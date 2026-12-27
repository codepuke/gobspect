---
title: Opaque Type Decoding
---

When a Go type implements `GobEncoder`, `BinaryMarshaler`, or `TextMarshaler`, gob serializes it as an opaque byte blob, sometimes with a type name and sometimes without one. The wire format carries no schema for the blob's contents, so gobspect decodes these blobs with knowledge of the formats it ships with or that you give it, and shows you the raw bytes when it has none. This page explains how gob names these types, how gobspect picks a decoder, what each built-in decoder produces, and how to add your own.

## Why Some Values Arrive as Byte Blobs

Gob normally describes its own data: struct, slice, and map types are sent as wire type definitions, and any reader can walk the values. A type with a custom marshaler opts out of that. The encoder calls the type's `GobEncode`, `MarshalBinary`, or `MarshalText` method and writes whatever bytes come back. Only the type knows what those bytes mean.

:::examples gobencoder-type

A reader of such a stream sees three things: a wire kind (`GobEncoderT`, `BinaryMarshalerT`, or `TextMarshalerT`), a type name that is often empty, and the blob. gobspect keeps all three in an `OpaqueValue` node and tries to decode the blob.

## How Gob Names Opaque Types

The name gob sends for an opaque type (`CommonType.Name`, kept in `OpaqueValue.TypeName`) depends on how the program held the value when it encoded it. The table shows what a `time.Time` arrives as. The test suite in `testdata/gen` checks every row for every built-in type, using the real types.

| How the value was encoded | `OpaqueValue.TypeName` | Name of the enclosing `InterfaceValue` |
|---|---|---|
| Struct field of the value type, `struct{ T time.Time }` | `Time` | (none) |
| Top-level value, `enc.Encode(t)` | `Time` | (none) |
| Struct field of pointer type, `struct{ T *time.Time }` | empty | (none) |
| Top-level pointer, `enc.Encode(&t)` | empty | (none) |
| Value in an interface field, `struct{ X any }{t}` | `Time` | `time.Time` |
| Pointer in an interface field, `struct{ X any }{&t}` | empty | `*time.Time` |
| Slice element, `[]time.Time` | `Time` | (none) |
| Map key or value, `map[time.Time]bool`, `map[string]time.Time` | empty | (none) |
| Array element, `[3]time.Time` | empty | (none) |
| Element of a slice of pointers, `[]*time.Time` | empty | (none) |

So:

- **The wire name is the bare type name, or nothing.** gob never sends a package path for an opaque type: `uuid.UUID` arrives as `UUID`, `shopspring/decimal.Decimal` as `Decimal`, `netip.Addr` as `Addr`. Any package's type named `Addr` arrives the same way.
- **A pointer arrives unnamed, and so does a map key or value or an array element.** gob describes those types without a name; only a struct field, a top-level value, an interface's value and a slice element pass the type's name on. Types whose `GobEncode` has a pointer receiver (`big.Int`, `big.Rat`, `big.Float`) can only be encoded through a pointer at the top level or in an interface, so those shapes are always unnamed for them, and gob cannot encode them as map values or array elements at all. A struct field of the value type, such as `struct{ N big.Int }`, still arrives as `Int` when the struct is encoded through a pointer, as does a slice element.
- **Only an interface carries a reliable name.** An interface value carries the name its type was registered under with `gob.Register`: the package path and type name for a value (`time.Time`, `github.com/google/uuid.UUID`), and `*` plus the *short* package name for a pointer (`*big.Int`, `*uuid.UUID`, `*decimal.Decimal`).

> **Caveat: gob's name cache is process-wide.** gob describes each type once per process and caches the description. If the first value of a type a process encodes is a top-level pointer (`enc.Encode(&t)`), a pointer in an interface, a map key or value, an array element, or an element of a slice of pointers, the cached description has an empty name, and from then on every stream the process writes sends that type unnamed, even in value fields. A pointer *field* does not do this, nor does a slice of values. Two programs encoding the same struct can therefore produce different streams, and a stream's names depend on what its writer happened to encode first. Interface names are not affected.

## How gobspect Picks a Decoder

`TextMarshalerT` blobs need no decoder: `MarshalText` returns UTF-8 text by contract, so every such blob is decoded as `string(raw)`. (Go 1.26 and later no longer use `TextMarshaler` encoding in gob, and encode such types as plain structs instead. Older streams still contain them. Of the familiar stdlib types only `regexp.Regexp` took this path; `net/url.URL` and the `net/netip` types also implement `BinaryMarshaler`, which gob prefers.)

`GobEncoderT` and `BinaryMarshalerT` blobs are arbitrary bytes. For these, gobspect tries decoders in this order, and the first to succeed wins:

1. **Your decoders, by name:** the one registered with `WithDecoder` for the enclosing interface's name, then the one for the wire name.
2. **Your unnamed decoders,** in the order you gave them, when the wire name is empty.
3. **The built-in decoder for the interface name,** such as `time.Time`, `*big.Int`, or `github.com/gofrs/uuid.UUID`, whose format the UUID built-in shares. An interface name is reliable, so when it is a built-in type's name, that built-in is the only one tried: if it rejects the blob, `DecodeErr` says why, and no other built-in gets a turn.
4. **Otherwise, the built-in decoder for the wire name,** such as `Time` or `Decimal`. This step is skipped when the interface name is a qualified name for some other type that happens to share the bare name: a value registered as `myapp.Addr` arrives with the wire name `Addr`, but it is not a `netip.Addr`. A wire name is the only name such a blob has, so if the built-in rejects it, `DecodeErr` says why, and nothing is guessed.
5. **Otherwise, content sniffing,** when the wire name is empty: each built-in whose format can be recognized tries the blob, in this order: `time.Time`, `decimal.Decimal`, `big.Float`, `big.Int`, `big.Rat`, UUID. A decoder found this way is a guess, and is marked as one (`Guessed`). An interface name that is no built-in type's does not prevent a guess, so an unnamed blob is guessed alike in a pointer field and in an interface: a `*myapp.ID` whose type embeds a `uuid.UUID`, and so marshals as one, is shown as a guessed UUID either way.

A built-in is only tried for the encoding its type uses: a UUID decoder never sees a `GobEncoder` blob, and a `time.Time` decoder never sees a `BinaryMarshaler` blob. Every built-in validates strictly, accepting only bytes the real type's encoder can produce, so a blob it does not recognize falls through to the next candidate. A blob nothing recognizes keeps `Decoded == nil` and is shown as hex.

### What sniffing can and cannot tell apart

Content sniffing exists because pointers, map entries and array elements, which are common, arrive unnamed. The formats are close to disjoint:

- `time.Time`: exactly 15 bytes (version 1) or 16 (version 2), consistent zone fields, nanoseconds below 10⁹, and, for a guess, a year from 1 to 9999 and a zone offset under 24 hours.
- `decimal.Decimal`: a 4-byte exponent and a canonical `big.Int`; for a guess, the exponent's first byte must be `0x00` or `0xFF`.
- `big.Float`: version byte `1`, valid flags, and a normalized mantissa of whole 64-bit words, or 32-bit words as a 32-bit platform writes it, no longer than the precision needs.
- `big.Int` and `big.Rat`: canonical encodings only (no leading zero bytes, no negative zero, a `big.Rat` in lowest terms with a positive denominator).
- UUID: any 16 bytes that none of the above accepted.

A built-in is only tried for its type's encoding, so the UUID, a `BinaryMarshaler`, never competes with the numbers and times, which are `GobEncoder`s: an unnamed UUID is always recognized as a UUID. The ambiguities that remain, which `testdata/gen` measures with the real types:

- **Any 16-byte `BinaryMarshaler` blob is guessed to be a UUID,** since a UUID is any 16 bytes and no other `BinaryMarshaler` built-in is sniffed. An unnamed IPv6 `netip.Addr` without a zone, a ULID or a 16-byte hash shows as a guessed UUID.
- **About 1 in 360 positive `big.Rat` values whose blob is exactly 16 bytes** (numerator and denominator 11 bytes together) also reads as a version 2 `time.Time` with a plausible date and offset, and since `time.Time` is tried first, is guessed to be a time. No other rational can be: a negative one starts with `0x03`, and a time is 15 or 16 bytes starting with `0x01` or `0x02`.
- **A `time.Time` outside the years 1 to 9999** is not guessed to be a time, and if its zone offset has a seconds part, its blob is a canonical `big.Int`, which it is then guessed to be.

That is why a guess is marked as one.

`net/netip` types are never sniffed: their blobs are 4 to 18 bytes with no structure to check, so a guess would be wrong more often than right. An unnamed `netip.Addr` stays hex, unless it is an IPv6 address without a zone, which is guessed to be a UUID. Pass it through an interface, or register an unnamed decoder that knows where your stream keeps addresses.

## What gobspect Records

Each `OpaqueValue` records how it was decoded:

| Field | Type | Content |
|---|---|---|
| `TypeName` | `string` | The wire name (`CommonType.Name`). Often empty: see [How gob names opaque types](#how-gob-names-opaque-types). |
| `GobTypeID` | `int` | The stream-scoped type ID; resolve it with `Stream.TypeByID`. |
| `Encoding` | `OpaqueEncoding` | `EncodingGob`, `EncodingBinary`, or `EncodingText` (the strings `"gob"`, `"binary"` and `"text"`), for `GobEncoderT`, `BinaryMarshalerT`, and `TextMarshalerT`. |
| `Raw` | `[]byte` | The complete blob, always kept. |
| `Decoded` | `any` | The decoded form, or `nil` when no decoder succeeded. |
| `DecodedBy` | `string` | Which decoder produced `Decoded`: a built-in's name (`time.Time`, `math/big.Int`, `math/big.Rat`, `math/big.Float`, `github.com/google/uuid.UUID`, `github.com/shopspring/decimal.Decimal`, `net/netip.Addr`, `net/netip.Prefix`, `net/netip.AddrPort`), the name you passed to `WithDecoder`, `unnamed[i]` for the i-th (from 0) `WithUnnamedDecoder`, or `encoding.TextMarshaler`. Empty when `Decoded` is nil. |
| `Guessed` | `bool` | The decoder was chosen by content alone, not by a name. |
| `DecodeErr` | `string` | When no decoder succeeded, the error from the last decoder that a name selected or that you registered, prefixed with its `DecodedBy` name. Sniffing failures are not reported: a blob of a type nothing knows fails every sniffer. |

`ToJSON` adds `decodedBy`, `guessed`, and `decodeErr` keys to an opaque node only when they are set, and a `decodedType` key, naming the Go type, when `Decoded` is a number.

`Decoded` only ever holds a string, a bool, or a value of a predeclared integer or float type. It never holds a `time.Time`, `big.Int`, `uuid.UUID`, or other wrapper type, so reading the AST never requires importing the original types. Every built-in produces a string.

The enclosing interface name is not a field of `OpaqueValue`: it is the `TypeName` of the `InterfaceValue` that holds the opaque value.

## Built-in Decoders

Each built-in renders exactly what the real type's own `String` (or `Format`, or `Text`) method renders, within a rendering budget that keeps hostile input cheap. Beyond the budget, a value renders in an exact or clearly marked bounded form whose cost is linear in the blob's size. The budget is tied to the blob's size where the text or the time would otherwise not be: no blob decodes to text more than a couple of dozen times its own length, nor takes more than a few microseconds per byte, so a stream's decoded form stays within a constant multiple of the stream.

| Type | Wire name | Encoding | Rendered as | Sniffed |
|---|---|---|---|---|
| `time.Time` | `Time` | gob | `Format(time.RFC3339Nano)` | yes |
| `big.Int` | `Int` | gob | `String()`: `-1234` | yes |
| `big.Rat` | `Rat` | gob | `RatString()`: `355/113` | yes |
| `big.Float` | `Float` | gob | `Text('f', -1)`: `3.14` | yes |
| Decimal (shopspring) | `Decimal` | gob | `String()`: `123.45` | yes |
| UUID (google, gofrs, satori) | `UUID` | binary | `550e8400-…` | yes |
| `netip.Addr` | `Addr` | binary | `String()`: `fe80::1%eth0` | no |
| `netip.Prefix` | `Prefix` | binary | `String()`: `10.0.0.0/24` | no |
| `netip.AddrPort` | `AddrPort` | binary | `String()`: `[::1]:80` | no |

The types are `math/big`'s, `net/netip`'s, `github.com/shopspring/decimal.Decimal`, and the `UUID` types of `github.com/google/uuid`, `github.com/gofrs/uuid` and `github.com/satori/go.uuid`. A time renders like `2024-01-15T09:30:00.123456789-06:00`, and a UUID in the standard 8-4-4-4-12 form. Pass `WithoutBuiltins()` to `New` to turn all of them off.

### time.Time

`time.Time` implements `GobEncoder` with a value receiver (its `GobEncode` calls `MarshalBinary`). Two versions exist:

| Offset | Size | Content |
|---|---|---|
| 0 | 1 | Version: `1`, or `2` when the zone offset has a seconds part |
| 1 | 8 | Seconds since January 1, year 1, 00:00:00 UTC (not the Unix epoch), big-endian int64 |
| 9 | 4 | Nanoseconds, big-endian int32, 0 to 999,999,999 |
| 13 | 2 | Zone offset in minutes east of UTC, big-endian int16. `-1` means UTC, not a −1-minute offset. |
| 15 | 1 | Version 2 only: the seconds part of the offset, signed, with the same sign as the minutes, from −59 to 59 |

The encoder accepts any offset whose minutes fit an int16, so a `time.FixedZone` may be up to about 546 hours from UTC, and the decoder accepts the same. Only a guess insists on an offset under 24 hours.

The blob carries the offset but not the zone's name, so the decoder renders the instant in an unnamed fixed zone with that offset (or UTC), never in the machine's local zone. It does this through `time.Unix(...).In(zone).Format(layout)`, so the output matches what `Format` gives for the original value, including negative years, offsets with a seconds part (such as Local Mean Time, `-04:56:02`), and instants near the int64 limits. Layouts that print a zone abbreviation (`MST`) print the offset instead.

To render times with another layout, pass `WithTimeFormat` to `New`. It affects only the built-in decoder.

```go
ins := gobspect.New(gobspect.WithTimeFormat(time.RFC1123Z))
```

### math/big.Int and math/big.Rat

Both start with a byte holding `version << 1 | negative`, where the version is always 1: `0x02` for zero or positive, `0x03` for negative.

| Type | Layout |
|---|---|
| `big.Int` | The sign byte, then the absolute value in big-endian bytes (none for zero). |
| `big.Rat` | The sign byte (the sign of the numerator), a 4-byte big-endian numerator length, the numerator's absolute value, then the denominator's absolute value. A `big.Rat` whose denominator was never set encodes no denominator bytes, meaning 1. |

Only canonical encodings are accepted: no leading zero bytes, no negative zero, no zero denominator, and a `big.Rat` in lowest terms. The real types never produce anything else; the old decoder rendered such bytes as `-0` or `5/0`.

Within the budget (each magnitude up to 2¹⁵ bits, 4 KiB or about 9,860 digits) the value renders in decimal. Beyond it, the value renders as its first eight bytes in hex and its approximate digit count, such as `0x9f3a5c0d4e2b1a08…(~9866 digits)`, instead of spending seconds on a 16 MiB number. A big.Int of 16 MiB or more whose bytes also happen to parse as a canonical big.Rat is still decoded as a big.Int, because big.Int is tried first.

### math/big.Float

| Offset | Size | Content |
|---|---|---|
| 0 | 1 | Version (`1`) |
| 1 | 1 | Rounding mode (3 bits), accuracy (2 bits), form (2 bits: zero, finite, infinite), negative (1 bit) |
| 2 | 4 | Precision in bits, big-endian uint32 |
| 6 | 4 | Finite form only: binary exponent, big-endian int32 |
| 10 | rest | Finite form only: the mantissa, as whole 32- or 64-bit words (the writing platform's), most significant first, normalized |

The decoder validates every field the real type's `GobDecode` leaves unchecked: a rounding mode of 7 makes `GobDecode` itself panic later. The mantissa may not have more words than the precision needs.

A 32-bit platform (`GOARCH=386`, `arm`) writes the mantissa in 32-bit words: 1.5 at 24 bits of precision is `010a0000001800000001c0000000`. The real type's `GobDecode` on a 64-bit platform rejects a mantissa of an odd number of such words; gobspect accepts a mantissa whose length is a positive multiple of 4 bytes with its top bit set, at most 8 × ⌈prec/64⌉ bytes when the length is a multiple of 8 and at most 4 × ⌈prec/32⌉ bytes otherwise, which is exactly what either platform writes. It decodes and renders such a value as the same value written on a 64-bit platform, with its mantissa padded to whole 64-bit words, which leaves the value unchanged; the rendering budget below counts the padded length.

`Text('f', -1)` takes time that grows with the precision and the exponent, both of which come off the wire: a 49-byte stream took more than 8 seconds, some blobs ran for minutes, and even an 18-byte blob of 1024-bit precision took 130 µs. To find the shortest decimal, `Text` works with the value's neighbours at its precision, which have f = prec − exp fractional bits (exp being the binary exponent `MantExp` reports), and its time grows as f × max(prec, f). The decoder renders `Text('f', -1)` when:

- the binary exponent is within ±1100,
- the precision is at most 4096 bits, and
- f × max(prec, f) is at most 77,824 for each byte of the blob, its mantissa counted in whole 64-bit words.

Every value of up to 64 bits of precision within ±1100 qualifies, so every float64 does, and the most a blob can cost is a few microseconds per byte. Beyond that the decoder renders the exact hexadecimal form `Text('x', -1)`, such as `0x1.8p+2000` or `0x1p+00` for a 1 held at 2048 bits of precision, and beyond the 2¹⁵-bit mantissa budget a bounded hex form prefixed with `~`.

### shopspring/decimal.Decimal

`GobEncode` calls `MarshalBinary`: a 4-byte big-endian int32 exponent, then the coefficient encoded as a `big.Int`. The value is coefficient × 10^exponent. The zero `Decimal{}` encodes as four zero bytes with no coefficient.

The rendering matches `Decimal.String`: plain notation, with trailing zeros after the decimal point removed (`-123.4500` renders as `-123.45`). Plain notation spells out a zero for each unit of the exponent, so a six-byte blob holding 1 × 10¹⁰²⁴ would become 1,025 characters. An exponent beyond ±(8 × the blob's length + 64) therefore renders as coefficient `e` exponent instead, such as `1e1024`: ±112 for a one-byte coefficient, ±136 for a four-byte one, enough for money and measurements but not for every `NewFromFloat` result (`5e-324` stays `5e-324`). The exponent is the one after the coefficient's trailing zeros are moved into a negative exponent, as `String` moves them: `1500` × 10⁻¹²³ renders as `15e-121`. A coefficient beyond the 2¹⁵-bit budget renders bounded, as for `big.Int`.

### UUID

`github.com/google/uuid.UUID`, `github.com/gofrs/uuid.UUID` (and its `/v5` module) and `github.com/satori/go.uuid.UUID` all implement `BinaryMarshaler` with exactly 16 bytes in RFC 4122 order, and all arrive with the wire name `UUID`. All three packages are named `uuid`, so their pointers share the interface name `*uuid.UUID`. Rendered in the standard 8-4-4-4-12 form.

### net/netip.Addr, Prefix, AddrPort

These arrive as `BinaryMarshalerT` and are decoded by the standard library's own `UnmarshalBinary`, keeping only the `String()` form. An `Addr` is 4 bytes (IPv4) or 16 bytes plus an optional zone; a `Prefix` adds a 1-byte prefix length; an `AddrPort` adds a 2-byte little-endian port. Invalid values, such as the zero values, are not decoded. Since these types are never sniffed, they are decoded only by name.

## Comparing Opaque Values

`CompareOpaque(a, b OpaqueValue) (cmp int, ok bool)` orders two values decoded by the same built-in, by the values they encode rather than by their text: `big.Int`, `big.Rat`, `big.Float`, and `decimal.Decimal` numerically (so `9` sorts before `10` and `-2` before `-1`), and `time.Time` by instant, then by zone offset, with UTC before an offset of zero. It reports `ok == false` for values decoded by different decoders, by a decoder with no order (UUID, netip, your own), or not decoded at all. Values that are equal but encoded differently, such as the decimals `1.5` and `1.50`, are ordered by their raw bytes, so `cmp` is 0 only for identical blobs.

Comparing two `big.Rat` values or two decimals exactly means multiplying them, which takes time that grows faster than their size: two rationals with 4 MiB parts took 10 seconds. So comparison has the same 2¹⁵-bit budget as rendering. A `big.Rat` with a numerator or denominator beyond it, or a decimal with a coefficient beyond it, sorts after every value of its sign within the budget (before them, if negative), and among such values by approximate magnitude, computed from the length and leading bytes, then by raw bytes. Where each value falls depends on that value alone, so the order is still total and consistent, and `cmp` is still 0 only for identical blobs; it is just not exactly numeric for numbers of more than about 9,860 digits. Every comparison takes at most about a hundred microseconds, or time linear in the blobs' size beyond the budget.

## Adding Your Own Decoders

Decoders are options to `New`. An `Inspector` never changes after `New` returns, so one can decode many streams at once.

:::examples register-decoder

One decoder can serve both ways. This one checks the blob's length and prefix before it decodes anything, so it is safe to try on every unnamed blob in a stream:

:::examples decoder-func

A decoder receives an `OpaqueInfo` with the blob's wire name, the name of the interface it arrived in (if it is that interface's value), its type ID, and its encoding, then the raw bytes. Choose names using [the table above](#how-gob-names-opaque-types): values sent through an interface are best matched by their `gob.Register` name, which is unambiguous; bare wire names are shared by every type of that name, and are empty for pointers.

The rules a `DecoderFunc` must follow:

- **Validate, and return an error for bytes you do not recognize.** Unnamed decoders see blobs of every unnamed type in the stream, and name-matched ones see whatever a stream claims is that type. An error, or a `(nil, nil)` result, passes the blob on to the next decoder, and finally to the built-ins.
- **Return a simple value.** `Decoded` holds a string, a bool, or a predeclared integer or float. A pointer is followed to the value it points to, so a `*string` is stored as the string, never as an address. A value of a defined type with one of those underlying types (a `type Level int`) is converted to it, and anything else (a map, a struct, a `time.Time`) is stored as its `fmt.Sprint` text, taken through the pointer when you return one, so a `*big.Int` is stored as its `String`.
- **Do not retain `raw`,** do not panic, and be safe for concurrent use. A panic, in your decoder or in the `Error` or `String` method of what it returns, is recovered and treated as an error, so a hostile stream cannot crash the program through your decoder.

Your decoders run before the built-ins, so a `WithDecoder` under a built-in's name (`time.Time`, `Time`) replaces it for that name, and if your decoder fails, the built-in still gets its turn. A later `WithDecoder` for the same name replaces an earlier one. The order of options does not matter otherwise.

## When Decoding Fails

Decoding an opaque blob never fails the stream. When no decoder succeeds, `Decoded` stays `nil`, the formatter shows the raw bytes, and `DecodeErr` says why, if a decoder chosen by name, or one you registered, tried and failed:

```text
time.Time: inconsistent zone offset 60 min 0 s
```

If your decoder seems to do nothing, check `DecodeErr` on the values it should have decoded.

## Formatting Opaque Values

The formatter renders `Decoded` when it is set (strings as they are, anything else through `fmt.Sprint`), and otherwise the raw bytes, prefixed with the wire name in parentheses when there is one:

```text
(CustomType) 0a1b2c3d4e5f…
```

Several `Format` options affect opaque values:

- `WithMaxBytes(n)` caps how many raw bytes are rendered before the `…` suffix. Default 64; zero means no limit.
- `WithBytesFormat(f)` selects the raw-bytes rendering: `BytesHex` (lowercase hex, the default), `BytesBase64`, or `BytesLiteral`.
- `WithRawOpaques(true)` renders the raw bytes even when `Decoded` is set.
- A value decoded by content sniffing (`Guessed`) is prefixed with its decoder's name and a question mark, e.g. `(time.Time?) 2024-06-01T12:00:00Z` or `(math/big.Int?) 12345`, so a guess never reads as an identification. A value matched by name renders bare. `WithUnquotedStrings` (used for CSV/TSV cells) leaves the marker out.
- `WithRedactTypes` matches against `OpaqueValue.TypeName`, like any other type name, and against `DecodedBy`. A directly encoded opaque value often has an empty `TypeName` (see above); it is matched through the qualified name of the interface that holds it when there is one, and through the name of the decoder that recognized it, so `time.Time` redacts an unnamed `*time.Time` field decoded by sniffing.
- A decoded string is printed bare when printable and not beginning with a double quote, and Go-quoted otherwise, like every other name from the stream, so a custom decoder cannot put terminal escape sequences into `Format` output.
