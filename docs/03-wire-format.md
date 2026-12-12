---
title: Gob Wire Format Reference
---

# Gob Wire Format Reference

This page is a reference for the [`encoding/gob`](https://pkg.go.dev/encoding/gob) wire format — the byte-level encoding that gobspect reads. You do not need any of this to use the library, but it helps when interpreting gobspect's output: the type IDs, sparse struct fields, opaque blobs, and message framing described here all surface directly in the decoded value tree and in error messages. The authoritative specification is the [gob package documentation](https://pkg.go.dev/encoding/gob).

## Integer Encoding

All framing and structural values use gob's variable-length integer encoding.

**Unsigned integers:** If the value is < 128, it is sent as a single byte. Otherwise it is sent as a big-endian byte stream preceded by one byte holding the negated byte count. Examples:

- `0` → `0x00`
- `127` → `0x7F`
- `128` → `0xFF 0x80` (byte count = 1, negated = 0xFF)
- `256` → `0xFE 0x01 0x00` (byte count = 2, negated = 0xFE)

**Signed integers:** Encoded as unsigned integers after zig-zag transformation. Non-negative values are sent as `2*x`, negative values as `~(2*x)` (bitwise complement). This ensures small-magnitude values use few bytes regardless of sign.

Note that this scheme is *not* the same as the varints in Go's `encoding/binary` package.

## Predefined Type IDs

These are hardcoded and never appear as type definitions in the stream:

| ID | Type |
|---|---|
| 1 | bool |
| 2 | int (all signed integer sizes) |
| 3 | uint (all unsigned integer sizes) |
| 4 | float (float32 and float64) |
| 5 | []byte |
| 6 | string |
| 7 | complex (complex64 and complex128) |
| 8 | interface{} |

`[]byte` is a special case: it is a builtin type with its own ID, not a slice of uint8 with a sliceType definition.

## Bootstrap Type IDs

Used to decode the type definition system itself. A decoder must understand these without ever seeing definitions for them:

| ID | Type |
|---|---|
| 16 | wireType |
| 17 | arrayType |
| 18 | CommonType |
| 19 | sliceType |
| 20 | structType |
| 21 | fieldType |
| 22 | []fieldType |
| 23 | mapType |

## Stream Grammar

A gob stream is a sequence of length-prefixed messages. Each message carries either a type definition (negative type ID) or a value (positive type ID):

```text
GobStream        = DelimitedMessage*
DelimitedMessage = uint(length) Message
Message          = TypeSequence TypedValue
TypeSequence     = (TypeDefinition DelimitedTypeDefinition*)?
DelimitedTypeDefinition = uint(length) TypeDefinition
TypeDefinition   = int(-typeId) encodingOfWireType
TypedValue       = int(typeId) Value
```

Key points:

- **Negative type IDs signal type definitions. Positive type IDs signal values.**
- **Type IDs are session-scoped.** They are assigned by the encoder in the order types are first sent, so the same Go type can have different IDs in different streams. A decoder builds a fresh type registry per stream.
- **User-defined type IDs start at 64.** IDs below 64 are reserved for the builtin and bootstrap types. gobspect rejects a stream that tries to define a reserved ID, or that defines the same ID twice — errors of the form `type definition for reserved ID …` or `duplicate definition for type ID …` indicate a corrupt (or hostile) stream. Type IDs are `int32`s, as in the standard library, so an ID outside that range is rejected too (`type ID … out of range`).
- **A type-definition message holds one definition and nothing else.** The grammar would let a message carry several delimited definitions before its value, but the standard library decoder rejects any bytes after a top-level definition (`extra data in buffer`), and so does gobspect. Only inside an interface value may a definition be followed by more data (see Interface Encoding).

Each call to `Encoder.Encode` on the producing side emits the type definitions the value needs (only those not already sent) followed by a value message. A stream of many encoded values is therefore front-loaded with type definitions and then settles into compact value messages (interface values are the one case where a single `Encode` spans several messages — see the Interface Encoding section):

:::examples stream-multiple-values

There is no end-of-stream marker in the grammar — a stream simply stops when the underlying reader is exhausted, and a consumer decodes until it sees `io.EOF`:

:::examples end-of-stream

## Value Encoding

```text
Value           = SingletonValue | StructValue
SingletonValue  = uint(0) FieldValue
FieldValue      = builtinValue | ArrayValue | MapValue | SliceValue
                  | StructValue | InterfaceValue

StructValue     = (uint(fieldDelta) FieldValue)*
```

**Struct fields are encoded sparsely.** The encoder tracks the index of the last field it sent, starting at −1 before any field. Each transmitted field is preceded by a uint delta — the gap from that previous index — so the first field of a struct (index 0) carries delta 1, and consecutive fields each carry delta 1. Zero-valued fields are omitted entirely, which shows up as a larger delta. A delta of 0 terminates the struct.

The omission of zero-valued fields is observable from outside: a struct with a zero field encodes to fewer bytes than the same struct fully populated, and the decoder restores the missing field on the way back in:

:::examples zero-fields-omitted

**Non-struct top-level values** (ints, strings, slices, maps, …) are encoded as a singleton: a single `uint(0)` marker — the "delta" addressing field 0 of an implicit one-field struct — followed immediately by the value. There is no trailing terminator after a singleton value.

**Slices, arrays, and maps** are encoded as a uint element count followed by the elements back to back (key then value, alternating, for maps). Elements carry no field deltas — just their raw value encodings:

:::examples encode-slice

:::examples encode-map

Structs, by contrast, need a type definition on the wire before their first value:

:::examples encode-struct

Decoding walks the same deltas in reverse, filling in each transmitted field:

:::examples decode-struct

A struct field can itself be a struct — the field value is a complete nested struct encoding, deltas, terminator and all:

:::examples nested-struct

### An annotated example

Encoding the int `7` produces four bytes:

```text
03 04 00 0e
```

| Bytes | Meaning |
|---|---|
| `03` | message length: 3 body bytes follow |
| `04` | signed type ID 2 (int) — zig-zag encoded as 2×2 = 4 |
| `00` | singleton marker `uint(0)` |
| `0e` | the value 7 — zig-zag encoded as 2×7 = 14 |

No type definition message is needed because `int` is a predefined type. Every scalar kind follows the same shape — a predefined type ID, the singleton marker, and a compact payload:

:::examples encode-scalars

## Type Definitions (wireType)

A type definition message carries a `wireType` — a struct with seven optional fields, exactly one of which is set. The set field determines the kind. gobspect rejects a definition that sets none or several, since the schema and the value decoder could otherwise disagree about the type's kind:

```go
wireType struct {
    ArrayT           *arrayType       // field 1
    SliceT           *sliceType       // field 2
    StructT          *structType      // field 3
    MapT             *mapType         // field 4
    GobEncoderT      *gobEncoderType  // field 5
    BinaryMarshalerT *gobEncoderType  // field 6
    TextMarshalerT   *gobEncoderType  // field 7
}
```

The per-kind descriptors:

```go
CommonType struct { Name string; Id typeId }

arrayType  struct { CommonType; Elem typeId; Len int }
sliceType  struct { CommonType; Elem typeId }
mapType    struct { CommonType; Key typeId; Elem typeId }
structType struct { CommonType; Field []fieldType }
fieldType  struct { Name string; Id typeId }

gobEncoderType struct { CommonType }
```

**Embedded structs are not flattened on the wire.** Although `CommonType` is written as an embedded field in the Go source above, gob encodes it as a *nested struct at field 1* of each containing type — its `Name` and `Id` are fields of that inner struct, not inlined fields of the outer one. Every descriptor therefore begins with field delta 1 introducing a complete, terminated `CommonType` struct, after which the remaining fields (`Elem`, `Key`, `Len`, `Field`) follow at deltas 2 and up.

## Interface Encoding

Interface-typed values embed the concrete type's name, the definitions of any types the receiver has not seen yet, and the concrete value:

```text
InterfaceValue       = NilInterfaceValue | NonNilInterfaceValue
NilInterfaceValue    = uint(0)
NonNilInterfaceValue = ConcreteTypeName TypeSequence InterfaceContents
ConcreteTypeName     = uint(nameLength) name
TypeSequence         = (TypeDefinition DelimitedTypeDefinition*)?
InterfaceContents    = int(concreteTypeId) DelimitedValue
DelimitedValue       = uint(valueLength) Value
```

The concrete type name is a registered string (e.g. `"time.Time"`), capped at 1024 bytes. A zero name length signals a nil interface.

Interface values are more intricate than the grammar suggests, because of how the encoder sends a type definition: it appends the definition to the buffer it is filling and then *flushes* that buffer as one length-delimited unit, wherever the encoder happens to be.

- **At the top level, a flush ends the current message.** The value message stops right after the concrete type name and the first definition; any further definitions follow as ordinary type-definition messages, and the concrete type ID and value arrive in a *continuation message* whose body carries on with the interrupted value. A single decoded value containing interfaces can therefore consume several wire messages.
- **Inside another interface's value, a flush writes a delimited chunk into that value.** So after a definition, when bytes remain in the message, a uint length prefix for the next chunk follows. It carries no information; the decoder reads past it.
- **The value length is advisory.** When the concrete value holds a nested interface whose type is new, the definition splits the value into several chunks and `valueLength` covers only the first. gobspect, like the standard library, decodes the value in place, using the length only as a sanity check: it must be non-zero and fit in the message.

:::examples interface-values

## Opaque Encoder Blobs

When a wireType has `GobEncoderT`, `BinaryMarshalerT`, or `TextMarshalerT` set, the value is a raw byte blob: a uint byte length followed by exactly that many bytes. No structural information is provided — the format is defined entirely by the implementing type's marshal method.

How gobspect interprets the blob depends on the variant:

- **`TextMarshalerT`** blobs are UTF-8 text by contract. gobspect always decodes them as strings, with no registry lookup. Note that Go 1.26 removed `TextMarshaler` support from gob — streams written by older Go versions still contain `TextMarshalerT` types, but newer encoders write those types as plain structs.
- **`GobEncoderT` and `BinaryMarshalerT`** blobs are handed to the decoder for the type's name: the `gob.Register` name of the interface value the blob arrived in, if any, then the bare name in `CommonType.Name` (built-ins cover `time.Time`, `big.Int`, and more; see [Opaque type decoding](02-opaque-types.md#how-gobspect-picks-a-decoder)). Undecoded blobs keep their raw bytes.
- **Blobs with an empty type name** are common: gob leaves `CommonType.Name` empty for a value encoded through a pointer or as a map key or value or an array element, and, once a process has encoded a type in one of those shapes (a pointer field aside), for every later value of it. They are tried against the decoders given with `WithUnnamedDecoder`, in order, and then against the built-in formats, which gobspect recognizes by validating the content.

The opaque type you will meet most often is `time.Time`, which implements `GobEncoder` and travels as an opaque blob while round-tripping like any other value:

:::examples time-values

## Limits

gobspect enforces hard bounds while decoding, matching or tightening the standard library's, so a corrupt or hostile stream fails with an error instead of exhausting memory. Exceeding any of these surfaces as a decode error:

| Limit | Value |
|---|---|
| Message body length | 64 MiB (2²⁶ bytes) |
| Struct field count per type definition | 65,536 |
| Slice, array, or map element count | 2³⁰ |
| String, `[]byte`, or opaque blob length | 2³⁰ bytes |
| Type name or field name in a type definition | 65,536 bytes |
| Interface concrete type name | 1,024 bytes |
| Value nesting depth | 10,000 levels by default; see `WithMaxDepth` |

Wire-supplied lengths are also validated against the bytes actually remaining in the message before any allocation, so a fabricated length cannot force a large up-front allocation. Counts that can't be checked that way are not trusted for allocation either. A slice, array, or map pre-allocates at most 64 elements, drawn from a budget of one element per byte of the value's message that all nesting levels share, and then grows as elements actually arrive. A message body is read in 1 MiB chunks, so a length prefix promising 64 MiB costs at most 1 MiB until the bytes turn up. Independently of these per-item bounds, `WithReadLimit` caps the total bytes read from a stream.

The name limit is far above any name a real program writes. The longest come from anonymous struct types, which gob names by their reflect form with the struct tags included: an ordinary struct field of a tagged anonymous struct type sends a name of over a kilobyte, which is why the limit is not the interface name's 1,024 bytes.

These limits bound decoding, not rendering. Rendered output can exceed the input by up to one name's length per value, since every value repeats its type's name; indentation already does the same, adding about twice the depth to every line, so a 40 KB stream nested 9,000 levels deep renders to about 5 GB of indented JSON. The renderers take time linear in their output and write it as they go, so a caller rendering untrusted input should render through a writer that stops at a size it can afford (`FormatTo`, `ToJSONTo`, `Schema.FormatTo`), rather than to a string.

## How This Maps to gobspect

The wire concepts above appear directly in gobspect's API:

- **Value messages → `Stream.Values`.** Each top-level value in the stream yields one decoded `Value` — usually one positive-ID message, plus any continuation messages its interface fields pulled in. The singleton wrapper and struct field deltas are consumed during decoding and do not appear in the tree.
- **Sparse fields → missing entries in `StructValue.Fields`.** A field the encoder omitted (because it was zero-valued) is simply absent; gobspect does not invent zero placeholders, because the wire carries no record of them.
- **Type IDs → `GobTypeID` and `Stream.TypeByID`.** Composite and opaque nodes (`StructValue`, `MapValue`, `SliceValue`, `ArrayValue`, `OpaqueValue`) record their stream-scoped type ID in `GobTypeID` (also exposed via the `Value.TypeID` method). Pass it to `Stream.TypeByID` to recover the full definition. Maps, slices, and arrays also record the type IDs of their keys and elements, in `KeyTypeID` and `ElemTypeID`.
- **Type definition messages → `TypeInfo`.** Every negative-ID message becomes a `TypeInfo` in `Stream.Types`, with `TypeRef` links between types; `Stream.Schema` renders them as Go-style declarations.
- **Encoder blobs → `OpaqueValue`.** The blob's bytes land in `Raw`, the wireType variant (`EncodingGob`, `EncodingBinary`, or `EncodingText`) in `Encoding`, the `CommonType.Name` in `TypeName`, and any decoder output in `Decoded`.
- **Message framing → `MessageInfo`.** `Stream.Messages` iterates the raw framing without decoding values: each `MessageInfo` carries the message's `Index`, byte `Offset`, `BodyLen`, signed `TypeID` (negative = type definition), and raw `Body` — useful for size profiling or indexing a stream.
