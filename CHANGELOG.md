# Changelog

All notable changes to gobspect are tracked here. The format loosely follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project
adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## v0.5.1

Dependency updates; no change to the library's API or output.

- `decompress`, and so gq, reads zstd with github.com/klauspost/compress
  v1.21.0 (was v1.19.2). gq checks for a terminal with golang.org/x/term
  v0.49.0 (was v0.45.0).
- Tests use github.com/stretchr/testify v1.12.1.
- The fixture generator in `testdata/gen` checks the built-in decimal decoder
  against github.com/shopspring/decimal v1.6.0. Its wire format and `String`
  output are unchanged, so no fixture changed.

## v0.5.0

Fixes from a bug hunt of the library, gq and the subpackages. Several change
documented behaviour or refuse input that used to be accepted, so this is a
minor release. Every fix has a test that failed before it.

### Breaking changes

- **gq's aggregations reach every match of a fan-out path.**
  `gq.Aggregate`, and so `-sum`, `-min`, `-max` and `-avg`, now aggregates
  every value a path such as `Items.*.Price` or `..Price` reaches, each node
  once. Before, it took only the first match in each result, so on
  `demo_data.gob` `-sum 'Items.*.Price'` printed 73995.1 instead of
  223358.08. `-avg` divides by the number of values aggregated.
- **`gq.Pipeline.Index` counts stream positions, skipped values included.**
  Under `WithSkipCorruptValues`, `-index N` used to count only the values
  that decoded, so it picked the wrong one after a skip. Naming a skipped
  value is now an error matching the new `gq.ErrIndexSkipped`.
- **gq: `-skip-errors` with `-diff` is a usage error**, because a skipped
  value would pair every later record with the wrong one. With
  `-skip-errors`, every mode now prints `gq: skipped N corrupt values` on
  stderr.
- **gq: an empty value for a flag that takes a word is a usage error**:
  `-f ''`, `-diff ''`, `-sort ''`, `-time-format ''`, `-bytes ''`,
  `-hetero ''` and the like. Each used to be ignored silently or, for
  `-diff ''`, to panic. `-sum ''` and the other aggregation flags still mean
  the match itself.
- **Types that share a gob name get distinct declarations.** In a schema,
  the type with the lowest ID keeps the name, and the others are declared
  `Name_ID` (or `typeN` if that is taken), with every reference following.
  Two different `Item` types used to be declared twice under one name.
  `TypeDecl` gains `ID`, and `Schema.JSON` gains `"id"`.
- **Names that are not valid UTF-8 stay distinct in every JSON output.**
  Schema JSON and the JSON of `TypeInfo`, `FieldInfo`, `TypeRef` and
  `TypeStats` write such a name as base64 with a `<key>Encoding: "base64"`
  marker, as `ToJSON` already did; they used to become U+FFFD and collide.
  In `Stats` JSON such field names move from `fieldPresence` to
  `fieldPresenceBase64`.
- **The read-limit error says what was exceeded**: "stream passes the read
  limit of N bytes", matching the new `ErrReadLimit`. It used to name a
  `MaxBytes` limit and blame whichever message crossed it.
- **`Stats.Format` says "value messages:"** where it said "values:", which
  counted messages, not values.
- **A type or field name over 64 KiB is refused.** Interface names keep
  their 1,024-byte limit. Real names fit easily: the longest gob sends are
  anonymous struct types with tags, at about 1.2 KB for nine tagged fields.
  The docs now say that rendering can repeat a name once per value, and
  that untrusted input belongs behind a capped writer.
- **Names that begin with `"` are quoted when rendered**, so a printable
  name can no longer look like the quoted form of a different one.
- **`WithRedactTypes` covers named maps, slices and arrays**, and unnamed
  keys and elements by the name their container gives them: with
  `WithRedactTypes("Secret")`, a `map[string]Secret` or `[]*Secret` used to
  print in clear.
- **decompress refuses an xz block that declares a dictionary over 64 MiB**,
  with "xz: block needs an N-byte dictionary, over the 64 MiB limit;
  decompress with xz -d first" (the error wraps `*lzma.ErrDictSize`).

### Added

- `ErrReadLimit`, `TypeDecl.ID`, `gq.ErrIndexSkipped`.
- `MarshalJSON` and `UnmarshalJSON` on `TypeInfo`, `FieldInfo`, `TypeRef` and
  `TypeStats`.

### Fixed

- **A tiny xz file could allocate gigabytes.** `github.com/ulikunitz/xz` is
  now v0.5.18, which grows the dictionary only as data arrives: a 60-byte
  file declaring a 4 GiB dictionary allocated 4 GiB, and an 8 KB one of
  many such blocks took 8.4 GB and 32 s even under `-read-limit`.
- **`Schema`, `Types` and `Stats` keep no values.** They decode through a
  mode that checks every value and keeps none. On a 117 KB gzip of one
  `[]int` of 60 million zeros, `gq -schema` went from 3.2 GB and 5 to 7 s to
  256 MB and 0.7 s.
- **Generic instantiations whose names contain a space**, such as
  `Box[interface {}]`, are declared in the schema; they were taken for
  anonymous types and left out.
- **A named container that gob sends unnamed** no longer lends its name to
  its element type in the schema.
- **big.Float values written on 32-bit platforms decode.** Their mantissa
  words are 4 bytes; the decoder accepted only 8.
- **Zero padding after a gzip or bzip2 stream reads as its end**, as gzip
  and bzip2 themselves accept it. Other trailing data is an error.
- **gq: a Windows console counts as a terminal** for the "no input" check,
  which never fired there.
- **gq: a lone argument naming an existing file**, with no `-f`, gets the
  "pass the input with -f" hint (exit 2) when stdin is empty, and in every
  mode that takes no query (`-schema`, `-types`, `-stats`, `-diff`)
  whatever stdin holds. `gq -count data.gob </dev/null` used to print 0.
- **gq: `gq -h > /dev/full` exits 1.** The help bypassed the writer whose
  errors gq checks.
- **Docs:** the README's `sort` example drops the CSV header with
  `-no-headers`.

## v0.4.1

Documentation and gq usability. The library is unchanged. The gq changes
are additive: each command line that now behaves differently was a usage
error before, or, without `-f`, waited on a terminal.

### Changed

- **gq accepts flags after the query, as jq does.** `gq -f data.gob .ID
  -format json` used to fail with "too many arguments"; flags may now come
  before or after the query. `--` ends the flags, so every argument after
  it is positional: `gq -f data.gob -- -Name` queries a field named
  `-Name`.
- **A file given as a second argument gets a hint.** `gq .ID data.gob`, or
  `gq data.gob .ID`, prints `gq: pass the input with -f: gq -f FILE
  'QUERY'` (exit 2) when the extra argument names an existing file. A lone
  argument is still always the query.
- **Usage errors are three lines, not the whole flag list.** An unknown
  flag, a missing flag value or too many arguments prints the error with
  the `gq:` prefix, the usage line and `run 'gq -h' for help` on stderr,
  exit 2. `gq -h` prints the full flag list on stdout, as before, and now
  says that flags may follow the query.
- **No input is an error instead of a hang.** Without `-f`, a stdin that is
  a terminal (a character device other than `/dev/null`, which still reads
  as an empty stream) prints
  `gq: no input: pass -f FILE or pipe a gob stream` and exits 2, instead
  of waiting for a stream nobody will type.

### Documentation

- **The gq pages run on the demo stream.** The sample data comes right
  after installation, and every example that can runs on `demo_data.gob`
  with its real output, including `-index 0`, `-schema`, `-stats` and
  `-types`; the few that need another stream shape say so. The examples
  used to assume one struct wrapping an `Orders` slice, while the demo,
  like most gob files, is a sequence of top-level records.
- **Corrections.** `-schema` sorts types by name, with fields in
  declaration order; `[F~p]` tests slice and array elements or map keys,
  never map values; `-format json` writes one document per result, not an
  array; `-sum`, `-min`, `-max` and `-avg` take integers and floats only and
  exit 2 on anything else; CSV prints `4.5`, never `4.50`; an undecoded
  opaque is prefixed with its bare wire name, `(CustomType)`.
- **Links.** The pages link each other with relative links and GitHub
  heading anchors: the gq pages to one another and to the API guide, the
  gobspect overview to gq and gobspect-mcp, the architecture page to the
  API guide, and the wire format to the opaque types page. Output blocks
  are tagged `text`.
- **Snippets.** The format-options snippet now declares the value it
  formats, and the opaque-types page's decoder is a compiled, tested
  snippet (`decoder-func`) instead of a hand-written block that was not
  valid Go. The renderer's internals moved from the API guide to the
  architecture page.

## v0.4.0

A correctness and hardening release, prompted by a bug hunt over the whole
module. gobspect now decodes every stream the standard library writes,
including the nested interface values it used to reject. Time and memory stay
bounded on hostile input in the decoder, in the opaque decoders and in every
renderer, and names and text from the stream are escaped wherever they are
printed. Opaque decoding validates content and treats gob's type names as
hints, so pointer fields of `time.Time`, `big.Int`, decimals and UUIDs now
decode too. Comparison, diffing and sorting share one structural total order
configured by `Comparer`. The query language has defined filter semantics and
a strict parser, and gq streams its output and rejects flags it would ignore.
Many APIs changed; each break is listed below with a migration note. There are
no deprecated aliases.

### Breaking changes

#### Decoding and streams

- **Errors are `*DecodeError`.** Old: nested errors with one `gob:` prefix per
  level, such as `gob: decoding field "X" of "T": ...`. New: every error a
  `Stream` returns (from `Values`, `Collect`, `Messages`, `Schema` and
  `Stats`) is a `*gobspect.DecodeError` with `Message`, `Offset`, `Path` and
  `Err`, reading `gob: message N at offset O[, path P]: cause`. `Offset` is
  where decoding stopped rather than where the value began, and `Message` is
  the message being read at that point, which can be an interface
  continuation. *Migration:* read the position with
  `errors.AsType[*gobspect.DecodeError]`, match the cause with `errors.Is`,
  and use `DecodeError.Path` instead of parsing the old text.
- **Truncation matches `io.ErrUnexpectedEOF`.** Old: a stream cut off partway
  through a message could end with a bare `io.EOF`, indistinguishable from a
  clean end. New: once a message's first byte has been read, running out of
  input (in the length prefix, the body, an item, an interface name or a
  missing continuation message) matches `io.ErrUnexpectedEOF`, and no stream
  error matches `io.EOF`. A stream that ends cleanly between messages still
  ends the iteration without an error. *Migration:* drop `errors.Is(err,
  io.EOF)` checks on stream errors; test for `io.ErrUnexpectedEOF` to detect
  truncation.
- **Reusing a `Stream` returns `ErrStreamConsumed`.** Old: `Values`,
  `Messages` and `Stats` panicked on a stream that had already been read. New:
  they return, or yield as their first and only element,
  `gobspect.ErrStreamConsumed`. `Collect` and `Schema` still finish a decoding
  pass, but return `ErrStreamConsumed` after `Messages`, whose frames-only
  pass registers no type definitions. *Migration:* create a new `Stream` for
  each pass.
- **Fatal errors are sticky.** Old: after a framing, I/O, read-limit or
  type-definition error, a further `Collect` or `Schema` read on from wherever
  the failure left the reader. New: every later call returns the same
  `*DecodeError`, and a message whose type ID cannot be read is fatal too. A
  value that fails to decode inside an intact message is still not fatal.
  *Migration:* open a new `Stream` instead of retrying one that failed.
- **Strict framing.** Old: a type-definition message could carry several
  definitions and a trailing value, and a wireType that set no variant, or
  several, was reported as one kind and decoded as another. New: a
  type-definition message holds exactly one definition and nothing else, and a
  wireType sets exactly one variant, as the standard library requires.
  *Migration:* none for streams `encoding/gob` wrote.
- **`Stream.Types` and `Stream.TypeByID` return deep copies.** Old: callers
  could change the stream's type registry through the returned slices and
  references. New: each call returns a snapshot that later decoding never
  changes. *Migration:* call `Types` again to see definitions that arrived
  since.
- **`Option` is `func(*settings)`.** Old: `func(*Inspector)`. Calls such as
  `New(WithReadLimit(n))` are unaffected; only code that wrote its own
  `Option` breaks, and no option can change an `Inspector` after `New`
  returns.
- **A message for an undefined type is fatal, in skip mode too.** Old: with
  `WithSkipCorruptValues`, a message whose type ID the stream never defined
  was skipped and counted. New: it ends the stream with a fatal error, as does
  a bad type definition spliced into a value's own message. The encoder
  defines every type before the first message that uses it, so such a message
  is either corrupt or the middle of a value whose start failed to decode,
  and skipping it read the rest of that value as records (an intact later
  value could be dropped with a nil error). Type IDs outside gob's int32 range
  are rejected as corrupt. *Migration:* none for streams the encoder wrote;
  a damaged archive now stops at the damage instead of skipping past it.

#### Value AST and type metadata

- **`TypeKind` constants are renamed, and the zero value is invalid.** Old →
  new: `KindStruct` → `TypeStruct`, `KindMap` → `TypeMap`, `KindSlice` →
  `TypeSlice`, `KindArray` → `TypeArray`, `KindGobEncoder` → `TypeGobEncoder`,
  `KindBinaryMarshaler` → `TypeBinaryMarshaler`, `KindTextMarshaler` →
  `TypeTextMarshaler`. The numbers changed: the zero value is the new
  `TypeInvalid`, so an unset kind no longer passes for a struct, and
  `TypeKind(n).String()` for an undefined `n` is `"TypeKind(n)"` instead of
  `"unknown"`. *Migration:* rename the constants, and store kinds by name: a
  `TypeKind` now marshals to text.
- **`ValueKind(v)` is removed.** New: the `Value` interface has a `Kind()`
  method returning the new `Kind` enum (`KindStruct`, `KindMap`, ...,
  `KindOpaque`), whose `String` gives the same names. *Migration:*
  `gobspect.ValueKind(v)` → `v.Kind().String()`, or compare `v.Kind()` with a
  `Kind` constant. `Value` is sealed, so no implementation breaks.
- **`OpaqueValue.Encoding` and `OpaqueInfo.Encoding` are `OpaqueEncoding`.**
  Old: `string`. New: the `OpaqueEncoding` string type, with constants
  `EncodingGob`, `EncodingBinary` and `EncodingText`; the values and the JSON
  output are unchanged. *Migration:* comparisons with untyped string constants
  still compile; convert with `string(ov.Encoding)` where a `string` is
  needed.
- **The metadata types marshal to JSON with lowercase keys.** Old: Go field
  names (`"Kind": 0`, `"ByType"`). New: `TypeInfo`, `FieldInfo`, `TypeRef`,
  `Stats` and `TypeStats` use the keys of `Schema.JSON` and the Value JSON
  (`id`, `name`, `kind`, `fields`, `typeId`, `key`, `elem`, `len`;
  `totalMessages`, `totalBodyBytes`, `typeDefMessages`, `valueMessages`,
  `byType`, `valueCount`, `bodyBytes`, `fieldPresence`, `decodedOpaques`,
  `guessedOpaques`, `undecodedOpaques`, `skipped`), kinds are strings
  (`"kind": "struct"`), and empty `fields`, `key`, `elem`, `len` and
  `fieldPresence` are omitted. This changes `gq -types` and `gq -stats -format
  json`. *Migration:* update consumers: `jq '.ByType[0]'` becomes `jq
  '.byType[0]'`.
- **`Stats.ByType` is keyed by each top-level value's wire type.** Old: every
  top-level scalar was lumped into one `type0 (struct)` entry, and ties
  between types with equal counts and names fell in map order. New: top-level
  scalars get their own entries (`int`, `string`, ...) with kind
  `TypeBuiltin`, a top-level interface value counts under `interface{}` rather
  than its concrete type, `FieldPresence` counts the fields of top-level
  struct values through any interface layers, and ties break on `TypeID`.
  *Migration:* look entries up by `TypeID` or `Name`, and expect an
  `interface{}` entry for a stream of `any` values.
- **`query.ProjectionTypeName` moved to `gobspect.ProjectionTypeName`.** The
  marker describes a `Value`, so it lives with the AST, and `tabular` no
  longer imports `query`. *Migration:* rename the reference.

#### Opaque types

- **`Inspector.RegisterDecoder` and `Inspector.RegisterUnnamedDecoder` are
  removed.** New: pass the `WithDecoder(name, fn)` and
  `WithUnnamedDecoder(fn)` options to `New`. An `Inspector` is immutable once
  built, and safe for concurrent use; registering a decoder while streams
  decoded was a data race. *Migration:* `ins := gobspect.New();
  ins.RegisterDecoder("myapp.Token", fn)` → `ins :=
  gobspect.New(gobspect.WithDecoder("myapp.Token", fn))`.
- **`DecoderFunc` takes an `OpaqueInfo`.** Old: `func(raw []byte) (any,
  error)`. New: `func(info OpaqueInfo, raw []byte) (any, error)`, where
  `OpaqueInfo` carries the blob's `WireName`, the `InterfaceName` it arrived
  in, its `TypeID` and its `Encoding`. *Migration:* add the parameter, and
  make the decoder reject bytes it does not recognize by returning an error
  (or `nil, nil`): unnamed decoders see the blobs of every unnamed type, and a
  failure passes the blob on to the next decoder.
- **`OpaqueValue.Decoded` holds only strings, bools and predeclared integers
  and floats.** A decoder result of a defined type with one of those
  underlying types is converted to it, and anything else, such as a map, a
  struct or a `time.Time`, is stored as its `fmt.Sprint` text. *Migration:*
  return a string or a primitive from your decoder.
- **An interface name that is a built-in's `gob.Register` name selects that
  built-in alone.** If it rejects the blob, `DecodeErr` says why and nothing
  is guessed: a `*big.Int` interface holding a time blob used to be shown as
  `(time.Time?)`. An interface name that is no built-in's no longer stops
  content sniffing: an unnamed blob in such an interface (`*myapp.ID`) is
  guessed and marked `Guessed`, exactly as in a pointer field.
  *Migration:* none unless you relied on either old result.
- **Decoded text is bounded by the size of the blob.** A shopspring decimal
  renders in plain notation only while its exponent is within ±(8 × blob
  length + 64), ±112 for a one-byte coefficient (was a fixed ±1024), and as
  `coefficient e exponent` past it. A `big.Float` renders with `Text('f',
  -1)` only while, besides |exp| ≤ 1100 and prec ≤ 4096, f × max(prec, f) ≤
  77,824 × blob length, where f = prec − exp; past it, as exact hex. Every
  value of up to 64 bits of precision, so every float64, still renders
  exactly. *Migration:* none for ordinary values.
- **`CompareOpaque` orders huge rationals and decimals by magnitude.** A
  `big.Rat` with a part, or a decimal with a coefficient, of more than 2^15
  bits sorts after every value of its sign within that budget (before them
  if negative), and among such values by approximate magnitude, then raw
  bytes, instead of being multiplied out. It is still a total order.

#### Formatting and schemas

- **`WithRedactKeys` matches string map keys by their raw value.** Old: by
  their quoted rendering, `"\"password\""`. New: `"password"`; bool and
  numeric keys match their rendering, and interface wrappers around keys are
  looked through. *Migration:* remove the quotes from configured keys.
- **`WithRedactTypes` accepts the bare or the qualified spelling of a type
  name.** `"Time"` and `"time.Time"` both match direct and interface-held
  `time.Time` values, leading `*`s are ignored, and an opaque value also
  matches by `DecodedBy`. `TextLength: 0` now keeps the value's rendered
  width, as documented, instead of always writing ten fill characters.
  *Migration:* check configured names: a bare name now matches qualified
  interface names too.
- **`WithInlineWidth` counts runes**, as documented, not bytes.
- **`FormatSchema` writes composite types with declared names.** Old: gob's
  reflect-style names, such as `[]main.Item` and `map[string]*main.Node`. New:
  `[]Item` and `map[string]Node`. Unnamed struct and opaque types get
  synthetic declarations, named after a hint such as `zzKey` or as `typeN`,
  and so do self-referential or very long anonymous types. `query.SchemaAt`
  results change to match. *Migration:* update golden files and anything that
  parses schema text.
- **`Format` sorts map entries by a 256-byte prefix.** Old: entries sorted by
  their whole rendered key, ties broken by `CanonicalKey` bytes. New: by the
  first 256 bytes of each key's plain rendering, made unindented (as at the
  top level), and keys that render alike that far by a structural order that
  tells apart exactly what `CanonicalKey` does, then the same for their
  values. Output is unchanged wherever keys differ in their first 256 bytes;
  only entries whose keys render alike that far (NaN keys, repeated keys,
  keys equal up to the `WithMaxBytes` cut or past 256 bytes) can move.
  *Migration:* regenerate golden files that pin the order of such entries.
- **JSON marks numeric decoded values.** An opaque whose `Decoded` is a
  number now carries a `"decodedType"` key naming its Go type (`int64`,
  `uint8`, `float32`, ...), so a `decoded` without it is never a number and a
  NaN float no longer reads like the string `"NaN"`. *Migration:* read
  `decodedType` when you need to tell them apart.

#### Comparison, diff and sorting

- **`Comparer.Compare` and `CompareValues` are structural.** Old: composites,
  and opaques, compared by their `Format` text, and numbers of different kinds
  through `float64`, so the order was wrong and not transitive. New: a total
  order over kinds (nil < bool < number < complex < string < bytes < opaque <
  struct < map < slice < array); ints, uints and floats by exact value, with
  `NaN` first; opaques through `CompareOpaque` (`big.Int` 9 < 10, times by
  instant), otherwise by raw bytes; composites field by field, entry by entry
  or element by element; concrete values before interface type names, so the
  values in an `any` field sort by magnitude. *Migration:* re-check any stored
  ordering or golden output that relied on the old text order.
- **`Equal` agrees with `Compare`.** `Equal(a, b)` holds exactly when
  `Compare(a, b) == 0`, which changes it in these ways: struct fields match by
  name in any order; a value wrapped in an interface on one side only no
  longer equals the bare value; `-0` differs from `0`, while NaNs are equal
  whatever their payload; `OpaqueValue.DecodedBy` participates; and map
  `TypeName`, `KeyType` and `ElemType` and slice `ElemType` participate even
  when the collection is empty. *Migration:* use
  `Comparer{IgnoreInterfaceTypeName: true}` where one-sided interface wrapping
  should not count.
- **`Comparer.Fold` uses Unicode simple case folding**, the folding
  `strings.EqualFold` uses, instead of `strings.ToLower`, and reaches strings
  at any depth, map keys included. `gq -sort-fold` follows.
- **`CompareValuesFold` is removed.** *Migration:*
  `gobspect.CompareValuesFold(a, b)` → `gobspect.Comparer{Fold:
  true}.Compare(a, b)`.
- **`diff.Diff` agrees with `Comparer.Equal`**: it returns nil exactly when
  the values are equal. A changed interface type name (`Miles(5)` →
  `Kilos(5)`) is reported as `Changed`, struct fields match by name, map
  entries match by comparer-aware key and are listed in key order, and a
  change of type label (a struct, map or slice type name, an array length) is
  `Changed`. *Migration:* pass
  `diff.WithComparer(gobspect.Comparer{IgnoreInterfaceTypeName: true})` to
  ignore interface type names.
- **`sortval` keys are query paths with a `Comparer`.** Old → new:
  `SortKey.Field string` → `SortKey.Path query.Path`, `SortSpec.Fold bool` →
  `SortSpec.Comparer gobspect.Comparer`, and `ParseSortSpec(keysFlag string,
  defaultDesc, fold, dropMissing bool)` → `ParseSortSpec(expr string, opts
  ParseOptions)`. A key that does not parse as a path is an error.
  *Migration:* `sortval.ParseSortSpec("Name", false, true, false)` →
  `sortval.ParseSortSpec("Name", sortval.ParseOptions{Comparer:
  gobspect.Comparer{Fold: true}})`; build a `SortKey` with `query.Parse`.
- **`diff.Diff` treats a Go nil `Value` as `NilValue`.** Old: `Diff(nil,
  NilValue{})` returned an Added delta although `Equal` reported the two
  equal. New: a nil argument is `NilValue`, as in `Unwrap` and the
  comparer, so `Diff(nil, v)` is a Changed delta from `NilValue{}`.
  *Migration:* expect Changed, not Added, when one side is nil.
- **Sort keys may contain colons.** Old: `ParseSortSpec` took anything after
  a key's last colon as a direction and rejected `M.a:b`. New: only `:asc`
  and `:desc` (any case) are directions; any other colon is part of the path,
  so `Labels.app:tier` sorts by the map key `app:tier`. A key whose last name
  ends in `:desc` needs an explicit direction after it (`Labels.x:desc:asc`).
  *Migration:* none unless a key relied on an unknown direction being an
  error.
- **Maps with composite or tied keys order by key, then value.** Old:
  `Compare` put the entries of a map with composite keys (structs, maps,
  slices, arrays) in the byte order of their `Comparer.Key`s, and entries
  whose keys tie (NaN keys, keys equal under `Fold`, repeated keys) in the
  byte order of their values' `Key`s, in which -1 sorts after 5. New: entries
  are taken in key order and tied keys in value order, both by `Compare`,
  which is what the docs always said. `Compare`, `sortval` and `diff`'s map
  delta order change for such maps only. *Migration:* none needed; results
  that depended on the old order were unspecified.
- **`Comparer.Key` and `CanonicalKey` encode differently.** A map's entries,
  and a struct's fields under `Key`, are now written in the order above
  instead of in the byte order of their encodings. Both keys are still
  opaque, injective and stable within a build. *Migration:* do not compare
  keys persisted by an earlier version with new ones.

#### Query

- **Globs no longer use `path.Match`.** `*` matches any run of characters
  including `/`, so `[URL=*]` matches `"http://x/y"`; `?` matches exactly one
  rune; `[a-z]` and `[^a-z]` classes and `\` escapes keep their meaning.
  Patterns compile when the path is parsed, and a malformed one (`[N="[a-"]`,
  `[N=\]`, an empty or reversed class) is a parse error instead of a pattern
  that never matches. *Migration:* patterns that relied on `*` stopping at `/`
  need a narrower pattern.
- **Filter semantics are defined by position.** A filter run directly after
  `*` or `..` tests each node the fan-out produced; anywhere else it selects
  the matching elements of a slice, array or map, or keeps or drops any other
  node. Every candidate is tested as a record, so `[a][b]` is exactly `[a &&
  b]`, and map records filter like struct records:
  `Orders[Status=active][Region=us]` and `Orders.*[Status=shipped]` now work
  on `[]map[string]T` (both returned nothing before). *Migration:* re-check
  filters on maps and filters chained after a fan-out.
- **Stricter path syntax.** `Parse` rejects a `.` before a filter
  (`Orders.[Status=x]`), a projection directly after a descent (`..SKU,Price`;
  write `..[SKU!].SKU,Price`), descent names that are not valid names (`..a
  b`, `..a=b`, `..a]`, `..a,b`) and ordering operators with bool literals
  (`[F<true]`). Parse error messages and positions changed, and
  `ParseError.Pos` points at the offending byte. *Migration:* rewrite the
  rejected forms as shown.
- **`query.SchemaAt` resolves schemas read from real streams.** Composite
  types use declared names, pointers are dropped and qualified names fall back
  to the bare name, so `Items.0.Price`, `Items.*.Price`, `ByKey.a.Price` and
  `..Kids..Name` resolve instead of failing. A step into an `interface{}`
  field yields `"interface{}"` instead of an error, an index on a map with
  non-string keys is an error, matching the runtime, and filter results follow
  the new filter semantics. *Migration:* expect declared names in results.
- **`SchemaAt` describes a projection as an anonymous struct.** Old: the bare
  word `"struct"`, after which every further segment failed. New: `"struct {
  SKU string; Zip string }"`, which later segments, filters and descents
  navigate like a declared struct; a column whose path cannot resolve has type
  `"nil"`. *Migration:* match the new form if you compared against
  `"struct"`.

#### gq engine and CLI

- **`gq.Aggregate` takes a result sequence.** Old: `Aggregate(stream, match,
  op, value)`. New: `Aggregate(results iter.Seq2[gobspect.Value, error], op,
  value)`, so every pipeline stage applies before aggregation. *Migration:*
  `gq.Aggregate(stream, path, op, value)` → `gq.Aggregate(gq.Pipeline{Path:
  path, Index: gq.IndexAll}.Results(stream), op, value)`.
- **`gq.AggregateResult.IsInt` is replaced by `Kind`.** `Kind` is a `NumKind`
  (`NumFloat`, `NumInt`, `NumUint`), integer results are exact in `Int` or the
  new `Uint`, and `Float` always holds a float64 approximation. *Migration:*
  `res.IsInt` → `res.Kind != gq.NumFloat`, or print with `res.String()`.
- **An out-of-range `Pipeline.Index` is an error.** `Run`, `RunRender` and
  `RunTabular` return an error matching `gq.ErrIndexOutOfRange` where they
  returned `matched == false, nil`; `gq -index N` exits 1 and reports the
  stream's value count. *Migration:* handle `errors.Is(err,
  gq.ErrIndexOutOfRange)`.
- **`gq -diff PATH` reads `PATH` as the before side** and the main input as
  the after side, matching the documented `gq -diff old.gob -f new.gob`. Old
  output had `+` and `-` inverted.
- **`gq -diff` follows `diff(1)` exit codes**: 0 identical, 1 different, 2 on
  any error (errors used to exit 1, like a difference). *Migration:* treat 2
  as failure in scripts.
- **gq rejects flags it used to ignore**: `-color` outside pretty values,
  pretty diffs and go schemas; `-no-headers` and `-hetero` outside csv and
  tsv; `-bytes` and `-max-bytes` with json and jsonl; `-null-on-miss` without
  a query expression. `-no-color` stays accepted everywhere. *Migration:* drop
  the flags that had no effect.
- **`gq -r` and `gq.RenderOptions.Raw` escape control characters** other than
  tab, newline and CR, as Go escapes such as `\x1b`.
- **`-time-format` is rejected with `-count`, `-sum`, `-min`, `-max` and
  `-avg`.** Nothing in aggregation reads the rendered time text, so the flag
  was silently ignored there, against gq's rule that it never ignores a flag.
  *Migration:* drop the flag from aggregation runs.

#### Tabular output

- **`gq -format tsv` and `tabular.TSV` write real TSV.** Old: CSV quoting with
  a tab delimiter. New: no quoting; a tab, newline, CR or backslash in a cell
  is written as `\t`, `\n`, `\r` or `\\` (the PostgreSQL text format), and
  every other control character, DEL, C1 control and invalid UTF-8 byte as
  `\xNN`, all lossless under `COPY`. Select the dialect with
  `tabular.WithFormat`; `WithDelimiter` now applies to CSV only. *Migration:*
  `tabular.WithDelimiter('\t')` → `tabular.WithFormat(tabular.TSV)`, unless
  you need CSV quoting with tabs.
- **CSV output escapes control characters.** Every control character other
  than tab, newline and CR, DEL, C1 controls and invalid UTF-8 bytes are
  written as Go escapes (`\x1b`, `\u009b`) before quoting, which is not
  reversible. Header cells are escaped too, in both dialects.
- **Cells render through `FormatScalar`.** Integer-valued floats get `.0`
  (`2.0`), `NaN`, `+Inf` and `-Inf` are spelled as in `Format`, an undecoded
  opaque is `(TypeName) <hex>` instead of `(opaque)`, and an empty `[]byte` is
  `[]` instead of an empty cell. *Migration:* update consumers that parse
  these cells.

### Added

#### Decoding and the Value AST

- **`DecodeError`** and **`ErrStreamConsumed`** (see Breaking changes).
  `DecodeError.Path` names the failing item in Go-like syntax: `.Lines[1]`,
  `.Meta["k"]`, `.Any.(main.Point)`.
- **`Value.Kind()` and the `Kind` enum**, with `String`,
  `MarshalText`/`UnmarshalText` (the names `ToJSON` writes in `"kind"`) and
  `IsComposite`.
- **`Children` and `Walk` iterators.** `Children(v)` yields a node's direct
  children with the `Step` that reaches each; `Walk(v)` visits a whole tree
  depth-first, pre-order, with the `Path` from the root. Both keep their own
  stack, so any depth works, allow an early `break`, and yield a Go nil child
  as `NilValue`. `Step` and `Path` render in `DecodeError.Path` syntax.
- **`MapValue.KeyTypeID`, `MapValue.ElemTypeID`, `SliceValue.ElemTypeID` and
  `ArrayValue.ElemTypeID`**: the wire type IDs behind the `KeyType` and
  `ElemType` labels, which `Stream.TypeByID` resolves. `ToJSON` writes them as
  `keyTypeId` and `elemTypeId`.
- **`OpaqueEncoding`** with `EncodingGob`, `EncodingBinary` and
  `EncodingText`.
- **`TypeInvalid` and `TypeBuiltin`** `TypeKind` values, and
  `TypeKind.MarshalText`/`UnmarshalText`. `TypeBuiltin` marks the types gob
  predefines, which `Stats` reports for top-level scalars.
- **`gobspect.ProjectionTypeName`**, the `TypeName` of a query projection's
  synthetic struct.
- **`WithMaxDepth(n)`** raises or lowers the 10,000-level nesting limit for
  data that legitimately nests deeper, such as a long linked list. Its doc
  spells out the goroutine-stack cost the limit guards against.

#### Opaque types

- **`WithDecoder(name, fn)`, `WithUnnamedDecoder(fn)` and
  `WithoutBuiltins()`** options to `New`. `WithDecoder` matches the
  `gob.Register` name of the enclosing interface value first, then the bare
  wire name.
- **`OpaqueInfo`**, what a `DecoderFunc` is told about a blob: `WireName`,
  `InterfaceName`, `TypeID` and `Encoding`.
- **`OpaqueValue.DecodedBy`, `Guessed` and `DecodeErr`**: which decoder
  produced `Decoded` (`time.Time`, `math/big.Int`, the `WithDecoder` name,
  `unnamed[i]`, `encoding.TextMarshaler`, ...), whether a built-in was chosen
  from the blob's content because gob sent no name, and the error of a decoder
  that a name selected, or that the caller registered, when none succeeded.
  `ToJSON` writes them as `decodedBy`, `guessed` and `decodeErr` when they are
  set.
- **Content sniffing for unnamed blobs.** gob sends no name for a pointer
  (`*time.Time` and `*big.Int` fields, a top-level `Encode(&v)`), nor, once
  the writing process has encoded a type through a top-level pointer, for any
  later value of it. Such blobs are now recognized as `time.Time`,
  `decimal.Decimal`, `big.Float`, `big.Int`, `big.Rat` or a UUID by validating
  their content, and marked `Guessed`. `net/netip` types are matched by name
  only.
- **Built-ins are found by the interface's `gob.Register` name** (`time.Time`,
  `*big.Int`, `github.com/google/uuid.UUID`, `*uuid.UUID`, ...), so `big.Int`,
  `big.Rat` and `big.Float` struct fields (wire names `Int`, `Rat`, `Float`)
  and every interface-wrapped built-in now decode.
- **`CompareOpaque(a, b OpaqueValue) (cmp int, ok bool)`** orders two values
  decoded by the same built-in by the value they encode, working from `Raw`:
  `big.Int`, `big.Rat`, `big.Float` and `decimal.Decimal` numerically, and
  `time.Time` by instant, then zone offset.
- **`Stats.GuessedOpaques`** (`guessedOpaques` in JSON): how many decoded
  opaques were recognized by content.
- **The UUID built-in also answers to `github.com/satori/go.uuid.UUID`**, the
  `gob.Register` name of satori's UUID, which has the same wire format.

#### Formatting and JSON

- **`FormatScalar(v, opts...) (string, bool)`**, the scalar renderer behind
  `Format`, now shared by `tabular`, `diff` and `gq`.
- **`CanonicalKey(v) string`**, an injective binary key for structural
  identity: names byte for byte, floats by bit pattern, payloads untruncated,
  map entries in any order; stream type IDs, and what a decoder made of `Raw`
  (`Decoded`, `DecodedBy`, `Guessed`, `DecodeErr`), excluded.
- **`WithUnquotedStrings(bool)`** writes strings and decoded opaque text bare
  and unescaped, for writers that escape cells themselves.
- **`ToJSONTo(w, v, opts...)`** streams JSON to an `io.Writer`, and
  **`WithJSONIndent(prefix, indent)`** makes indentation an option.
- **`WithLargeIntsAsStrings(true)`** writes integers beyond ±(2^53−1) as
  decimal strings, for JavaScript consumers; numbers stay the default.

#### Comparison, diff and sorting

- **`Comparer.Key(v) string`**, a comparer-aware canonical key, equal for two
  values exactly when `Comparer.Equal` holds, for hashing and matching, in
  time close to linear in the size of the value.
- **`diff.Option` and `diff.WithComparer(gobspect.Comparer)`.** `Diff` and
  `DiffStreams` take `...Option`, and the comparer's `IgnoreInterfaceTypeName`
  and `Fold` apply at every depth.
- **`diff.DiffSeq(a, b, opts...)`**, a streaming diff of two
  `iter.Seq2[gobspect.Value, error]` sequences that pulls one value from each
  side at a time, and **`diff.WriteStream`** and **`diff.WriteStreamJSON`**,
  which write its deltas as they arrive, byte-identical to `FormatStream` and
  `StreamToJSON`/`StreamToJSONIndent`.
- **`sortval.ParseOptions`** (`Desc`, `Comparer`, `DropMissing`).
- **`diff.Format` notes what differs when a change's two lines read the
  same.** Differences are found by value, so the `-` and `+` lines could print
  alike (decimals `1.5` and `1.50`, an int and a uint 5, long strings that
  differ past the cut). Each such line now ends in a `//` note naming the
  first thing that tells the sides apart.
- **`query.SplitPaths`** splits a comma-separated list of paths at the commas
  outside filters, with the parser's own filter grammar; `sortval` uses it.

#### gq engine and CLI

- **`gq.Pipeline.Results(stream)`** returns the pipeline's results (index →
  query → sort → offset → limit) as an `iter.Seq2[gobspect.Value, error]`.
- **`gq.ErrIndexOutOfRange`**, and **`gq.NumKind`** (`NumFloat`, `NumInt`,
  `NumUint`) with `AggregateResult.Kind` and `AggregateResult.Uint`.
- **`gq -sort` keys may be paths**: `Address.Zip` selects a nested field and
  `.` the match itself, so scalar results such as `.Items.*.Price` sort.
  Commas and colons inside filters or quotes belong to the key.
- **`gq -csv-safe`** (csv and tsv only) turns on the formula guard.
- **`gq -large-ints strings`** (json and jsonl only) writes integers beyond
  ±(2^53−1) as decimal strings.

#### Tabular output and decompression

- **`tabular.Format`** with `tabular.CSV` and `tabular.TSV`, selected with
  **`tabular.WithFormat`**.
- **`tabular.WithFormulaGuard(bool)`**, an opt-in guard against CSV injection
  that prefixes `'` to cells, headers included, starting with `=`, `+`, `-`,
  `@`, tab or CR; plain decimal numbers are left alone.
- **`decompress.WithMaxZipSize`**, **`decompress.DefaultMaxZipSize`** (1 GiB)
  and **`decompress.ErrZipTooLarge`**: a zip archive that must be buffered is
  capped. gq sets the cap to `-read-limit` plus 1 MiB when `-read-limit` is
  set.

#### Testing

- **`FuzzDecodeDifferential`**, a structure-aware differential fuzz target: it
  generates nested `any`, map, slice, struct and linked-list values, encodes
  one to three per stream with `encoding/gob`, and requires gobspect, in
  strict and skip mode, to decode every value with a matching shape.
- **`FuzzDecode`** asserts that a decoding pass allocates at most 256 × the
  input size plus 2 MiB, and is seeded with the hostile streams from
  `hardening_test.go`. **`FuzzPresent`** renders decoded values and schemas
  under every option bundle with a per-input time budget, and checks plain
  output for raw control characters.
- **`testdata/gen`**, a nested module that regenerates every fixture
  deterministically (`go generate` in the root) and tests the built-in
  decoders against the real `uuid`, `decimal`, `big` and `time` types in every
  shape gob gives them, each in a fresh process.
- `BenchmarkStreamValues` and `BenchmarkStreamStats` over a 100,000-record
  stream.

### Changed

#### Decoding

- **Decoding is about 2.6× faster and allocates about a third less.** Message
  bodies are decoded from a `[]byte` cursor instead of through
  `io.ByteReader`, strings and byte slices are copied out in one step, and a
  struct's field slice is sized from its definition. On 100,000 realistic
  records (18 MB), `Values` went from 56 to 147 MB/s and from 6.3M to 4.3M
  allocations, and `Stats` from 48 to 98 MB/s. Decoded strings, `[]byte`
  values and opaque `Raw` bytes never alias the message buffer.
- **Every `Stream` accessor runs one message loop**; `Values`, `Messages`,
  `Collect`, `Schema` and `Stats` are projections of it.
- **`Stream.Schema` drains the stream without retaining values**, so memory no
  longer grows with the number of values.
- **Under `WithSkipCorruptValues`**, framing errors and failures in a
  type-definition message reached through an interface continuation are fatal,
  as top-level type-definition errors already were. `SkipCount` and
  `Stats.Skipped` count each skipped value once, however many continuation
  messages it spanned.
- **`Stats` is cheaper**: opaques are counted as they decode, and field
  presence reuses per-type state instead of a map per value.

#### Opaque types

- **Lookup order.** The caller's decoders run before the built-ins, and a
  failing caller decoder leaves the blob to the built-ins. The order is: the
  caller's decoders by interface name, then by wire name; the caller's unnamed
  decoders; the built-in for the interface name, then for the wire name;
  content sniffing. A qualified interface name for a type that is not a
  built-in (`myapp.Addr`) no longer lets the bare wire name (`Addr`) route the
  blob to a built-in.
- **Every built-in validates strictly and renders what the real type
  renders**: `time.Time` through `time.Format`, `decimal.Decimal` with
  trailing fractional zeros removed (`123.40` is now `123.4`, as
  `Decimal.String` gives), `big.Rat` as `RatString`, and `big.Float` as
  `Text('f', -1)`.
- **Rendering budget.** Numbers too large to render cheaply render in a
  bounded or exact form: a `big.Int`, a `big.Rat` part or a decimal
  coefficient beyond 2^15 bits as `0x<first 8 bytes>…(~N digits)`; a decimal
  with an exponent beyond ±1024 as `<coefficient>e<exponent>`; a `big.Float`
  with a binary exponent beyond ±1100 or a precision beyond 1024 bits (4096
  when the blob carries the mantissa) as exact hex (`Text('x', -1)`), and
  beyond 2^15 mantissa bits as `~` plus bounded hex.
- **`Format` marks a guess.** A value decoded by content sniffing renders with
  its decoder's name and a question mark, as in `(time.Time?)
  2024-06-01T12:00:00Z`, so a guess never reads as an identification. Tabular
  cells leave the marker out.
- **`WithTimeFormat`** only sets the layout of the built-in `time.Time`
  decoder; it no longer registers a decoder.
- **A caller's decoder returning a pointer has it followed**: a `*string` is
  stored as the string, not as an address that changes from run to run. A
  panic in the `Error` or `String` method of what a decoder returns is now a
  decode failure (`DecodeErr`), not fmt's `%!v(PANIC=...)` text. `Format`
  normalizes a hand-built `Decoded` the same way, and shows the raw bytes
  when it has no usable text.

#### Formatting and JSON

- **`Format` and `FormatTo` render in one streaming pass**, in time linear in
  the output (sorting large maps adds a logarithmic factor) and memory that
  grows with the value, not the output. A 4000-deep linked list went from 30 s
  and 220 GB allocated to 0.3 s.
- **Names and text from the stream are escaped when printed.** Struct type and
  field names, collection type labels, interface and opaque type prefixes,
  opaque decoded strings, schema names, `Stats.Format` names, `diff.Format`
  type and field names, and tabular cells are printed bare when printable and
  Go-quoted otherwise, so a crafted stream cannot put terminal escape
  sequences or forged lines into the output. The AST and `TypeDecl.Name` keep
  the raw text.
- **`ToJSON` is a streaming encoder.** It no longer builds a `map[string]any`
  per node or probe-marshals opaque decoded values; apart from the fixes below
  and the new `keyTypeId` and `elemTypeId` keys, its output is byte-identical.
  Its error result is always nil. `gq -format json` and `jsonl` stream through
  `ToJSONTo`.
- **A hand-built opaque `Decoded` that is not a string, bool or number** is
  written by `ToJSON` as its `fmt.Sprint` text, as normalization would make
  it.
- **`Stats.Format`** reports `opaque values: N decoded (M guessed), K
  undecoded`.
- **`diff.Format`** writes a composite leaf on one line without collapsing
  runs of spaces inside its strings.

#### Comparison, diff and sorting

- **`sortval.SortMatches`** resolves each row's keys once and looks through
  every interface layer, not just one.
- **`gq -diff`** streams both inputs through `diff.DiffSeq` instead of
  collecting them, writing each delta as it is found.

#### Query

- **`query` treats a Go nil `Value` as `NilValue`** wherever it sits in a
  hand-built tree, the root included, as `Format`, `ToJSON` and `Walk` do; it
  used to be skipped as if missing.
- **Comparison literals.** Only sign-and-digits literals get exact integer
  handling. Other numbers `strconv.ParseFloat` accepts (hex floats, `Inf`) are
  compared exactly against integer fields after rounding the literal once,
  out-of-range literals (`1e400`, 400-digit integers) saturate instead of
  failing to parse, and `NaN` never compares true.
- **Projection columns are unwrapped** like every other result, so a column
  holding an interface value yields the concrete value.
- **`query.MustAll` panics name the deepest segment reached**, like `MustGet`:
  `... matched nothing at segment "C"`.

#### gq CLI

- **gq writes all output through one buffered writer** with a single flush
  point; printing the 1,500-order demo file went from 40,500 write syscalls to
  10.
- **`cmd/gq` is split** into `config.go` (flags and table-driven validation)
  and `modes.go` (one function per mode). Enumerated flag values such as
  `-schema-format` are validated before any input is read.
- **`gq.Pipeline` is built from iterator stages**; `Run`, `RunRender` and
  `RunTabular` are thin wrappers, and the duplicated sorted and unsorted loops
  are gone.

#### Decompression

- **`decompress.Reader(r, opts...)` takes options.** A seekable source (an
  `io.ReaderAt` and `io.Seeker`, such as a regular file) is read in place
  instead of being buffered.

#### Documentation

- **Snippet topic ids renamed** for cross-language consistency on
  codepuke.com, where one topic renders every port's variant (gobspect, gobts,
  pygob, gobdotnet) in one tabbed block: `encode-nested-struct` →
  `nested-struct`, `encode-interface` → `interface-values`, `encode-time` →
  `time-values`, in `example_stdlib_test.go` and `docs/03-wire-format.md`.
  gobspect's API-only topics are unchanged. codepuke.com must re-sync to pick
  up the new ids.
- **Snippet fixture data matches the cross-port contract**: `Point{X: 3, Y:
  4}` is the running struct, `encode-slice` uses `[]int{1, 2, 3}`,
  `encode-map` `{"one": 1, "two": 2}`, `nested-struct` a `Line` of two
  `Point`s, `interface-values` a `Box` holding a `Point` registered as
  `main.Point`, `stream-multiple-values` two points through one encoder, and
  `time-values` `2009-11-10T23:00:00Z`. New topics: `end-of-stream`,
  `encode-scalars` and `zero-fields-omitted`. Skipped by design:
  `define-schema`, `semantic-type`, `custom-marshaler` (covered by
  `gobencoder-type`) and `uuid-values` (it would add a uuid dependency).
- **Every page describes the current API**: the README, `docs/`, the gq README
  and `cmd/gq/docs/`, the package READMEs, the package doc comments,
  `CLAUDE.md` and `CONTRIBUTING.md`. The gq query-language page now covers
  glob classes, `*` crossing `/`, how `[a][b]|[c]` binds and gob's omitted
  zero fields, and every shell example quotes its wildcard queries.

### Fixed

#### Decoding

- **Nested interface values failed on valid stdlib streams.** A value such as
  `map[string]any{"a": map[string]any{"b": []any{1}}}` errored, or in skip
  mode came out as zero values with a nil error. Interface values are now
  decoded in place on the shared message reader, with the value length treated
  as advisory and the delimiter after each inline type definition skipped, as
  the standard library does. This also removes a quadratic copy per interface
  level.
- **Error wrapping was quadratic in nesting depth.** The depth-limit error was
  about 300 KB, with 10,002 `gob:` prefixes, and cost gigabytes to build; it
  is now one short line, built in constant memory per level.
- **Truncated data could surface as a bare `io.EOF`** and be mistaken for a
  clean end of stream.
- **Allocation followed the counts a stream announced.** Container
  pre-allocation multiplied with nesting depth (650 MB from a 30 KB stream);
  it is now capped at 64 elements per container and drawn from a per-value
  budget of one element per message byte. A struct type definition announcing
  up to 65,536 fields allocated them all before reading any, and a 5-byte
  length prefix allocated a 64 MiB body before reading it; field lists are now
  capped at the bytes remaining, and message bodies over 1 MiB are read in 1
  MiB chunks that grow as bytes arrive.
- **A rejected type definition could stay in the registry** used for value
  decoding while missing from `Stream.Types`.
- **After a fatal error, a further `Collect` or `Schema` resumed reading**
  from wherever the failure left the reader, decoding garbage or skipping a
  type definition.
- **`Values`, `Messages` and `Stats` panicked when a `Stream` was reused.**
- **`Stats` miscounted.** It counted only the first message of a value whose
  interface fields pulled in continuation messages, lumped every top-level
  scalar into one `type0 (struct)` entry, ignored the fields of structs inside
  top-level interfaces, and ordered `ByType` nondeterministically for types
  with equal counts and names.
- **A bad type definition spliced into a value's message was not fatal.** In
  strict mode the error was not sticky, so a second `Collect` decoded the
  continuation as a value; in skip mode the intact values after it were
  dropped one by one with a nil error.

#### Opaque types

- **Unnamed blobs starting `0x02` or `0x03` were rendered as big integers**,
  whatever they were: a `*time.Time` with a sub-minute zone offset (any
  pre-1900 Local Mean Time) became a 28-digit integer, about 1 in 125
  `*uuid.UUID`s became an integer or a rational, and an empty blob became `0`.
- **A `big.Float` blob could burn seconds to minutes of CPU** (a 49-byte
  stream took more than 8 s), and a 16 MiB `big.Int` over a minute; both now
  decode in milliseconds.
- **`time.Time` rendering matches `time.Time.Format`**: negative years
  (`-0001`, was `-001`), offsets between −60 s and 0 (`+00:00`, was `-00:00`),
  and instants near the int64 limits.
- **Decimals with an exponent beyond ±10000** (`1e10001`) were rejected; they
  now render.
- **Non-canonical blobs are rejected.** Non-canonical `big.Rat` blobs rendered
  as `-0` or `5/0`; they are now rejected, as are non-canonical `big.Int`s, a
  `big.Float` with an invalid rounding mode (which made `GobDecode` panic
  later) and inconsistent `time.Time` zone fields.
- **A `big.Int` of 16 MiB or more whose magnitude started `01 00 00 00`** was
  decoded as a `big.Rat`.
- **Decoder errors were discarded**; they are now reported in
  `OpaqueValue.DecodeErr`.
- **`WithRedactTypes` missed opaque values gob left unnamed**, such as a
  `*time.Time` field; it now also matches `DecodedBy`.
- **Opaque decoded text could be about 170 times the blob**: a six-byte
  decimal became 1,025 characters, so a 64 MiB message could keep gigabytes
  of text, and an 18-byte `big.Float` took 130 µs to render. Both are now
  bounded per byte of blob.
- **`CompareOpaque` on two `big.Rat` values with 4 MiB parts took 10 s**; it
  now takes milliseconds.
- **`time.Time` blobs with zone offsets of 24 hours or more were rejected**,
  though `MarshalBinary` writes any offset whose minutes fit an int16. A
  version-2 seconds byte outside −59..59, which it never writes, is now
  rejected. A guess still requires an offset under a day.
- **A caller's decoder could crash `Collect`.** Normalization ran outside the
  panic recovery, the recovery formatted the panic value with fmt (which
  panics again on a value whose `Error` panics), and an error whose `Error`
  panicked escaped too. All are now contained.
- **Docs claimed about 1 in 128 unnamed UUIDs is guessed to be a `big.Int`**,
  which cannot happen, since built-ins are tried only for their own encoding.
  The real collisions are documented and asserted by testdata/gen: a 16-byte
  `BinaryMarshaler` blob (a zoneless IPv6 `netip.Addr`, a ULID) is guessed to
  be a UUID, about 1 in 360 positive `big.Rat`s with a 16-byte blob to be a
  `time.Time`, and a time outside years 1 to 9999 with a sub-minute offset to
  be a `big.Int`. The name-cache caveat now covers map keys and values, array
  elements and pointer-slice elements, which gob also sends unnamed.

#### Formatting and JSON

- **`Format` was exponential** on maps whose keys render on several lines,
  since each key was re-rendered per nesting level, and on redacted subtrees,
  which `WithRedactKeys` and `WithRedactTypes` rendered in full to measure.
  Colored output of nested maps was quadratic.
- **`FormatSchema` was exponential** on anonymous types that refer to
  themselves or share sub-types (a 41-byte stream hung it), and dropped
  unnamed struct types (map keys and elements, array elements, the elements of
  slices of pointers), leaving fields typed by bare IDs.
- **Names from the stream could carry terminal escape sequences and forged
  lines** into `Format`, `FormatSchema`, `Stats.Format`, `diff.Format` and
  tabular output.
- **`Format` rendered NaN and infinities** as `NaN.0`, `+Inf.0` and `-Inf.0`.
- **`Format` ordered map entries whose keys render alike** (NaN keys, keys
  equal up to the `WithMaxBytes` cut, opaque keys with equal decoded text) by
  wire order, so equal maps could render differently.
- **A Go nil `Value`** (alone or inside an `InterfaceValue`) rendered as
  `?(unknown <nil>)`; it now renders as `nil`. `ToJSON` failed on one; it now
  writes a `nil` node.
- **`ToJSON` failed on values nested deeper than about 3400 levels**; it now
  handles anything the decoder accepts, up to its 10,000-level limit.
- **`ToJSON` replaced invalid UTF-8 in names with U+FFFD.** Type names, field
  names, key and element labels, `decodedBy`, `decodeErr` and `encoding` that
  are not valid UTF-8 are now base64 with a `<key>Encoding: "base64"` marker,
  and an invalid-UTF-8 string `decoded` gets `decodedEncoding: "base64"`, so a
  decoded string that merely looks like base64 is never ambiguous.
- **A NaN or infinite opaque `decoded` ignored `WithNonFiniteAsNull`.**
- **`Format` was cubic in depth on map keys** that render on several lines,
  and on keys that render alike. Every key was rendered whole into a string
  to sort by and copied again by every enclosing key, and ties were broken
  with `CanonicalKey` of whole subtrees. A 19.7 KB `map[*Node]int` chain 2000
  deep took 31 s, allocated 99 GB and wrote 40 MB; it now takes 12 ms and 4
  MB, and a key up to 256 bytes is rendered exactly once.
- **Inline-fit probes built indentation they never wrote**: a probe that
  stopped at a line break still closed every collection it was in, and grew
  its own indentation cache to the full depth each time.
- **`ToJSONTo` buffered a deep value's whole opening text**, flushing only
  when a node closed: a 9 KB stream nesting a slice type 9000 deep took 2.78
  GB under `gq -format json`. It now flushes at every member and bracket; a
  4000-deep stream went from 471 MB to 12 MB RSS.

#### Comparison, diff and sorting

- **Ordering was wrong and not transitive**: opaques compared by decoded text
  (`big.Int` 9 > 10, a time 5 s > 5.5 s), composites by `Format` text, numbers
  of different kinds through `float64`, and `Equal` and `Compare` disagreed on
  −0, on empty slices with different element types and on interface wrapping.
- **`gq -sort` on an `any` field** ordered 1, 100.0, 50, 2.5 as 2.5, 100, 1,
  50, grouping by interface type name before value.
- **`Comparer{Fold: true}` did not fold strings nested in composites.**
- **Map `Equal` was O(n²)**, and diff called it at every level; both are
  linear now, through a hash join on `Comparer.Key`.
- **`diff.Diff` ignored a change in an interface's concrete type**, so
  `Holder{Miles(5)}` → `Holder{Kilos(5)}` was no difference and `gq -diff`
  exited 0.
- **`diff` and `sortval` peeled only one interface layer.**
- **`diff` matched map keys by their rendered text**, which truncates bytes
  and conflates opaques; map deltas came out in Go map order, and repeated or
  NaN keys could be dropped.
- **`diff.ToJSON` and `StreamToJSON` rounded integers past 2^53** through
  `float64`; numbers are now exact (`18446744073709551615`).
- **`diff` JSON wrote invalid-UTF-8 names through `json.Marshal`**, which
  replaces each bad byte with U+FFFD, so two different names could come out
  alike. Such a name is now written as base64 with a `typeNameEncoding` or
  `nameEncoding` marker, the convention of the root `ToJSON`.
- **`ParseSortSpec` failed on `[A=x"y],B`**: its scanner toggled quoting at
  every `"`, even inside an unquoted pattern.
- **Comparison, keys and diff were superlinear in nesting depth** on maps
  whose keys tie or are composite. Comparing two maps sorted both entry
  lists, breaking ties with `Comparer.Key` of whole subtrees, and `Key`
  copied every member's encoding into its parent at each level. A 30 KB
  stream of NaN-keyed maps 500 deep took 2.8 s in `CompareValues` (22 s at
  1000); `Equal`, `Key`, `CanonicalKey` and `diff.Diff` were quadratic.
  Each call now canonicalizes every struct and map once, so all of them are
  close to linear: depth 1000 compares in about 1 ms.

#### Query

- **`query` unwraps nested interface values at every step**, not just one
  layer: navigation, filters, `..Name` descents, `[F=x]` string matches, map
  keys, and every `/` step of a projection column (`MustGet(item,
  "SKU,Meta/Owner")` with `Meta any`). A nil interface behaves as `NilValue`.
- **Integer segments keep their text**, so `"02134"`, `"-1"` and `"-0"` reach
  the string map keys spelled that way, and `Path.String()` reproduces them.
- **Quoted filter patterns may contain `!]` and `!!]`**; `[Note="x!]y"]` was
  mis-split.
- **Hex-float and `NaN` literals** are no longer treated as overflowed
  integers.
- **Chained descents (`..A..B`)** yield each node once instead of once per
  enclosing match, in linear time instead of C(depth, k).
- **Duplicate projection columns report both components**: `duplicate
  projection column "Zip": "Billing/Zip" and "Shipping/Zip" both end in it`.
- **`query/README.md` examples** `Orders[Discount!].Items` and
  `Orders[Status=?*].Customer` returned nothing, and the README claimed `Get`
  returns the shallowest match (it returns the first in pre-order). Every
  README example is now covered by a test.
- **Globs matched invalid UTF-8 inexactly.** `[F=\*\xff]` matched
  `"*�"` and not `"*\xff"`, while `[F=*\xff]` matched `"a\xff"`, and an
  invalid byte in a pattern also matched a real U+FFFD. A character is now a
  valid rune or a single invalid byte that equals only itself, and a property
  test checks the literal fast path against the general matcher.
- **Integer literals beyond 64 bits were rounded against floats**, so a float
  of exactly 2^64 passed `[F==18446744073709551617]`. They now compare
  exactly.
- **A filter after a descent yielded some nodes twice**: in `..B[B!!]`, a map
  found as `B` and its own entry keyed `B` both passed that entry on.

#### gq CLI and engine

- **`-diff` printed `+` and `-` inverted** relative to its documented
  direction.
- **Write errors on stdout** now exit 1 for `-count`, `-sum`, `-min`, `-max`,
  `-avg` and csv/tsv output, and are reported once (a failed csv run printed
  the error twice). A decode error is no longer lost when the final table
  flush also fails.
- **A broken pipe exits 0**, as documented, instead of 141 (SIGPIPE). With
  `-diff` output over 64 KiB, it exits 1 when the streams differ, not 0.
- **`-schema` and `-types` no longer retain every decoded value**; an 800 KB
  `.gz` reached 911 MB RSS.
- **`-diff` held both streams in memory** and printed nothing if either failed
  to decode at the end.
- **`-types` prints `[]`** instead of `null` for a stream with no type
  definitions.
- **`-diff -format jsonl` prints one compact line.**
- **`-null-on-miss` with csv or tsv** prints nothing instead of a `null` row.
- **Aggregation min and max degraded to `float64`** once the int64 sum
  overflowed (six IDs from 1600000000000000001 to …006 reported max = min =
  1600000000000000000); integer sums, minima and maxima are exact across the
  whole int64 and uint64 range.
- **The `gq.Pipeline` doc** no longer claims the zero value matches every
  value: `Index` 0 selects the first value only.
- **Docs**: the root README's gq examples (`gq --schema data.gob`, `gq
  .Orders.*.ID orders.gob`) did not work; `-sort-fold` was documented as
  Unicode case folding but lowercased; `-bytes literal` was documented as raw
  bytes; `-skip-errors` claimed only type-definition errors stay fatal, when
  framing and truncation errors do too.

#### Tabular output and decompression

- **`tabular` peels interface wrappers through every layer**
  (`gobspect.Unwrap`), not just one.
- **The partition separator's write error** is no longer dropped.
- **A zip archive on a pipe could exhaust memory** before `-read-limit`
  applied; buffering is now capped.
- **The docs claimed `Values` never reads past an early `break`.** Decoding
  stops at once, but a reader that is not an `io.ByteReader` is wrapped in a
  `bufio.Reader`, which reads ahead; the docs now say so, and how to avoid it.
- **A one-column CSV lost every row whose cell was empty.** `encoding/csv`
  writes a record of one empty field as an empty line, which CSV readers
  skip; such a record is now written as `""`. TSV is unchanged and
  documented: an empty line is how PostgreSQL writes that row too.

### Removed

- **`Inspector.RegisterDecoder` and `Inspector.RegisterUnnamedDecoder`**: use
  the `WithDecoder` and `WithUnnamedDecoder` options.
- **`ValueKind(v)`**: use `v.Kind()`.
- **`CompareValuesFold`**: use `Comparer{Fold: true}.Compare`.
- **`query.ProjectionTypeName`**: use `gobspect.ProjectionTypeName`.
- **The `uuid.UUID`, `decimal.Decimal`, `shopspring/decimal.Decimal` and
  `netip.*` decoder alias keys**, which no stream ever carried.
- **`testdata/generate.go`**, replaced by the `testdata/gen` module.
- **The eager duplicate evaluator in `query`**; `Get`, `All`, `Keys`,
  `MustGet` and `MustAll` all run on the single lazy walker. No exported API
  changed.

## v0.3.1

The logic that downstream frontends (notably the gobspect-mcp server) had been
reimplementing from `cmd/gq` is now public API. Everything is additive: no
existing signature changed or was removed.

### Added

- **`gq` subpackage** (`github.com/codepuke/gobspect/gq`) — the gq query
  engine as a library:
  - `Pipeline` drives a stream through the standard result flow (query →
    index → sort → offset → limit) into a `Sink`, with turnkey drivers
    `RunRender` (pretty/json/jsonl) and `RunTabular` (CSV/TSV). `RunTabular`
    reads the printer's heterogeneous mode and sorts per struct-type
    partition automatically in partition mode, so the partition-sort behavior
    can no longer diverge between frontends. Sink errors come back wrapped in
    `*SinkError` (transparent to `errors.Is`/`errors.As`), keeping output
    failures distinguishable from decode failures.
  - `Render` writes one `Value` in the gq output formats with the raw,
    compact, and color switches.
  - `Aggregate` reduces query matches (`count`, `sum`, `min`, `max`, `avg`)
    with exact `int64` arithmetic degrading to `float64` only on overflow or
    float input; non-numeric targets report `ErrNonNumeric`.
- **`decompress` subpackage** (`github.com/codepuke/gobspect/decompress`) —
  `decompress.Reader` transparently decompresses gzip, zstd, xz, bzip2, and
  single-file zip archives, detected by magic-byte sniffing rather than file
  extension; unrecognized input passes through unchanged. Brings zstd
  (`klauspost/compress`) and xz (`ulikunitz/xz`) module dependencies, used
  only by this subpackage (plus `dsnet/compress` as a test-only bzip2
  writer).
- **`Unwrap`** in the root package strips every `InterfaceValue` layer
  (normalizing a nil inner value to `NilValue`) — the recursive unwrap the
  comparison layer gained in v0.2.3, now exported for consumers.
- **`tabular.Printer.HeterogeneousMode`** accessor, so pipeline drivers can
  derive partition behavior from the printer itself.
- **`gq -read-limit N`** flag wiring the long-exposed `WithReadLimit` option
  into the CLI: caps decompressed bytes read from the input (default 0 = no
  limit). With compressed input the cap applies post-decompression, so a
  decompression bomb errors out early instead of exhausting memory.
- **`gq` reads zstd, xz, bzip2, and zip input** (previously gzip only), on
  stdin, `-f`, and `-diff` alike, via the shared `decompress` sniffing.

### Fixed

- **`gq -r` unwraps nested interface layers.** The raw-string check peeled a
  single `InterfaceValue`, so a doubly-wrapped string printed as a quoted
  pretty value instead of the bare string — the same defect class fixed in
  `Equal`/`CompareValues` for v0.2.3. The extracted renderer (and the
  aggregation layer's numeric coercion, which shared the single-level peel)
  now unwrap recursively via `Unwrap`.

### Test / infrastructure

- Two new fuzz targets: `decompress.FuzzReader` (magic sniffing and all five
  codecs over arbitrary bytes, with a passthrough byte-identity oracle) and
  `gq.FuzzRender` (rendering and pipeline over hostile decoded values).
  `FuzzGQ` gained `-read-limit` argument coverage.
- The `cmd/gq` behavioral suite runs unmodified against the extracted engine
  — the extraction is behavior-preserving by that proof. Two white-box tests
  of moved helpers were ported: the `printValue` ANSI-color test now drives
  `gq.Render`, and the `formatFloat` int64-boundary test moved to the gq
  package.

## v0.2.3

### Fixed

- **`Equal` and `CompareValues` are reflexive for nested interface values.**
  Both peeled a single `InterfaceValue` layer before dispatching, so a value
  wrapped more than once — `InterfaceValue{Value: InterfaceValue{…}}`, which
  gob streams do produce — reached no case in the comparison switch and fell
  through to "not equal", even when compared against itself. `diff` inherited
  the fault and reported phantom differences between identical values. The
  same hole existed for an `InterfaceValue` holding a nil inner value; it now
  normalises to `NilValue`.
- **`CompareValues` no longer contradicts itself by nesting depth.** Interface
  type names were ignored at the top level but honored one level down, because
  composite values fall back to comparing `Format` output and `Format` renders
  the `(TypeName)` prefix. The same pair of values could compare equal or
  unequal depending only on how deeply they sat.

### Changed

- **An interface's concrete type name now participates in comparison.**
  `Equal` previously documented that an `InterfaceValue`'s `TypeName` was
  disregarded. For struct concretes that was harmless — the inner
  `StructValue.TypeName` already told `Dog` from `Cat` — but for named scalar
  types it is the only surviving distinction: `Miles(5)` and `Kilos(5)` both
  decode to `InterfaceValue{Value: IntValue{5}}`, and they compared equal.
  Values that differ only by the concrete type stored in an interface are now
  reported as different.

  A one-sided wrapper is still unwrapped, so a value read through an interface
  continues to equal the same value read directly.

### Added

- **`Comparer`**, a configurable comparison front end. `Comparer.Equal` and
  `Comparer.Compare` take the same arguments as the package-level functions,
  which are now shorthands for the zero value (and `Comparer{Fold: true}`).
  - `IgnoreInterfaceTypeName` restores the previous behavior, uniformly at
    every nesting depth. Set it when diffing streams from different builds of
    the same program: `TypeName` holds the fully-qualified type, so a module
    path change or package move otherwise makes every interface-typed field
    read as modified.
  - `Fold` selects case-insensitive string comparison, and composes with
    `IgnoreInterfaceTypeName` rather than excluding it.

### Test / infrastructure

- **Six new fuzz targets** covering previously unfuzzed surface: value
  rendering and JSON serialization (`FuzzRender`), comparison and diffing
  (`FuzzCompareDiff`), path evaluation over decoded streams (`FuzzQueryEval`),
  CSV/TSV output (`FuzzTabular`), sort-spec parsing and sorting
  (`FuzzSortval`), and the `gq` CLI end to end including gzip sniffing
  (`FuzzGQ`). Targets assert real properties — rendering determinism, JSON
  validity, ordering antisymmetry, permutation-preserving sorts, and
  rectangular CSV output — rather than only checking for panics.
- **`FuzzDecode` extended** to drive `Stream.Messages`, `Stream.Stats`, and
  the type-table accessors, and to repeat every pass with
  `WithSkipCorruptValues` enabled so the resync path is exercised.
- **`FuzzORGroups` made reproducible**: its alternative-shuffling step drew
  from the global `math/rand` source, so a commutativity failure need not
  reproduce from its saved corpus entry. It is now seeded from the input
  expression.
- A three-hour, nine-target fuzzing campaign found both defects above.
  Baselines are recorded at the top of each target's file.

## v0.2.2

### Fixed

- **`query`: signed integer filter literals compare correctly against uint
  fields.** `+`-prefixed literals (`[U==+5]`) and negative zero (`[U<=-0]`)
  were treated as below the uint64 range, silently inverting comparisons;
  `+`-prefixed literals above `MaxInt64` (`[M==+18446744073709551615]`) never
  matched.
- **`query`: element filters on empty collections yield nothing.** An empty
  slice, array, or map was mistaken for a scalar and tested as a predicate, so
  `Empty[Field!!]` wrongly yielded the empty container itself.
- **`query`: `MustGet` panic messages render the failing filter operator as
  written.** `!!`, `!=`, `!~`, `==`, `<`, `>`, `<=`, and `>=` all previously
  displayed as `=`; quoted patterns are now re-quoted.
- **`query`: `SchemaAt` accepts filter-as-predicate paths the runtime
  resolves.** A filter on a non-collection type (e.g. `[ID!]` on a struct
  root) now returns the type unchanged instead of a "not a collection" error.
- **`gq`: float aggregation results landing exactly on 2^63 print correctly.**
  The integer fast path in `-sum`/`-min`/`-max`/`-avg` output relied on an
  out-of-range float→int64 conversion, printing `9223372036854775807` (off by
  one, and platform-dependent) instead of `9.223372036854776e+18`.
- **`gq`: `-index` values below -1 are rejected** with a usage error instead
  of silently behaving like "all values".
- **`gq`: an accidentally committed 3.6 MB `cmd/gq/gq` binary was removed**
  from the repository and is now gitignored.

### Documentation

- `gq` README: the `[Field~pattern]` filter was documented as a substring
  match; it is a collection-contains match (slice/array/map with an entry
  matching the glob). The filter table now also covers `!!`, `!=`, `!~`, and
  the ordering comparisons, and the aggregation section notes that gob's
  omitted zero-valued fields are skipped by `-avg`/`-min`/`-max`.

## v0.2.1

### Security / robustness

The decoder now upholds its "never panics, never over-allocates on untrusted
input" contract against several crafted-stream attacks:

- **Recursion depth is bounded.** A self-referential type definition could
  previously drive value decoding (and `Schema()`) into unbounded recursion,
  crashing the process with an unrecoverable stack overflow. Both now enforce
  a depth limit.
- **Element and byte counts are bounded by the message body.** Slice, map,
  array, `[]byte`, string, and opaque lengths are validated against the bytes
  actually available and grown incrementally, so a tiny message can no longer
  force a multi-gigabyte allocation.
- **Type IDs are validated.** Definitions for reserved (builtin) IDs and
  duplicate redefinitions are rejected, matching the stdlib decoder — they
  could otherwise make `TypeByID`/`Schema` disagree with how values decode.
- **Opaque decoder panics are contained.** A registered decoder that panics on
  hostile input now degrades to raw-bytes display instead of taking down the
  caller.
- **Trailing bytes after a value are reported** rather than silently ignored.

### Fixed

- **shopspring/decimal.Decimal was decoded with the wrong byte order.** The
  4-byte exponent is at the *front* of the blob, not the end; real decimal
  values previously mis-decoded or errored. Extreme exponents are now rejected
  instead of panicking or allocating gigabytes. A fixture generated by the real
  library guards the layout.
- **Opaque decoders now match the bare wire type name.** `time.Time`,
  `uuid.UUID`, `decimal.Decimal`, and the `netip.*` types are keyed under the
  unqualified name gob actually emits (`Time`, `UUID`, `Decimal`, `Addr`, …),
  so interface-wrapped values decode; qualified aliases are kept.
- **`Format` no longer re-renders subtrees per nesting level**, which made
  deeply nested values take exponential time (an effective hang past ~40
  levels). Redaction width is now measured from the plain rendering, so ANSI
  color codes no longer inflate the number of fill characters.
- **`ToJSON` no longer fails the whole document on NaN/±Inf floats.** They
  serialize as `"NaN"`/`"+Inf"`/`"-Inf"` by default, or `null` under the new
  `WithNonFiniteAsNull` option (`gq -nonfinite null`). Non-UTF-8 string values
  are base64-encoded instead of being corrupted to U+FFFD.
- **`Equal` treats NaN as equal to NaN** so a value equals itself and self-
  diffs are empty; `CompareValues` orders NaN totally (below all numbers) and
  gives `ComplexValue` a proper numeric ordering slot instead of comparing it
  by formatted-string.
- **`diff` distinguishes map keys that format identically** (e.g. `int(1)` vs
  `uint(1)`), so a real change is no longer reported as "no difference"; long
  one-line diff values truncate on a rune boundary.
- **`tabular` union mode now emits one rectangular table** (buffered until
  `Flush`) instead of a mid-file header and ragged rows; scalar rows honor the
  heterogeneous-type mode; interface-wrapped `[]byte` cells honor the
  configured bytes format.
- **Various decoder edge cases**: `big.Rat`/`big.Float` no longer panic or
  over-allocate on 32-bit platforms or extreme exponents; out-of-range
  `time.Time` nanoseconds are rejected rather than rendered as garbage.

### `query`

- **`Get` now returns the first match of `All` in document order.** A fan-out
  segment (`*` or a filter) previously committed to the first element before
  evaluating the rest of the path, so `Get(root, "Items.*.Name")` failed when
  the first item had no `Name` even though later items did (common with gob,
  which omits zero-valued fields). `..` descent already behaved this way; all
  segment kinds now agree, and evaluation is lazy (stops at the first match).
- **`Get` results are unwrapped from `InterfaceValue`,** matching `All`. The
  same path previously returned the wrapper from `Get` but the inner concrete
  value from `All`.
- **`SchemaAt` supports wildcard descent (`..[Filter]`).** Filters following a
  wildcard descend are now resolved as per-node predicates — matching the
  runtime — instead of erroneously extracting element types twice, which made
  every `..[Filter]` path fail with "no candidate types match segment".
- **Numeric filters are exact across the full int64/uint64 range.** Integer
  patterns near or beyond the 2^63/2^64 boundaries (e.g.
  `[ID==9223372036854775808]`) previously fell into a float64 comparison that
  collapsed adjacent large integers, producing false matches and misses.
  Float comparison is now used only for `FloatValue` fields and float-syntax
  literals.
- **Interface-keyed maps are navigable.** Keys of a `map[any]T` arrive wrapped
  in `InterfaceValue`; path segments, filter field lookups, `[Field~pattern]`
  key matching, and `Keys` now unwrap them, so string keys behave like
  `map[string]T` keys.

### `gq`

- **Conflicting or ignored flag combinations are now rejected** (exit 2)
  instead of silently ignored — e.g. `-count -sum`, `-stats -format csv`,
  `-diff -schema`, or mode flags combined with flags they don't use.
- **`-h`/`-help` prints usage to stdout and exits 0** (previously exit 2).
- **Aggregations keep int64/uint64 precision**, degrading to float64 only when
  a float appears or an accumulator overflows, so summing large integer IDs no
  longer silently rounds.
- **gzip auto-detection is content-based for files too** — a gzipped `-f`/
  `-diff` input is decompressed regardless of its extension.
- **`-nonfinite strings|null`** selects the JSON rendering of non-finite
  floats; `-max-bytes` rejects negative values; output write errors on the
  diff/schema/types/stats paths are reported instead of dropped.

### Dependencies

- `golang.org/x/term` 0.42.0 → 0.45.0, `golang.org/x/sys` 0.43.0 → 0.47.0;
  `x/term` promoted to a direct dependency.

## v0.2.0

### Breaking

- **`sortval.SortSpec.Desc bool` is replaced by per-key directions.** `Keys`
  is now `[]SortKey`, where `SortKey` is `{Field string; Desc bool}`, so a
  single spec can mix ascending and descending keys (e.g. `Name,Score:desc`).
  The signature of `ParseSortSpec` is unchanged except for the meaning of the
  third argument: `desc` is now the **default direction** applied only to keys
  with no explicit `:asc`/`:desc` suffix.
- **`gq -sort-desc` is now "default direction"**, not a hard override.
  Combine it with per-key `:asc` suffixes to mix directions.
- **Error messages from `Stream.Values()` and `Stream.Messages()`** are now
  wrapped with `gob: message N at offset B: …` prefixes. Tools that string-
  match against the previous error text will need to update.

### Added

- **`gq -diff PATH`** — structural diff against another `.gob` file, aligned
  by index. Exits 1 when any position differs, 0 otherwise. Pairs with
  `-format json` for a machine-readable delta tree.
- **`gq -stats`** — stream-level summary: message counts, body bytes, per-
  type record counts and byte consumption, struct field presence rates, and
  opaque decoder coverage. `-format json` emits the same data as JSON.
- **`gq -format jsonl`** — one compact JSON value per line, ideal for piping
  into `jq` without materialising the whole stream.
- **`gq -schema-format json`** — machine-readable schema output (array of
  type declarations with `name`, `kind`, `fields`/`target`/`annotation`)
  for downstream tooling.
- **`gq -skip-errors`** — continue past value-decode failures instead of
  aborting; the skip count is available via `Stream.SkipCount()`.
- **`gq -count`, `-sum`, `-min`, `-max`, `-avg`** — single-pass aggregators
  over the query match set. Numeric aggregators take a path expression
  relative to each match.
- **`gq -sort Name:asc,Score:desc`** — per-key sort directions alongside
  the existing multi-key sort.
- **Per-partition sort for `gq -hetero partition`** — the documented-but-
  unimplemented feature now sorts within each partition independently and
  emits partitions in arrival order.
- **`gobspect.Equal(a, b Value) bool`** — strict structural equality that
  complements `CompareValues`. Kind-for-kind only; no cross-numeric coercion.
- **`gobspect.MessageInfo` + `Stream.Messages()`** — iterator yielding one
  `MessageInfo` per length-prefixed frame (offset, body length, type ID,
  raw body), without forcing a full value decode. Enables size profiling
  and stream indexing.
- **`gobspect.WithSkipCorruptValues(bool)`** — Inspector option pair for the
  CLI's `-skip-errors`; type-definition errors remain fatal to keep the
  type registry consistent.
- **`Stream.Stats() (*Stats, error)`** + `Stats.Format`, `Stats.JSON`,
  `Stats.JSONIndent` — single-pass population-level statistics over a
  stream.
- **`Schema.JSON()` and `Schema.JSONIndent()`** — machine-readable schema
  rendering; mirrors the new `gq -schema-format json` output.
- **Static recursive-descent in `query.SchemaAt`** — `..Name` expressions
  are resolved by widening the search to every reachable type and returning
  the sorted, pipe-joined union of distinct result types (e.g. `int|string`).
  Previously this returned an error.
- **Built-in opaque decoders for `net/netip.Addr`, `netip.Prefix`,
  `netip.AddrPort`** — BinaryMarshaler blobs decoded via stdlib
  `UnmarshalBinary`, stored in `OpaqueValue.Decoded` as canonical strings
  so the Value AST stays free of inspected types.
- **New `gobspect/diff` subpackage** — `Diff`, `DiffStreams`, `Delta` AST
  (Added/Removed/Changed/StructDelta/MapDelta/SliceDelta/ArrayDelta), plus
  text and JSON renderers. The `gq -diff` flag is the CLI surface.
- **Colorized diff output** — `diff.ColorScheme`, `diff.ANSIColorScheme`, and
  `diff.WithColor` mirror the existing `gobspect.WithColor` pattern. `gq -diff`
  auto-enables ANSI color when stdout is a TTY; `-color` / `-no-color` force
  either mode. JSON diff output stays plain.

### Changed

- **`gq -sort-desc`** semantics moved from "flip every key" to "default for
  keys without `:asc`/`:desc`", enabling mixed-direction sorts.
- **Error reporting** now includes message index and byte offset for every
  value-level and framing-level decode failure (see Breaking).
- **`Inspector.WithReadLimit(0)` handling** is clarified: the byte counter
  is always active (it powers `MessageInfo.Offset` and error diagnostics);
  the zero limit simply disables the ceiling check.
- **`gobspect.Style.apply` renamed to `Style.Apply`** so other subpackages
  (notably `diff`) can render through the shared style type. Internal-only
  rename; no deprecation shim.

### Fixed

- **`time.Time` sub-minute negative-offset round-trip** now recovers the
  original zone offset. The stdlib's `time.UnmarshalBinary` reads byte 15 of
  the version-2 payload as `uint8`, losing the sign for values like `0xFE`.
  Our clean-room decoder reads it as `int8` and returns the correct offset —
  the decoder deliberately diverges from the stdlib bug, which was fixed
  upstream in Go 1.27.

### Test / infrastructure

- Coverage raised on previously-untested public API: `ParseBytesFormat`,
  `Schema.TypeByName`, `Stream.Stats`, `Stats.Format`, `Stats.JSON`,
  `Stats.JSONIndent`, the diff package's formatters, and per-feature CLI
  integration tests for all new flags.
- All v0.2.0 features land with behavior tests; no deprecation shims are
  maintained for pre-0.2 callers because the project has no external users
  yet.

## v0.1.0

Initial release.
