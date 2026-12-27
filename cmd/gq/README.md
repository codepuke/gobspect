# gq

`gq` is a command-line tool for inspecting Go gob binary streams, in the spirit of jq. It decodes arbitrary `.gob` files without requiring the original type definitions and prints human-readable output.

This README is a one-page summary. The full documentation starts at the [gq overview](docs/00-overview.md): [query language](docs/01-query-language.md), [output formats](docs/02-output-formats.md), [selecting, sorting, and paging](docs/03-selecting-sorting-paging.md), [schema, stats, aggregation, diff](docs/04-schema-stats-aggregation-diff.md), and the [flag reference](docs/05-reference.md).

## Installation

```sh
go install github.com/codepuke/gobspect/cmd/gq@latest
```

`go install` puts the binary in `$(go env GOPATH)/bin`; add that directory to your `PATH` if your shell cannot find `gq`.

To build a local binary into the `dist/` folder from the repository root:

```sh
go build -o dist/gq ./cmd/gq
```

Requires Go 1.26 or later.

### Demo Data

To generate sample data to play with, a stream of 1500 top-level `Order` records, run the included `demo` tool. Without a checkout:

```sh
go run github.com/codepuke/gobspect/cmd/demo@latest demo_data.gob
```

The examples below run on `demo_data.gob`. From a checkout, compile and run it into `dist/`:

```sh
go build -o dist/demo ./cmd/demo
./dist/demo dist/demo_data.gob

# See the embedded type declarations
./dist/gq -schema -f dist/demo_data.gob

# Print the very first order in the stream
./dist/gq -index 0 -f dist/demo_data.gob

# Extract just the first 10 customer names
./dist/gq -limit 10 -f dist/demo_data.gob .Customer

# Traverse into the line items and extract the first 10 prices over 30
./dist/gq -limit 10 -f dist/demo_data.gob '.Items[Price>30].Price'
```

## Usage

```text
gq [flags] [query]
```

- **No arguments** — reads from stdin (or `-f`), prints all values.
- **One positional argument** — it is the query expression; input comes from `-f` or stdin. If it names an existing file and there is no `-f` and no input on stdin, or the mode takes no query (`-schema`, `-types`, `-stats`, `-diff`), gq says to pass the file with `-f`.
- **Two or more positional arguments** — error. When one names an existing file, gq says to pass it with `-f`.

Flags may also follow the query, as in jq: `gq -f demo_data.gob .ID -format json`. `--` ends the flags. Without `-f`, stdin must not be a terminal: gq exits 2 with `gq: no input: pass -f FILE or pipe a gob stream` rather than wait.

Query expressions use dot-separated field names in the spirit of jq. A leading `.` is accepted and stripped (`.Field` and `Field` are equivalent). An empty expression — or no expression at all — matches the entire value.

## Flags

| Flag | Default | Description |
|------|---------|-------------|
| `-f`, `-file` | stdin | Input file path; if omitted, reads from stdin |
| `-format` | `pretty` | Output format: `pretty`, `json`, `jsonl`, `csv`, or `tsv` |
| `-schema` | false | Print type schema and exit |
| `-schema-format` | `go` | Schema output format: `go` (Go-style declarations) or `json` (machine-readable) |
| `-types` | false | Print raw type definitions as JSON and exit |
| `-stats` | false | Print stream-level statistics (message counts, per-type breakdown, field presence) and exit; pairs with `-format json` |
| `-index N` | -1 | Print only the Nth value (0-based); -1 = all; an index past the end of the stream is an error, and so is one naming a value `-skip-errors` skipped, which keeps its position |
| `-bytes` | `hex` | Byte slice rendering: `hex`, `base64`, or `literal`; `pretty`/`csv`/`tsv` only |
| `-max-bytes N` | 64 | Truncation limit for byte slices; 0 = no limit; `pretty`/`csv`/`tsv` only |
| `-color` | auto | Force color on; `pretty` values, `pretty` diffs, and `go` schemas only |
| `-no-color` | auto | Force color off; accepted in every mode |
| `-r` | false | Raw string: omit quotes for string results; `pretty` only. Also applies to strings wrapped in an interface value (common for top-level `any` fields). Control characters other than tab, newline and CR are printed as escapes such as `\x1b`. |
| `-compact` | false | Compact JSON output (no indentation); `json` only |
| `-no-headers` | false | Suppress header row; `csv`/`tsv` only |
| `-csv-safe` | false | Prefix a single quote to cells a spreadsheet would run as formulas (CSV injection); `csv`/`tsv` only |
| `-null-on-miss` | false | Print `null` (nothing, in `csv`/`tsv`) instead of exiting 1 when the query matches nothing; requires a query |
| `-time-format` | RFC3339Nano | Go time layout for `time.Time` values; values and `-diff` only |
| `-hetero` | `first` | Heterogeneous-type handling for `csv`/`tsv`: `first`, `reject`, `union`, or `partition` (see below) |
| `-limit N` | 0 | Stop after N results (0 = no limit) |
| `-offset N` | 0 | Skip the first N results |
| `-sort` | `""` | Comma-separated sort keys: column names or paths into each match (`Name`, `Address.Zip`, `.` for the match itself), each with an optional `:asc` or `:desc` suffix (e.g. `Name,Score:desc`) |
| `-sort-desc` | `false` | Default direction for entries without an explicit suffix |
| `-sort-fold` | `false` | Case-insensitive string comparison in sort (Unicode simple case folding) |
| `-sort-drop-missing` | `false` | Exclude rows missing all sort keys |
| `-skip-errors` | `false` | Skip values that fail to decode and continue, then report the number skipped on stderr; framing errors (truncation, bad lengths, `-read-limit`) and type-def errors remain fatal. Not with `-diff`, whose pairing a skipped value would shift |
| `-diff PATH` | `""` | Structural diff from the `PATH` file (before) to the input (after), aligned by index; exits 0 when identical, 1 when they differ, 2 on error |
| `-count` | `false` | After filtering, print the number of matches and exit |
| `-sum PATH` | `""` | Sum a numeric path over the matches and exit |
| `-min PATH` | `""` | Minimum of a numeric path over the matches |
| `-max PATH` | `""` | Maximum of a numeric path over the matches |
| `-avg PATH` | `""` | Average of a numeric path over the matches |
| `-nonfinite` | `strings` | JSON rendering of non-finite floats (NaN, ±Inf): `strings` (`"NaN"`, `"+Inf"`, `"-Inf"`) or `null`; `json`/`jsonl` only |
| `-large-ints` | `numbers` | JSON rendering of integers beyond ±(2^53−1), which JavaScript rounds: `numbers` or `strings` (decimal strings such as `"18446744073709551615"`); `json`/`jsonl` only |
| `-read-limit N` | 0 | Maximum decompressed bytes to read from the input; 0 = no limit. Errors out instead of decoding past the cap — set it when inspecting untrusted files (a small compressed input can expand enormously) |

Color is enabled automatically when stdout is a terminal and disabled when piping or redirecting.

`-count`/`-sum`/`-min`/`-max`/`-avg` are mutually exclusive and select an
aggregation mode. Integers are exact across the whole `int64` and `uint64`
range: an integer result that fits either type prints in full, whatever the
intermediate sums were. A float value makes `-sum` and `-avg` floating point,
while `-min`/`-max` stay exact when an integer wins; a sum that outgrows
`uint64` also falls back to floating point. Flags that would be ignored by the selected mode — for example
`-format csv` with `-stats`, or `-schema` combined with `-diff` — are rejected
with a usage error (exit 2) rather than silently dropped. `-h`/`-help` prints
usage to stdout and exits 0.

Compressed input — gzip, zstd, xz, bzip2, or a single-file zip archive — is
detected by content, not filename: a compressed file passed to `-f`/`-diff` is
decompressed regardless of its extension, matching the stdin behavior. One
compression layer is removed; `-read-limit` bounds the decompressed bytes read.
A zip archive piped into stdin must be buffered in memory (its directory sits
at the end); that buffer is capped at 1 GiB, or at `-read-limit` plus 1 MiB
when `-read-limit` is set. A zip passed with `-f` is read in place. An xz
block that declares a dictionary larger than 64 MiB (`xz -9` uses 64 MiB) is
refused; decompress such a file with `xz -d` first.

## Query syntax

Expressions are dot-separated path segments. The full syntax is defined by the [`query`](../../query/README.md) package.

| Expression | Meaning |
|------------|---------|
| `.` or `""` | Identity — the whole value |
| `.Field` | Struct field or string map key named `Field` |
| `.0` | First element of a slice or array |
| `.-1` | Last element |
| `.*` | All elements of a slice, array, or map |
| `..Field` | Recursive descent: find `Field` at any depth |
| `[Field!]` | Filter: keep elements where `Field` exists (`[Field!!]`: where it is absent) |
| `[Field=pattern]` | Filter: glob match (`*`, `?`, and `[a-z]` classes); `[Field!=pattern]` negates |
| `[Field~pattern]` | Filter: `Field` is a slice or array with a string element matching the glob, or a map with such a key; `[Field!~pattern]` negates |
| `[Field==3.14]` | Filter: numeric/bool comparison (`==`, `<`, `>`, `<=`, `>=`) |
| `[F1=a]\|[F2=b]` | Filter: OR of multiple conditions |
| `A,B,C` | Field projection: returns a struct subset with only the named fields |

Filters and wildcards fan out: when a query matches multiple values, each is printed on its own line.

A few rules worth knowing:

- In a glob, `*` matches `/` too, so `[URL=https://*]` matches any `https://` URL. A pattern with a character class must be in double quotes (`[Ver="v[0-9]*"]`), and a malformed pattern is a usage error.
- `|` binds tighter than writing filters back to back: `[a][b]|[c]` means *a AND (b OR c)*.
- gob omits a struct field holding `false`, `0`, or `""`, so `[Enabled==false]` and `[Count==0]` never match a struct record; use `[Enabled!!]` and `[Count!!]` instead.

## Examples

```sh
# Print all values in a stream
gq -f demo_data.gob

# Navigate to a nested field
gq -f demo_data.gob .Items.0.SKU

# Pipe from stdin
cat demo_data.gob | gq .Customer

# Print the Go-style type schema
gq -schema -f demo_data.gob

# Output as JSON
gq -format json -f demo_data.gob

# Export specific fields as CSV
gq -format csv -f demo_data.gob '.Items.*.SKU,Price'

# Extract a string field without quotes
gq -r -f demo_data.gob .Customer

# Find all orders where Status is "shipped"
gq -f demo_data.gob '[Status=shipped]'

# Inspect raw bytes as base64 (message.gob: records with a Payload []byte)
gq -bytes base64 -f message.gob .Payload

# Compact JSON output
gq -format json -compact -f demo_data.gob

# Only the first value from a multi-value stream
gq -index 0 -f demo_data.gob

# Export to TSV without headers
gq -format tsv -no-headers -f demo_data.gob 'ID,Customer,Status' > orders.tsv

# .gz files (and gzipped stdin) are decompressed automatically
gzip -k demo_data.gob
gq -schema -f demo_data.gob.gz
cat demo_data.gob.gz | gq -schema
```

## Output

### Pretty (default)

Structs render as indented field trees. Collections render inline when short, indented when long. Opaque types such as `time.Time` and `math/big.Int` are decoded and shown as readable values.

```text
$ gq -index 0 -f demo_data.gob
Order{
  Customer: "Bob"
  ID: 1000
  Items: []LineItem{
    LineItem{
      Price: 47.5
      Quantity: 9
      SKU: "D2"
    }
  }
  PlacedAt: 2024-03-26T21:56:00Z
  Status: "cancelled"
  Tags: map[string]string{"region": "US", "source": "web"}
}
```

### JSON (`-format json`)

Each value is a discriminated-union object with a `"kind"` field, here compacted with `-compact`:

```text
$ gq -format json -compact -index 0 -f demo_data.gob .Items.0
{"fields":[{"name":"Price","value":{"kind":"float","v":47.5}},{"name":"Quantity","value":{"kind":"int","v":9}},{"name":"SKU","value":{"kind":"string","v":"D2"}}],"kind":"struct","typeId":65,"typeName":"LineItem"}
```

Without `-compact` each value is indented. Several results are written one after another as separate documents, never wrapped in an array. The [JSON output](../../docs/01-api.md#json-output) section of the API guide lists every node kind and its keys.

### JSON Lines (`-format jsonl`)

One compact JSON value per line; ideal for piping into downstream tools like `jq`:

```sh
gq -format jsonl -f demo_data.gob 'ID,Customer' | jq 'select(.fields[1].value.v == "Alice") | .fields[0].value.v'
```

Each line holds the same object as `-format json` writes, on one line.

### Tabular (`-format csv` and `-format tsv`)

Tabular formats export a normalized grid. Column order follows the Go type definition for the first matched struct, so sparse gob instances (where zero fields are omitted on the wire) still produce correctly aligned rows.

```text
$ gq -format csv -limit 3 -f demo_data.gob '.Items.*'
Price,Quantity,SKU
47.5,9,D2
78.15,8,Y12
46.53,3,X9
```

Field projections (`.Field1,Field2`) define the column set explicitly:

```text
$ gq -format csv -limit 3 -f demo_data.gob '.Items.*.SKU,Price'
SKU,Price
D2,47.5
Y12,78.15
X9,46.53
```

When the export may be opened in a spreadsheet, add `-csv-safe`: a cell starting with `=`, `+`, `-`, `@`, a tab, or a carriage return gets a leading `'`, so `=HYPERLINK(...)` from an untrusted stream is shown as text instead of running. Plain numbers such as `-5` are left alone. It is off by default because it changes the data.

CSV quotes cells that contain a comma, quote, or line break (RFC 4180). TSV never quotes: a tab, newline, carriage return, or backslash inside a cell is written as `\t`, `\n`, `\r`, or `\\` (the PostgreSQL text-format convention), so every record is one line and every tab separates columns.

**Heterogeneous struct types** — if the query matches structs of two different Go types, the `-hetero` flag controls the behavior (default: `first`):

| Mode | Behavior |
|------|----------|
| `first` | Silently skip rows whose type differs from the first row's type |
| `reject` | Return an error on any type mismatch |
| `union` | Emit one rectangular table, under one header, with the union of all columns; every row gets empty cells for columns its type lacks. Rows are buffered until the stream ends (the other modes stream row-by-row) |
| `partition` | Emit a blank line and a new header when the type changes |

Field projections are always accepted regardless of source type, so `.ID,Customer` works across any struct that has those fields.

### Structural diff (`-diff`)

Compares two gob streams, aligning top-level values by index, and emits a per-position delta tree. Useful for spotting regressions between archived snapshots:

```sh
gq -diff snapshot-2025-01.gob -f snapshot-2025-02.gob
```

The file named by `-diff` is the **before** side and the main input (`-f` or stdin) the **after** side, so `-` lines show what only the `-diff` file has and `+` lines what only the input has.

Values compare structurally, never by their text: struct fields match by name, map entries by key (listed in key order), slice and array elements by position. Gob omits zero-valued fields, so a field that changed to its zero value shows as removed. A change of the concrete type behind an `any` field is a difference even when the value prints the same, and numbers compare exactly (`-0` differs from `0`; JSON output writes integers past 2^53 in full).

Both streams are read in step and each differing position is written as soon as it is found, so neither stream is held in memory.

Exit codes follow `diff(1)`: 0 when the streams are identical, 1 when any position differs, and 2 on any error (an unreadable or corrupt file, a write error), so a failure is never mistaken for a difference; a closed pipe after a difference still exits 1. Pair with `-format json` for a machine-readable delta document suitable for review tools, or `-format jsonl` for the same document on a single line.

Text output is colorized with ANSI escapes when stdout is a TTY — additions in green, removals in red, struct/map/slice headers in bold cyan, stream-position markers (`[N]`) dimmed. Use `-no-color` to force plain output (for piping into `less -R`-less readers or file redirects), or `-color` to force color on regardless of detection. `-format json` output is always plain.

### Aggregation (`-count`, `-sum`, `-min`, `-max`, `-avg`)

Reduce the match set to a single scalar and print it. The aggregator takes a path expression relative to each match (for `-sum`/`-min`/`-max`/`-avg`); `-count` needs no path.

```sh
gq -count -f demo_data.gob '[Status=shipped]'          # 292
gq -sum Quantity -f demo_data.gob '.Items.*'           # 25169
gq -avg Price -f demo_data.gob '[Status=shipped].Items.*'
```

An aggregation path that fans out (`Items.*.Price`, `..Price`) contributes every value it reaches, each node once: `gq -sum '..Price' -f demo_data.gob` prints the same total as `gq -sum Price -f demo_data.gob '.Items.*'`, 223358.07999999897. `-avg` divides by the number of values aggregated.

These are single-pass over the stream and never materialise the full match set in memory. The path given to `-sum`, `-min`, `-max` or `-avg` must reach an integer or a float: a string, a time or an opaque number such as a decimal is a usage error (exit 2).

Gob omits zero-valued fields on the wire, so a match whose aggregation path is absent (an encoded zero) is skipped: `-avg` divides by the count of present values only, and `-min`/`-max` never see the omitted zeros.

### Statistics (`-stats`)

Summarises a stream without emitting individual values. Handy for sizing a file, spotting the dominant types, or seeing which struct fields are populated most often:

```text
$ gq -stats -f demo_data.gob
messages: 1505 (value messages: 1500, type defs: 5)
body bytes: 174840
opaque values: 1500 decoded, 0 undecoded

by type:
  Order                       1500 values      174624 bytes  (struct)
    Customer                  1500 (100.0%)
    ID                        1500 (100.0%)
    Items                     1500 (100.0%)
    PlacedAt                  1500 (100.0%)
    Status                    1500 (100.0%)
    Tags                      1500 (100.0%)
```

Pair with `-format json` for machine-readable output suitable for aggregation:

```sh
gq -stats -format json -f demo_data.gob | jq '.byType[0]'
```

### Schema (`-schema`)

Renders the Go-style type declarations embedded in the stream, types in order of name and fields in the order of the Go declaration:

```text
$ gq -schema -f demo_data.gob
type LineItem struct {
  Price     float
  Quantity  int
  SKU       string
}

type Order struct {
  Customer  string
  ID        uint
  Items     []LineItem
  PlacedAt  Time  // GobEncoder
  Status    string
  Tags      map[string]string
}

type Time // GobEncoder
```

Pass `-schema-format json` for a machine-readable rendering suitable for downstream tooling (code generators, documentation pipelines, compatibility checkers):

```sh
gq -schema -schema-format json -f demo_data.gob
```

The output is a JSON array of type declarations with `name`, `id` (the stream type ID behind the declaration), `kind`, and kind-specific keys (`fields`, `target`, `annotation`).

## Pagination

`-offset` and `-limit` control which results are returned from the full match set.

- `-offset N` skips the first N matches.
- `-limit N` stops after N matches (0 means no limit).

When `-sort` is not set, pagination follows **wire order** — the order in which values appear in the gob stream. This order is not guaranteed to be stable across re-encodings.

When `-sort` is set, `-offset` and `-limit` apply to the **sorted result set**, making pagination stable across pages as long as the sort keys are unique (or the input is otherwise stable). See [Sorting](#sorting) below.

```sh
# First 10 results
gq -limit 10 -f demo_data.gob

# Results 21 to 30
gq -offset 20 -limit 10 -f demo_data.gob
```

## Sorting

`-sort` accepts a single sort key or a comma-separated list of keys and sorts all matches before emitting output. A key is a column name or, more generally, a path into each match in the query syntax: `Name`, `Address.Zip` for a nested field, or `.` for the match itself, which sorts scalar results such as `.Items.*.Price`. Sorting works on match sets produced by both whole records and [projection queries](#tabular--format-csv-and--format-tsv) (`.Items.*.SKU,Price,Address/Zip`).

A comma inside a filter (`Items[SKU="A,B"].Qty`) belongs to its key; every other comma separates keys. Only `:asc` and `:desc` (any letter case) are directions: any other colon is part of the path, so `-sort Labels.app:tier` sorts by the map key `app:tier`, and a misspelling such as `Name:dsc` names a field `Name:dsc`. For a key that itself ends in `:desc`, add a direction after it: `Labels.x:desc:asc`.

### Flags

| Flag | Default | Description |
|------|---------|-------------|
| `-sort` | `""` | Comma-separated sort keys: column names or paths into each match (`Name`, `Address.Zip`, `.` for the match itself), each with an optional `:asc` or `:desc` suffix (e.g. `Name,Score:desc`) |
| `-sort-desc` | `false` | Default direction for entries without an explicit suffix |
| `-sort-fold` | `false` | Case-insensitive string comparison in sort (Unicode simple case folding) |
| `-sort-drop-missing` | `false` | Exclude rows missing all sort keys |

When `-sort-drop-missing` is false (the default), rows that are missing all sort keys sort as if the key were `nil` (lowest rank in ascending order). When true, those rows are excluded from output entirely.

When `-sort-fold` is true, strings compare under Unicode simple case folding, the folding Go's `strings.EqualFold` uses: `Go`, `GO` and `go` tie, and so do `k` and the Kelvin sign. It is not full case folding (`ß` and `SS` stay distinct), and it is not locale-aware. It applies to every string a key selects, including strings nested inside composite keys.

### Kind-order total ordering

Values of different kinds are ordered as follows:

- `NilValue` < `BoolValue` < `IntValue`/`UintValue`/`FloatValue` (numeric) < `ComplexValue` < `StringValue` < `BytesValue` < `OpaqueValue` < struct < map < slice < array

Within the numeric group, values are compared by exact magnitude, with no `float64` rounding, so huge integers compare correctly against each other and against floats; `NaN` sorts first. A key in an `any` field sorts by value whatever its concrete type: `1`, `2.5`, `50`, `100.0`. Opaque numbers (`big.Int`, `big.Rat`, `big.Float`, decimals) and times sort by the value they encode, not by their text, so 9 sorts before 10. Composite keys compare structurally, field by field or element by element, never by their rendered text.

### Projection integration

When a query uses the `/`-depth projection syntax, the projected column name is the **last `/`-component**. For example, `ID,Customer,Tags/region` produces a column named `region`, so `-sort region` matches it:

```sh
gq -format csv -sort region -f demo_data.gob 'ID,Customer,Tags/region'
```

See the [Tabular](#tabular--format-csv-and--format-tsv) section for more on field projections.

### Memory usage

`-sort` **materializes all matches in memory** before emitting any output. For very large streams this may be infeasible. In that case, omit `-sort` and sort externally — for example, pipe CSV output through `sort(1)`, with `-no-headers` so the header row is not sorted into the data:

```sh
gq -format csv -no-headers -f demo_data.gob 'ID,Customer' | sort -t, -k2
```

### Interaction with pagination

`-sort` combined with `-offset`/`-limit` paginates over **sorted** data. Without `-sort`, pagination follows wire order.

```sh
# Page 3 of results sorted by date (10 per page)
gq -sort PlacedAt -offset 20 -limit 10 -f demo_data.gob
```

### Interaction with `-hetero`

- **`-hetero partition`**: `-sort` sorts within each partition independently; partitions are emitted in wire-arrival order of their type.
- **`-hetero union`**: `-sort` sorts across the unified row set. Rows from an earlier type that lack a sort key introduced by a later type's expanded columns follow the `-sort-drop-missing` rule.

### Examples

```sh
# Sort orders by customer name
gq -sort Customer -f demo_data.gob

# Multi-key sort: status then date, descending
gq -sort Status,PlacedAt -sort-desc -f demo_data.gob

# Mixed directions per-key: status ascending, date descending
gq -sort Status,PlacedAt:desc -f demo_data.gob

# Paginate sorted results
gq -sort PlacedAt -offset 20 -limit 10 -f demo_data.gob

# Sort projected columns (Tags/region projects as column "region")
gq -format csv -sort region -f demo_data.gob 'ID,Customer,Tags/region'

# Case-insensitive, drop records missing the sort field
gq -sort Customer -sort-fold -sort-drop-missing -f demo_data.gob
```

## Exit codes

| Code | Meaning |
|------|---------|
| 0 | Success, or broken pipe (stdout closed early) |
| 1 | Decode error, write error, an `-index` out of range or naming a skipped value, or path not found (without `-null-on-miss`) |
| 2 | Usage error: bad flags, invalid query expression, too many arguments, no input (no `-f` and stdin is a terminal), or a non-numeric value under `-sum`, `-min`, `-max` or `-avg` |

`-diff` uses the `diff(1)` convention instead: 0 identical, 1 different, 2 on any error.
