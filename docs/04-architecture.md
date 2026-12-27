---
title: How gobspect Works
---

gobspect is a decode-only introspection library for Go's `encoding/gob` wire format. It reads arbitrary gob streams without requiring the original Go types and produces a structured, human-readable representation of the contents. This page explains the design: what the library promises, how the pieces fit together, and where its limits are.

## Design Principles

- **Decode only.** Encoding is out of scope. If you control the types, use `encoding/gob` directly.
- **No third-party imports of inspected types.** Decoders for types like `github.com/google/uuid` and `github.com/shopspring/decimal` are clean-room reimplementations of their wire formats, so `go.mod` stays minimal and gobspect keeps working even if an upstream type changes or disappears. The standard library is a different matter: it is always available to consumers, so gobspect uses it internally where that aids correctness — for example, `net/netip` decoding delegates to the stdlib's own `UnmarshalBinary` to track its behavior exactly. Either way, inspected types never leak into the output: an `OpaqueValue.Decoded` field holds formatted strings or primitive Go values, never a `time.Time` or `netip.Addr`.
- **Two-layer output.** A structural AST preserves all wire information. Presentation layers render it for humans or machines. Consumers choose which layer they need.
- **Extensible opaque decoding.** You can pass your own decoders for application-specific `GobEncoder`/`BinaryMarshaler` types to `New`, and override any built-in.

## Two-Layer Model

### Layer 1: the structural AST

The core output of decoding is a tree of `Value` nodes. This layer preserves everything from the wire format: type IDs, type names, field names, raw bytes for opaque blobs. It never loses information, and it is the foundation every other feature is built on.

```go
type Value interface {
    gobValue()
    Kind() Kind
    TypeID() int
}
```

Concrete node types: `StructValue`, `MapValue`, `SliceValue`, `ArrayValue`, `IntValue`, `UintValue`, `FloatValue`, `ComplexValue`, `BoolValue`, `StringValue`, `BytesValue`, `NilValue`, `OpaqueValue`, `InterfaceValue`. Dispatch on them with a type switch, or on `Kind()`, which reports the node type as a small enum. `Children` and `Walk` iterate over a node's children and over a whole tree, with the `Step`s and `Path` that reach each node, so consumers that only need to visit nodes don't repeat the per-kind child logic. See [The Value AST](01-api.md#the-value-ast) in the API guide for the full type definitions.

### Layer 2: presentation

`Format(v Value, opts ...FormatOption) string` walks the AST and produces readable text; `FormatTo` writes the same output to an `io.Writer`. Options such as `WithIndent`, `WithMaxBytes`, `WithBytesFormat`, `WithColor`, and the redaction options adjust the rendering without ever touching the underlying AST.

The renderer writes straight to its writer. It looks ahead for two decisions. Whether a map, slice or array fits on one line is decided by a probe that renders into a counter and stops at the inline width or the first line break; a collection found to fit renders its children inline without probing them again. Where a map entry goes is decided by the plain text of its key's rendering, compared over the first 256 bytes: the renderer renders each key that far, sorts the maps inside that prefix once and remembers their order for when the key is rendered in full, and writes a key no longer than its prefix straight from it, reindented for its depth, rather than rendering it again. A key that spans several lines is compared as it renders at the top level, without the indentation of its continuation lines; that changes no order, but it makes a map's order the same wherever the map sits. Keys that render alike that far (NaN keys, keys that differ only past the `WithMaxBytes` cut or past 256 bytes, opaque keys with equal decoded text) are ordered by their structure, through the same canonicalizing comparison `Comparer` uses, and entries whose keys are identical by the structure of their values, in a fixed order that tells apart exactly what `CanonicalKey` tells apart. So a map's order never depends on wire order, and rendering takes time proportional to its output, with a logarithmic factor for sorting large maps, and memory that grows with the value rather than the output, even for deep or adversarial trees. Names from the stream are escaped as they are written, never in the AST, and `FormatScalar` exposes the scalar renderer to the `tabular`, `diff` and `gq` packages so that every surface renders a value alike.

:::examples format-options

Formatting is not the only consumer of the AST. The same `Value` tree feeds several other output surfaces, all covered in depth in the [API guide](01-api.md):

- **JSON** — `ToJSON`, `ToJSONIndent` and `ToJSONTo` render a `Value` as JSON, streaming it out over `Walk` rather than building an intermediate document.
- **Schema** — `Stream.Schema` drains a stream and returns every type definition it declares, formatted as a `Schema`.
- **Stats** — `Stream.Stats` accumulates per-type and per-field statistics across a whole stream.
- **Comparison** — `Equal`, `CompareValues`, and the configurable `Comparer` compare two `Value` trees structurally, which is also what powers the diff subpackage.

:::examples to-json

Because every one of these reads from the same lossless AST, they always agree with each other: what `Format` shows you is what `ToJSON` serializes and what `Equal` compares.

## Built-in Opaque Decoders

Types that implement `GobEncoder`, `BinaryMarshaler`, or `TextMarshaler` appear on the wire as opaque byte blobs. gobspect represents them as `OpaqueValue` nodes carrying the raw bytes, and ships decoders for common types that render them exactly as the types' own `String` methods do:

| Type | Rendered as |
|---|---|
| `time.Time` | `Format(time.RFC3339Nano)` (customizable via `WithTimeFormat`) |
| UUID (`google/uuid`, `gofrs/uuid`, `satori/go.uuid`) | `8-4-4-4-12` hex |
| `big.Int` / `big.Rat` | Decimal string; `big.Rat` as `num/den` or an integer |
| `big.Float` | `Text('f', -1)`, or exact hex past the rendering budget |
| `shopspring/decimal.Decimal` | `String()`, e.g. `123.45` |
| `netip.Addr` | Canonical address string, e.g. `192.0.2.1`, `fe80::1%eth0` |
| `netip.Prefix` | CIDR string, e.g. `10.0.0.0/24` |
| `netip.AddrPort` | `192.0.2.1:80`, `[fe80::1]:8080` |
| Any `TextMarshalerT` | The UTF-8 string as-is |
| Unknown `GobEncoderT` / `BinaryMarshalerT` | `(TypeName) 0a1b2c3d…` hex, truncated at 64 bytes by default |
| `[]byte` | Quoted string if printable UTF-8, hex otherwise |

Two caveats worth knowing:

- **Go 1.26 removed `TextMarshaler` support from gob.** Streams written by older Go versions may still contain `TextMarshalerT` blobs — gobspect decodes them as UTF-8 strings automatically — but streams from Go 1.26+ encode those types as plain structs instead.
- **Gob names opaque types unreliably.** The wire name is the bare type name (`"Time"`, `"UUID"`, `"Decimal"`) or nothing: gob sends no name for a pointer, a map key or value or an array element, nor, once a process has encoded a type in one of those shapes (a pointer field aside), for any later value of it. Only an interface carries a dependable name, the `gob.Register` one. gobspect looks a decoder up by the interface name, which alone decides when it names a built-in, then the wire name, and recognizes an unnamed built-in type by validating its content, which it records in `OpaqueValue.Guessed`. Every built-in rejects bytes the real type could not have produced, and renders within a budget, so a hostile blob decodes in milliseconds.

Pass your own decoders to `New` with `WithDecoder`, keyed by name, or `WithUnnamedDecoder`. They run before the built-ins, which `WithoutBuiltins` turns off. An `Inspector` is immutable once built, so it can decode many streams concurrently:

:::examples register-decoder

## Stream Processing

Gob streams are sequential and self-describing: type definitions arrive inline, interleaved with values. The decoder maintains a per-stream type registry and processes messages in order:

1. Read the message byte count, then the whole message body.
2. If the type ID is negative, it is a type definition. Decode it and register it.
3. If the type ID is positive, it is a value. Look up the type and decode the value into the AST. An interface field whose concrete type is new to the stream can continue into later messages, which carry the type definitions it needs and then the rest of the value; those are read as part of the same value.
4. Repeat until the stream ends cleanly between messages.

Every accessor on a `Stream` runs this one loop and projects its results: `Values` keeps the decoded values, `Messages` reads only the frames, and `Stats` counts every message the loop reads, continuation messages included. `Schema` and `Stats` need no values, only the type definitions and counts, so they switch the value decoder into a discard mode, which is per-stream decoder state: it runs every check and reports every error exactly as when values are kept (`FuzzDecode` holds it to that), but builds no container's elements, keeping only the field names of the struct at the top of each value for `Stats`' field presence; `Schema` also leaves opaque blobs undecoded. Their memory is then the message being read plus the nesting depth, however large a value is. Message bodies are fully buffered before decoding, so values are decoded straight from the byte slice; decoded strings, byte slices and opaque blobs are copies, so a retained value never keeps its message's buffer alive.

The decoder yields one `Value` per top-level `Encode` call in the original stream; a stream may contain any number of values. On the wire, gob wraps non-struct top-level values in a synthetic single-field struct — gobspect strips that wrapper, so an encoded `int` yields an `IntValue` directly.

```go
ins := gobspect.New()
stream := ins.Stream(r)
```

`Stream.Values` returns a lazy iterator, so you can stop early without decoding the rest of the input; `Stream.Collect` drains everything into a slice. Type definitions accumulate as the stream is consumed and are available at any point through `Stream.Types` and `Stream.TypeByID` — by the time a value is yielded, every type it references is already registered.

:::examples stream-values

Because type IDs are scoped to a single stream, each call to `Inspector.Stream` builds a fresh registry; a `Stream` is single-use. `Values`, `Messages` and `Stats` read from the start of the stream, so calling one on a `Stream` that has already been read returns `ErrStreamConsumed` rather than silently starting mid-stream; `Collect` and `Schema` drain whatever a decoding pass left.

## Packages

The module is organized as a small core plus focused subpackages, each importable on its own:

- **`github.com/codepuke/gobspect`** — the core: stream decoding, the `Value` AST, formatting, JSON output, schema extraction, statistics, and structural comparison.
- **`github.com/codepuke/gobspect/query`** — path-based navigation of decoded `Value` trees (`"Orders.*.Customer.Name"`), including wildcards, filters, and recursive descent.
- **`github.com/codepuke/gobspect/diff`** — structural diffing of two `Value` trees or two streams, producing a `Delta` AST that mirrors the input structure.
- **`github.com/codepuke/gobspect/sortval`** — sorting sequences of `Value` nodes by keys that query paths select, ordered by a `Comparer`.
- **`github.com/codepuke/gobspect/tabular`** — CSV and TSV rendering of `Value` nodes, with an opt-in guard against spreadsheet formula injection.
- **`github.com/codepuke/gobspect/decompress`** — transparent decompression by magic-byte sniffing (gzip, zstd, xz, bzip2, zip); uncompressed input passes through unchanged.
- **`github.com/codepuke/gobspect/gq`** — the gq query engine as a library: the result pipeline, output rendering, and aggregation behind the CLI.
- **`gq` (command)** — a jq-inspired command-line tool for inspecting gob streams, documented in [the gq overview](../cmd/gq/docs/00-overview.md) and installable with:

```sh
go install github.com/codepuke/gobspect/cmd/gq@latest
```

The `gq` and `decompress` subpackages are libraries in their own right so that frontends beyond the CLI — an MCP server, your own tooling — share one implementation of query execution, rendering, aggregation, and compression sniffing, and behave identically to the `gq` command.

## Error Handling and Limits

The decoder operates on untrusted input. It never panics: all size fields are bounds-checked before allocation, and every failure is returned as an error. Partial results are preserved where possible — `Stream.Collect` returns the values decoded before an error alongside the error itself.

Every decoding error a `Stream` returns is a `*gobspect.DecodeError`, which records the index of the message being read, the byte offset where decoding stopped, and a path to the failing item inside the value, such as `.Orders[3].Customer.(main.Person).Name`. The path is collected as the recursive decoder unwinds, at constant cost per level, and rendered once. The cause sits in `Err` and is visible to `errors.Is`: a stream that ends partway through a message matches `io.ErrUnexpectedEOF`, so a truncated file is never mistaken for a clean end. Only a stream that ends exactly between messages finishes without an error.

Errors are either fatal or confined to one value. Framing errors (a bad length prefix, a truncated stream, an I/O error, the read limit), a message whose type ID is unreadable, out of range or never defined, and every bad type definition, whether in its own message, in one an interface value pulls in, or spliced into the value's own message, are fatal: they leave the decoder out of step with the message boundaries, the type registry inconsistent, or the middle of a value about to be read as a value of its own. That last case is why an undefined type ID is fatal even in skip mode: the encoder defines every type before the first message that uses it, so a message that begins with an undefined ID is the continuation of a value whose start failed to decode. A fatal error is sticky: every later call on the `Stream` returns the same error rather than reading on from a position that can no longer be trusted. A value that fails to decode inside an intact message is not fatal; the stream stands at the next message.

For streams that may contain occasional bad records, `WithSkipCorruptValues` tells the inspector to skip values that fail to decode and keep going, counting them in `Stream.SkipCount`. It never skips a fatal error.

Hard limits are always enforced: 64 MiB (1<<26) maximum message size, 65536 maximum struct fields, 1<<30 maximum elements in slices, maps, and arrays, 64 KiB (1<<16) for a type or field name in a type definition, checked on its length prefix before it is copied, and 10,000 levels of value nesting (raised with `WithMaxDepth`, at a cost of roughly a kilobyte of goroutine stack per level in the decoder and in recursive consumers of the AST). Allocation follows the bytes actually present, not the counts a stream announces: a container pre-allocates at most 64 elements and grows as elements arrive, and a message body over 1 MiB is read in chunks. On top of those fixed guards, `WithReadLimit` caps the total bytes read from a stream — useful when the input's size is not known in advance:

```go
ins := gobspect.New(gobspect.WithReadLimit(10 << 20)) // 10 MiB
```

These limits bound decoding, not rendering. Every rendered value repeats its type's name, so rendered output can exceed the input by up to one name's length per value, which the name limit holds to 64 KiB; indentation already amplifies on the same scale, adding about twice the depth to every line, so a 40 KB stream nested 9,000 levels deep renders to about 5 GB of indented JSON. The renderers take time linear in their output and write it as they go, without building it in memory. A caller rendering untrusted input should therefore render through a writer that fails once it has taken as much as the caller can afford (`FormatTo`, `ToJSONTo`): both renderers stop at the first write error.
