---
title: "Flag reference"
---

This page is the complete reference for `gq`'s command line: the invocation forms, every flag with its default, which flags combine with which modes, and the exit-code contract. The topic pages explain each area in depth; this one is for looking things up. Its examples run on `demo_data.gob`, the sample stream from [Getting sample data](00-overview.md#getting-sample-data).

## Invocation

```sh
gq [flags] [query]
```

- **No positional arguments** — reads from stdin (or the file given with `-f`) and prints all values.
- **One positional argument** — it is the query expression; input still comes from `-f` or stdin. If it names an existing file, there is no `-f`, and stdin is empty (`/dev/null` or an empty pipe), the file was meant as the input: `gq -count demo_data.gob </dev/null` is a usage error (exit 2) with the message below, given before any output. In a mode that takes no query (`-schema`, `-types`, `-stats`, `-diff`), a positional argument naming an existing file without `-f` gets the same answer whatever stdin holds: `gq -schema demo_data.gob` says `gq: pass the input with -f: gq -schema -f FILE`.
- **Two or more positional arguments** — usage error (exit 2). When one of them names an existing file, the message says how to pass it: `gq: pass the input with -f: gq -f FILE 'QUERY'`.

Flags may come before or after the query, as in jq, and the two orders mean the same:

```sh
gq -format json -f demo_data.gob .ID
gq -f demo_data.gob .ID -format json
```

`--` ends the flags: every argument after it is positional, so `gq -f demo_data.gob -- -Name` queries a field named `-Name`. A flag that takes a value takes the next argument whatever it looks like, so `-index -1` works anywhere.

Without `-f`, `gq` reads stdin. A stdin that is a terminal (a console on Windows), or on Unix any other character device except `/dev/null` (which reads as an empty stream, as `NUL` does on Windows), is a usage error rather than a wait for input nobody will type: `gq: no input: pass -f FILE or pipe a gob stream`, exit 2.

Query expressions use dot-separated field names in the spirit of jq. A leading `.` is accepted and stripped (`.Field` and `Field` are equivalent), and an empty expression — or none at all — matches the entire value. The full syntax is on the [Query language](01-query-language.md) page. Quote expressions containing `*`, `[`, `!`, or `|` so the shell passes them through untouched.

`-h` or `-help` prints the usage and every flag to stdout and exits 0. A malformed command line, such as an unknown flag, prints the error, the usage line and `run 'gq -h' for help` to stderr and exits 2.

## All flags

### Input

| Flag | Default | Description |
|------|---------|-------------|
| `-f`, `-file` | stdin | Input file path; if omitted, reads from stdin, which must not be a terminal. Compressed input (gzip, zstd, xz, bzip2, single-file zip) is detected by content and decompressed automatically; see [Compressed input](00-overview.md#compressed-input) |
| `-read-limit N` | 0 | Maximum decompressed bytes to read from the input; 0 = no limit. Errors out instead of decoding past the cap |
| `-skip-errors` | false | Skip values that fail to decode and continue, then report the number skipped on stderr; framing errors (truncation, bad lengths, `-read-limit`) and type-definition errors remain fatal. Not with `-diff`, whose pairing a skipped value would shift |

### Mode selectors

Each of these selects an exclusive mode; see [Schema, stats, aggregation, diff](04-schema-stats-aggregation-diff.md).

| Flag | Default | Description |
|------|---------|-------------|
| `-schema` | false | Print type schema and exit |
| `-schema-format` | `go` | Schema output format: `go` (Go-style declarations) or `json` (machine-readable); requires `-schema` |
| `-types` | false | Print raw type definitions as JSON and exit |
| `-stats` | false | Print stream-level statistics (message counts, per-type breakdown, field presence) and exit |
| `-diff PATH` | `""` | Structural diff from the `PATH` file (before) to the input (after), aligned by index; exits 0 when identical, 1 when they differ, 2 on error |
| `-count` | false | After filtering, print the number of matches and exit |
| `-sum PATH` | `""` | Sum a numeric path over the matches and exit; the path must reach an integer or float (exit 2 otherwise) |
| `-min PATH` | `""` | Minimum of a numeric path over the matches |
| `-max PATH` | `""` | Maximum of a numeric path over the matches |
| `-avg PATH` | `""` | Average of a numeric path over the matches |

### Output format

Covered in depth on the [Output formats](02-output-formats.md) page.

| Flag | Default | Description |
|------|---------|-------------|
| `-format` | `pretty` | Output format: `pretty`, `json`, `jsonl`, `csv`, or `tsv` |
| `-compact` | false | Compact JSON output (no indentation); `-format json` only |
| `-no-headers` | false | Suppress header row; `csv`/`tsv` only |
| `-csv-safe` | false | Prefix a single quote to cells a spreadsheet would run as formulas (CSV injection); `csv`/`tsv` only |
| `-hetero` | `first` | Heterogeneous-type handling for `csv`/`tsv`: `first`, `reject`, `union`, or `partition` |
| `-nonfinite` | `strings` | JSON rendering of non-finite floats (NaN, ±Inf): `strings` (`"NaN"`, `"+Inf"`, `"-Inf"`) or `null`; `json`/`jsonl` only |
| `-large-ints` | `numbers` | JSON rendering of integers beyond ±(2^53−1), which JavaScript rounds: `numbers` or `strings` (decimal strings such as `"18446744073709551615"`); `json`/`jsonl` only |

### Rendering

| Flag | Default | Description |
|------|---------|-------------|
| `-r` | false | Raw string: omit quotes for string results; `pretty` only. Also applies to strings wrapped in an interface value (common for top-level `any` fields). Control characters other than tab, newline and CR are printed as escapes such as `\x1b` |
| `-bytes` | `hex` | Byte slice rendering: `hex`, `base64`, or `literal`; `pretty`, `csv`, `tsv` only |
| `-max-bytes N` | 64 | Truncation limit for byte slices; 0 = no limit; `pretty`, `csv`, `tsv` only |
| `-time-format` | RFC3339Nano | Go time layout for `time.Time` values; output only, so it applies to values and `-diff` but not to aggregation, whose filters never read a time's text |
| `-color` | auto | Force color on; only for output that has color: `pretty` values, `pretty` diffs, and `go` schemas |
| `-no-color` | auto | Force color off; accepted in every mode |

Color is enabled automatically when stdout is a terminal and disabled when piping or redirecting; the two flags override the detection in either direction.

### Selection and pagination

Covered on the [Selecting, sorting, and paging](03-selecting-sorting-paging.md) page.

| Flag | Default | Description |
|------|---------|-------------|
| `-index N` | -1 | Print only the Nth top-level value (0-based); -1 = all; an index past the end of the stream is an error, and so is one naming a value `-skip-errors` skipped, which keeps its position |
| `-offset N` | 0 | Skip the first N results |
| `-limit N` | 0 | Stop after N results; 0 = no limit |
| `-null-on-miss` | false | Print `null` (nothing, in `csv`/`tsv`) instead of exiting 1 when the query matches nothing; requires a query expression |

### Sorting

Also covered on the [Selecting, sorting, and paging](03-selecting-sorting-paging.md#sorting) page. The three modifier flags require `-sort`.

| Flag | Default | Description |
|------|---------|-------------|
| `-sort` | `""` | Comma-separated sort keys: column names or paths into each match (`Name`, `Address.Zip`, `.` for the match itself), each with an optional `:asc` or `:desc` suffix (e.g. `Name,Score:desc`) |
| `-sort-desc` | false | Default direction for entries without an explicit suffix |
| `-sort-fold` | false | Case-insensitive string comparison in sort (Unicode simple case folding) |
| `-sort-drop-missing` | false | Exclude rows missing all sort keys |

## Flag compatibility

`gq` never silently ignores a flag. Any flag that would have no effect in the selected mode — or that contradicts another flag — is rejected with a usage error (exit 2) naming the conflict. The rules:

**Mutual exclusions.**

- `-count`, `-sum`, `-min`, `-max`, and `-avg` are mutually exclusive; any one of them selects aggregation mode.
- The mode selectors (`-schema`, `-types`, `-stats`, `-diff`, and the aggregation flags) conflict with each other — exactly one mode at a time.
- `-color` and `-no-color` cannot be combined.
- `-skip-errors` and `-diff` cannot be combined: `-diff` pairs values by position, and a skipped value would shift every pair after it.

**Universal flags** work in every mode: `-f`/`-file`, `-no-color`, and `-read-limit`. `-skip-errors` works in every mode but `-diff`. `-no-color` is universal because "no color" holds for every output; `-color` is not, because most outputs have no color to turn on.

**Per-mode flags.** Beyond the universal set, each mode accepts only the flags that affect it:

| Mode | Extra flags accepted | Query expression | `-format` values |
|------|----------------------|------------------|-------------------|
| normal (no mode flag) | everything in the tables above, within the format rules below | yes | `pretty`, `json`, `jsonl`, `csv`, `tsv` |
| `-diff` | `-format`, `-time-format`, `-color` (with `pretty`) | no | `pretty`, `json`, `jsonl` |
| `-schema` | `-schema-format`, `-color` (with `go`) | no | — |
| `-types` | none | no | — |
| `-stats` | `-format` | no | `pretty`, `json` |
| aggregation | none | yes | — |

So `-format csv` with `-stats`, `-sort` with `-schema`, `-color` with `-types`, or a query expression alongside `-diff` are all usage errors rather than no-ops.

**No-effect combinations in normal mode.** Even without a mode flag, a flag that the chosen `-format` would ignore is rejected:

- `-compact` requires `-format json` (`jsonl` is always compact and rejects `-compact` explicitly).
- `-r` and `-color` require `-format pretty`.
- `-nonfinite` and `-large-ints` require `-format json` or `jsonl`.
- `-no-headers`, `-hetero`, and `-csv-safe` require `-format csv` or `tsv`.
- `-bytes` and `-max-bytes` require `-format pretty`, `csv`, or `tsv`: JSON always writes byte slices as complete base64.
- `-sort-desc`, `-sort-fold`, and `-sort-drop-missing` require `-sort`.
- `-null-on-miss` requires a query expression: without one there is nothing to miss.
- `-schema-format` requires `-schema`.

**Empty values.** An empty value never stands in for a flag's default: `-f ''`, `-diff ''`, `-sort ''`, `-time-format ''`, and an empty value for a flag that takes one of a list of words (`-format ''`, `-bytes ''`, ...) are usage errors, so an unset shell variable cannot quietly turn `-f "$FILE"` into a read of stdin. The aggregation flags are the exception: an empty path is the match itself, so `gq -sum '' -f demo_data.gob '.Items.*.Price'` sums the prices.

## Robustness and untrusted input

**Partially corrupt streams.** By default, the first value that fails to decode aborts the run with exit 1. With `-skip-errors`, `gq` skips the failing value and continues with the rest of the stream — useful for salvaging the intact records of a partially corrupted file. Some errors remain fatal even with `-skip-errors`:

- **Framing errors** — a truncated stream, a corrupt length prefix, or input past the `-read-limit` cap. Once a message boundary is lost, `gq` can no longer tell where the next message starts, so the run stops there with exit 1. In the default streaming output, a file truncated mid-message still prints every value before the cut, then the error.
- **Type-definition errors**, including a definition that an interface value pulls in from a later message. Once a type definition is unreadable, every later value referencing it would be garbage, so there is nothing safe to continue with.

```sh
gq -skip-errors -f damaged.gob
```

A skipped value keeps its position in the stream: `-index` counts it, so the values after it keep their numbers, and an `-index` that names it is an error, exit 1. When the run ends, `gq` says on stderr how many values it skipped, in every mode. Here `damaged.gob` is `demo_data.gob` with its second order broken:

```sh
gq -skip-errors -count -f damaged.gob
```

```text
1499
gq: skipped 1 corrupt value
```

```sh
gq -skip-errors -index 1 -f damaged.gob
```

```text
gq: skipped 1 corrupt value
gq: index names a skipped value: value 1 is corrupt and was skipped
```

`-diff` refuses `-skip-errors` (exit 2): it pairs the two streams' values by position, and a skipped value would shift every pair after it.

**Decompression caps.** Compressed input is decompressed transparently (see [Compressed input](00-overview.md#compressed-input)), which means a tiny file on disk can expand to an enormous stream in memory and output — the classic "zip bomb". When inspecting files you did not produce, set `-read-limit` to a byte budget you are comfortable with; `gq` errors out instead of decoding past the cap:

```sh
# Refuse to read more than 100 MiB of decompressed data
gq -read-limit 104857600 -f untrusted.gob.zst
```

`-read-limit` also bounds the one input `gq` must hold in memory before decoding: a zip archive piped into stdin, which is buffered because its directory sits at the end. That buffer may grow to the read limit plus 1 MiB of headroom for archive metadata (1 GiB when no `-read-limit` is set). A zip passed with `-f` is read in place and never buffered.

The gob decoder itself also enforces hard internal limits (64 MiB per message, bounded element counts) regardless of `-read-limit`, so malformed length fields cannot trigger runaway allocation.

## Exit codes

| Code | Meaning |
|------|---------|
| 0 | Success, or broken pipe (stdout closed early, e.g. by `head`) |
| 1 | Decode error, write error, an `-index` out of range or naming a skipped value, or path not found (without `-null-on-miss`) |
| 2 | Usage error: bad flags, invalid query expression, too many arguments, no input (no `-f` and stdin is a terminal), or a non-numeric value under `-sum`, `-min`, `-max` or `-avg` |

Nuances worth knowing when scripting:

- **Broken pipe is success.** `gq -f demo_data.gob | head` exits 0 even though `head` closed the pipe early; you can page and truncate output freely.
- **Path not found is 1 — unless `-null-on-miss`.** A query that matches nothing normally exits 1 so scripts can detect the miss. With `-null-on-miss`, it prints `null` (or nothing, in tabular formats) and exits 0.
- **`-diff` follows the `diff(1)` convention.** Identical streams exit 0, any difference exits 1, and every error exits 2: a usage error, an unreadable or corrupt file, or a failed write. A failure is never mistaken for a difference. A broken pipe still reports the comparison's result: 0 or 1.
- **`-h`/`-help` exits 0** and prints usage to stdout, not stderr.
- **A non-numeric aggregation is a usage error.** `-sum`, `-min`, `-max` and `-avg` take integers and floats only; a path that reaches a string, a time or an opaque number such as a decimal exits 2 and names the path.
