// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package logcompactprocessor

import (
	"context"
	"fmt"
	"testing"

	"go.opentelemetry.io/collector/consumer/consumertest"
	"go.opentelemetry.io/collector/pdata/plog"
)

func benchLogs(n int) plog.Logs {
	recs := make([]rec, n)
	for i := range recs {
		recs[i] = rec{
			fmt.Sprintf("2026-12-18T10:00:%02d.%03dZ INFO [http-nio-8080-exec-%d] com.example.OrderService - Order %d created for customer %d in %d ms", i%60, i%1000, i%16, 100000+i, i%977, i%300),
			"<*> INFO <*> com.example.OrderService - Order <*> created for customer <*> in <*> ms",
		}
	}
	return makeLogs(recs...)
}

func BenchmarkConsumeLogs(b *testing.B) {
	p, err := newLogCompactProcessor(processortestSettings(), defaultCfg(), consumertest.NewNop())
	if err != nil {
		b.Fatal(err)
	}
	src := benchLogs(1000)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		ld := plog.NewLogs()
		src.CopyTo(ld)
		b.StartTimer()
		if err := p.ConsumeLogs(context.Background(), ld); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(b.N*1000)/b.Elapsed().Seconds(), "records/s")
}

func BenchmarkAlignEncode(b *testing.B) {
	body := "2026-12-18T10:00:01.123Z INFO [http-nio-8080-exec-3] com.example.OrderService - Order 100001 created for customer 42 in 17 ms"
	tmpl := "<*> INFO <*> com.example.OrderService - Order <*> created for customer <*> in <*> ms"
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		segs, vals, _ := align(body, tmpl)
		c := canonicalTemplate(segs)
		_ = encodeEvent(templateID(c), vals)
	}
}

func BenchmarkDecode(b *testing.B) {
	body := "2026-12-18T10:00:01.123Z INFO [http-nio-8080-exec-3] com.example.OrderService - Order 100001 created for customer 42 in 17 ms"
	segs, vals, _ := align(body, "<*> INFO <*> com.example.OrderService - Order <*> created for customer <*> in <*> ms")
	c := canonicalTemplate(segs)
	enc := encodeEvent(templateID(c), vals)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _ = decodeEvent(enc, c)
	}
}
