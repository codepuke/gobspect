# gobspect

`gobspect` is a decode-only introspection library for Go's `encoding/gob` wire format. It reads arbitrary gob streams without requiring the original Go types and produces a structured AST and human-readable output. Included in this repo is a query package and CLI inspection tool.

## gq — command-line tool

**[`gq`](cmd/gq/README.md)** is a jq-inspired CLI for inspecting gob streams from the terminal. No Go code required:

```sh
go install github.com/codepuke/gobspect/cmd/gq@latest
go run github.com/codepuke/gobspect/cmd/demo@latest demo_data.gob   # 1500 sample orders

gq -schema -f demo_data.gob                  # print the Go-style type schema
gq -f demo_data.gob '[Status=shipped].ID'    # a field of every record that matches
cat demo_data.gob | gq -format json .Customer
```

The [gq documentation](cmd/gq/docs/00-overview.md) covers the query syntax, the output formats and every flag; the [gq README](cmd/gq/README.md) is a one-page summary.

For AI assistants, [gobspect-mcp](https://github.com/codepuke/gobspect-mcp/blob/main/docs/00-overview.md) serves gobspect's decoding, querying and export as Model Context Protocol tools.

## Library overview

Standard `encoding/gob` decoding requires the original type definitions at decode time. `gobspect` removes this requirement: it parses the wire format directly, reconstructs the type graph from the inline type definitions present in every gob stream, and yields a structured representation of the encoded data.

This is useful for debugging serialized data, building inspection tools, or reading gob streams from code you do not control.

Two output layers are provided:

- **Structural AST** (`Value` and its subtypes): a complete representation of the wire data, preserving type IDs, type names, field names, and raw bytes for opaque blobs. This layer does not lose information.
- **Human-readable formatting** (`Format`): a text rendering of a `Value` tree, with built-in decoders for common opaque types.

## Installation

```sh
go get github.com/codepuke/gobspect
```

Requires Go 1.26 or later.

## Usage

### Schema inspection

When you encounter an unknown `.gob` file, `Stream.Schema` is usually the first call to make. It drains the stream, reads the type definitions embedded in every gob stream, and renders them as Go-style type declarations:

```go
ins := gobspect.New()
schema, err := ins.Stream(r).Schema() // r is any io.Reader
if err != nil {
    log.Fatal(err)
}
fmt.Println(schema)
```

For a stream that encodes an `Order` struct holding a slice of `LineItem`s and two opaque types, the output looks like:

```text
type Decimal // GobEncoder

type LineItem struct {
  Price     Decimal  // GobEncoder
  Quantity  int
  SKU       string
}

type Order struct {
  Customer  string
  ID        uint
  Items     []LineItem
  PlacedAt  Time  // GobEncoder
}

type Time // GobEncoder
```

Types are declared in order of name, and each struct's fields in the order the stream defines them, which is the order of the Go declaration. Opaque types — values that implement `GobEncoder` or `BinaryMarshaler` — appear as standalone declarations and as inline comments on the fields that reference them. The gob wire format records only the short type name and raw encoded bytes for opaque types — no underlying structure and no import path — so no valid Go type declaration can be produced.

`Stream.Schema` drains the stream and returns a `*Schema`. Use `Stream.Types` to access the structured `[]TypeInfo` slice directly, or call `FormatSchema` to convert it:

```go
ins := gobspect.New()
stream := ins.Stream(r)
for v, err := range stream.Values() {
    if err != nil {
        log.Fatal(err)
    }
    fmt.Println(gobspect.Format(v))
}
schema := gobspect.FormatSchema(stream.Types())
fmt.Println(schema)
```

`Schema.Format` and `Schema.FormatTo` accept `SchemaFormatOption` values (`SchemaWithColor`, `SchemaWithIndent`) to control rendering, and `Schema.JSON` emits the declarations as a JSON array.

### Decode a stream and format the output

```go
ins := gobspect.New()
values, err := ins.Stream(r).Collect() // r is any io.Reader
if err != nil {
    log.Fatal(err)
}
for _, v := range values {
    fmt.Println(gobspect.Format(v))
}
```

`New` returns an `Inspector` with every built-in opaque decoder enabled (`WithoutBuiltins` turns them off). `Collect` returns one `Value` per top-level `Encode` call in the original stream. A stream may contain multiple values.

### Stream values one at a time with an iterator

```go
ins := gobspect.New()
stream := ins.Stream(r)
for v, err := range stream.Values() {
    if err != nil {
        log.Fatal(err)
    }
    fmt.Println(gobspect.Format(v))
}
```

`Values` returns an `iter.Seq2[Value, error]` that yields each decoded value as it is read, without buffering the entire stream first. An early `break` is safe and stops decoding immediately. A reader that doesn't implement `io.ByteReader` is wrapped in a `bufio.Reader`, so it may have been read ahead of the last value; pass a `*bytes.Reader` or your own `*bufio.Reader` if you need to resume reading exactly where decoding stopped.

> **Note:** A `Stream` is single-use. Calling `Values`, `Messages`, or `Stats` on a `Stream` that has already been read yields `gobspect.ErrStreamConsumed` instead of reading. `Collect` and `Schema` finish whatever a decoding pass left. Create a new `Stream` with `ins.Stream(r)` for each pass.

**When to prefer `Values` over `Collect`:**
- The stream is large and you want to process or discard each value before reading the next.
- You want to stop partway through (e.g., search for the first matching value).
- You want to integrate with other range-based pipelines.

Use `Collect` when you need all values as a slice.

### Inspect type definitions alongside values

```go
ins := gobspect.New()
stream := ins.Stream(r)
for v, err := range stream.Values() {
    if err != nil {
        log.Fatal(err)
    }
    // stream.Types() grows as the stream is consumed.
    fmt.Printf("decoded value; %d types known so far\n", len(stream.Types()))
    fmt.Println(gobspect.Format(v))
}
// After the loop, stream.Types() contains all type definitions.
for _, ti := range stream.Types() {
    fmt.Printf("type %s kind=%v fields=%d\n", ti.Name, ti.Kind, len(ti.Fields))
}
```

`Stream.Types` returns a snapshot of the `TypeInfo` for every type definition encountered so far, in stream order. The set grows as the stream is consumed, so call it again for an up-to-date copy; each snapshot is a deep copy that later decoding never changes.

### Inspecting raw framing

`Stream.Messages` returns an `iter.Seq2[MessageInfo, error]` that yields one entry per length-prefixed frame in the stream *without* decoding the value body. Each `MessageInfo` carries the byte `Offset`, `BodyLen`, signed `TypeID`, and the `Body` bytes. This is the right tool for size profiling, building a frame index, or comparing wire layouts:

```go
for m, err := range ins.Stream(r).Messages() {
    if err != nil { log.Fatal(err) }
    fmt.Printf("msg %d @%d len=%d typeID=%d typeDef=%v\n",
        m.Index, m.Offset, m.BodyLen, m.TypeID, m.IsTypeDef())
}
```

`Stream.Stats` wraps a full decode pass and returns population-level counts (per-type record totals, body byte consumption, struct field presence rates, opaque decoder coverage). Use it for a quick profile of an unknown file.

### Structural diff

The `gobspect/diff` subpackage compares two `Value` trees or two streams position-by-position, producing a `Delta` AST that can be rendered as text or JSON. A delta is empty exactly when the values are equal under the `Comparer` passed with `diff.WithComparer` (the zero `Comparer` by default), so a change of the concrete type held in an interface is a change unless the comparer ignores interface type names. `diff.DiffSeq` diffs two value sequences, such as two `Stream.Values()`, holding one value of each at a time, and `WriteStream`/`WriteStreamJSON` render its deltas as they arrive. Because gob omits zero-valued struct fields, a field changed to its zero value shows as removed. The CLI exposes it via `gq -diff old.gob -f new.gob`, which exits 0 when the streams are identical, 1 when there are changes, and 2 on error, like `diff(1)`.

### Compressed streams

The [`decompress`](decompress) subpackage (`github.com/codepuke/gobspect/decompress`) recognizes gzip, zstd, xz, bzip2, and single-file zip archives by sniffing magic bytes — no filename needed — and passes anything else through unchanged:

```go
r, err := decompress.Reader(file) // file may be compressed or plain
if err != nil { ... }
defer r.Close() // releases decompressor state; does not close file
vals, err := gobspect.New().Stream(r).Collect()
if err != nil { ... }
```

Pair it with `gobspect.WithReadLimit` when the input is untrusted: the limit caps decompressed bytes, so a decompression bomb errors out instead of exhausting memory. A zip archive must hold exactly one file. It is read in place when the source is seekable, such as an `*os.File`; from a pipe it has to be buffered in memory, up to `decompress.DefaultMaxZipSize` (1 GiB), and a larger archive fails with an error matching `decompress.ErrZipTooLarge`. Pass `decompress.WithMaxZipSize(n)` to `Reader` to change the cap. An xz block that declares a dictionary larger than 64 MiB, the dictionary of `xz -9`, is refused rather than allocated; decompress such a file with `xz -d` first. For a format the package does not know, wrap the reader with your own decompressor first — `Inspector.Stream` accepts any `io.Reader`.

### Register a custom opaque decoder

Types that implement `GobEncoder` or `BinaryMarshaler` are serialized as opaque byte blobs. `gobspect` ships decoders for common standard library and third-party types (see [Built-in opaque decoders](#built-in-opaque-decoders)). For your own types, pass a decoder to `New`:

```go
ins := gobspect.New(gobspect.WithDecoder("myapp/auth.SessionToken",
    func(info gobspect.OpaqueInfo, raw []byte) (any, error) {
        if len(raw) < 8 {
            return nil, errors.New("session token too short")
        }
        created := time.Unix(int64(binary.BigEndian.Uint64(raw[:8])), 0).UTC()
        return fmt.Sprintf("token %x created %s", raw[8:], created.Format(time.RFC3339)), nil
    }))
```

The name is the one the type was registered under with `gob.Register` when the value travels in an interface (the most reliable name), or the bare type name gob puts on the wire (`SessionToken`). Gob sends no name at all for a pointer, so `WithUnnamedDecoder` adds decoders tried on unnamed blobs; such a decoder must reject bytes it does not recognize. Your decoders run before the built-ins. The result is stored in `OpaqueValue.Decoded` as a string, bool or number, and `OpaqueValue.DecodedBy` records which decoder produced it.

> **Note:** gob names opaque types unreliably: the name depends on whether the value was held through a pointer, an interface, or neither, and on what the writing process encoded first. [docs/02-opaque-types.md](docs/02-opaque-types.md) has the full table, the lookup order, and how gobspect recognizes unnamed built-in types by their content.

### JSON output

Individual values can be serialized with `gobspect.ToJSON(v)` (compact) or `gobspect.ToJSONIndent(v, "", "  ")` (pretty-printed), or written straight to an `io.Writer` with `gobspect.ToJSONTo(w, v)`.

```go
type Point struct{ X, Y int }

var buf bytes.Buffer
gob.NewEncoder(&buf).Encode(Point{X: 3, Y: 7})

ins := gobspect.New()
values, err := ins.Stream(&buf).Collect()
if err != nil {
    log.Fatal(err)
}

// Pretty-print a single value.
b, err := gobspect.ToJSONIndent(values[0], "", "  ")
if err != nil {
    log.Fatal(err)
}
fmt.Println(string(b))
```

The above produces output like:

```json
{
  "fields": [
    {"name": "X", "value": {"kind": "int", "v": 3}},
    {"name": "Y", "value": {"kind": "int", "v": 7}}
  ],
  "kind": "struct",
  "typeId": 64,
  "typeName": "Point"
}
```

> **Note:** `typeId` is session-scoped. The numeric value depends on the order type definitions appear in the stream and will differ between sessions.

Every node carries a `"kind"` discriminator. The full field mapping per kind is documented in [docs/01-api.md](docs/01-api.md).

### Format options

These options are passed to `Format(v, ...FormatOption)`:

| Option | Type | Description |
|---|---|---|
| `WithIndent(s)` | `FormatOption` | Indentation string for nested output. Default: `"  "` |
| `WithMaxBytes(n)` | `FormatOption` | Max bytes rendered for `BytesValue` and `OpaqueValue.Raw`. Default: 64. Zero = no limit. Applies to all byte formats. |
| `WithRawOpaques(bool)` | `FormatOption` | Always show raw bytes even when `OpaqueValue.Decoded` is set. |
| `WithBytesFormat(f)` | `FormatOption` | How `BytesValue` and `OpaqueValue.Raw` are rendered: `BytesHex` (default), `BytesBase64`, or `BytesLiteral`. When set explicitly, the printable-UTF-8 shortcut is suppressed. |
| `WithRedactKeys(cfg)` | `FormatOption` | Redact values at render time when the field or map-key name matches. See [Redacting sensitive fields](#redacting-sensitive-fields). |
| `WithRedactTypes(cfg)` | `FormatOption` | Redact values whose type name matches. Supports custom fill character and length. May be combined with `WithRedactKeys`. |
| `WithInlineWidth(n)` | `FormatOption` | Widest single-line form, in runes, of a map, slice or array rendered inline. Default: 72. Negative = always indented. |
| `WithMapOrder(o)` | `FormatOption` | `MapOrderSorted` (default: by the first 256 bytes of each key's rendering, ties broken by structure) or `MapOrderInsertion` (wire order). |
| `WithColor(scheme)` | `FormatOption` | Syntax highlighting, e.g. `ANSIColorScheme`. |
| `WithUnquotedStrings(bool)` | `FormatOption` | Write strings and decoded opaque text bare and unescaped, for writers that escape cells themselves. |

Names from the stream (type, field and type-label names) and decoded opaque strings are printed bare when printable and not beginning with a double quote, and Go-quoted otherwise; string values are always quoted. A crafted stream cannot put terminal escape sequences or forged lines into `Format` output. Rendering streams to the writer and takes time linear in the output, however deep the tree, apart from a logarithmic factor for sorting large maps.

`FormatScalar(v, opts...)` renders one scalar (bool, number, string, bytes, nil, opaque, or an interface holding one) exactly as `Format` would, and reports `false` for composites. The `tabular`, `diff` and `gq` packages use it, so a value reads the same everywhere.

`WithTimeFormat(layout)` is an **`Inspector`-level option** passed to `New()`, not to `Format()`. It sets the Go time layout the built-in `time.Time` decoder renders with. Default: `time.RFC3339Nano`.

```go
ins := gobspect.New(gobspect.WithTimeFormat("2006-01-02"))
```

```go
out := gobspect.Format(v,
    gobspect.WithIndent("\t"),      // default: two spaces
    gobspect.WithMaxBytes(128),     // max bytes shown for opaque/bytes, default: 64
    gobspect.WithRawOpaques(true),  // always show raw bytes even when Decoded is set
    gobspect.WithBytesFormat(gobspect.BytesBase64), // base64 instead of hex
)
```

### Redacting sensitive fields

`WithRedactKeys` replaces the rendered value of matching struct fields or map entries with a fill character string. The AST is never modified — redaction happens at render time only.

```go
out := gobspect.Format(v,
    gobspect.WithRedactKeys(gobspect.RedactConfig{
        Keys:       []string{"Password", "Token"},
        Char:       '*',
        TextLength: 0, // 0 = original width for single-line values, "***" for multi-line
    }),
)
```

`WithRedactTypes` redacts all values whose `TypeName` matches, regardless of where they appear: structs, named maps, slices and arrays, interface values and opaque values. An opaque value also matches by the decoder that recognized it (`DecodedBy`), so `time.Time` catches a time gob left unnamed. It accepts a `RedactTypesConfig` that controls which types to redact and how the fill characters are rendered:

```go
out := gobspect.Format(v,
    gobspect.WithRedactTypes(gobspect.RedactTypesConfig{
        Types:      []string{"Sensitive", "SecretKey"},
        Char:       '*',
        TextLength: 0, // 0 = original width for single-line values, "***" for multi-line
    }),
)
```

Both options may be combined; a value is redacted if it matches either rule.

Key matching for struct fields is by exact field name. For map entries with string keys, matching is by the key's raw value (`"password"` matches the key `"password"`); bool and numeric keys match their rendering (`"42"`), and interface wrappers around a key are looked through. Case-sensitive exact match only.

Type matching ignores leading `*`s and accepts either spelling of a type gob names two ways: a value encoded directly carries the bare name (`Time`), while a value in an interface field carries the qualified name it was registered under (`time.Time`). `"Time"` and `"time.Time"` both redact every `time.Time`. A qualified name never matches a differently qualified interface value, but since a direct value carries no package, `"time.Time"` also redacts a direct value of another type named `Time`.

gob sends map keys and values, array elements and the elements of slices of pointers without a type name when their type is first reached that way. Such a value is matched by the name its container's type name gives it: `"Secret"` redacts the values of a `map[string]Secret` and the elements of a `[]*Secret`. The elements of a named container type, such as `type Vault map[string]Secret`, carry no name when gob sends them unnamed; redact the container (`"Vault"`) or use `WithRedactKeys` for those.

With `TextLength: 0`, a single-line value becomes as many fill characters as its rendering has runes, and a multi-line value becomes three.

## Built-in opaque decoders

The following types are decoded automatically when encountered in a stream, each rendered exactly as the type's own `String` (or `Format`, or `Text`) method renders it:

| Type | Encoding | Formatted as |
|---|---|---|
| `time.Time` | `GobEncoder` | `Format(time.RFC3339Nano)`, or the layout given to `WithTimeFormat` |
| `math/big.Int` | `GobEncoder` | Decimal string |
| `math/big.Rat` | `GobEncoder` | `numerator/denominator`, or an integer |
| `math/big.Float` | `GobEncoder` | `Text('f', -1)` |
| `github.com/shopspring/decimal.Decimal` | `GobEncoder` | `String()`, e.g. `123.45` |
| `github.com/google/uuid.UUID`, `github.com/gofrs/uuid.UUID`, `github.com/satori/go.uuid.UUID` | `BinaryMarshaler` | Standard UUID string |
| `net/netip.Addr`, `Prefix`, `AddrPort` | `BinaryMarshaler` | `String()` |
| Any `TextMarshaler` (pre-Go 1.26 streams) | `TextMarshaler` | UTF-8 string as-is |

Gob often sends these types without a name (always for pointers), so gobspect also recognizes all but the `netip` types by validating their content; such a decode sets `OpaqueValue.Guessed`. Numbers too large to render cheaply (beyond about 9,860 digits, a `big.Float` of extreme precision or exponent, or a decimal whose exponent is large for its size) render in a bounded form instead, so a hostile stream cannot stall decoding or inflate it. `gobspect.CompareOpaque` orders two decoded numbers or times by value. `WithoutBuiltins()` turns all of this off.

Unknown `GobEncoder` and `BinaryMarshaler` types are stored as `OpaqueValue` with `Decoded = nil` and rendered as `(TypeName) <hex>`.

## Value AST types

All AST node types implement the sealed `Value` interface and can be inspected with a type switch:

```go
switch v := v.(type) {
case gobspect.StructValue:
    for _, f := range v.Fields {
        fmt.Printf("%s = %v\n", f.Name, f.Value)
    }
case gobspect.IntValue:
    fmt.Println(v.V)
case gobspect.OpaqueValue:
    fmt.Printf("opaque %s: %v\n", v.TypeName, v.Decoded)
// ... InterfaceValue, MapValue, SliceValue, ArrayValue,
//     UintValue, FloatValue, ComplexValue, BoolValue,
//     StringValue, BytesValue, NilValue
}
```

Every node also reports its kind as an enum (`v.Kind() == gobspect.KindStruct`), and `gobspect.Walk` visits a whole tree, map keys and interface values included, with the path to each node:

```go
for path, v := range gobspect.Walk(root) {
    if v.Kind() == gobspect.KindOpaque {
        fmt.Println(path) // e.g. .Orders[2].CreatedAt
    }
}
```

The full type definitions are documented in [docs/01-api.md](docs/01-api.md).

## Decoding limits

Limits can be set at construction time to bound resource use on untrusted input:

```go
ins := gobspect.New(gobspect.WithReadLimit(4 * 1024 * 1024)) // 4 MiB
```

`WithReadLimit` caps the total bytes read across the entire stream. Zero means no limit. A stream that would pass it fails with a fatal error, `stream passes the read limit of N bytes`, that matches `gobspect.ErrReadLimit` under `errors.Is`.

Hard limits are always enforced regardless of options: 64 MiB per message, 65536 struct fields, 2^30 elements in slices, maps, and arrays, 64 KiB per type or field name, and 10,000 levels of value nesting (`WithMaxDepth` raises it, at a cost in goroutine stack). Memory follows the bytes actually present rather than the counts a stream announces, so a short hostile stream cannot make the decoder allocate gigabytes.

The limits bound decoding, not rendering. Rendered output can exceed the input by up to one name's length per value, and indentation adds about twice the depth to every line: a 40 KB stream nested 9,000 levels deep renders to about 5 GB of indented JSON. Rendering takes time linear in its output, so when the input is untrusted, render with `FormatTo` or `ToJSONTo` into a writer that stops at a size you can afford.

## Error handling

The decoder does not panic on malformed input. All errors are returned. `Stream.Collect` returns partial results alongside any error: a stream that decodes successfully up to a corrupt message returns those values plus the error. The `Values` iterator similarly stops and yields `(nil, err)` on the first error.

Every stream decoding error is a `*gobspect.DecodeError` carrying the message index, the byte offset where decoding stopped, and a path to the failing item (`.Lines[1].Qty`). A stream truncated partway through a message matches `io.ErrUnexpectedEOF` under `errors.Is`; a stream that ends cleanly between messages just ends the iteration.

Framing errors, read-limit errors, bad type definitions, and messages for types the stream never defined are fatal and sticky: once a `Stream` has returned one, every later call returns the same error rather than reading on from a position it can no longer trust. A single value that fails to decode is not fatal; `WithSkipCorruptValues` skips such values and keeps going.

## Query

The [`query`](query/README.md) subpackage (`github.com/codepuke/gobspect/query`) provides path-based navigation of decoded `Value` trees without manual type switches:

```go
v, ok    := query.Get(root, "Orders.0.Customer.Name")
names    := query.All(root, "Orders.*.Customer.Name")
keys, _  := query.Keys(root, "Orders.0")
```

For hot paths or explicit error handling, compile the expression once with `query.Parse` and reuse it with `query.GetPath` or `query.AllPath`:

```go
p, err := query.Parse("Orders.*.Customer.Name")
if err != nil { ... }
for _, root := range roots {
    names := query.AllPath(root, p)
    // ...
}
```

For lazy, streaming enumeration (early-break safe), use `query.AllPathSeq`:

```go
for v := range query.AllPathSeq(root, p) {
    // process v; break at any time to stop early
}
```

See [query/README.md](query/README.md) for the full path syntax, filter expressions, and API reference.

## Sorting

The [`sortval`](sortval/README.md) subpackage (`github.com/codepuke/gobspect/sortval`) sorts sequences of `Value` nodes by keys that query paths select from each value:

```go
spec, err := sortval.ParseSortSpec("Name,Address.Zip:desc", sortval.ParseOptions{
    Comparer: gobspect.Comparer{Fold: true}, // case-insensitive strings
})
if err != nil { ... }

sorted := sortval.SortMatches(sortval.SeqOf(results), spec)
```

`ParseSortSpec` accepts gq's `-sort` syntax, a comma-separated list of query paths (`.` for the values themselves) each with an optional `:asc` or `:desc` suffix, and a `ParseOptions` with the default direction, the `gobspect.Comparer` that orders keys, and whether to drop rows missing every key. Keys order as the comparer orders them: numbers by exact magnitude across int, uint and float, opaque numbers and times by value, and no comparison by rendered text.

See [sortval/README.md](sortval/README.md) for the full API reference.

## Tabular output

The [`tabular`](tabular/README.md) subpackage (`github.com/codepuke/gobspect/tabular`) writes `Value` nodes as CSV or TSV rows:

```go
tp := tabular.NewPrinter(&buf,
    tabular.WithStream(stream),
    tabular.WithFormat(tabular.TSV), // the default is tabular.CSV
    tabular.WithHeterogeneousMode(tabular.HeterogeneousUnion),
)

for v, err := range stream.Values() {
    if err != nil { ... }
    if err := tp.WriteValue(v); err != nil { ... }
}
if err := tp.Flush(); err != nil { ... }
```

The printer derives a header row from the first struct's field definitions, aligns sparse gob rows to the canonical column order, and supports four strategies for mixed-type streams: `HeterogeneousFirstWins`, `HeterogeneousReject`, `HeterogeneousUnion`, and `HeterogeneousPartition`.

`tabular.CSV` quotes cells as `encoding/csv` does; `WithDelimiter` swaps the comma for another separator. `tabular.TSV` never quotes: it escapes a tab, newline, CR or backslash inside a cell as `\t`, `\n`, `\r` or `\\`, and other control bytes as `\xNN`, the PostgreSQL text format, so every record is one line and `COPY` reads it back losslessly. Either way, cells come from an untrusted stream, so no terminal escape sequence reaches the output. `WithFormulaGuard(true)` prefixes a single quote to cells a spreadsheet would run as formulas (`=`, `+`, `-`, `@`), for output that may be opened in Excel or Sheets.

See [tabular/README.md](tabular/README.md) for all options and heterogeneous-mode details.

## The gq engine

The [`gq`](gq) subpackage (`github.com/codepuke/gobspect/gq`) is the query engine behind the `gq` command, exported so other frontends (MCP servers, custom tools) get identical behavior without reimplementing it. It composes the pieces above into the standard result flow — index → query → sort → offset → limit → output:

```go
pipeline := gq.Pipeline{
    Path:  path,        // query.Path; the zero Path is the identity
    Index: gq.IndexAll, // or the Nth top-level value; the zero Index is the first value only
    Sort:  spec,        // sortval.SortSpec; zero value keeps stream order
    Offset: 10, Limit: 25,
}
matched, err := pipeline.RunRender(stream, os.Stdout, gq.RenderOptions{Format: gq.FormatJSONL})
if err != nil { ... }
if !matched { ... } // nothing matched the query
```

`Pipeline.Results` returns the results as an `iter.Seq2[gobspect.Value, error]`. `Run` delivers them to any `Sink` func, `RunRender` writes them in gq's `pretty`/`json`/`jsonl` formats, and `RunTabular` feeds a `tabular.Printer`, sorting per struct-type partition automatically when the printer is in partition mode. An `Index` past the end of the stream is an error matching `gq.ErrIndexOutOfRange`. `Index` counts stream positions: a value `gobspect.WithSkipCorruptValues` skipped keeps its position, and an `Index` naming it is an error matching `gq.ErrIndexSkipped`.

`gq.Aggregate` reduces a result sequence numerically (`count`, `sum`, `min`, `max`, `avg`), so every pipeline stage applies first. The value path picks the numbers out of each result, every value it resolves to, so `Items.*.Price` or `..Price` aggregates every match. Integers stay exact across the whole `int64` and `uint64` range; the result falls back to `float64` only when a float takes part or a sum outgrows 64 bits:

```go
res, err := gq.Aggregate(pipeline.Results(stream), gq.OpSum, pricePath)
if err != nil { ... }
fmt.Println(res) // exact integer, or a compact float
```

## Documentation

- [docs/00-overview.md](docs/00-overview.md) - What gobspect does and where to start
- [docs/01-api.md](docs/01-api.md) - Full API reference including all Value node types and formatting options
- [docs/04-architecture.md](docs/04-architecture.md) - Design principles and two-layer model
- [docs/03-wire-format.md](docs/03-wire-format.md) - Gob wire format reference for implementers
- [docs/02-opaque-types.md](docs/02-opaque-types.md) - Opaque type decoding strategy and built-in decoder formats
- [cmd/gq/docs/00-overview.md](cmd/gq/docs/00-overview.md) - The gq command: queries, output formats, flags

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for guidelines on opening issues, making minimal focused changes, and the pull request process.

## License

[MIT](LICENSE.txt)
