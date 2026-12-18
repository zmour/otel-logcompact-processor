# logcompact processor — specification (v1)

Reversible, byte-exact encoding of log bodies using the template written by
`drainprocessor` (`log.record.template`). Pipeline:
`filelog -> drain -> logcompact -> batch -> <exporter>`.

## Alignment
1. Body must be a valid UTF-8 string, otherwise it is sent unchanged (`not_text`).
2. Body and template are tokenised the way Drain does it: leading/trailing
   Unicode whitespace is cut off (kept verbatim as prefix/suffix), the rest is
   split on single spaces `" "` (empty tokens allowed). Token counts must match.
3. In each template token, `<*>` and mask tokens `<name>` are **variables**;
   everything else is literal and must equal the body token byte for byte.
   A token mixing literals and variables is matched piecewise.
4. The **exact template** is the list of literal segments `s0..sN` between the
   `N` variable values, copied from the body (spaces, tabs, prefix, suffix
   included). Drain `extra_delimiters` are not supported: such records fall
   back to raw (`template_mismatch`).

## Wire format
| Element | Format |
|---|---|
| Escaping (values and segments) | `\` → `\\`, `\|` → `\|`, LF → `\n`, CR → `\r` |
| Canonical template `T` | `esc(s0) \| esc(s1) \| … \| esc(sN)` |
| Template ID | `base62(XXH3-64(T))`, alphabet `0-9A-Za-z`, no padding |
| Encoded event body | `@lc1\|` ID `\|` esc(v1) `\|` … `\|` esc(vN) |
| Dictionary record body | `@lc1d\|` ID `\|` T, attribute `logcompact.record_type=dictionary` |
| Escaped raw body | `@lc1!` + original body |

Any raw body that starts with `@lc` (the marker family) is sent as an escaped
raw body, so a raw log is never decoded as an encoded one. Decoding: `@lc1|` →
look up ID, interleave segments and values; `@lc1!` → strip 5 bytes; anything
else is left as is.

## Decision per record (first matching reason wins)
| Reason | Condition |
|---|---|
| `not_text` | body is not a string, or not valid UTF-8 |
| `no_template` | template attribute absent or empty |
| `template_mismatch` | alignment fails |
| `id_collision` | ID already maps to a different canonical template |
| `below_min_occurrences` | template seen fewer than `min_occurrences` times (this record included) |
| `no_gain` | encoded body is not strictly shorter than the original |
| `roundtrip_mismatch` | in-memory decode differs from the original |
| — (encoded) | otherwise |

## Dictionary
A dictionary record is appended to the same batch (same resource, new scope)
the first time a template is used, after a restart (state is in memory only),
after `dictionary_interval` has elapsed since it was last sent, and after the
template was evicted from the LRU and seen again. If the next consumer returns
an error, templates emitted in that batch are not marked as sent.

## Configuration
| Key | Default | Rule |
|---|---|---|
| `min_occurrences` | `3` | ≥ 1 |
| `dictionary_interval` | `1h` | > 0 |
| `max_templates` | `10000` | ≥ 1 (LRU size) |

## Metrics
`otelcol_processor_logcompact_records_encoded`,
`otelcol_processor_logcompact_records_raw{reason}`,
`otelcol_processor_logcompact_bytes_in`, `otelcol_processor_logcompact_bytes_out`
(body bytes; `bytes_out` includes dictionary records, so it reflects the real output).

## Errors
The processor never drops or reorders records and never returns an error of its
own; downstream errors are returned unchanged.
