// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

//go:generate make mdatagen

// Package logcompactprocessor implements a processor that losslessly encodes
// log bodies against the template written by the drain processor, and emits
// dictionary records so that a backend can restore every body byte for byte.
package logcompactprocessor // import "github.com/zmour/otel-logcompact-processor/logcompactprocessor"
