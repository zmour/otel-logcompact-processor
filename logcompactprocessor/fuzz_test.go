// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package logcompactprocessor

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/consumer/consumertest"
	"go.opentelemetry.io/collector/pdata/plog"
)

// drainLikeTemplate builds a template from body the way Drain lays it out
// (trimmed, split on single spaces), wildcarding the tokens selected by mask.
func drainLikeTemplate(body string, mask []byte) string {
	toks := strings.Split(strings.TrimSpace(body), " ")
	for i := range toks {
		if len(mask) == 0 {
			break
		}
		switch mask[i%len(mask)] % 4 {
		case 1:
			toks[i] = "<*>"
		case 2:
			if len(toks[i]) > 2 {
				toks[i] = toks[i][:1] + "<v>" + toks[i][len(toks[i])-1:]
			}
		}
	}
	return strings.Join(toks, " ")
}

// FuzzRoundTrip checks that every body the processor emits decodes back to
// the original, byte for byte, whatever the body and the template are.
func FuzzRoundTrip(f *testing.F) {
	seeds := []string{
		"user alice logged in from 10.0.0.1",
		"  two  spaces\tand tabs  ",
		"pipe | and backslash \\ and\nnewline\r\n",
		"@lc1|abc marker prefixed",
		"@lc1!escaped",
		"\xff\xfe invalid utf8",
		"",
		"ip=10.0.0.1, port=443",
	}
	for _, s := range seeds {
		f.Add(s, "", []byte{1, 0, 2})
		f.Add(s, s, []byte{})
	}
	f.Fuzz(func(t *testing.T, body, tmpl string, mask []byte) {
		if tmpl == "" {
			tmpl = drainLikeTemplate(body, mask)
		}
		// Codec level: alignment must reconstruct the body exactly.
		if segs, vals, ok := align(body, tmpl); ok {
			require.Equal(t, body, reconstruct(segs, vals))
			canonical := canonicalTemplate(segs)
			dec, ok := decodeEvent(encodeEvent(templateID(canonical), vals), canonical)
			require.True(t, ok)
			require.Equal(t, body, dec)
		}

		// Processor level: same body three times so it passes min_occurrences.
		sink := new(consumertest.LogsSink)
		cfg := defaultCfg()
		p, err := newLogCompactProcessor(processortestSettings(), cfg, sink)
		require.NoError(t, err)
		ld := plog.NewLogs()
		lrs := ld.ResourceLogs().AppendEmpty().ScopeLogs().AppendEmpty().LogRecords()
		for i := 0; i < 3; i++ {
			lr := lrs.AppendEmpty()
			lr.Body().SetStr(body)
			lr.Attributes().PutStr(templateAttribute, tmpl)
		}
		require.NoError(t, p.ConsumeLogs(context.Background(), ld))
		bodies, _, _ := newTestDecoder().split(t, sink.AllLogs()[0])
		require.Equal(t, []string{body, body, body}, bodies)
	})
}
