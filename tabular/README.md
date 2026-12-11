# gobspect/tabular

Package `tabular` writes [`gobspect.Value`](../README.md) nodes as CSV or TSV rows.

```
import "github.com/codepuke/gobspect/tabular"
```

## Overview

`tabular` is designed for presenting decoded gob streams as flat tabular data. It automatically derives a header row from the first struct's field definitions, aligns sparse gob rows to the canonical column order, and provides several strategies for handling streams that contain more than one struct type.

```go
stream := ins.Stream(r)

var buf bytes.Buffer
tp := tabular.NewPrinter(&buf,
    tabular.WithStream(stream),
    tabular.WithFormat(tabular.CSV), // or tabular.TSV
)

for v, err := range stream.Values() {
    if err != nil { ... }
    if err := tp.WriteValue(v); err != nil { ... }
}

if err := tp.Flush(); err != nil { ... }

fmt.Print(buf.String())
// Name,Score
// alice,42
// bob,17
```

## Creating a Printer

```go
func NewPrinter(out io.Writer, opts ...Option) *Printer
```

Defaults: CSV with a comma delimiter, headers enabled, `HeterogeneousFirstWins`, `BytesHex`, no byte truncation.

## Options

| Option | Default | Description |
|--------|---------|-------------|
| `WithFormat(f Format)` | `CSV` | Output dialect: `CSV` or `TSV` (see [Dialects](#dialects)). |
| `WithDelimiter(r rune)` | `','` | CSV column separator. Has no effect on `TSV`. |
| `WithNoHeaders(b bool)` | `false` | Suppress the header row when true. |
| `WithHeterogeneousMode(m HeterogeneousMode)` | `HeterogeneousFirstWins` | Controls mixed-type rows. |
| `WithBytesFormat(f gobspect.BytesFormat)` | `gobspect.BytesHex` | Rendering format for `BytesValue` cells. |
| `WithMaxBytes(n int)` | `0` (no limit) | Truncate byte slices to at most n bytes before encoding. |
| `WithStream(s *gobspect.Stream)` | `nil` | Enables canonical column ordering via `stream.TypeByID`. |
| `WithFormulaGuard(b bool)` | `false` | Neutralize cells a spreadsheet would run as formulas (see [Formula guard](#formula-guard)). |

### Dialects

`CSV` follows RFC 4180 as implemented by `encoding/csv`: a cell that contains the delimiter, a double quote, CR or LF, or that starts with a space, is wrapped in double quotes, and embedded quotes are doubled. A row of one empty cell is written as `""`: `encoding/csv` alone would write an empty line, which CSV readers skip, so the row would be lost. `WithDelimiter` swaps the comma for another separator, such as `;`.

`TSV` is tab-separated values with **no quoting**. Inside a cell, four characters are written as two-character backslash escapes, following the PostgreSQL text-format convention. This is compatible with the IANA `text/tab-separated-values` registration, which forbids tabs and newlines inside fields:

| Character | Written as |
|-----------|------------|
| tab | `\t` |
| newline | `\n` |
| carriage return | `\r` |
| backslash | `\\` |

Every other control character, DEL, and each byte of a C1 control or of invalid UTF-8 is written as `\xNN` (see [Escaping](#escaping)). Every TSV record is therefore exactly one line, and every tab is a column separator, so `cut -f`, `awk -F'\t'` and PostgreSQL's `COPY ... FROM` read it directly. A quote is just a quote: `say "hi"` is written as-is. With no quoting there is no other way to write a row of one empty cell than as an empty line, which is how PostgreSQL writes it too; a reader that skips blank lines drops such rows.

`CSV` with `WithDelimiter('\t')` is a different dialect: tab-separated, but CSV-quoted. Choose it only for a consumer that expects CSV quoting with tabs.

### Formula guard

Spreadsheets treat a cell that starts with `=`, `+`, `-` or `@` as a formula, and some also act on a leading tab or carriage return. A crafted gob stream can therefore smuggle `=HYPERLINK(...)` or a DDE payload into an exported sheet ("CSV injection"). `WithFormulaGuard(true)` prefixes such cells with a single quote, which spreadsheets display as text:

| Cell | Written as |
|------|------------|
| `=HYPERLINK("http://x")` | `'=HYPERLINK("http://x")` |
| `@SUM(A1)` | `'@SUM(A1)` |
| `-2+3` | `'-2+3` |
| `-5`, `+1.5e3` | unchanged: plain numbers are not formulas |

Header cells are guarded as well, because field names come from the stream. The guard applies to both dialects. It is off by default because it changes the data: turn it on when a person may open the output in a spreadsheet, and leave it off when a program needs the exact cell text.

### WithStream

When a `*gobspect.Stream` is provided, the printer looks up the canonical type definition for the first struct via `stream.TypeByID`. This ensures column order matches the original Go struct field declaration order, even when gob's sparse encoding omits zero-valued fields from some rows.

Without a stream, column order is derived from the fields present in the first row.

## Writing values

### WriteValue

```go
func (p *Printer) WriteValue(v gobspect.Value) error
```

Writes a single value as a tabular row. On the first call it emits the header row (unless `WithNoHeaders` was set).

- **Struct values**: each field becomes a column. Fields absent from a row (gob omits zero-valued fields) are emitted as empty strings so every row has the same column count as the header.
- **Scalar values**: a single-column table with header `"value"`.
- **Interface values**: unwrapped automatically, through every nested layer, before writing.

### Flush

```go
func (p *Printer) Flush() error
```

Writes any rows buffered by union mode, flushes the underlying writer, and returns any write error. Rows are buffered in both dialects, so always call `Flush` after all rows have been written, and check its error.

## Heterogeneous modes

When a gob stream contains structs of different types, `HeterogeneousMode` controls the behavior:

```go
type HeterogeneousMode int

const (
    HeterogeneousFirstWins  HeterogeneousMode = iota // silently drop rows of a different type (default)
    HeterogeneousReject                              // return an error on type change
    HeterogeneousUnion                               // one rectangular table with the union of all columns (buffered)
    HeterogeneousPartition                           // emit a blank line + new header on type change
)
```

### ParseHeterogeneousMode

```go
func ParseHeterogeneousMode(s string) (HeterogeneousMode, bool)
```

Converts `"first"`, `"reject"`, `"union"`, or `"partition"` (case-insensitive) to the corresponding constant. An empty string maps to `HeterogeneousFirstWins`. Returns `(HeterogeneousFirstWins, false)` for unrecognised values.

```go
mode, ok := tabular.ParseHeterogeneousMode("union")
if !ok { ... }
tp := tabular.NewPrinter(&buf, tabular.WithHeterogeneousMode(mode))
```

### union mode

`HeterogeneousUnion` emits one rectangular table whose header is the union of every row's columns, in first-appearance order. Each row is padded with empty cells for the columns its own type lacks. Because the full column set is not known until the final row, union mode buffers all rows and writes them on `Flush` (the other modes stream row-by-row).

```
Name,Score,Rank
alice,42,
bob,17,3
```

### partition mode

`HeterogeneousPartition` emits a blank line, then starts a new section with a fresh header whenever the struct type changes.

```
Name,Score
alice,42

Name,Level
dave,7
```

### reject mode

`HeterogeneousReject` returns an error immediately when a row of a different type arrives. The error message suggests using a field projection query to unify columns.

## Projection structs

When a value is a projection struct (produced by a `gobspect/query` projection expression like `.Name,Score`, and marked by its `TypeName` being `gobspect.ProjectionTypeName`), the printer uses the struct's own field order and accepts values from any source type without triggering heterogeneous-type logic.

## CellString

```go
func CellString(v gobspect.Value) string
```

Converts a single `Value` to a flat string for a CSV cell. Scalars are rendered by `gobspect.FormatScalar`, so numbers, bytes and opaque values read exactly as they do in `gobspect.Format`; strings and decoded opaque text are written bare, exactly as stored. `BytesValue` is rendered as lowercase hex. Nested composite types (`StructValue`, `SliceValue`, `ArrayValue`, `MapValue`) produce descriptive placeholders: `"(struct)"`, `"(slice)"`, etc.

`CellString` does not respect `WithBytesFormat` or `WithMaxBytes` — it always uses hex. Use `Printer.WriteValue` for format-aware rendering.

The result is raw text from the stream and may hold control characters. A `Printer` escapes every cell, header or data, as it writes it (see [Escaping](#escaping)).

| Type | Output |
|------|--------|
| `StringValue` | raw string value |
| `IntValue` / `UintValue` | decimal |
| `FloatValue` | shortest decimal, with `.0` when integer-valued (`3.14`, `2.0`, `1e+21`); `NaN`, `+Inf`, `-Inf` |
| `ComplexValue` | `(real+imagi)` / `(real-imagi)` |
| `BoolValue` | `"true"` / `"false"` |
| `NilValue` | `""` (empty) |
| `BytesValue` | lowercase hex; `[]` when empty |
| `OpaqueValue` with decoded value | decoded string, or the decoded number |
| `OpaqueValue` without decoded value | `(TypeName) ` followed by the raw bytes |
| `InterfaceValue` | unwrapped and converted recursively; a nil interface is `""` |
| `StructValue` | `"(struct)"` |
| `SliceValue` | `"(slice)"` |
| `ArrayValue` | `"(array)"` |
| `MapValue` | `"(map)"` |

## Escaping

Field names and cell values come from the stream and can hold any byte. The printer escapes them so that output written to a terminal can never carry an escape sequence:

- **TSV** writes tab, newline, carriage return and backslash as `\t`, `\n`, `\r` and `\\`, and every other control character, DEL, and every byte of a C1 control or of invalid UTF-8 as `\xNN`. This is PostgreSQL's `COPY` text format, which reads every escape back, so TSV output is lossless.
- **CSV** quotes cells as RFC 4180 requires; newlines inside a quoted cell stay as they are. Every other control character, DEL, C1 control and invalid UTF-8 byte is first written as a Go escape (`\x1b`, `\u009b`). CSV has no escape syntax, and a literal backslash is not escaped, so this change is not reversible: use TSV when the data must round-trip exactly.
