# OTel LogCompact — processor

Lossless, template-based encoding of log bodies for the OpenTelemetry
Collector. The `logcompact` processor uses the template written by the
`drain` processor to send the constant part of each log line once, in a
dictionary record, and only the variable values with each event. Every
original body can be restored byte for byte.

- Component: [`logcompactprocessor/`](logcompactprocessor/README.md) (Go module `github.com/zmour/otel-logcompact-processor/logcompactprocessor`, stability: development)
- Wire format and error cases: [SPEC.md](SPEC.md)
- Test lab: [`lab/`](lab) (Docker Compose: Collector built with OCB, Splunk Enterprise, log generator)
- Search-time decoder for Splunk: [otel_log_compact_for_splunk](https://github.com/zmour/otel_log_compact_for_splunk)
- Notes for a donation to opentelemetry-collector-contrib: [CONTRIBUTION.md](CONTRIBUTION.md)

## Measured results

Lab run on 2026-12-18, Collector v0.167.0 (all components), Splunk Enterprise
10.6.2.5, 20,000 synthetic events per data set, default processor settings.
The same files are sent to two indexes, `raw` and `compact`.

### Volume (Splunk `license_usage.log`, dictionary included)

Gain = 1 − (compact bytes + dictionary bytes) / raw bytes.

| Data set | Raw bytes | Compact bytes | Dictionary bytes | Gain |
|---|---:|---:|---:|---:|
| Application (Java-style) | 2,937,756 | 1,729,200 | 1,174 | **41.1 %** |
| JSON | 3,318,978 | 1,674,076 | 1,012 | **49.5 %** |
| Linux syslog | 2,291,150 | 1,616,162 | 1,041 | **29.4 %** |
| Windows Security (text, multi-line) | 11,387,347 | 8,646,055 | 1,721 | **24.1 %** |
| High cardinality text | 1,980,967 | 1,980,967 | 0 | **0.0 %** |
| Total | 21,916,198 | 15,646,460 | 4,948 | **28.6 %** |

High-cardinality lines get no stable template, so they are sent unchanged
(`below_min_occurrences`): the processor adds no overhead there.
Source: [`lab/results/license-usage.json`](lab/results/license-usage.json).

### Correctness

| Check | Result | Evidence |
|---|---|---|
| Round-trip fuzzing, 10 minutes (`make fuzz`) | PASS, 21,980,854 executions, 0 difference | [`fuzz-10m.txt`](lab/results/fuzz-10m.txt) |
| `go vet`, `go test -race` (`make test`) | PASS, 98.7 % statement coverage | [`make-test.txt`](lab/results/make-test.txt) |
| End to end (`make e2e`): same event count in `raw` and `compact`, SHA-256 of every decoded event | 100,000 / 100,000 events, 0 mismatch, 5 data sets | [`e2e.log`](lab/results/e2e.log), [`e2e-after-restart.json`](lab/results/e2e-after-restart.json) |
| Collector restarted mid-run, KV Store emptied then rebuilt from the index | 0 mismatch, 0 missing template | [`e2e-after-rebuild.json`](lab/results/e2e-after-rebuild.json) |

Unit tests cover multiple spaces, tabs, invalid UTF-8, `|`, `\`, multi-line
bodies, empty bodies and bodies that start with the marker.

### Performance (`go test -bench`, Intel Core Ultra 5 125H)

| Benchmark | Result |
|---|---|
| `ConsumeLogs`, batches of 1,000 application lines | ~185,000 records/s per core, 87 allocations per record |
| Align + encode one line | ~3.4 µs |
| Decode one line | ~1.4 µs |

Source: [`lab/results/go-bench.txt`](lab/results/go-bench.txt).

## Usage

Requirements: Go 1.26, GNU make, Docker with Compose v2, Python 3.

```sh
make test     # go vet, go test -race, vendor-neutrality check
make fuzz     # 10-minute round-trip fuzzing (FUZZTIME=10m)
make e2e      # lab end-to-end test (Splunk license accepted via SPLUNK_START_ARGS)
make bench    # Go benchmarks + volume measurement from license_usage.log
make lab-down
```

`make e2e` expects a checkout of
[otel_log_compact_for_splunk](https://github.com/zmour/otel_log_compact_for_splunk)
next to this repository (or `APP_DIR=/path/to/it`). Lab credentials are random
and generated into `lab/.env` (git-ignored) on first run.

Build a Collector with the processor using the
[OpenTelemetry Collector Builder](https://opentelemetry.io/docs/collector/custom-collector/),
as in [`lab/collector/builder-config.yaml`](lab/collector/builder-config.yaml).

## CI

[`ci/github-actions-ci.yml`](ci/github-actions-ci.yml) runs `make test`, a
60-second fuzz run, the benchmarks and the OCB build. It is not active yet:
move it to `.github/workflows/` to enable it.

## License

Apache-2.0, see [LICENSE](LICENSE).
