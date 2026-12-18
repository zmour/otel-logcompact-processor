// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package logcompactprocessor // import "github.com/zmour/otel-logcompact-processor/logcompactprocessor"

import (
	"context"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/pdata/pcommon"
	"go.opentelemetry.io/collector/pdata/plog"
	"go.opentelemetry.io/collector/processor"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/zmour/otel-logcompact-processor/logcompactprocessor/internal/metadata"
)

const (
	// templateAttribute is written by the drain processor.
	templateAttribute = "log.record.template"
	// recordTypeAttribute marks dictionary records.
	recordTypeAttribute  = "logcompact.record_type"
	recordTypeDictionary = "dictionary"
	scopeName            = "github.com/zmour/otel-logcompact-processor/logcompactprocessor"
)

// Reasons a record is sent unencoded (values of the "reason" metric attribute).
const (
	reasonNotText           = "not_text"
	reasonNoTemplate        = "no_template"
	reasonTemplateMismatch  = "template_mismatch"
	reasonIDCollision       = "id_collision"
	reasonBelowMinOccurs    = "below_min_occurrences"
	reasonNoGain            = "no_gain"
	reasonRoundtripMismatch = "roundtrip_mismatch"
	reasonMarkerEscaped     = "marker_escaped"
)

// sentMark records the dictionary state of a template before this batch
// marked it as sent, so it can be restored if the next consumer fails.
type sentMark struct {
	entry    *templateEntry
	sent     bool
	lastSent time.Time
}

type logCompactProcessor struct {
	cfg       *Config
	next      consumer.Logs
	telemetry *metadata.TelemetryBuilder
	now       func() time.Time

	mu    sync.Mutex
	cache *templateCache

	// pre-built metric options, one per reason
	reasonOpts map[string]metric.AddOption
}

var _ processor.Logs = (*logCompactProcessor)(nil)

func newLogCompactProcessor(set processor.Settings, cfg *Config, next consumer.Logs) (*logCompactProcessor, error) {
	tel, err := metadata.NewTelemetryBuilder(set.TelemetrySettings)
	if err != nil {
		return nil, err
	}
	reasons := []string{
		reasonNotText, reasonNoTemplate, reasonTemplateMismatch, reasonIDCollision,
		reasonBelowMinOccurs, reasonNoGain, reasonRoundtripMismatch, reasonMarkerEscaped,
	}
	opts := make(map[string]metric.AddOption, len(reasons))
	for _, r := range reasons {
		opts[r] = metric.WithAttributeSet(attribute.NewSet(attribute.String("reason", r)))
	}
	return &logCompactProcessor{
		cfg:        cfg,
		next:       next,
		telemetry:  tel,
		now:        time.Now,
		cache:      newTemplateCache(cfg.MaxTemplates),
		reasonOpts: opts,
	}, nil
}

func (*logCompactProcessor) Start(context.Context, component.Host) error { return nil }

func (p *logCompactProcessor) Shutdown(context.Context) error {
	p.telemetry.Shutdown()
	return nil
}

func (*logCompactProcessor) Capabilities() consumer.Capabilities {
	return consumer.Capabilities{MutatesData: true}
}

// batchStats accumulates metric values for one ConsumeLogs call.
type batchStats struct {
	encoded  int64
	raw      map[string]int64
	bytesIn  int64
	bytesOut int64
}

// ConsumeLogs encodes eligible records, appends dictionary records, and hands
// the batch to the next consumer. Templates first sent in this batch are only
// kept as sent if the next consumer accepts it.
func (p *logCompactProcessor) ConsumeLogs(ctx context.Context, ld plog.Logs) error {
	stats := batchStats{raw: make(map[string]int64)}
	var marks []sentMark

	p.mu.Lock()
	now := p.now()
	rls := ld.ResourceLogs()
	for i := 0; i < rls.Len(); i++ {
		rl := rls.At(i)
		var dict []string
		inBatch := make(map[string]bool)
		sls := rl.ScopeLogs()
		for j := 0; j < sls.Len(); j++ {
			lrs := sls.At(j).LogRecords()
			for k := 0; k < lrs.Len(); k++ {
				e := p.processRecord(lrs.At(k), &stats)
				if e == nil || inBatch[e.id] {
					continue
				}
				if e.sent && now.Sub(e.lastSent) < p.cfg.DictionaryInterval {
					continue
				}
				inBatch[e.id] = true
				marks = append(marks, sentMark{entry: e, sent: e.sent, lastSent: e.lastSent})
				e.sent, e.lastSent = true, now
				dict = append(dict, dictionaryBody(e.id, e.canonical))
			}
		}
		if len(dict) > 0 {
			appendDictionary(rl, dict, now, &stats)
		}
	}
	p.mu.Unlock()

	p.telemetry.ProcessorLogcompactBytesIn.Add(ctx, stats.bytesIn)
	p.telemetry.ProcessorLogcompactBytesOut.Add(ctx, stats.bytesOut)
	if stats.encoded > 0 {
		p.telemetry.ProcessorLogcompactRecordsEncoded.Add(ctx, stats.encoded)
	}
	for r, n := range stats.raw {
		p.telemetry.ProcessorLogcompactRecordsRaw.Add(ctx, n, p.reasonOpts[r])
	}

	err := p.next.ConsumeLogs(ctx, ld)
	if err != nil && len(marks) > 0 {
		p.mu.Lock()
		for _, m := range marks {
			// Only roll back if the entry was not evicted or re-sent since.
			if p.cache.byID[m.entry.id] == m.entry {
				m.entry.sent, m.entry.lastSent = m.sent, m.lastSent
			}
		}
		p.mu.Unlock()
	}
	return err
}

func appendDictionary(rl plog.ResourceLogs, bodies []string, now time.Time, stats *batchStats) {
	sl := rl.ScopeLogs().AppendEmpty()
	sl.Scope().SetName(scopeName)
	ts := pcommon.NewTimestampFromTime(now)
	for _, b := range bodies {
		lr := sl.LogRecords().AppendEmpty()
		lr.SetTimestamp(ts)
		lr.SetObservedTimestamp(ts)
		lr.Body().SetStr(b)
		lr.Attributes().PutStr(recordTypeAttribute, recordTypeDictionary)
		stats.bytesOut += int64(len(b))
	}
}

// processRecord encodes lr in place when it is safe and worthwhile, and
// returns the template entry it was encoded with (nil when sent raw).
func (p *logCompactProcessor) processRecord(lr plog.LogRecord, stats *batchStats) *templateEntry {
	body := lr.Body()
	if body.Type() != pcommon.ValueTypeStr {
		n := int64(len(body.AsString()))
		stats.bytesIn += n
		stats.bytesOut += n
		stats.raw[reasonNotText]++
		return nil
	}
	orig := body.Str()
	stats.bytesIn += int64(len(orig))

	e, enc, reason := p.tryEncode(lr, orig)
	if reason != "" {
		if strings.HasPrefix(orig, markerFamily) {
			escaped := markerEscaped + orig
			body.SetStr(escaped)
			stats.bytesOut += int64(len(escaped))
			stats.raw[reasonMarkerEscaped]++
			return nil
		}
		stats.bytesOut += int64(len(orig))
		stats.raw[reason]++
		return nil
	}
	body.SetStr(enc)
	stats.bytesOut += int64(len(enc))
	stats.encoded++
	return e
}

// tryEncode returns the template entry and encoded body, or the reason the
// record must be sent as is.
func (p *logCompactProcessor) tryEncode(lr plog.LogRecord, orig string) (*templateEntry, string, string) {
	if !utf8.ValidString(orig) {
		return nil, "", reasonNotText
	}
	tv, ok := lr.Attributes().Get(templateAttribute)
	if !ok || tv.Type() != pcommon.ValueTypeStr || tv.Str() == "" {
		return nil, "", reasonNoTemplate
	}
	segments, values, ok := align(orig, tv.Str())
	if !ok {
		return nil, "", reasonTemplateMismatch
	}
	canonical := canonicalTemplate(segments)
	id := templateID(canonical)

	e := p.cache.get(id)
	if e == nil {
		e = p.cache.add(id, canonical)
	} else if e.canonical != canonical {
		return nil, "", reasonIDCollision
	}
	e.seen++
	if e.seen < p.cfg.MinOccurrences {
		return nil, "", reasonBelowMinOccurs
	}
	enc := encodeEvent(id, values)
	if len(enc) >= len(orig) {
		return nil, "", reasonNoGain
	}
	if dec, ok := decodeEvent(enc, canonical); !ok || dec != orig {
		return nil, "", reasonRoundtripMismatch
	}
	return e, enc, ""
}
