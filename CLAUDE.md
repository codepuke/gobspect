# Project: gobspect

A decode-only introspection library for Go's `encoding/gob` wire format. It reads arbitrary gob streams without requiring the original Go types and produces a structured AST and human-readable output.

## PRD.md Execution

ALWAYS check off each box as the tasks are completed.

When asked to implement a PRD.md:
1. Read the full PRD file before spawning any agents
2. Implement features in the order they appear — dependencies flow top to bottom
3. Spawn each feature as an isolated Agent invocation
4. Do not spawn the next Agent until the current one completes with passing tests
5. After all features complete, run `go test ./...` and report results

## Key Design Decisions

- **Decode only.** No encoding support. Do not add encoding functionality.
- **Opaque type decoders don't leak inspected types through the AST.** The Value AST (`types.go`) must never expose `time.Time`, `big.Int`, `uuid.UUID`, or similar through field types. `OpaqueValue.Decoded` is `any` and holds formatted strings or primitive Go values only — never stdlib or third-party wrapper types. This lets consumers read the AST without depending on the original Go types.
  - **Stdlib imports are allowed in `builtins.go`** when they aid correctness (e.g., `big.Float.GobDecode`) or simplify formatting (e.g., `time.FixedZone` + `time.Format`). The stdlib is always available to consumers, so using it internally adds no dependency burden.
  - **Third-party imports of inspected types are forbidden.** Never import `github.com/google/uuid`, `github.com/shopspring/decimal`, or similar — reimplement their wire formats. This keeps `go.mod` minimal and protects decoders from the upstream type being removed, renamed, or having its wire format drift.
  - `decode.go`, `valuedecode.go`, and `wire.go` should remain free of inspected-type imports even from stdlib — those files decode the wire format itself, not opaque blobs, and have no reason to touch inspected types.
  - Presentation layers (`format.go`, `json.go`) and test code may import inspected types when needed.
- **Two-layer output:** a structural `Value` AST that preserves all wire information, and a `Format()` function for human-readable rendering. Never discard wire information in the AST to make formatting easier.
- **Extensible opaque decoding.** Users pass `DecoderFunc`s to `New` with the `WithDecoder` (by name) and `WithUnnamedDecoder` options. A `DecoderFunc` gets an `OpaqueInfo` (wire name, enclosing interface name, type ID, encoding) and the raw bytes. Names are hints, not facts: every decoder validates the content and returns an error for bytes it does not recognize, so the blob falls through to the next candidate. The caller's decoders run before the built-ins, which are found by interface name (that built-in alone, since the name is reliable), otherwise by wire name, otherwise, for a blob with no wire name, by content alone; `WithoutBuiltins` disables them. An `Inspector` is immutable once `New` returns: never add a method that changes one.

## Architecture

Read `docs/04-architecture.md` for the full design. In brief:

- `doc.go` — package-level godoc comment, and the `go:generate` line that regenerates the fixtures
- `decode.go` — `Inspector`, `New` and the decode options; the one message loop (`decoder.next`) behind every `Stream` accessor: framing, type-definition registration, value dispatch
- `stream.go` — `Stream`: `Values`, `Messages`, `Collect`, `Schema`, `Types`, `TypeByID`, as projections of that loop; single use (`ErrStreamConsumed`) and sticky fatal errors
- `valuedecode.go` — value decoding: primitives, structs, maps, slices, arrays, opaques, interfaces; the depth limit and pre-allocation budget
- `wire.go` — the `[]byte` cursor and wire primitives (varint, type ID, wireType struct decoding)
- `errors.go` — `DecodeError`, `ErrStreamConsumed`, and the value paths a `DecodeError` reports
- `types.go` — Value AST node types (StructValue, MapValue, OpaqueValue, etc.), `Kind`, `TypeKind`, `OpaqueEncoding`, `TypeInfo`, `MessageInfo`, `Unwrap`, `ProjectionTypeName`
- `walk.go` — the `Children` and `Walk` iterators, with `Step` and `Path`
- `registry.go` — `DecoderFunc`, `OpaqueInfo`, the decoder options, and the opaque lookup order (caller's decoders, then built-ins by name, then by content)
- `builtins.go` — the built-in opaque decoders: strict parsers, renderers within a time budget, `CompareOpaque`
- `format.go` — human-readable rendering of Value trees, `FormatScalar`, redaction and color
- `schema.go` — `FormatSchema` and `Schema` rendering, Go-style and JSON
- `json.go` — `ToJSON`, `ToJSONIndent`, `ToJSONTo`: a streaming encoder driven by `Walk`
- `stats.go` — `Stream.Stats`
- `compare.go` — `Comparer` (`Equal`, `Compare`, `Key`), the one structural total order; `Equal` and `CompareValues`
- `canonical.go` — `CanonicalKey`, the injective structural key
- `internal/escape` — the escaper for names and text from the stream, used by every renderer; `internal/jsoncheck` — a JSON validator without `encoding/json`'s depth limit, for tests; `internal/valuegen` — random `Value` trees for property and fuzz tests
- Subpackages: `query/` (path navigation), `diff/` (structural diff), `sortval/` (sorting by query paths), `tabular/` (CSV/TSV), `decompress/` (magic-byte decompression), `gq/` (the gq engine as a library: pipeline, rendering, aggregation)
- `cmd/gq` — the CLI: `config.go` holds the flags and the table-driven validation, `modes.go` one function per mode; `cmd/demo` — a sample-data generator
- `testdata/gen` — a nested module that generates the fixtures and tests the built-in decoders against the real types (see Testing Conventions)

## Code Style

- Standard Go conventions. Run `gofmt`, `go vet`, `staticcheck`.
- Error messages start lowercase, no trailing punctuation, and include context: `"decoding struct field %q: %w"`.
- No panics in library code. All errors returned. Use `fmt.Errorf` with `%w` for wrapping. Exception: the `query` package's string-taking convenience functions (`Get`, `All`, `AllSeq`, `Keys`, `MustGet`, `MustAll`) panic on syntactically invalid path expressions, following the Go `regexp.MustCompile` convention; `MustGet` and `MustAll` also panic when the path matches nothing. Use `Parse` + path-typed functions (`GetPath`, `AllPath`, etc.) when you need error-based handling.
- Comments on exported types and functions follow godoc conventions.
- Assume Go 1.26 or later: Avoid `interface{}` in new code; use `any`. Use generics when appropriate. When helpful, use new with the new feature that allows its operand to be an expression, e.g. `new(yearsSince(born))`.
- Prefer the `slices` and `maps` standard library packages over hand-rolled helpers. Use `slices.Contains`, `slices.SortFunc`, `maps.Keys`, etc. instead of writing equivalent loops or utility functions.

## Testing Conventions

- Use `github.com/stretchr/testify` for assertions.
- Table-driven tests with `t.Run()` subtests.
- Separate success and failure test functions when it reduces complexity.
- Gob test fixtures are written by `testdata/gen`, a nested module with its own `go.mod` (it requires `github.com/google/uuid` and `github.com/shopspring/decimal`, which the library must not). Regenerate with `go generate` in the repository root (or `go -C testdata/gen run .`); the output is deterministic, so regenerating changes no fixture unless the generator changed. Never edit a fixture by hand.
- `go test ./...` in the root does not reach the nested module. Run its tests with `go -C testdata/gen test ./...` (also `vet` and `staticcheck`) whenever you touch opaque decoding or fixtures: they check every fixture is current and compare the built-in decoders with the real types in every shape gob can give them, each shape in a fresh process because gob caches type names process-wide.
- Test files live alongside the code they test, named for what they test. Fixture `.gob` files live in `testdata/`.
- Fuzz targets live beside the code they exercise, mostly in `*fuzz*_test.go` files (`FuzzDecode`, `FuzzDecodeDifferential`, `FuzzPresent`, and one per subpackage); inputs that once failed are kept under each package's `testdata/fuzz/`.
- Golden file tests for formatter output: `testdata/*.golden` files compared with `testify` assertions.

## Wire Format

Read `docs/03-wire-format.md` for the full reference. Key points:

- Negative type IDs = type definitions. Positive = values.
- Type IDs are session-scoped. Build a fresh registry per stream.
- Bootstrap types (wireType, structType, etc.) have hardcoded IDs 16-23.
- Structs use sparse field encoding with deltas. Zero-valued fields are omitted.
- Non-struct top-level values are wrapped in a synthetic single-field struct.

## Opaque Types

Read `docs/02-opaque-types.md`. Key points:

- `TextMarshalerT` blobs are always UTF-8 strings. One universal handler, no decoder lookup.
- `GobEncoderT` and `BinaryMarshalerT` require per-type decoders.
- Built-in decoders: `time.Time`, `math/big.Int`, `math/big.Rat`, `math/big.Float`, `uuid.UUID` (google, gofrs and satori), `shopspring/decimal.Decimal`, `net/netip.Addr`/`Prefix`/`AddrPort`. Each renders exactly what the real type's `String`/`Format`/`Text` does, within a rendering budget; past it, a bounded or exact-hex form.
- Gob's names are hints, not facts: the wire name is the bare type name or empty (always empty for pointers, map keys and values, array elements and elements of slices of pointers, and for every value once the writing process has first encoded the type in one of those shapes, other than a pointer field), and any package's `Addr` arrives as `Addr`. Only an enclosing interface's `gob.Register` name is reliable. So every built-in must validate strictly, accepting only bytes the real encoder emits, and unnamed blobs are matched by content and marked `Guessed`.
- `OpaqueValue.DecodedBy`/`Guessed`/`DecodeErr` record provenance. `Decoded` holds only strings, bools and predeclared numbers; `normalizeDecoded` enforces that for user decoders.
- `CompareOpaque` orders two values decoded by the same built-in by the value they encode, working from `Raw`. Never put a structured value in `Decoded` to make it orderable.
- Unknown opaque types: store raw bytes in `OpaqueValue`, format as hex with type name prefix.

## Common Tasks

### Adding a new built-in opaque decoder

1. Document the binary format in `docs/02-opaque-types.md`.
2. Add an entry to the `builtins` table in `builtins.go`: its `DecodedBy` name (the `gob.Register` name of the value type), encoding, bare wire name, the `*pkg.T` pointer name, a strict parser that rejects anything the real encoder cannot produce, a renderer that stays within the rendering budget, and, if the type has an order, a compare function. Set `sniff` only if the format is distinctive enough to guess from content; its position in the table is its sniffing order.
3. Add parse, render, rejection and budget tests in `builtins_test.go`, and lookup cases in `registry_test.go`.
4. Add the type to the samples in `testdata/gen/shapes_test.go` and a random differential test in `testdata/gen/differential_test.go`, and a fixture to `testdata/gen/main.go` if a test needs one. Run `go -C testdata/gen test ./...`.
5. Add a formatter golden test if the rendering is new.

### Implementing a new Value node type

1. Add the struct to `types.go` with the `gobValue()`, `Kind()` and `TypeID()` methods, and a `Kind` constant with its name in `valueKindNames`.
2. Produce it in `valuedecode.go`'s value dispatch.
3. Give it children in `walk.go` if it has any, and handle it in the switches over every kind: `format.go`, `json.go`, `canonical.go`, `compare.go`, and `internal/valuegen`.
4. Add tests for decoding, formatting, JSON, comparison and traversal.

## Things to Watch Out For

- The `debug.go` in the Go standard library's `encoding/gob` package is a useful reference implementation of a standalone gob reader. Study it but do not copy from it — write clean-room implementations.
- Gob's varint encoding is NOT the same as `encoding/binary` varints. Gob uses its own scheme (see `docs/03-wire-format.md`).
- Struct field deltas are 1-based and represent the gap from the previous field index, not absolute positions.
- `[]byte` is a special case: it's a builtin type (ID 5), NOT a slice of uint8 with a sliceType definition.
- Interface values contain an embedded type sequence — the decoder must handle recursive type definitions mid-value. At the top level a definition ends the message and the value continues in a later one; inside another interface's value, each definition is followed by a length prefix to skip. The interface value's length is advisory, so decode the value in place on the shared message cursor, as the stdlib does.
- Go 1.26+ removed TextMarshaler support from gob. Streams from older Go versions may still use `TextMarshalerT`, but new streams encode those types as plain structs.
- An opaque type's `CommonType.Name` is the bare type name for a value (`Time`, even in a plain struct field or a `[]time.Time`) and empty for a pointer (`*time.Time` field, top-level `Encode(&t)`), a map key or value, an array element, and an element of a `[]*time.Time`. gob caches names process-wide: once a process first encodes a type through a top-level pointer, a pointer in an interface, a map, an array or a slice of pointers, it sends that type unnamed everywhere. Tests that assert wire names must encode in a fresh process (see `testdata/gen`); in the root package, gob-encoded stdlib values may arrive named or not depending on test order.
- The per-message size limit is 64 MiB (1<<26). The struct field count limit is 65536. Slice/map/array element count limit is 1<<30. Value nesting is limited to 10000 levels by default (`WithMaxDepth` changes it). None of these counts may drive an allocation on its own: a container pre-allocates at most 64 elements from a per-value budget of one element per message byte, field lists are capped at the bytes remaining, and message bodies over 1 MiB are read in chunks. `FuzzDecode` checks that a decoding pass allocates at most 256 × the input size plus 2 MiB.
