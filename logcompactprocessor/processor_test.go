// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package logcompactprocessor

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component/componenttest"
	"go.opentelemetry.io/collector/confmap/confmaptest"
	"go.opentelemetry.io/collector/consumer/consumertest"
	"go.opentelemetry.io/collector/pdata/plog"
	"go.opentelemetry.io/collector/processor"
	"go.opentelemetry.io/collector/processor/processortest"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/metric/metricdata/metricdatatest"

	"github.com/zmour/otel-logcompact-processor/logcompactprocessor/internal/metadata"
	"github.com/zmour/otel-logcompact-processor/logcompactprocessor/internal/metadatatest"
)

const loginTmpl = "user <*> logged in from <*>"

// rec is a test log record: body and optional drain template.
type rec struct{ body, tmpl string }

func makeLogs(recs ...rec) plog.Logs {
	ld := plog.NewLogs()
	lrs := ld.ResourceLogs().AppendEmpty().ScopeLogs().AppendEmpty().LogRecords()
	for _, r := range recs {
		lr := lrs.AppendEmpty()
		lr.Body().SetStr(r.body)
		if r.tmpl != "" {
			lr.Attributes().PutStr(templateAttribute, r.tmpl)
		}
	}
	return ld
}

func login(i int) rec {
	return rec{fmt.Sprintf("user user%04d logged in from 10.0.%d.%d", i, i/256, i%256), loginTmpl}
}

// testDecoder plays the backend: it learns dictionary records and decodes
// every other record.
type testDecoder struct{ dict map[string]string }

func newTestDecoder() *testDecoder { return &testDecoder{dict: map[string]string{}} }

// split returns decoded event bodies and the number of dictionary records.
func (d *testDecoder) split(t *testing.T, ld plog.Logs) (bodies, statuses []string, dictCount int) {
	t.Helper()
	// Dictionary records first: the backend looks templates up at search time.
	forEach(ld, func(lr plog.LogRecord) {
		if v, ok := lr.Attributes().Get(recordTypeAttribute); ok && v.Str() == recordTypeDictionary {
			b := lr.Body().Str()
			require.True(t, strings.HasPrefix(b, markerDictionary))
			rest := b[len(markerDictionary):]
			i := strings.IndexByte(rest, '|')
			require.Positive(t, i)
			d.dict[rest[:i]] = rest[i+1:]
			dictCount++
		}
	})
	forEach(ld, func(lr plog.LogRecord) {
		if _, ok := lr.Attributes().Get(recordTypeAttribute); ok {
			return
		}
		out, st := decodeBody(lr.Body().AsString(), func(id string) (string, bool) {
			c, ok := d.dict[id]
			return c, ok
		})
		bodies = append(bodies, out)
		statuses = append(statuses, st)
	})
	return bodies, statuses, dictCount
}

func forEach(ld plog.Logs, f func(plog.LogRecord)) {
	rls := ld.ResourceLogs()
	for i := 0; i < rls.Len(); i++ {
		sls := rls.At(i).ScopeLogs()
		for j := 0; j < sls.Len(); j++ {
			lrs := sls.At(j).LogRecords()
			for k := 0; k < lrs.Len(); k++ {
				f(lrs.At(k))
			}
		}
	}
}

func newTestProcessor(t *testing.T, cfg *Config, next *consumertest.LogsSink) *logCompactProcessor {
	t.Helper()
	p, err := newLogCompactProcessor(processortest.NewNopSettings(metadata.Type), cfg, next)
	require.NoError(t, err)
	return p
}

func defaultCfg() *Config { return createDefaultConfig().(*Config) }

func bodiesOf(recs []rec) []string {
	out := make([]string, len(recs))
	for i, r := range recs {
		out[i] = r.body
	}
	return out
}

func TestConfig(t *testing.T) {
	cm, err := confmaptest.LoadConf("testdata/config.yaml")
	require.NoError(t, err)
	cfg := defaultCfg()
	require.NoError(t, cm.Unmarshal(cfg))
	assert.Equal(t, 5, cfg.MinOccurrences)
	assert.Equal(t, 10*time.Minute, cfg.DictionaryInterval)
	assert.Equal(t, 500, cfg.MaxTemplates)
	require.NoError(t, cfg.Validate())

	require.NoError(t, defaultCfg().Validate())
	assert.Equal(t, 3, defaultCfg().MinOccurrences)
	assert.Equal(t, time.Hour, defaultCfg().DictionaryInterval)
	assert.Equal(t, 10000, defaultCfg().MaxTemplates)

	bad := &Config{}
	err = bad.Validate()
	require.Error(t, err)
	for _, k := range []string{"min_occurrences", "dictionary_interval", "max_templates"} {
		assert.Contains(t, err.Error(), k)
	}
}

func TestEncodesAfterMinOccurrencesAndRoundTrips(t *testing.T) {
	sink := new(consumertest.LogsSink)
	p := newTestProcessor(t, defaultCfg(), sink)
	var recs []rec
	for i := 0; i < 10; i++ {
		recs = append(recs, login(i))
	}
	require.NoError(t, p.ConsumeLogs(context.Background(), makeLogs(recs...)))

	bodies, statuses, dicts := newTestDecoder().split(t, sink.AllLogs()[0])
	assert.Equal(t, bodiesOf(recs), bodies)
	assert.Equal(t, 1, dicts, "one dictionary record for one template")
	assert.Equal(t, []string{"not_encoded", "not_encoded"}, statuses[:2], "below min_occurrences")
	for _, s := range statuses[2:] {
		assert.Equal(t, "decoded", s)
	}
}

func TestFallbackReasons(t *testing.T) {
	cfg := defaultCfg()
	cfg.MinOccurrences = 1
	tests := []struct {
		name   string
		setup  func(lr plog.LogRecord)
		reason string
		want   func(t *testing.T, lr plog.LogRecord)
	}{
		{"bytes body", func(lr plog.LogRecord) {
			lr.Body().SetEmptyBytes().FromRaw([]byte("user a logged in from b"))
			lr.Attributes().PutStr(templateAttribute, loginTmpl)
		}, reasonNotText, nil},
		{"map body", func(lr plog.LogRecord) {
			lr.Body().SetEmptyMap().PutStr("k", "v")
			lr.Attributes().PutStr(templateAttribute, "<*>")
		}, reasonNotText, nil},
		{"invalid utf8", func(lr plog.LogRecord) {
			lr.Body().SetStr("user \xff\xfe logged in from 10.0.0.1")
			lr.Attributes().PutStr(templateAttribute, loginTmpl)
		}, reasonNotText, nil},
		{"empty body", func(lr plog.LogRecord) {
			lr.Body().SetStr("")
			lr.Attributes().PutStr(templateAttribute, "<*>")
		}, reasonTemplateMismatch, nil},
		{"no template", func(lr plog.LogRecord) {
			lr.Body().SetStr("user alice logged in from 10.0.0.1")
		}, reasonNoTemplate, nil},
		{"non-string template", func(lr plog.LogRecord) {
			lr.Body().SetStr("user alice logged in from 10.0.0.1")
			lr.Attributes().PutInt(templateAttribute, 3)
		}, reasonNoTemplate, nil},
		{"mismatch", func(lr plog.LogRecord) {
			lr.Body().SetStr("user alice logged out")
			lr.Attributes().PutStr(templateAttribute, loginTmpl)
		}, reasonTemplateMismatch, nil},
		{"no gain", func(lr plog.LogRecord) {
			lr.Body().SetStr("a b")
			lr.Attributes().PutStr(templateAttribute, "<*> <*>")
		}, reasonNoGain, nil},
		{"raw body starting with marker", func(lr plog.LogRecord) {
			lr.Body().SetStr("@lc1|abc")
		}, reasonMarkerEscaped, func(t *testing.T, lr plog.LogRecord) {
			assert.Equal(t, "@lc1!@lc1|abc", lr.Body().Str())
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tel := componenttest.NewTelemetry()
			t.Cleanup(func() { require.NoError(t, tel.Shutdown(context.Background())) })
			sink := new(consumertest.LogsSink)
			p, err := newLogCompactProcessor(metadatatest.NewSettings(tel), cfg, sink)
			require.NoError(t, err)

			ld := plog.NewLogs()
			lr := ld.ResourceLogs().AppendEmpty().ScopeLogs().AppendEmpty().LogRecords().AppendEmpty()
			tt.setup(lr)
			orig := plog.NewLogs()
			ld.CopyTo(orig)
			require.NoError(t, p.ConsumeLogs(context.Background(), ld))

			out := sink.AllLogs()[0]
			assert.Equal(t, 1, out.LogRecordCount(), "no dictionary record for a raw event")
			got := out.ResourceLogs().At(0).ScopeLogs().At(0).LogRecords().At(0)
			if tt.want != nil {
				tt.want(t, got)
			} else {
				assert.Equal(t, orig.ResourceLogs().At(0).ScopeLogs().At(0).LogRecords().At(0).Body().AsRaw(), got.Body().AsRaw())
			}
			metadatatest.AssertEqualProcessorLogcompactRecordsRaw(t, tel, []metricdata.DataPoint[int64]{
				{Value: 1, Attributes: attribute.NewSet(attribute.String("reason", tt.reason))},
			}, metricdatatest.IgnoreTimestamp())
		})
	}
}

func TestEncodedMarkerBodyIsNeverMisdecoded(t *testing.T) {
	cfg := defaultCfg()
	cfg.MinOccurrences = 1
	sink := new(consumertest.LogsSink)
	p := newTestProcessor(t, cfg, sink)
	// A raw log that looks exactly like an encoded event, with a template
	// that cannot be used, and one that can be encoded.
	recs := []rec{
		{"@lc1|0|x", ""},
		{"@lc1!already escaped", ""},
		{"@lc1d|0|dictionary lookalike", ""},
		{"@lc1|abc user alice logged in from somewhere-long", "@lc1|abc user <*> logged in from <*>"},
	}
	require.NoError(t, p.ConsumeLogs(context.Background(), makeLogs(recs...)))
	bodies, statuses, _ := newTestDecoder().split(t, sink.AllLogs()[0])
	assert.Equal(t, bodiesOf(recs), bodies)
	assert.Equal(t, []string{"escaped", "escaped", "escaped", "decoded"}, statuses)
}

func TestIDCollision(t *testing.T) {
	cfg := defaultCfg()
	cfg.MinOccurrences = 1
	sink := new(consumertest.LogsSink)
	p := newTestProcessor(t, cfg, sink)
	r := login(1)
	segs, _, ok := align(r.body, r.tmpl)
	require.True(t, ok)
	// Force another template onto the ID this record would get.
	p.cache.add(templateID(canonicalTemplate(segs)), "something else")

	require.NoError(t, p.ConsumeLogs(context.Background(), makeLogs(r)))
	got := sink.AllLogs()[0]
	assert.Equal(t, 1, got.LogRecordCount())
	assert.Equal(t, r.body, got.ResourceLogs().At(0).ScopeLogs().At(0).LogRecords().At(0).Body().Str())
}

func TestDictionaryReemission(t *testing.T) {
	cfg := defaultCfg()
	cfg.MinOccurrences = 1
	cfg.DictionaryInterval = time.Minute
	sink := new(consumertest.LogsSink)
	p := newTestProcessor(t, cfg, sink)
	now := time.Unix(1_700_000_000, 0)
	p.now = func() time.Time { return now }

	send := func(i int) int {
		sink.Reset()
		require.NoError(t, p.ConsumeLogs(context.Background(), makeLogs(login(i), login(i+1))))
		_, _, n := newTestDecoder().split(t, sink.AllLogs()[0])
		return n
	}
	assert.Equal(t, 1, send(0), "first use")
	assert.Equal(t, 0, send(2), "already sent")
	now = now.Add(59 * time.Second)
	assert.Equal(t, 0, send(4), "interval not elapsed")
	now = now.Add(time.Second)
	assert.Equal(t, 1, send(6), "interval elapsed")

	// Restart: a new processor has no state and sends the template again.
	p2 := newTestProcessor(t, cfg, sink)
	sink.Reset()
	require.NoError(t, p2.ConsumeLogs(context.Background(), makeLogs(login(8))))
	_, _, n := newTestDecoder().split(t, sink.AllLogs()[0])
	assert.Equal(t, 1, n, "after restart")
}

type failingSink struct {
	consumertest.LogsSink
	fail bool
}

func (f *failingSink) ConsumeLogs(ctx context.Context, ld plog.Logs) error {
	if f.fail {
		return errors.New("downstream unavailable")
	}
	return f.LogsSink.ConsumeLogs(ctx, ld)
}

func TestDictionaryNotMarkedSentOnDownstreamError(t *testing.T) {
	cfg := defaultCfg()
	cfg.MinOccurrences = 1
	sink := &failingSink{fail: true}
	p, err := newLogCompactProcessor(processortest.NewNopSettings(metadata.Type), cfg, sink)
	require.NoError(t, err)

	err = p.ConsumeLogs(context.Background(), makeLogs(login(1)))
	require.EqualError(t, err, "downstream unavailable")

	sink.fail = false
	require.NoError(t, p.ConsumeLogs(context.Background(), makeLogs(login(2))))
	bodies, statuses, n := newTestDecoder().split(t, sink.AllLogs()[0])
	assert.Equal(t, 1, n, "template sent again after the failed batch")
	assert.Equal(t, []string{login(2).body}, bodies)
	assert.Equal(t, []string{"decoded"}, statuses)
}

func TestLRUEvictionReemits(t *testing.T) {
	cfg := defaultCfg()
	cfg.MinOccurrences = 1
	cfg.MaxTemplates = 2
	sink := new(consumertest.LogsSink)
	p := newTestProcessor(t, cfg, sink)
	tmpl := func(n int) rec {
		return rec{fmt.Sprintf("template%d has a fairly long constant text part x", n), fmt.Sprintf("template%d has a fairly long constant text part <*>", n)}
	}
	dicts := func(r rec) int {
		sink.Reset()
		require.NoError(t, p.ConsumeLogs(context.Background(), makeLogs(r)))
		_, _, n := newTestDecoder().split(t, sink.AllLogs()[0])
		return n
	}
	assert.Equal(t, 1, dicts(tmpl(1)))
	assert.Equal(t, 1, dicts(tmpl(2)))
	assert.Equal(t, 0, dicts(tmpl(1)))
	assert.Equal(t, 1, dicts(tmpl(3)), "evicts template 2")
	assert.Equal(t, 2, p.cache.len())
	assert.Equal(t, 1, dicts(tmpl(2)), "evicted template is sent again")
	assert.Equal(t, 0, dicts(tmpl(3)))
}

func TestDictionaryKeepsResourceAndCountsBytes(t *testing.T) {
	tel := componenttest.NewTelemetry()
	t.Cleanup(func() { require.NoError(t, tel.Shutdown(context.Background())) })
	sink := new(consumertest.LogsSink)
	cfg := defaultCfg()
	cfg.MinOccurrences = 1
	p, err := newLogCompactProcessor(metadatatest.NewSettings(tel), cfg, sink)
	require.NoError(t, err)

	ld := makeLogs(login(1), login(2))
	ld.ResourceLogs().At(0).Resource().Attributes().PutStr("service.name", "svc")
	in := int64(len(login(1).body) + len(login(2).body))
	require.NoError(t, p.ConsumeLogs(context.Background(), ld))

	out := sink.AllLogs()[0]
	require.Equal(t, 1, out.ResourceLogs().Len())
	require.Equal(t, 2, out.ResourceLogs().At(0).ScopeLogs().Len())
	var outBytes int64
	forEach(out, func(lr plog.LogRecord) { outBytes += int64(len(lr.Body().Str())) })

	metadatatest.AssertEqualProcessorLogcompactBytesIn(t, tel, []metricdata.DataPoint[int64]{{Value: in}}, metricdatatest.IgnoreTimestamp())
	metadatatest.AssertEqualProcessorLogcompactBytesOut(t, tel, []metricdata.DataPoint[int64]{{Value: outBytes}}, metricdatatest.IgnoreTimestamp())
	metadatatest.AssertEqualProcessorLogcompactRecordsEncoded(t, tel, []metricdata.DataPoint[int64]{{Value: 2}}, metricdatatest.IgnoreTimestamp())
}

func TestFactoryLifecycle(t *testing.T) {
	f := NewFactory()
	sink := new(consumertest.LogsSink)
	p, err := f.CreateLogs(context.Background(), processortest.NewNopSettings(metadata.Type), f.CreateDefaultConfig(), sink)
	require.NoError(t, err)
	require.NoError(t, p.Start(context.Background(), componenttest.NewNopHost()))
	assert.True(t, p.Capabilities().MutatesData)
	require.NoError(t, p.Shutdown(context.Background()))
}

func processortestSettings() processor.Settings {
	return processortest.NewNopSettings(metadata.Type)
}
