---
title: Output formats
---

gq can render decoded gob values as a human-readable tree, as JSON for scripting, or as a table for spreadsheets and data pipelines. This page covers the `-format` flag, what each format looks like, and the rendering knobs that apply across formats.

## Choosing a format

The `-format` flag selects one of five output formats:

| Format | Best for |
|--------|----------|
| `pretty` (default) | Reading in a terminal |
| `json` | Scripting, machine consumption |
| `jsonl` | Streaming one value per line into tools like `jq` |
| `csv` | Spreadsheets, data import |
| `tsv` | Line-oriented tools (`cut`, `awk`, `sort`) and database bulk loads |

```sh
gq -f data.gob                     # pretty, the default
gq -format json -f data.gob
gq -format jsonl -f data.gob '.Orders.*'
gq -format csv -f data.gob '.Items.*'
```

Some flags only make sense with a particular format, and gq rejects combinations where a flag would be silently ignored — you get a usage error (exit 2) instead of surprising output. For example, `-compact` outside `-format json` is an error (JSON Lines is always compact, so `-compact` with `jsonl` is rejected too), `-r` and `-color` require `pretty`, `-nonfinite` and `-large-ints` require `json` or `jsonl`, `-no-headers`, `-hetero`, and `-csv-safe` require `csv` or `tsv`, and `-bytes`/`-max-bytes` are rejected with `json` and `jsonl`, which always write byte slices as complete base64.

`-format` itself is restricted in the special modes:

- **Diff mode** (`-diff`) supports `pretty`, `json`, and `jsonl`.
- **Stats mode** (`-stats`) supports `pretty` and `json`.
- **Schema, types, and aggregation modes** produce their own fixed output and reject `-format` entirely (schema output is controlled by `-schema-format` instead).

## Pretty output

The default format renders structs as indented field trees. Collections render inline when short and indented when long. Opaque types such as `time.Time` and `math/big.Int` are decoded and shown as readable values rather than raw bytes:

```
Order{
  Customer: "Alice"
  ID: 42
  Items: []LineItem{
    LineItem{
      SKU: "A1"
      Quantity: 2
      Price: 9.99
    }
  }
  PlacedAt: 2024-03-01T12:00:00Z
}
```

### Raw strings

When a query lands on a string, pretty output quotes it. Pass `-r` to omit the quotes — useful when feeding the value to another command:

```sh
gq -r -f session.gob .Username
```

`-r` also applies to strings wrapped in an interface value, which is common for top-level `any` fields. It is only meaningful with `pretty` output; combining it with another format is a usage error.

The string comes from the stream, so `-r` still escapes the control characters a terminal would act on: tab, newline and carriage return print as themselves, and anything else, such as ESC, prints as a Go-style escape like `\x1b`.

### Color

Pretty output is colorized with ANSI escapes when stdout is a terminal, and plain when piping or redirecting. Override the detection with `-color` (force on) or `-no-color` (force off):

```sh
gq -f data.gob | less -R          # piped: plain by default
gq -color -f data.gob | less -R   # force color through the pipe
```

`-color` and `-no-color` are mutually exclusive. `-color` is rejected where there is no color to force (`json`, `jsonl`, `csv`, `tsv`); `-no-color` is accepted everywhere.

## JSON and JSON Lines

`-format json` renders each value as a discriminated-union object with a `"kind"` field, so downstream tools can tell a string from a number from a struct without guessing:

```json
{
  "fields": [
    {"name": "Customer", "value": {"kind": "string", "v": "Alice"}},
    {"name": "ID",       "value": {"kind": "uint",   "v": 42}}
  ],
  "kind": "struct",
  "typeId": 64,
  "typeName": "Order"
}
```

Keys within each object are in sorted order. Every node kind and its keys are listed in the gobspect API Guide's JSON section.

Pass `-compact` for single-line JSON with no indentation:

```sh
gq -format json -compact -f data.gob
```

`-format jsonl` emits one compact JSON value per line — the same object structure as `json`, but collapsed onto a single line with no wrapping array. It is ideal for piping into `jq`:

```sh
gq -format jsonl -f data.gob '.Orders.*' | jq 'select(.fields[].value.v == "Alice")'
```

### Non-finite floats

JSON has no literal for NaN or infinity. The `-nonfinite` flag controls how gq renders them in `json` and `jsonl` output:

- `strings` (default) — `"NaN"`, `"+Inf"`, `"-Inf"`
- `null` — every non-finite float becomes `null`

```sh
gq -format json -nonfinite null -f measurements.gob
```

### Large integers

gq writes every integer as a JSON number, exact to the last digit, which Go, jq, and Python read without loss. JavaScript's `JSON.parse` does not: it rounds integers beyond ±(2^53−1), so an ID such as `9007199254740993` silently becomes `9007199254740992`. The `-large-ints` flag controls how gq renders integers outside that range in `json` and `jsonl` output:

- `numbers` (default) — every integer is a JSON number
- `strings` — an integer beyond ±(2^53−1) becomes a decimal string, such as `"18446744073709551615"`; smaller integers stay numbers

```sh
gq -format jsonl -large-ints strings -f events.gob | node ingest.js
```

## CSV and TSV

`-format csv` and `-format tsv` export a normalized grid. Column order follows the type definition embedded in the stream for the first matched struct — not the order fields happen to appear on the wire. Gob omits zero-valued fields when encoding, so individual values are often sparse; gq still produces correctly aligned rows, filling omitted fields with empty cells.

```sh
gq -format csv -f data.gob '.Items.*'
```

```
SKU,Quantity,Price
A1,2,9.99
B5,1,4.50
```

Field projections (`.Field1,Field2`) define the column set explicitly:

```sh
gq -format csv -f data.gob '.Items.*.SKU,Price'
```

```
SKU,Price
A1,9.99
B5,4.50
```

CSV output follows RFC 4180: a cell containing a comma, a double quote, or a line break is wrapped in double quotes, and embedded quotes are doubled (`"say ""hi"""`). In a one-column table, an empty cell is written as `""`, because an empty line would be skipped by CSV readers and the row lost. TSV has no quoting, so there such a row is an empty line, as PostgreSQL writes it; readers that skip blank lines drop it.

TSV output never quotes. Instead, a tab, newline, carriage return, or backslash inside a cell is written as the escape `\t`, `\n`, `\r`, or `\\`, following the PostgreSQL text-format convention, and any other control character or invalid UTF-8 byte as `\xNN`. Every record is one line and every tab separates columns, so `cut -f2` or `awk -F'\t'` always lands on the right field, and PostgreSQL's `COPY ... FROM` loads the file as-is. A quote is just a quote: `say "hi"` comes out unchanged. CSV output writes control characters other than tab, newline and carriage return as Go escapes such as `\x1b`, so neither format can carry a terminal escape sequence from the stream.

### Spreadsheet safety

Spreadsheets run a cell that starts with `=`, `+`, `-`, or `@` as a formula, and some also act on a leading tab or carriage return. Cell text comes straight from the gob stream, so a hostile stream can plant `=HYPERLINK(...)` or a command payload in your export — the attack known as CSV injection. When a person may open the output in a spreadsheet, pass `-csv-safe`:

```sh
gq -format csv -csv-safe -f untrusted.gob '.Users.*' > users.csv
```

Each such cell, headers included, gets a leading single quote (`'=HYPERLINK(...)`), which spreadsheets display as text. Cells that are plain numbers, such as `-5` or `+1.5e3`, are left alone. The flag works with `csv` and `tsv` and is off by default, because it changes the data a program reading the file would see.

Suppress the header row with `-no-headers` — handy when appending to an existing file or feeding tools that expect data only:

```sh
gq -format tsv -no-headers -f records.gob '.Orders.*.ID,Customer,Total' > orders.tsv
```

## Heterogeneous types in tables

A table needs a single column set, but a query can match structs of more than one type. The `-hetero` flag controls what happens then (default: `first`):

| Mode | Behavior |
|------|----------|
| `first` | Silently skip rows whose type differs from the first row's type |
| `reject` | Return an error on any type mismatch |
| `union` | Emit one rectangular table with the union of all columns; every row gets empty cells for columns its type lacks |
| `partition` | Emit a blank line and a new header row whenever the type changes |

```sh
gq -format csv -hetero union -f mixed.gob '.*'
```

There is a streaming trade-off: `first`, `reject`, and `partition` stream row-by-row, while `union` must buffer all rows until the stream ends — it cannot know the full column set before seeing every type. For very large streams, prefer a streaming mode or a projection.

Field projections are always accepted regardless of source type, so `.ID,Customer` works across any struct that has those fields — often the simplest way to get one clean table out of a mixed stream.

## Rendering knobs

These flags tune how individual values are rendered, across formats.

### Byte slices

`-bytes` selects the rendering for `[]byte` values in `pretty`, `csv`, and `tsv` output (JSON always uses base64):

- `hex` (default) — hexadecimal digits
- `base64` — standard base64
- `literal` — Go byte-slice literal syntax, `[]byte{0xde, 0xad, ...}`

```sh
gq -bytes base64 -f message.gob .Payload
```

By default byte slices are truncated after 64 bytes; `-max-bytes N` changes the limit, and `-max-bytes 0` disables truncation entirely:

```sh
gq -bytes hex -max-bytes 0 -f message.gob .Payload
```

### Time values

`-time-format` sets the layout for decoded `time.Time` values, using Go's reference-time layout syntax where the layout is written as how the moment `Mon Jan 2 15:04:05 2006 MST` would appear. The default is RFC 3339 with nanoseconds (`2006-01-02T15:04:05.999999999Z07:00`).

```sh
gq -time-format '2006-01-02 15:04' -f data.gob '.Orders.*.PlacedAt'
gq -time-format 'Jan 2, 2006' -f data.gob '.Orders.*.PlacedAt'
```

See the [Go time package documentation](https://pkg.go.dev/time#pkg-constants) for the full layout reference.

The layout changes only how a time is written, in every output format and in `-diff` output. It never changes which values match: filters test strings and numbers, not a time's text, and times sort by instant. So it has no effect with the aggregation flags, which print only a count or a number, and passing it there is a usage error.
