# Log Compact Processor

| Status    |                  |
| --------- | ---------------- |
| Stability | [development]: logs |
| Code Owners | [@zmour](https://github.com/zmour) |

[development]: https://github.com/open-telemetry/opentelemetry-collector/blob/main/docs/component-stability.md#development

The Log Compact Processor replaces each log body with a short, reversible
encoding built from the template that the
[drain processor](https://github.com/open-telemetry/opentelemetry-collector-contrib/tree/main/processor/drainprocessor)
writes in `log.record.template`. The constant part of the line is sent once,
in a *dictionary* record; each event only carries its variable values. A
backend restores every body **byte for byte** at read time.

The processor never drops a record. When it cannot prove that the encoding is
lossless, it sends the original body.

## How it works

```
filelog -> drain -> logcompact -> batch -> exporter
```

1. Body and template are aligned token by token, the way Drain tokenises
   (leading/trailing whitespace kept aside, split on single spaces). `<*>` and
   masking tokens such as `<ip>` are variables; every other byte, spaces and
   tabs included, is copied from the body and forms the **exact template**.
2. The template ID is the XXH3-64 hash of the exact template, in base62: the
   same template gets the same ID on every collector.
3. The body becomes `@lc1|<id>|<value1>|...|<valueN>`, where `\`, `|`, LF and CR
   are escaped.
4. The result is decoded in memory and compared with the original. The
   original is sent instead when:
   - the decoded body differs from the original (`roundtrip_mismatch`);
   - the encoding is not shorter (`no_gain`);
   - the body is not a valid UTF-8 string (`not_text`);
   - the template attribute is missing (`no_template`) or does not align (`template_mismatch`);
   - the ID already belongs to another template (`id_collision`);
   - the template was seen fewer than `min_occurrences` times (`below_min_occurrences`).
5. A new template is sent in a dictionary record (body
   `@lc1d|<id>|<template>`, attribute `logcompact.record_type=dictionary`) in
   the same batch as the first event that uses it. It is sent again after a
   restart, every `dictionary_interval`, and when it comes back after an LRU
   eviction. If the next consumer returns an error, the template is not marked
   as sent.
6. A raw body that starts with `@lc` is sent as `@lc1!` + body, so that it is
   never decoded by mistake.

The full wire format is in [SPEC.md](../SPEC.md).

## Configuration

```yaml
processors:
  logcompact:
    min_occurrences: 3          # default 3, >= 1
    dictionary_interval: 1h     # default 1h, > 0
    max_templates: 10000        # default 10000, >= 1 (LRU size)
```

Split dictionary records from events with the routing connector:

```yaml
connectors:
  routing:
    default_pipelines: [logs/events]
    table:
      - condition: log.attributes["logcompact.record_type"] == "dictionary"
        pipelines: [logs/dictionary]

service:
  pipelines:
    logs/in:
      receivers: [filelog]
      processors: [drain, logcompact]
      exporters: [routing]
    logs/events:
      receivers: [routing]
      processors: [batch]
      exporters: [otlphttp/events]
    logs/dictionary:
      receivers: [routing]
      processors: [batch]
      exporters: [otlphttp/dictionary]
```

## Metrics

| Metric | Description |
|---|---|
| `otelcol_processor_logcompact_records_encoded` | Records whose body was encoded. |
| `otelcol_processor_logcompact_records_raw{reason}` | Records sent with their original body, by reason (the reasons above, plus `marker_escaped`). |
| `otelcol_processor_logcompact_bytes_in` | Body bytes received. |
| `otelcol_processor_logcompact_bytes_out` | Body bytes sent, dictionary records included. |

## Limitations

- Drain `extra_delimiters` are not supported: such records are sent raw (`template_mismatch`).
- Two variables in one token without a literal between them are not encoded.
- The template is read from `log.record.template` (the drain processor default).
- State is kept in memory only: after a restart every template is sent again.
