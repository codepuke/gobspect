---
title: API Guide
---

gobspect decodes arbitrary `encoding/gob` streams without the original Go types. This page is a guided tour of the library's API: creating an inspector, iterating a stream, working with the Value AST, and rendering results as text, JSON, schemas, or statistics. For the exhaustive generated reference, see [pkg.go.dev](https://pkg.go.dev/github.com/codepuke/gobspect).

```go
import "github.com/codepuke/gobspect"
```

## Inspector and options

`Inspector` is the entry point. Create one with `New`. Built-in decoders for common opaque types (`time.Time`, `math/big.Int`, `math/big.Rat`, `math/big.Float`, UUIDs, `shopspring/decimal.Decimal`, `net/netip` types) are enabled unless you pass `WithoutBuiltins`. An `Inspector` never changes after `New` returns, so it is safe to share between goroutines decoding different streams.

```go
func New(opts ...Option) *Inspector
```

Options configure decoding behavior. Their order does not matter, except that a later `WithDecoder` for a name replaces an earlier one and unnamed decoders are tried in the order given:

```go
func WithReadLimit(n int64) Option                     // cap total bytes read; 0 = no limit
func WithMaxDepth(n int) Option                        // cap value nesting; default 10,000
func WithSkipCorruptValues(b bool) Option              // skip corrupt value messages instead of aborting
func WithTimeFormat(layout string) Option              // layout for time.Time values; default time.RFC3339Nano
func WithDecoder(name string, fn DecoderFunc) Option   // decode opaque blobs of the type named name
func WithUnnamedDecoder(fn DecoderFunc) Option         // decode opaque blobs gob sent without a name
func WithoutBuiltins() Option                          // disable the built-in opaque decoders
```

`WithReadLimit` is the primary safety knob when inspecting untrusted input:

```go
ins := gobspect.New(gobspect.WithReadLimit(10 << 20)) // 10 MiB
```

A stream that would pass the limit fails, before the message that would pass it is read, with a fatal error that reads `stream passes the read limit of N bytes` and matches `gobspect.ErrReadLimit` under `errors.Is`, so a frontend can name its own option in the message it shows.

`WithMaxDepth` sets how deeply a value may nest before it fails to decode, counting every struct, map, slice, array and interface level. The default, 10,000, protects the goroutine stack: decoding a value, and every recursive walk over it afterwards (`Format`, `Comparer`, `CanonicalKey`, `diff`, `query`), takes roughly a kilobyte of stack per level, and a stack that outgrows Go's maximum (1 GB on 64-bit systems) kills the process with an unrecoverable fatal error. A hostile stream gains a level per byte, so raise the limit only as far as your data needs, and on untrusted input pair it with a `WithReadLimit` small enough to keep the depth a stream can reach within it.

`WithSkipCorruptValues` makes the inspector continue past individual value messages that fail to decode — useful for archived logs with occasional bad records. Each skipped value is counted once and available via `Stream.SkipCount`. The [fatal errors](#errors) stay fatal: framing errors (a bad length prefix, a truncated stream), every bad type definition, whether in a message of its own or spliced into a value's, and any message that begins with the ID of a type the stream never defined. They would leave the decoder out of step with the stream or the type registry inconsistent, or have it read the rest of a broken value as values of their own.

### Decoding opaque types

Types that implement `GobEncoder`, `BinaryMarshaler`, or `TextMarshaler` appear in the output as opaque byte blobs. A `DecoderFunc` turns those bytes into something readable:

```go
type DecoderFunc func(info OpaqueInfo, raw []byte) (any, error)

type OpaqueInfo struct {
    WireName      string // the bare type name on the wire ("Time"), often empty
    InterfaceName string // the gob.Register name of the enclosing interface value, if any
    TypeID        int
    Encoding      OpaqueEncoding // EncodingGob or EncodingBinary
}
```

`WithDecoder(name, fn)` matches `name` against the interface name first, then the wire name. Gob sends no name for a pointer, a map key or value or an array element, nor, once a process has encoded a type in one of those shapes (a pointer field aside), for any later value of that type; `WithUnnamedDecoder(fn)` decoders are tried on those unnamed blobs. Your decoders run before the built-ins, and each should return an error for bytes it does not recognize, so the next decoder gets its turn. A decoder's result is stored in `OpaqueValue.Decoded` as a string, bool or number: a pointer is followed to the value it points to, and a value of any other type is stored as its `fmt.Sprint` text. A panic in a decoder, or in the `Error` or `String` method of what it returns, is recovered and treated as a failure.

`TextMarshaler` blobs are always UTF-8 strings, so they are decoded automatically with no registration needed. [Opaque Type Decoding](02-opaque-types.md) explains how gob names opaque types, the full lookup order, and each built-in format.

## Streaming and iteration

`Inspector.Stream` begins decoding a gob stream:

```go
func (ins *Inspector) Stream(r io.Reader) *Stream
```

Decoding is lazy — nothing is read from `r` until you advance the iterator returned by `Values`, or call a helper like `Collect`, `Schema`, or `Stats` that drains the stream.

```go
func (s *Stream) Values() iter.Seq2[Value, error]
func (s *Stream) Collect() ([]Value, error)
```

`Values` yields one decoded `Value` per top-level gob value. On error it yields `(nil, err)` and stops (see [Errors](#errors) below). Breaking out of the loop early is safe: no further messages are decoded. The underlying reader may still have been read ahead, though — a reader that doesn't implement `io.ByteReader` is wrapped in a `bufio.Reader`, which reads in blocks. To have the decoder consume exactly the messages it decoded and nothing more, pass a reader that implements `io.ByteReader`, such as a `*bytes.Reader` or a `*bufio.Reader` you keep reading from afterwards.

```go
ins := gobspect.New()
for v, err := range ins.Stream(r).Values() {
    if err != nil {
        log.Fatal(err)
    }
    fmt.Println(gobspect.Format(v))
}
```

`Collect` drains the remainder of the stream and returns all values at once. If iteration was partially consumed, it returns only the values not yet yielded; on error it returns the values collected so far alongside the error.

A `Stream` is **single-use**. `Values`, `Messages`, and `Stats` each read the stream from its start, so they need a fresh `Stream`: called on one that has already been read, they return (or yield, as the first and only element) the sentinel `ErrStreamConsumed` instead of reading. `Collect` and `Schema` drain whatever a decoding pass left — after a partial `Values` loop they pick up where it stopped, and after a completed pass `Collect` returns nothing — but they too return `ErrStreamConsumed` after `Messages`, which reads frames without registering type definitions. To read the data again, create a new `Stream`.

```go
var ErrStreamConsumed = errors.New("gobspect: stream already consumed")
```

A `Stream` is not safe for concurrent use, and it does not own its reader — close the underlying `io.Reader` yourself if needed.

### Type metadata during iteration

Type definitions are accumulated as the stream is consumed:

```go
func (s *Stream) Types() []TypeInfo
func (s *Stream) TypeByID(id int) (TypeInfo, bool)
```

`Types` returns a snapshot of the `TypeInfo`s seen so far, in wire order. It is a deep copy: decoding further never changes it (call `Types` again to see later definitions), and you may modify it freely. By the time a value is yielded, every type its type graph references is already present and cross-references (`TypeRef.Name`) are resolved. `TypeByID` gives O(1) lookup by stream-scoped type ID — pair it with a value's `TypeID()` method to find the definition for the value you just received.

```go
type TypeInfo struct {
    ID     int         `json:"id"`
    Name   string      `json:"name"`
    Kind   TypeKind    `json:"kind"`
    Fields []FieldInfo `json:"fields,omitempty"` // TypeStruct: {name, typeId}
    Key    *TypeRef    `json:"key,omitempty"`    // TypeMap: {id, name}
    Elem   *TypeRef    `json:"elem,omitempty"`   // TypeMap, TypeSlice, TypeArray
    Len    int         `json:"len,omitempty"`    // TypeArray
}
```

`TypeKind` is one of `TypeStruct`, `TypeMap`, `TypeSlice`, `TypeArray`, `TypeGobEncoder`, `TypeBinaryMarshaler`, or `TypeTextMarshaler`. Its zero value is `TypeInvalid`, so a kind that was never set can't pass for a struct; `TypeBuiltin` marks the types gob predefines (`int`, `string`, ...), which never appear in `Types` but do in `Stats`. A `TypeKind` marshals to text as its `String` form — `"struct"`, `"gob-encoder"`, and so on — so `json.Marshal(stream.Types())` produces the same lowercase keys and string kinds as `Schema.JSON`. A `TypeInfo`, `FieldInfo` or `TypeRef` name that is not valid UTF-8 is written as base64 with a `"nameEncoding": "base64"` marker, as `ToJSON` writes names, and read back from that form by `json.Unmarshal`.

:::examples stream-types

### Wire-level framing

`Messages` iterates the raw length-prefixed messages without decoding value bodies:

```go
func (s *Stream) Messages() iter.Seq2[MessageInfo, error]

type MessageInfo struct {
    Index   int    // 0-based message counter
    Offset  int64  // byte offset of the length prefix
    BodyLen int    // length of the message body
    TypeID  int    // signed type ID: negative = type def, positive = value
    Body    []byte // raw body bytes
}

func (m MessageInfo) IsTypeDef() bool
```

This is a cheap way to profile per-message sizes or locate message boundaries. `Messages` consumes the stream just like `Values` does, and unlike `Values` it does not register type definitions — if you need both decoded values and framing, run two streams over the data. It reports frames, not values: an interface value that continues into later messages shows up as several messages, the later ones starting with a type definition or with the concrete type's ID. `Stats` accounts for those continuation messages as part of their value.

### Skip counting

```go
func (s *Stream) SkipCount() int
```

Reports how many corrupt values have been skipped so far under `WithSkipCorruptValues`; a skipped value counts once, however many continuation messages it spanned. A value that fails before reading all of its continuation messages leaves the next one beginning with a type the stream never defined, which is fatal rather than a second skip. Always zero in strict mode.

### Errors

Every decoding error a `Stream` returns — from `Values`, `Collect`, `Messages`, `Schema`, or `Stats` — is a `*DecodeError`:

```go
type DecodeError struct {
    Message int    // index of the message being read when decoding stopped
    Offset  int64  // stream offset just past the last byte consumed
    Path    string // failing item inside the value, e.g. ".Lines[1].Qty"
    Err     error  // the cause
}

func (e *DecodeError) Error() string // "gob: message 3 at offset 120, path .Lines[1]: …"
func (e *DecodeError) Unwrap() error
```

`Path` uses Go-like syntax: `.Field` for a struct field, `[3]` for a slice or array element, `["key"]` for the value under a scalar map key, `{key 3}` or `{value 3}` for the key or value of the fourth map entry when the key can't be shown, and `.(T)` for an interface's concrete value. Paths deeper than 32 segments keep their outer and inner 16. `Path` is empty for failures outside a value, such as framing or type definitions.

Use `errors.AsType[*gobspect.DecodeError]` (or `errors.As`) to read the position, and `errors.Is` to match the cause. A stream that ends partway through a message — including in the middle of a value whose interface fields continue into a later message — matches `io.ErrUnexpectedEOF`. A stream that ends cleanly between messages simply ends the iteration, so no error ever matches `io.EOF`.

Some errors are **fatal**: framing errors (a bad length prefix, a truncated stream, an I/O error, the `WithReadLimit` cap, which matches `ErrReadLimit`); a message whose type ID can't be read, lies outside gob's int32 range or names a type the stream never defined, including a continuation message an interface value reads; and a bad type definition, whether it arrives in a message of its own or spliced into a value's. After a fatal error the decoder can no longer tell where the next message starts, which types later values use, or whether the next message begins a value or continues one, so the error is sticky: every later call on the `Stream` — `Values`, `Messages`, `Collect`, `Schema`, `Stats` — returns that same error instead of reading on. A value that fails to decode inside an intact message is not fatal: `Values` stops with its error, but the stream stands at the next message, and `Collect` carries on from there. `WithSkipCorruptValues` skips exactly these non-fatal failures.

The one error that isn't a `*DecodeError` is `ErrStreamConsumed`, which reports misuse rather than bad data.

## The Value AST

Every decoded value is a `Value`, a sealed interface implemented by exactly 14 concrete node types. Dispatch with a type switch, or on `Kind()` when only the node kind matters:

```go
type Value interface {
    // Kind reports the node type: KindStruct, KindMap, ..., KindOpaque.
    Kind() Kind
    // TypeID returns the stream-scoped type ID for composite and opaque
    // values; pure scalars return 0.
    TypeID() int
    // unexported sealing method
}
```

`Kind` has one constant per node type (`KindStruct`, `KindMap`, `KindSlice`, `KindArray`, `KindInt`, `KindUint`, `KindFloat`, `KindComplex`, `KindBool`, `KindString`, `KindBytes`, `KindNil`, `KindInterface`, `KindOpaque`) and a zero value, `KindInvalid`, that no `Value` reports. It marshals to text as its `String` form (`"struct"`, `"opaque"`, ...), the same names `ToJSON` writes in its `"kind"` field. `Kind` describes decoded values and `TypeKind` describes type definitions: a `TypeStruct` type decodes to a `KindStruct` value, but all three opaque type kinds decode to `KindOpaque`.

The node types:

| Node | Represents | Notable fields |
|------|------------|----------------|
| `StructValue` | gob struct | `TypeName`, `GobTypeID`, `Fields []Field` |
| `MapValue` | gob map | `TypeName`, `GobTypeID`, `KeyType`, `ElemType`, `KeyTypeID`, `ElemTypeID`, `Entries []MapEntry` |
| `SliceValue` | gob slice | `TypeName`, `GobTypeID`, `ElemType`, `ElemTypeID`, `Elems []Value` |
| `ArrayValue` | gob array | `TypeName`, `GobTypeID`, `ElemType`, `ElemTypeID`, `Len`, `Elems []Value` |
| `IntValue` | signed integer | `V int64` |
| `UintValue` | unsigned integer | `V uint64` |
| `FloatValue` | float | `V float64` |
| `ComplexValue` | complex number | `Real, Imag float64` |
| `BoolValue` | boolean | `V bool` |
| `StringValue` | string | `V string` |
| `BytesValue` | `[]byte` | `V []byte` |
| `NilValue` | nil pointer or nil interface | — |
| `InterfaceValue` | interface value | `TypeName` (concrete type name), `Value` (inner value, or `NilValue`) |
| `OpaqueValue` | GobEncoder / BinaryMarshaler / TextMarshaler blob | `TypeName`, `GobTypeID`, `Encoding` (`EncodingGob`, `EncodingBinary`, or `EncodingText`), `Raw []byte`, `Decoded any`, `DecodedBy`, `Guessed`, `DecodeErr` |

Composite nodes and `OpaqueValue` carry a `GobTypeID` field — the stream-scoped type ID, also returned by their `TypeID()` method — which you can pass to `Stream.TypeByID`. Scalar nodes return 0 from `TypeID()`. Maps, slices and arrays also record their key and element types twice: `KeyType` and `ElemType` are display labels fixed at decode time (`"string"`, `"Point"`, or `"type65"` for a type gob sent unnamed), so a `Value` detached from its stream still reads well, and `KeyTypeID` and `ElemTypeID` are the wire IDs, which `TypeByID` resolves for the types the stream defines. Builtin types (`int` is 2, `string` 6) have no definition to look up.

`OpaqueValue.Decoded` holds the decoded form (a string, bool or number), or `nil` if no decoder succeeded. `DecodedBy` names the decoder that produced it, `Guessed` reports that a built-in was chosen by the blob's content because gob sent no name, and `DecodeErr` holds the error of a decoder that a name selected, or that you registered, when none succeeded. The raw bytes are always preserved in `Raw`. `CompareOpaque(a, b)` orders two values decoded by the same built-in numeric or time decoder by the values they encode, and reports `ok == false` otherwise; rationals and decimals of more than about 9,860 digits, which would take too long to multiply, are ordered approximately, as [Comparing opaque values](02-opaque-types.md#comparing-opaque-values) describes.

`Unwrap` works on any `Value`:

```go
func Unwrap(v Value) Value // strips every InterfaceValue layer
```

`Unwrap` handles nested interfaces (gob streams do produce them) and normalises a nil interface to `NilValue`, so it never returns an `InterfaceValue`.

### Traversal

Two iterators walk a tree without a type switch:

```go
func Children(v Value) iter.Seq2[Step, Value]
func Walk(v Value) iter.Seq2[Path, Value]

type Step struct {
    Kind  StepKind // StepField, StepIndex, StepMapKey, StepMapValue, StepInterface
    Name  string   // field name, or the interface's concrete type name
    Index int      // position in Fields, Elems or Entries
    Key   Value    // the entry's key, for StepMapKey and StepMapValue
}

type Path []Step
```

`Children` yields a node's direct children with the edge that reaches each: a struct's field values, a slice's or array's elements, each map entry's key and then its value, and an interface's concrete value. Scalars and opaques have none. `Walk` visits every node of a tree depth-first, each node before its children, starting with the root at an empty `Path`. It keeps its own stack, so it handles any depth, and breaking out of the loop is safe. The yielded `Path` is reused as the walk goes on; clone it (`slices.Clone`) to keep it. A Go nil `Value`, which only a hand-built tree can hold, is yielded as `NilValue`, so neither iterator ever yields nil.

```go
for path, v := range gobspect.Walk(root) {
    if ov, ok := v.(gobspect.OpaqueValue); ok && ov.Decoded == nil {
        fmt.Printf("undecoded %s at %s\n", ov.TypeName, path)
    }
}
```

`Path.String` renders a path in the syntax of `DecodeError.Path`, such as `.Orders[2].Tags["region"]`. `Step.Index` identifies a child even when a crafted stream repeats a field name or a map key. A `gobspect.Path` records where one node is, every interface edge included; a `query.Path` is a different thing, a parsed query expression that can match many nodes and looks through interfaces without naming them.

## Formatting

`Format` renders any `Value` as a human-readable string; `FormatTo` writes the same output to an `io.Writer` and propagates write errors:

```go
func Format(v Value, opts ...FormatOption) string
func FormatTo(w io.Writer, v Value, opts ...FormatOption) error
```

Structs are always rendered as indented field trees. Maps, slices, and arrays are inlined when their whole single-line form fits within the inline width (default 72 runes) and indented otherwise. Map entries are sorted by the text of their keys' renderings, and keys that render alike by their structure, so the output never depends on wire order. Rendering streams to the writer and takes time proportional to the output, however deep or hostile the tree; [How gobspect works](04-architecture.md#layer-2-presentation) explains how, and the exact order of map entries.

Every name taken from the stream (struct type and field names, map key and element type labels, the `(TypeName)` prefix of interface and opaque values) and every opaque decoded string is written bare when it is printable and does not begin with a double quote, and Go-quoted with escapes otherwise, so a bare name never reads like a quoted one. String values are always quoted. A crafted stream therefore cannot put terminal escape sequences or forged lines into the output. The AST itself keeps every name raw.

The full option set:

```go
func WithIndent(indent string) FormatOption       // indentation string; default two spaces
func WithInlineWidth(n int) FormatOption          // inline threshold for maps/slices/arrays; default 72
func WithMaxBytes(n int) FormatOption             // max raw bytes shown for bytes/opaques; default 64, 0 = no limit
func WithRawOpaques(raw bool) FormatOption        // show raw bytes even when Decoded is set
func WithBytesFormat(f BytesFormat) FormatOption  // BytesHex (default), BytesBase64, BytesLiteral
func WithMapOrder(order MapOrder) FormatOption    // MapOrderSorted (default) or MapOrderInsertion
func WithColor(scheme ColorScheme) FormatOption   // syntax highlighting via a ColorScheme
func WithRedactKeys(cfg RedactConfig) FormatOption
func WithRedactTypes(cfg RedactTypesConfig) FormatOption
func WithUnquotedStrings(b bool) FormatOption     // strings and decoded text bare and unescaped, for cell writers
```

:::examples format-options

### Scalars

`FormatScalar` is the one scalar renderer behind `Format`, the `tabular` and `diff` packages and `gq`:

```go
func FormatScalar(v Value, opts ...FormatOption) (string, bool)
```

It renders a bool, number, string, `[]byte`, nil or opaque value, or an interface holding one, exactly as `Format` does, and returns `false` for composites. Floats keep a `.0` suffix when integer-valued, so they read differently from ints; `NaN`, `+Inf` and `-Inf` render as such. `WithUnquotedStrings(true)` writes strings and opaque decoded text bare, exactly as stored, for writers such as CSV that quote and escape cells themselves; that text can hold any byte, so never send it to a terminal unescaped.

### Byte rendering

`BytesFormat` selects hex (default), standard padded base64, or Go-literal style (`[]byte{0xde, ...}`). When set explicitly via `WithBytesFormat`, the printable-UTF-8 shortcut (rendering byte slices as quoted strings) is suppressed. `WithMaxBytes` truncates the slice before encoding and appends `…` when truncation occurs.

The same machinery is exported standalone:

```go
func FormatBytes(b []byte, format BytesFormat, maxBytes int) string
func ParseBytesFormat(s string) (BytesFormat, bool)
```

`ParseBytesFormat` accepts `"hex"`, `"base64"`, or `"literal"` (case-insensitive); an empty string maps to `BytesHex`, and any unrecognised value returns `(BytesHex, false)`.

### Color

`ColorScheme` assigns a `Style` (a prefix/suffix pair) to each token role — field names, type headers, strings, numbers, and so on. `ANSIColorScheme` is a pre-built scheme for terminal output; `NoColorScheme` (the zero value) is the identity and produces byte-identical plain output. `WithMapOrder(MapOrderInsertion)` skips key sorting and renders map entries in wire order.

### Redaction

Redaction replaces values at render time — the AST is never modified:

```go
type RedactConfig struct {
    Keys       []string // exact field/key names that trigger redaction
    Char       rune     // fill character; defaults to '*'
    TextLength int      // fill chars to emit; 0 = adaptive (see below)
}
```

`WithRedactKeys` matches exactly (case-sensitive; no globs or regex): struct fields by name, map entries with string keys by the key's raw value (`"password"`, not the quoted rendering), and bool or numeric keys by their rendering (`"42"`). Interface wrappers around a key are looked through; other keys never match.

`WithRedactTypes` takes a `RedactTypesConfig` with a `Types` list checked against the type names of `StructValue`, `MapValue`, `SliceValue`, `ArrayValue`, `InterfaceValue` and `OpaqueValue` nodes, so a named map, slice or array type (`type Keys map[string]string`) is redacted whole. gob names one type two ways: a directly encoded value carries its bare name (`Time`), and a value stored in an interface carries the package-qualified name it was registered under (`time.Time`). A configured name matches either. A bare name such as `Time` also matches qualified names with that bare form, and a qualified one such as `time.Time` also matches a value whose only name is the bare `Time`, so either spelling redacts every `time.Time`. A qualified name never matches a differently qualified interface value (`mytime.Time`), but since a direct value carries no package, it does match a direct value of any type with the same bare name. An opaque value's `DecodedBy`, the decoder that recognized it, is matched like an interface's qualified name, so `time.Time` and `Time` also redact a time gob left unnamed (a `*time.Time` field, say) that gobspect recognized by its content, guess or not. gob sends map keys and values, array elements and the elements of slices of pointers unnamed when their type is first reached that way, and then everywhere; such a value is matched by the bare name its container's reflect name gives it, so `Secret` redacts the values of a `map[string]main.Secret` and the elements of a `[]*main.Secret`. Only an anonymous container's name names its parts: the elements of a named container that gob sends unnamed, such as the values of a `type Vault map[string]Secret`, carry no name at all, so redact the container's own type (`Vault`) or use `WithRedactKeys` for them. Leading `*`s are ignored. The two options may be combined.

When `TextLength` is 0, single-line values are replaced by fill characters matching their rendered rune length, while multi-line values (such as nested structs) are replaced by exactly three fill characters (`***`). This applies to both options. Set `TextLength > 0` to always emit that exact count.

:::examples redact-output

## JSON output

`ToJSON` serializes a `Value` as a discriminated-union JSON object; every node carries a `"kind"` field:

```go
func ToJSON(v Value, opts ...JSONOption) ([]byte, error)
func ToJSONIndent(v Value, prefix, indent string, opts ...JSONOption) ([]byte, error)
func ToJSONTo(w io.Writer, v Value, opts ...JSONOption) error

func WithJSONIndent(prefix, indent string) JSONOption
func WithNonFiniteAsNull(b bool) JSONOption
func WithLargeIntsAsStrings(b bool) JSONOption
```

`ToJSONTo` writes the same document to an `io.Writer` in chunks of about 32 KiB as it is produced, instead of building it in memory first, so it holds no more than a chunk and the text of one member at a time, however large or deep the value; it returns the first write error. `ToJSONIndent(v, prefix, indent)` is `ToJSON` with `WithJSONIndent(prefix, indent)`, which indents as `encoding/json.MarshalIndent` does. All three stream the output as they walk the tree, without recursion, so a value as deep as the decoder accepts serializes fine; `encoding/json`'s own 10000-level nesting limit does not apply, though a consumer may have one. Keys within each object are in sorted order, and strings are escaped as `encoding/json` escapes them, `<`, `>` and `&` included.

:::examples to-json

Field mapping per kind:

| Kind | Extra JSON fields |
|------|-------------------|
| `struct` | `typeName`, `typeId`, `fields: [{name, value}]` |
| `map` | `typeName`, `typeId`, `keyType`, `keyTypeId`, `elemType`, `elemTypeId`, `entries: [{key, value}]` |
| `slice` | `typeName`, `typeId`, `elemType`, `elemTypeId`, `elems: [value]` |
| `array` | `typeName`, `typeId`, `elemType`, `elemTypeId`, `len`, `elems: [value]` |
| `int` | `v` (number; see large-integer note) |
| `uint` | `v` (number; see large-integer note) |
| `float` | `v` (number; see non-finite note) |
| `complex` | `real`, `imag` (numbers; see non-finite note) |
| `bool` | `v` (bool) |
| `string` | `v` (string), or `v` (base64) + `encoding: "base64"` for invalid UTF-8 |
| `bytes` | `v` (base64 string), `encoding: "base64"` |
| `nil` | _(no extra fields)_ |
| `interface` | `typeName`, `value` |
| `opaque` | `typeName`, `typeId`, `encoding`, `raw` (base64), `decoded`; `decodedBy`, `guessed` and `decodeErr` only when set; `decodedType` when `decoded` is a number |

`keyTypeId` and `elemTypeId` are the `KeyTypeID` and `ElemTypeID` fields of the node: the stream-scoped type IDs behind the `keyType` and `elemType` labels. `decoded` is the opaque value's `Decoded`: a string, number or boolean, or `null` when nothing decoded it. A number carries `decodedType`, the name of its Go type (`int64`, `uint8`, `float32`, ...), as a value's `kind` says what its `v` is: a number may be written as a string or as `null` (see the notes below), and the marker tells `NaN` from the string `"NaN"`. A `decoded` without `decodedType` is never a number.

A few edge cases keep the output lossless and valid:

- **Non-finite floats.** JSON has no number representation for `NaN` or infinities, so by default they are emitted as the strings `"NaN"`, `"+Inf"`, and `"-Inf"`: in `float` values, in the real and imaginary parts of `complex` values, and in a float `decoded`, which its `decodedType` marks as a float. Pass `WithNonFiniteAsNull(true)` to emit JSON `null` instead, for consumers that expect numbers to never be strings.
- **Large integers.** Every integer is a JSON number by default, exact for Go, jq and any consumer with 64-bit integers. JavaScript's `JSON.parse` rounds integers beyond ±(2^53−1). Pass `WithLargeIntsAsStrings(true)` to emit those as decimal strings, such as `"18446744073709551615"`, in an `int` or `uint` value's `v` and in an integer `decoded`, which its `decodedType` marks as an integer; smaller integers stay numbers.
- **Non-UTF-8 strings.** Gob strings are arbitrary byte sequences, and JSON strings must be UTF-8. Such strings are emitted as base64 with an `"encoding": "base64"` marker, the same treatment `bytes` gets.
- **Non-UTF-8 names and text.** The same holds for names from the stream and for opaque text: a `typeName`, field `name`, `keyType`, `elemType`, `decodedBy`, `decodeErr` or `encoding` that is not valid UTF-8 is written as base64, followed by a marker key named after it with the value `"base64"`: `typeNameEncoding`, `nameEncoding`, `keyTypeEncoding`, `elemTypeEncoding`, `decodedByEncoding`, `decodeErrEncoding` or `encodingEncoding`. A string `decoded` that is not valid UTF-8 gets the marker `"decodedEncoding": "base64"`. Valid text never gets an encoding marker, so one always means base64. The JSON of type information follows the same rule: the `name` of a `TypeInfo`, `FieldInfo` or `TypeRef` (so `json.Marshal(stream.Types())`); a declaration's `name`, `target` or `annotation` and a field's `name`, `type` or `annotation` in `Schema.JSON`; and a `byType` entry's `name` in `Stats.JSON`. `Stats`' `fieldPresence` is keyed by field name, and a key cannot carry a marker, so a field name that is not valid UTF-8 is counted instead in a sibling object, `fieldPresenceBase64`, keyed by the name's standard base64; it appears only when there is such a name.
- **Go nil values.** A Go nil `Value`, which only a hand-built tree can hold (as the root, an interface's `Value`, a field's `Value`, an element or a map key or value), is written as a `nil` node, as `Unwrap` treats it.

## Schema extraction

`Stream.Schema` drains the stream and returns every type definition as a formatted `Schema`:

```go
func (s *Stream) Schema() (*Schema, error)
```

Every value is still decoded and checked, because an interface value can carry type definitions in the middle of its bytes, but no part of it is kept and no opaque decoder runs: memory grows neither with the number of values nor with their size, beyond the message being read, so a single `[]int` of 60 million zeros costs its 60 MB message rather than gigabytes of decoded elements. `Schema` stops at the same error, registers the same types and skips the same values as `Collect` would, and returns a partial schema alongside any error. Like `Collect`, `Schema` may follow a partial `Values` loop or `Stats`, and still covers every type definition since the start of the stream.

:::examples schema-extract

A `Schema` holds `TypeDecl` entries (the declared name, the stream type ID behind it, kind, struct `FieldDecl` lists, target expressions for slices/maps/arrays, and annotations for opaque types) and renders several ways:

```go
func (s *Schema) String() string
func (s *Schema) Format(opts ...SchemaFormatOption) string
func (s *Schema) FormatTo(w io.Writer, opts ...SchemaFormatOption) error
func (s *Schema) JSON() ([]byte, error)
func (s *Schema) JSONIndent(prefix, indent string) ([]byte, error)
func (s *Schema) TypeByName(name string) (*TypeDecl, bool)
```

`String` produces a Go-style type declaration block. `SchemaWithColor` and `SchemaWithIndent` are the rendering options; `JSON` emits a machine-readable array of declarations for code generators and compatibility checkers; a name, type, target or annotation that is not valid UTF-8 is written as base64 with a marker key named after it, such as `"nameEncoding": "base64"`, as in [JSON output](#json-output). Names are escaped as `Format` escapes them when rendered, but stored raw in the `Schema`. `TypeByName` and `query.SchemaAt` look a type up by the name it is declared under, which is the stream's spelling of its gob name unless the schema had to give it another (below). A declaration's `ID` (`"id"` in the JSON) is the stream type ID behind it, the `GobTypeID` of its values, so a consumer holding a value can find the declaration it belongs to.

If you already hold a `[]TypeInfo` (from `Stream.Types`), `FormatSchema` converts it directly:

```go
func FormatSchema(types []TypeInfo) *Schema
```

Every named type is declared under its gob name, including a generic instantiation, whose gob name lists its type arguments (`Box[interface {}]`). Different types can share a gob name, such as two `Item` types from different packages: the one with the lowest type ID keeps the name, each other is declared as `Item_71`, after its type ID, or as `typeN` when that name is another type's gob name, and every reference uses the declared name. Anonymous composites, which gob names the way `reflect` prints them (`[]main.Item`, `map[string]*main.Node`), and anonymous struct literals are not declared; they are written inline, built from the type graph, so they refer to other types by their declared names (`[]Item`, `map[string]Node`). gob sends some struct and opaque types with no name at all: map key and element types, array element types, and the element types of slices of pointers, whenever the type is first reached that way. Each one gets a synthetic declaration, named after the type as it appears in its parent's reflect name (`zzKey` from `map[main.zzKey]string`) when that name is free, and `typeN`, after its type ID, otherwise. An anonymous composite that refers to itself, or whose inline form would be very long, is declared as `typeN` too. Each expression is computed once, so building a schema takes time proportional to the type table, whatever cycles a crafted stream defines.

## Canonical keys

```go
func CanonicalKey(v Value) string
```

`CanonicalKey` returns a binary string that identifies a value up to structural identity, for hashing and matching values rather than for display. Sorting by it gives a deterministic order, but one that means nothing else; order values with a `Comparer`. It is injective: two values share a key if and only if they are structurally identical. That means the same node kinds; the same names, byte for byte (type, field and interface names, opaque `TypeName` and `Encoding`, and the `TypeName`, `KeyType` and `ElemType` labels of composites); the same scalar payloads, with floats compared by bit pattern (a `NaN` equals a `NaN` with the same payload, and `-0` differs from `0`) and strings, bytes and raw blobs compared untruncated; struct fields and elements in the same order; and, for maps, the same entries in any order.

Nothing else participates. `GobTypeID`, `KeyTypeID` and `ElemTypeID` are scoped to one stream. An opaque's `Decoded`, `DecodedBy`, `Guessed` and `DecodeErr` record what a decoder made of `Raw` and depend on the decoders an `Inspector` was given, so two blobs with the same `TypeName`, `Encoding` and `Raw` share a key whatever decoded them. A Go nil `Value`, and an `InterfaceValue` holding one, count as `NilValue`, as in `Unwrap`.

Structural identity is finer than the zero `Comparer`'s equality in two ways and coarser in one: `NaN`s with different payloads and struct fields in different orders get different keys, but opaques that differ only in `DecodedBy` share one. Use `Comparer.Key` for a key that agrees with `Equal`. Computing a key takes time close to linear in the size of the value, however deeply it nests.

## Stream statistics

`Stream.Stats` drains the stream and returns a population-level summary:

```go
func (s *Stream) Stats() (*Stats, error)
```

`Stats` reports total message and body-byte counts, the split between type-definition and value messages, opaque decoder coverage (`DecodedOpaques` / `UndecodedOpaques`, and `GuessedOpaques`, the decoded ones a built-in identified by content alone), and the count of values skipped under `WithSkipCorruptValues`. Its `ByType` slice of `TypeStats` breaks values down by top-level wire type — value count, total body bytes, and per-field presence rates (`FieldPresence`), which reveal how often gob omitted each zero-valued struct field. For top-level interface values, presence counts the fields of the struct inside, through every interface layer.

The counts cover every message, including the continuation messages an interface value pulls in: each one counts once, as a type-definition message or as one of its value's messages, so `TotalMessages` equals `TypeDefMessages + ValueMessages` unless values were skipped. Top-level scalars are grouped by their builtin wire type (`int`, `string`, ...) with `Kind` `TypeBuiltin`. `ByType` is sorted by value count, then name, then type ID, so the order is deterministic.

A `Stats` always describes a completely drained stream; on error, `Stats` returns `(nil, err)` rather than a partial pass. Like `Schema`, it decodes and checks every value without keeping it, apart from the field names of the struct at the top of each value, so memory grows neither with the number of values nor with their size, beyond the message being read; unlike `Schema`, it runs the opaque decoders, for its opaque counts. Render with `Stats.Format(w)` for a human-readable table, which escapes type and field names as `Format` does, or `Stats.JSON()` / `Stats.JSONIndent` for aggregation across many files. The JSON uses lowercase keys like the rest of the library's JSON (`totalMessages`, `byType`, `typeId`, `valueCount`, `fieldPresence`, ...), and kinds are strings. A type name that is not valid UTF-8 is written as base64 with a `"nameEncoding": "base64"` marker, and a field name that is not goes in `fieldPresenceBase64`, keyed by its base64, instead of `fieldPresence`; `json.Unmarshal` reads both back.

## Comparing values

```go
type Comparer struct {
    IgnoreInterfaceTypeName bool // drop every InterfaceValue layer, at any depth
    Fold                    bool // compare strings under Unicode simple case folding
}

func (c Comparer) Equal(a, b Value) bool
func (c Comparer) Compare(a, b Value) int
func (c Comparer) Key(v Value) string

func Equal(a, b Value) bool        // Comparer{}.Equal
func CompareValues(a, b Value) int // Comparer{}.Compare
```

`Comparer` is the one place comparison is configured; the `diff` and `sortval` packages take one too. For every setting, `Compare` is a total order (returning -1, 0 or +1), `Equal(a, b)` holds exactly when `Compare(a, b)` is 0, and `Key(a) == Key(b)` exactly when `Equal(a, b)`. Nothing is compared by its rendered text, so nothing is truncated.

Because struct fields and map entries match in any order, a struct whose fields are out of name order, and every map, is put into a canonical order before it is compared or keyed. Each call to `Equal`, `Compare` or `Key` does that once for every struct and map it reaches, and a comparison made while sorting one of them stops at the first difference, so a call takes time close to linear in the size of its arguments however deeply they nest. Separate calls share nothing, so sorting many values with `Compare` puts a large map in order once for every comparison it takes part in.

Equality is structural:

- **Interfaces.** Every `InterfaceValue` layer counts: both values must sit in the same chain of interface type names around equal concrete values, so a value wrapped on one side only differs from the bare value. For a named scalar the name is the only place the distinction between, say, `Miles(5)` and `Kilos(5)` survives. Set `IgnoreInterfaceTypeName` when comparing streams from different builds of the same program, where a module path change would otherwise make every interface-typed field read as modified; it removes every layer, at every depth.
- **Numbers.** Kinds must match: `IntValue{5}`, `UintValue{5}` and `FloatValue{5}` are three different values. Every `NaN` equals every other `NaN`, whatever its payload, so a stream equals a copy of itself; `-0` differs from `0`, since gob keeps the sign and output shows it.
- **Strings** compare byte for byte or, under `Fold`, under Unicode simple case folding, the folding `strings.EqualFold` uses (`"ß"` does not equal `"SS"`). `Fold` reaches every string at any depth, map keys included, but never type or field names.
- **Opaques** compare `TypeName`, `Encoding`, `Raw` and `DecodedBy`; `Decoded`, `Guessed` and `DecodeErr` follow from those and do not participate.
- **Structs** match `TypeName` and match their fields by name in any order, as gob itself does. **Maps** match `TypeName`, `KeyType` and `ElemType` and their entries in any order. **Slices** match `TypeName`, `ElemType` and their elements in order; **arrays** also match `Len`. `GobTypeID` never participates, and a Go nil `Value` counts as `NilValue`.

`Compare` orders the concrete values first and the interface type-name chains only after that, so values in an `any` field sort by value whatever their concrete type. Across kinds the order is

```text
nil < bool < number < complex < string < []byte < opaque < struct < map < slice < array
```

Ints, uints and floats share one kind and compare by exact numeric value, without converting through `float64` (`Int(2^53+1)` sorts after `Float(2^53)`); `NaN` sorts first, and numbers of equal value order int, uint, float, with `-0` just before `0`. Complex values order by real, then imaginary part. Opaques order by `DecodedBy`, then by the value they encode where `CompareOpaque` can order them, so `big.Int` 9 sorts before 10 and a time 5 s before 5.5 s; other blobs order by their bytes. Structs order by type name, then field by field in name order; maps by their labels, then entry by entry in key order; slices and arrays element by element. Fields with the same name, which only a crafted stream or a hand-built value has, take their turn in value order, and so do map entries whose keys are equal, such as two `NaN` keys.

`Key` is a comparer-aware counterpart to `CanonicalKey`: a string that identifies a value's equivalence class under the comparer, for hashing and matching. Equal and the diff package use it to match map keys in linear time. It differs from `CanonicalKey` exactly where the comparer's equality differs from structural identity: every `NaN` gets one key, struct fields match in any order, an opaque's `DecodedBy` counts, and the comparer's settings apply.

## Companion subpackages

Six subpackages build on the core AST.

**`github.com/codepuke/gobspect/query`** — path-based navigation of `Value` trees without type switches: `query.Get(root, "Orders.0.Customer.Name")`, wildcards (`Orders.*.Name`), negative indexes, recursive descent (`..Price`), and filters (`..[Status=active]`). The string-taking convenience functions (`Get`, `All`, `AllSeq`, `Keys`, `MustGet`, `MustAll`) panic on syntactically invalid path expressions, following the `regexp.MustCompile` convention, and `MustGet`/`MustAll` also panic when nothing matches; `Parse` plus the path-typed variants (`GetPath`, `AllPath`, ...) give error-based handling.

:::examples query-get

**`github.com/codepuke/gobspect/diff`** — structural diffing of two `Value` trees or two streams. Produces a `Delta` AST mirroring the input structure, with text, color, and JSON rendering, plus `HasChanges` for quick regression checks. `diff.WithComparer` sets the `gobspect.Comparer` that decides equality, and a delta is empty exactly when that comparer calls the values equal: an interface's concrete type changing is a change unless the comparer ignores interface type names. Struct fields match by name and map entries by key, with map deltas in key order; slices, arrays and streams align by position. Gob omits zero-valued struct fields, so a field changed to its zero value shows as removed. `DiffSeq` diffs two `iter.Seq2[Value, error]` sequences, such as two streams' `Values()`, one position at a time without collecting either, and `WriteStream` and `WriteStreamJSON` render its deltas as they arrive. Values in the JSON form are embedded exactly as `ToJSON` renders them.

**`github.com/codepuke/gobspect/sortval`** — sorting utilities for sequences of `Value` nodes. A `SortSpec` holds keys, each a `query.Path` resolved against every value (so nested fields, map keys and scalar values themselves can be keys) with its own direction, and the `gobspect.Comparer` that orders them. `ParseSortSpec` parses gq's `-sort` syntax with a `ParseOptions` struct, and `SortMatches` resolves each value's keys once before sorting.

**`github.com/codepuke/gobspect/tabular`** — writes `Value` nodes as CSV or TSV rows, with column order derived from the stream's type definitions and modes for heterogeneous row shapes. `WithFormat(tabular.TSV)` writes real TSV, with no quoting and tab, newline, CR and backslash escaped as `\t`, `\n`, `\r` and `\\`; `WithFormulaGuard` neutralizes cells a spreadsheet would run as formulas.

**`github.com/codepuke/gobspect/decompress`** — transparent decompression by sniffing leading magic bytes: gzip, zstd, xz, bzip2, and zip. Anything else passes through unchanged, so wrapping an uncompressed stream is harmless. A zip archive that must be buffered in memory, because it arrives on a pipe rather than in a seekable file, is capped at `DefaultMaxZipSize` (1 GiB) unless `WithMaxZipSize` says otherwise. An xz block that declares a dictionary larger than 64 MiB, the dictionary of `xz -9`, is refused before anything is allocated; decompress such a file with `xz -d` first.

**`github.com/codepuke/gobspect/gq`** — the query-run engine behind the `gq` command as a library: pipeline (query matching, indexing, sorting, offset/limit), rendering (pretty, json, jsonl), and numeric aggregation (count, sum, min, max, avg). Built for embedding gq's exact semantics in other frontends.

## Further reference

This page is a curated tour, not an exhaustive listing. For every exported symbol with full godoc — including the ones elided here — see [pkg.go.dev/github.com/codepuke/gobspect](https://pkg.go.dev/github.com/codepuke/gobspect).
