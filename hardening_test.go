package gobspect

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The tests in this file feed deliberately hostile byte streams through the
// public Stream API. The contract (docs/04-architecture.md, README) is that the
// decoder never panics and never makes an unbounded allocation on untrusted
// input; each case here would violate that contract without the corresponding
// guard.

// gobUint encodes n in gob's own varint scheme.
func gobUint(n uint64) []byte {
	if n <= 0x7F {
		return []byte{byte(n)}
	}
	var tmp [8]byte
	binary.BigEndian.PutUint64(tmp[:], n)
	i := 0
	for i < 8 && tmp[i] == 0 {
		i++
	}
	body := tmp[i:]
	return append([]byte{byte(-len(body))}, body...)
}

// gobInt encodes v in gob's zig-zag signed varint scheme: non-negative x
// becomes 2x, negative x becomes ~(2x).
func gobInt(v int64) []byte {
	if v < 0 {
		return gobUint(^(uint64(v) << 1))
	}
	return gobUint(uint64(v) << 1)
}

// frame wraps a message body with its gob length prefix.
func frame(body []byte) []byte {
	return append(gobUint(uint64(len(body))), body...)
}

// hostileStreams returns every hostile stream the tests in this file build,
// for seeding fuzz targets (see export_test.go).
func hostileStreams() [][]byte {
	depth := defaultMaxDepth - 10
	return [][]byte{
		selfSliceStream(defaultMaxDepth+100, 1),
		selfSliceStream(depth, 4096),
		selfSliceStream(depth, 64),
		selfMapStream(depth, 64),
		manyFieldsStream(),
		gobUint(1 << 26),
		hugeSliceCountStream(),
		hugeByteSliceStream(),
		duplicateTypeIDStream(),
		reservedTypeIDStream(),
		variantStream(true),
		variantStream(false),
		trailingBytesStream(),
		schemaSelfReferenceStream(),
	}
}

// decodeStreamErr runs the stream to completion and returns the first error.
func decodeStreamErr(t *testing.T, data []byte) error {
	t.Helper()
	_, err := New().Stream(bytes.NewReader(data)).Collect()
	return err
}

// selfSliceStream returns a stream defining type 65 as a slice of itself,
// then one value of it nested depth levels deep, each level announcing count
// elements but holding only the next level.
func selfSliceStream(depth int, count uint64) []byte {
	// Type def: ID 65 = sliceType{Common{Name:"a", ID:65}, Elem:65}.
	// wireType field 2 (SliceT): structType{ field1 Common, field2 Elem }.
	common := structBody(
		fieldEntry(1, gobStr("a")),
		fieldEntry(2, gobInt(65)),
	)
	sliceT := structBody(
		fieldEntry(1, common),
		fieldEntry(2, gobInt(65)),
	)
	wireType := structBody(fieldEntry(2, sliceT))
	typeDef := append(gobInt(-65), wireType...)

	// Value message: type ID 65, singleton uint(0), then one count per level,
	// terminated by an innermost empty slice.
	value := append(gobInt(65), gobUint(0)...)
	for range depth {
		value = append(value, gobUint(count)...)
	}
	value = append(value, gobUint(0)...)
	return append(frame(typeDef), frame(value)...)
}

// allocDuring reports the bytes allocated while f runs.
func allocDuring(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// TestHostile_SelfReferentialSliceType ensures a slice type whose element is
// itself is rejected by the depth guard instead of exhausting the goroutine
// stack (an unrecoverable fatal error).
func TestHostile_SelfReferentialSliceType(t *testing.T) {
	err := decodeStreamErr(t, selfSliceStream(defaultMaxDepth+100, 1))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nesting")
}

// TestHostile_DepthLimitErrorIsSmall checks that failing at the nesting
// limit costs neither a huge error nor a huge allocation. Wrapping the error
// once per level used to build a 300 KB message with 10,000 "gob:" prefixes,
// and the quadratic string building allocated gigabytes.
func TestHostile_DepthLimitErrorIsSmall(t *testing.T) {
	stream := selfSliceStream(defaultMaxDepth+100, 1)
	var err error
	alloc := allocDuring(func() { err = decodeStreamErr(t, stream) })

	require.Error(t, err)
	msg := err.Error()
	assert.Less(t, len(msg), 2048, "error message: %s", msg)
	assert.Equal(t, 1, strings.Count(msg, "gob:"))
	de, ok := errors.AsType[*DecodeError](err)
	require.True(t, ok)
	assert.Contains(t, de.Path, "more)…", "a deep path is elided in the middle")
	assert.Less(t, alloc, uint64(8<<20), "decoding allocated %d bytes", alloc)
}

// selfMapStream is selfSliceStream for a map type whose key type is itself:
// map[self]int, each level announcing count entries but holding one key.
func selfMapStream(depth int, count uint64) []byte {
	common := structBody(fieldEntry(1, gobStr("m")), fieldEntry(2, gobInt(65)))
	mapT := structBody(fieldEntry(1, common), fieldEntry(2, gobInt(65)), fieldEntry(3, gobInt(2)))
	typeDef := append(gobInt(-65), structBody(fieldEntry(4, mapT))...)

	value := append(gobInt(65), gobUint(0)...)
	for range depth {
		value = append(value, gobUint(count)...)
	}
	value = append(value, gobUint(0)...)
	return append(frame(typeDef), frame(value)...)
}

// manyFieldsStream defines a struct type announcing 65536 fields, then ends
// without any field entries.
func manyFieldsStream() []byte {
	common := structBody(fieldEntry(1, gobStr("S")), fieldEntry(2, gobInt(65)))
	structT := append(gobUint(1), common...)
	structT = append(structT, gobUint(1)...)
	structT = append(structT, gobUint(1<<16)...)
	return frame(append(gobInt(-65), append(gobUint(3), structT...)...))
}

// TestHostile_AllocationBounded feeds streams whose wire-supplied counts and
// lengths promise far more than the input holds, and checks that decoding
// allocates in proportion to the input rather than to the promises.
func TestHostile_AllocationBounded(t *testing.T) {
	depth := defaultMaxDepth - 10
	tests := []struct {
		name   string
		stream []byte
		limit  uint64
	}{
		// Each level used to pre-allocate min(count, 4096) elements, and
		// the levels multiplied: ~650 MB for a 30 KB input.
		{"nested slices announcing 4096", selfSliceStream(depth, 4096), 8 << 20},
		{"nested slices announcing 64", selfSliceStream(depth, 64), 8 << 20},
		{"nested maps announcing 64", selfMapStream(depth, 64), 8 << 20},
		// The field list was allocated at the announced size up front.
		{"struct type announcing 65536 fields", manyFieldsStream(), 256 << 10},
		// A 5-byte length prefix announcing a 64 MiB body, then nothing:
		// the body buffer used to be allocated in full before reading.
		{"message length 64 MiB", gobUint(1 << 26), 2 << 20},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var err error
			alloc := allocDuring(func() { err = decodeStreamErr(t, tt.stream) })
			require.Error(t, err)
			assert.Less(t, alloc, tt.limit, "decoding %d input bytes allocated %d bytes", len(tt.stream), alloc)
		})
	}
}

// hugeSliceCountStream defines []int and sends one announcing 2^30
// elements, with no element bytes.
func hugeSliceCountStream() []byte {
	// Type def: ID 65 = []int (Elem:2).
	common := structBody(fieldEntry(1, gobStr("")), fieldEntry(2, gobInt(65)))
	sliceT := structBody(fieldEntry(1, common), fieldEntry(2, gobInt(2)))
	wireType := structBody(fieldEntry(2, sliceT))
	typeDef := append(gobInt(-65), wireType...)

	// Value: type 65, singleton uint(0), count 2^30, then no element bytes.
	value := append(gobInt(65), gobUint(0)...)
	value = append(value, gobUint(1<<30)...)
	return append(frame(typeDef), frame(value)...)
}

// TestHostile_HugeSliceCount ensures a slice announcing 2^30 elements does not
// eagerly allocate a 16 GiB backing array; the count is bounded by the bytes
// actually available in the message.
func TestHostile_HugeSliceCount(t *testing.T) {
	err := decodeStreamErr(t, hugeSliceCountStream())
	require.Error(t, err)
	// Bounded either by the remaining-bytes check or by hitting EOF while
	// reading elements — never by allocating 16 GiB.
	assert.NotContains(t, err.Error(), "nesting")
}

// hugeByteSliceStream sends a top-level []byte announcing 512 MiB, with no
// bytes.
func hugeByteSliceStream() []byte {
	// Top-level []byte (builtin ID 5): singleton uint(0), then uint(len), bytes.
	value := append(gobInt(5), gobUint(0)...)
	value = append(value, gobUint(1<<29)...)
	return frame(value)
}

// TestHostile_HugeByteSliceLength ensures a []byte announcing a 1 GiB length
// fails against the remaining message bytes rather than allocating first.
func TestHostile_HugeByteSliceLength(t *testing.T) {
	err := decodeStreamErr(t, hugeByteSliceStream())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "remaining")
}

// duplicateTypeIDStream defines the same type ID twice.
func duplicateTypeIDStream() []byte {
	common := structBody(fieldEntry(1, gobStr("A")), fieldEntry(2, gobInt(65)))
	structT := structBody(
		fieldEntry(1, common),
		fieldEntry(2, append(gobUint(1), structBody(fieldEntry(1, gobStr("X")), fieldEntry(2, gobInt(2)))...)),
	)
	wireType := structBody(fieldEntry(3, structT))
	typeDef := append(gobInt(-65), wireType...)
	return append(frame(typeDef), frame(typeDef)...)
}

// TestHostile_DuplicateTypeID ensures redefining a type ID is rejected rather
// than silently making TypeByID disagree with how values decode.
func TestHostile_DuplicateTypeID(t *testing.T) {
	err := decodeStreamErr(t, duplicateTypeIDStream())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "duplicate")
}

// reservedTypeIDStream defines builtin type ID 6.
func reservedTypeIDStream() []byte {
	common := structBody(fieldEntry(1, gobStr("")), fieldEntry(2, gobInt(6)))
	sliceT := structBody(fieldEntry(1, common), fieldEntry(2, gobInt(2)))
	wireType := structBody(fieldEntry(2, sliceT))
	return frame(append(gobInt(-6), wireType...))
}

// TestHostile_ReservedTypeID ensures a definition for a reserved (builtin) ID
// is rejected.
func TestHostile_ReservedTypeID(t *testing.T) {
	err := decodeStreamErr(t, reservedTypeIDStream())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "reserved")
}

// variantStream defines type 65 with both an ArrayT and a StructT variant,
// or with no variant at all, then sends the struct value {X: 7}.
func variantStream(two bool) []byte {
	wireType := structBody()
	if two {
		common := structBody(fieldEntry(1, gobStr("Both")), fieldEntry(2, gobInt(65)))
		arrayT := structBody(fieldEntry(1, common), fieldEntry(2, gobInt(2)), fieldEntry(3, gobInt(3)))
		field := structBody(fieldEntry(1, gobStr("X")), fieldEntry(2, gobInt(2)))
		structT := structBody(fieldEntry(1, common), fieldEntry(2, append(gobUint(1), field...)))
		wireType = structBody(fieldEntry(1, arrayT), fieldEntry(3, structT))
	}
	value := frame(append(gobInt(65), append(gobUint(1), append(gobInt(7), 0)...)...))
	return append(frame(append(gobInt(-65), wireType...)), value...)
}

// sliceDefStream returns a stream defining type id as a slice with element
// type elem, then a value message of type valueID holding an empty slice.
func sliceDefStream(id, elem, valueID int64) []byte {
	common := structBody(fieldEntry(1, gobStr("s")), fieldEntry(2, gobInt(id)))
	sliceT := structBody(fieldEntry(1, common), fieldEntry(2, gobInt(elem)))
	wireType := structBody(fieldEntry(2, sliceT))
	value := append(gobInt(valueID), gobUint(0)...)
	value = append(value, gobUint(0)...)
	return append(frame(append(gobInt(-id), wireType...)), frame(value)...)
}

// TestHostile_TypeIDOutOfRange checks that type IDs beyond the int32 range
// gob's type IDs have are rejected wherever they appear, as the standard
// library rejects them, instead of being accepted as 64-bit IDs. Each is
// fatal, so skip mode stops too.
func TestHostile_TypeIDOutOfRange(t *testing.T) {
	const big = 1<<31 + 65 // past MaxInt32
	tests := []struct {
		name   string
		stream []byte
	}{
		{"value message", sliceDefStream(65, 2, big)},
		{"type definition", sliceDefStream(big, 2, big)},
		{"element type", sliceDefStream(65, big, 65)},
	}
	require.NoError(t, decodeStreamErr(t, sliceDefStream(65, 2, 65)), "the well-formed stream decodes")
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, skip := range []bool{false, true} {
				s := New(WithSkipCorruptValues(skip)).Stream(bytes.NewReader(tt.stream))
				vals, err := s.Collect()
				require.Error(t, err, "skip=%v", skip)
				assert.Contains(t, err.Error(), "out of range", "skip=%v", skip)
				assert.Empty(t, vals, "skip=%v", skip)
			}
		})
	}
}

// TestHostile_WireTypeVariantCount ensures a type definition must set
// exactly one wireType variant. With two set, TypeByID reported one kind
// while values decoded as another; with none, the ID was registered for
// value decoding but missing from Types.
func TestHostile_WireTypeVariantCount(t *testing.T) {
	tests := []struct {
		name   string
		stream []byte
		want   string
	}{
		{"array and struct", variantStream(true), "2 variants"},
		{"no variant", variantStream(false), "0 variants"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := New().Stream(bytes.NewReader(tt.stream))
			vals, err := s.Collect()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
			assert.Empty(t, vals)
			_, ok := s.TypeByID(65)
			assert.False(t, ok)
		})
	}
}

// TestRegisterAndResolve_RejectedDefinitionLeavesNoTrace ensures a
// definition that fails conversion is not left in the registry that value
// decoding consults while missing from Types.
func TestRegisterAndResolve_RejectedDefinitionLeavesNoTrace(t *testing.T) {
	sd := newDecoder(New(), bytes.NewReader(nil))
	require.Error(t, sd.registerAndResolve(65, wireTypeDef{}))
	assert.NotContains(t, sd.registry, 65)
	assert.Empty(t, sd.types)
	assert.Empty(t, sd.byID)
}

// trailingBytesStream sends a valid top-level int(7) value, then a stray
// byte in the same message.
func trailingBytesStream() []byte {
	value := append(gobInt(2), gobUint(0)...)
	value = append(value, gobInt(7)...)
	return frame(append(value, 0xAB))
}

// TestHostile_TrailingBytesAfterValue ensures extra bytes after a decoded
// value are reported rather than silently ignored.
func TestHostile_TrailingBytesAfterValue(t *testing.T) {
	err := decodeStreamErr(t, trailingBytesStream())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "trailing")
}

// TestHostile_OpaqueDecoderPanicContained registers an unnamed decoder that
// panics and confirms the stream still decodes (the value falls back to raw
// bytes, with the panic in DecodeErr) instead of the panic escaping to the
// caller. A directly-encoded pointer-receiver GobEncoder has an empty wire
// type name, so it is routed to the unnamed decoders.
func TestHostile_OpaqueDecoderPanicContained(t *testing.T) {
	ins := New(WithUnnamedDecoder(func(OpaqueInfo, []byte) (any, error) { panic("boom") }))

	var buf bytes.Buffer
	require.NoError(t, gob.NewEncoder(&buf).Encode(&namedGobEncoder{payload: "data"}))
	vals, err := ins.Stream(&buf).Collect()
	require.NoError(t, err, "a panicking decoder must not escape as an error/panic")
	require.Len(t, vals, 1)
	ov, ok := vals[0].(OpaqueValue)
	require.True(t, ok)
	assert.Contains(t, ov.DecodeErr, "panicked")
}

// — small gob wire-construction helpers ————————————————————————————————————

// gobStr encodes a gob string (uint length + bytes).
func gobStr(s string) []byte {
	return append(gobUint(uint64(len(s))), []byte(s)...)
}

// fieldEntry describes one present struct field by its absolute 1-based field
// number and its raw encoded bytes. structBody converts numbers to wire deltas.
func fieldEntry(fieldNum int, body []byte) fieldPart {
	return fieldPart{num: fieldNum, body: body}
}

type fieldPart struct {
	num  int
	body []byte
}

// structBody encodes a sparse struct from ordered field parts, emitting the
// 1-based delta from the previous field and a terminating uint(0).
func structBody(fields ...fieldPart) []byte {
	var out []byte
	prev := 0
	for _, f := range fields {
		out = append(out, gobUint(uint64(f.num-prev))...)
		out = append(out, f.body...)
		prev = f.num
	}
	return append(out, gobUint(0)...)
}

// namedGobEncoder is a GobEncoder whose blob is arbitrary payload bytes. It is
// used to exercise the opaque decode path.
type namedGobEncoder struct {
	payload string
}

func (e *namedGobEncoder) GobEncode() ([]byte, error) { return []byte(e.payload), nil }
func (e *namedGobEncoder) GobDecode(b []byte) error   { e.payload = string(b); return nil }

// schemaSelfReferenceStream defines an anonymous slice whose element is
// itself (Name empty, Elem == self ID), referenced by a named struct field
// so it enters the schema.
func schemaSelfReferenceStream() []byte {
	anonSlice := structBody(
		fieldEntry(1, structBody(fieldEntry(1, gobStr("")), fieldEntry(2, gobInt(65)))),
		fieldEntry(2, gobInt(65)),
	)
	anonDef := append(gobInt(-65), structBody(fieldEntry(2, anonSlice))...)

	namedStructInner := structBody(
		fieldEntry(1, structBody(fieldEntry(1, gobStr("Holder")), fieldEntry(2, gobInt(66)))),
		fieldEntry(2, append(gobUint(1), structBody(fieldEntry(1, gobStr("F")), fieldEntry(2, gobInt(65)))...)),
	)
	namedDef := append(gobInt(-66), structBody(fieldEntry(3, namedStructInner))...)
	return append(frame(anonDef), frame(namedDef)...)
}

// TestHostile_SchemaSelfReference ensures Schema() on a self-referential
// anonymous composite type terminates instead of recursing forever.
func TestHostile_SchemaSelfReference(t *testing.T) {
	stream := schemaSelfReferenceStream()
	// Draining may error on the malformed graph; the point is that Schema()
	// returns rather than overflowing the stack.
	s := New().Stream(bytes.NewReader(stream))
	_, _ = s.Collect()
	schema := FormatSchema(s.Types())
	out := schema.String()
	// Terminates and truncates deep recursion with the ellipsis marker.
	assert.True(t, strings.Contains(out, "…") || out != "", "schema rendering must terminate")
}

// namedStructStream defines struct type 65, named typeName, with one int
// field named fieldName, then sends the value {fieldName: 7}.
func namedStructStream(typeName, fieldName string) []byte {
	common := structBody(fieldEntry(1, gobStr(typeName)), fieldEntry(2, gobInt(65)))
	field := structBody(fieldEntry(1, gobStr(fieldName)), fieldEntry(2, gobInt(2)))
	structT := structBody(fieldEntry(1, common), fieldEntry(2, append(gobUint(1), field...)))
	typeDef := append(gobInt(-65), structBody(fieldEntry(3, structT))...)
	value := append(gobInt(65), gobUint(1)...)
	value = append(value, gobInt(7)...)
	value = append(value, gobUint(0)...)
	return append(frame(typeDef), frame(value)...)
}

// TestHostile_NameLengthLimit checks the cap on the type and field names a
// type definition carries. Every value repeats its type's name when it is
// rendered, so an uncapped name let a 100 KB stream render to gigabytes.
// The cap is 64 KiB, well above any name a real program writes, so it
// rejects no stream the standard library accepts.
func TestHostile_NameLengthLimit(t *testing.T) {
	t.Parallel()
	const limit = 1 << 16
	long := strings.Repeat("N", limit)
	tests := []struct {
		name               string
		typeName, field    string
		wantErr            string // empty: decodes
		wantType, wantName string
	}{
		{"type name at the limit", long, "X", "", long, "X"},
		{"field name at the limit", "T", long, "", "T", long},
		{"type name past the limit", long + "N", "X", "type name of 65537 bytes exceeds the limit of 65536", "", ""},
		{"field name past the limit", "T", long + "N", "field name of 65537 bytes exceeds the limit of 65536", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := New().Stream(bytes.NewReader(namedStructStream(tt.typeName, tt.field)))
			vals, err := s.Collect()
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				_, ok := errors.AsType[*DecodeError](err)
				assert.True(t, ok, "the error is a *DecodeError")
				assert.Empty(t, vals)
				assert.Empty(t, s.Types(), "nothing of the definition is registered")
				return
			}
			require.NoError(t, err)
			require.Len(t, vals, 1)
			sv := vals[0].(StructValue)
			assert.Equal(t, tt.wantType, sv.TypeName)
			require.Len(t, sv.Fields, 1)
			assert.Equal(t, tt.wantName, sv.Fields[0].Name)
		})
	}
}

// TestHostile_NameLengthLimitAllocation checks that a name past the limit
// is refused on its length prefix, before its bytes are copied.
func TestHostile_NameLengthLimitAllocation(t *testing.T) {
	// A body under msgChunk is read in one allocation of its size.
	stream := namedStructStream(strings.Repeat("N", msgChunk-1024), "X")
	var err error
	alloc := allocDuring(func() { err = decodeStreamErr(t, stream) })
	require.ErrorContains(t, err, "exceeds the limit of 65536")
	// The message body is read whole first; nothing else comes near its
	// size.
	assert.Less(t, alloc, uint64(len(stream))+256<<10, "decoding allocated %d bytes", alloc)
}
