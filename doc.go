// Package gobspect is a decode-only introspection library for Go's
// encoding/gob wire format. It reads arbitrary gob streams without requiring
// the original Go types, producing a structured [Value] AST and human-readable
// output via [Format].
//
// # Basic usage
//
//	ins := gobspect.New()
//	stream := ins.Stream(r)
//
//	for v, err := range stream.Values() {
//	    if err != nil {
//	        log.Fatal(err)
//	    }
//	    fmt.Println(gobspect.Format(v))
//	}
//
//	// stream.Types() now contains every type encountered
//
// To collect all values at once:
//
//	values, err := ins.Stream(r).Collect()
//
// # Value AST
//
// [Stream.Values] returns an iterator over [Value] nodes. Each [Value] is one
// of the concrete node types listed below; use a type switch to dispatch on them,
// or [Value.Kind] when only the node kind matters:
//
//   - [StructValue] — a gob struct with named [Field] entries
//   - [MapValue] — a gob map with [MapEntry] key/value pairs
//   - [SliceValue] — a gob slice
//   - [ArrayValue] — a gob array
//   - [IntValue], [UintValue], [FloatValue], [ComplexValue] — numeric scalars
//   - [BoolValue] — a boolean
//   - [StringValue] — a string
//   - [BytesValue] — a []byte
//   - [InterfaceValue] — an interface value carrying a concrete type name and inner [Value]
//   - [NilValue] — a nil pointer or nil interface
//   - [OpaqueValue] — raw bytes produced by GobEncoder, BinaryMarshaler, or TextMarshaler,
//     with an optional best-effort decoded form in the Decoded field
//
// [Children] yields a node's direct children and [Walk] visits a whole tree,
// each with the [Step] or [Path] that reaches every node, so code that only
// needs to visit nodes does not repeat the per-type logic.
//
// # Type metadata
//
// [Stream.Types] returns [TypeInfo] for every type definition in the stream as
// the stream is consumed. By the time a value is yielded by [Stream.Values],
// all type definitions it references are already present in [Stream.Types] and
// all [TypeRef.Name] fields are resolved. [Stream.TypeByID] provides O(1) lookup
// by stream-scoped type ID.
//
// [Stream.Schema] drains the stream and returns all type definitions formatted
// as a [Schema].
//
// # Looking up types during iteration
//
//	stream := ins.Stream(r)
//	for v, err := range stream.Values() {
//	    if err != nil { log.Fatal(err) }
//	    sv, ok := v.(gobspect.StructValue)
//	    if !ok { continue }
//	    ti, ok := stream.TypeByID(sv.TypeID())
//	    if ok {
//	        fmt.Printf("type %s has %d fields\n", ti.Name, len(ti.Fields))
//	    }
//	}
//
// # Opaque types
//
// Types that implement GobEncoder, BinaryMarshaler, or TextMarshaler are
// represented as [OpaqueValue]. Built-in decoders render common types
// exactly as the types themselves do:
//
//   - time.Time
//   - math/big.Int, math/big.Rat and math/big.Float
//   - github.com/shopspring/decimal.Decimal
//   - UUID types from github.com/google/uuid, github.com/gofrs/uuid and
//     github.com/satori/go.uuid
//   - net/netip.Addr, Prefix and AddrPort
//
// Gob names opaque types unreliably, and never names a pointer, a map entry
// or an array element, so a built-in is found by the name of the interface
// the value arrived in, by the bare type name on the wire, or, for an
// unnamed blob, by validating its content, which [OpaqueValue.Guessed]
// reports. Pass [WithDecoder] and
// [WithUnnamedDecoder] to [New] to decode your own types; they run before
// the built-ins, which [WithoutBuiltins] disables. TextMarshaler blobs are
// always decoded as UTF-8 strings. [CompareOpaque] orders decoded numbers
// and times by value.
//
// # Formatting
//
// [Format] renders any [Value] as a human-readable string. [FormatTo] writes
// the same output to an [io.Writer] and propagates write errors. Structs are
// always indented; maps, slices, and arrays are inlined when their one-line
// form fits in 72 runes ([WithInlineWidth]) and indented otherwise. Map
// entries are sorted by key for deterministic output. Use [WithIndent],
// [WithMaxBytes], and [WithRawOpaques] to adjust the output. Names and
// strings from the stream are escaped as they are written, so a crafted
// stream cannot put terminal escape sequences into the output.
//
// [ToJSON], [ToJSONIndent] and [ToJSONTo] render a [Value] as JSON instead,
// and [Stream.Stats] profiles a whole stream.
//
// # Comparison
//
// [Comparer] compares and orders values structurally, under one total order;
// [Equal] and [CompareValues] use the zero Comparer. [CanonicalKey] returns
// an injective key for structural identity, for hashing and matching values.
//
// # Errors
//
// The decoder never panics on malformed input. Every error a [Stream]
// returns is a [*DecodeError] carrying the message index, the byte offset
// where decoding stopped and the path to the failing item; a stream cut off
// partway through a message matches [io.ErrUnexpectedEOF]. Framing errors,
// bad type definitions and messages for types the stream never defined are
// fatal and sticky: every later call on the Stream returns the same error
// (see [Stream] for the full list). A Stream is single-use, and reading one
// again returns [ErrStreamConsumed].
//
// # Decoding limits
//
// Pass [WithReadLimit] to [New] to cap total bytes read from a stream:
//
//	ins := gobspect.New(gobspect.WithReadLimit(10 << 20)) // 10 MiB
//
// # Path-based navigation
//
// The companion subpackage github.com/codepuke/gobspect/query provides
// path-based navigation of decoded Value trees. Use query.AllPathSeq for
// lazy, streaming enumeration of matching values (early-break safe), or
// query.AllPath to collect all matches into a slice.
//
// # Companion subpackages
//
// Beyond query, sibling subpackages cover sorting (sortval), CSV/TSV output
// (tabular), structural diffing (diff), transparent decompression by
// magic-byte sniffing (decompress), and the full query-run engine behind the
// gq command — pipeline, rendering, aggregation — as a library (gq).
package gobspect

// The fixtures in testdata are written by the nested module in testdata/gen,
// which also holds the differential tests against the real opaque types.
//go:generate go -C testdata/gen run .
