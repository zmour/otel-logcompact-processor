// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package logcompactprocessor // import "github.com/zmour/otel-logcompact-processor/logcompactprocessor"

import (
	"context"
	"time"

	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/processor"

	"github.com/zmour/otel-logcompact-processor/logcompactprocessor/internal/metadata"
)

// NewFactory returns a new factory for the logcompact processor.
func NewFactory() processor.Factory {
	return processor.NewFactory(
		metadata.Type,
		createDefaultConfig,
		processor.WithLogs(createLogsProcessor, metadata.LogsStability),
	)
}

func createDefaultConfig() component.Config {
	return &Config{
		MinOccurrences:     3,
		DictionaryInterval: time.Hour,
		MaxTemplates:       10000,
	}
}

func createLogsProcessor(
	_ context.Context,
	set processor.Settings,
	cfg component.Config,
	next consumer.Logs,
) (processor.Logs, error) {
	return newLogCompactProcessor(set, cfg.(*Config), next)
}
