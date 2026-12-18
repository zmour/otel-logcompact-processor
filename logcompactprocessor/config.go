// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package logcompactprocessor // import "github.com/zmour/otel-logcompact-processor/logcompactprocessor"

import (
	"errors"
	"time"
)

// Config defines configuration for the logcompact processor.
type Config struct {
	// MinOccurrences is how many times a template must have been seen (the
	// current record included) before records using it are encoded. Default: 3.
	MinOccurrences int `mapstructure:"min_occurrences"`

	// DictionaryInterval is how often a template in use is sent again in a
	// dictionary record. Default: 1h.
	DictionaryInterval time.Duration `mapstructure:"dictionary_interval"`

	// MaxTemplates bounds the number of templates kept in memory (LRU).
	// Default: 10000.
	MaxTemplates int `mapstructure:"max_templates"`

	// prevent unkeyed literal initialization
	_ struct{}
}

// Validate checks the Config for invalid values.
func (cfg *Config) Validate() error {
	var errs []error
	if cfg.MinOccurrences < 1 {
		errs = append(errs, errors.New("min_occurrences must be >= 1"))
	}
	if cfg.DictionaryInterval <= 0 {
		errs = append(errs, errors.New("dictionary_interval must be > 0"))
	}
	if cfg.MaxTemplates < 1 {
		errs = append(errs, errors.New("max_templates must be >= 1"))
	}
	return errors.Join(errs...)
}
