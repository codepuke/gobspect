package gobspect_test

import (
	"math"
	"testing"

	"github.com/codepuke/gobspect"
	"github.com/stretchr/testify/assert"
)

// nanWithPayload returns a quiet NaN carrying payload in its low bits.
func nanWithPayload(payload uint64) float64 {
	return math.Float64frombits(0x7ff8000000000000 | payload)
}

// TestCanonicalKey_Distinct lists pairs of values that are not structurally
// identical and so must get different keys. Several pairs render alike in
// Format, or would collide under a naive concatenation.
func TestCanonicalKey_Distinct(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		a, b gobspect.Value
	}{
		{"int vs uint", gobspect.IntValue{V: 1}, gobspect.UintValue{V: 1}},
		{"int vs float", gobspect.IntValue{V: 1}, gobspect.FloatValue{V: 1}},
		{"string vs bytes", gobspect.StringValue{V: "a"}, gobspect.BytesValue{V: []byte("a")}},
		{"negative zero", gobspect.FloatValue{V: 0}, gobspect.FloatValue{V: math.Copysign(0, -1)}},
		{"NaN payloads", gobspect.FloatValue{V: nanWithPayload(1)}, gobspect.FloatValue{V: nanWithPayload(2)}},
		{"complex parts swapped", gobspect.ComplexValue{Real: 1, Imag: 2}, gobspect.ComplexValue{Real: 2, Imag: 1}},
		{"bytes past truncation", gobspect.BytesValue{V: make([]byte, 100)}, gobspect.BytesValue{V: append(make([]byte, 99), 1)}},
		{
			"opaque raw differs, decoded equal",
			gobspect.OpaqueValue{TypeName: "T", Raw: []byte{1}, Decoded: "x"},
			gobspect.OpaqueValue{TypeName: "T", Raw: []byte{2}, Decoded: "x"},
		},
		{
			"opaque encoding",
			gobspect.OpaqueValue{TypeName: "T", Encoding: "gob", Raw: []byte{1}},
			gobspect.OpaqueValue{TypeName: "T", Encoding: "binary", Raw: []byte{1}},
		},
		{
			"interface type name",
			gobspect.InterfaceValue{TypeName: "Miles", Value: gobspect.IntValue{V: 5}},
			gobspect.InterfaceValue{TypeName: "Kilos", Value: gobspect.IntValue{V: 5}},
		},
		{
			"interface vs bare",
			gobspect.InterfaceValue{TypeName: "", Value: gobspect.IntValue{V: 5}},
			gobspect.IntValue{V: 5},
		},
		{
			"field boundary",
			gobspect.StructValue{Fields: []gobspect.Field{{Name: "ab", Value: gobspect.StringValue{V: "c"}}}},
			gobspect.StructValue{Fields: []gobspect.Field{{Name: "a", Value: gobspect.StringValue{V: "bc"}}}},
		},
		{
			"struct type name",
			gobspect.StructValue{TypeName: "A"},
			gobspect.StructValue{TypeName: "B"},
		},
		{
			"slice element order",
			gobspect.SliceValue{Elems: []gobspect.Value{gobspect.IntValue{V: 1}, gobspect.IntValue{V: 2}}},
			gobspect.SliceValue{Elems: []gobspect.Value{gobspect.IntValue{V: 2}, gobspect.IntValue{V: 1}}},
		},
		{
			"slice element type",
			gobspect.SliceValue{ElemType: "int"},
			gobspect.SliceValue{ElemType: "string"},
		},
		{
			"slice vs array",
			gobspect.SliceValue{ElemType: "int"},
			gobspect.ArrayValue{ElemType: "int"},
		},
		{
			"array length",
			gobspect.ArrayValue{ElemType: "int", Len: 1},
			gobspect.ArrayValue{ElemType: "int", Len: 2},
		},
		{
			"map entry pairing",
			gobspect.MapValue{Entries: []gobspect.MapEntry{
				{Key: gobspect.IntValue{V: 1}, Value: gobspect.IntValue{V: 1}},
				{Key: gobspect.IntValue{V: 2}, Value: gobspect.IntValue{V: 2}},
			}},
			gobspect.MapValue{Entries: []gobspect.MapEntry{
				{Key: gobspect.IntValue{V: 1}, Value: gobspect.IntValue{V: 2}},
				{Key: gobspect.IntValue{V: 2}, Value: gobspect.IntValue{V: 1}},
			}},
		},
		{
			"map duplicate entry count",
			gobspect.MapValue{Entries: []gobspect.MapEntry{
				{Key: gobspect.IntValue{V: 1}, Value: gobspect.IntValue{V: 1}},
			}},
			gobspect.MapValue{Entries: []gobspect.MapEntry{
				{Key: gobspect.IntValue{V: 1}, Value: gobspect.IntValue{V: 1}},
				{Key: gobspect.IntValue{V: 1}, Value: gobspect.IntValue{V: 1}},
			}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.NotEqual(t, gobspect.CanonicalKey(tt.a), gobspect.CanonicalKey(tt.b))
		})
	}
}

// TestCanonicalKey_Identical lists pairs that are structurally identical
// and so must share a key.
func TestCanonicalKey_Identical(t *testing.T) {
	t.Parallel()
	nan := nanWithPayload(7)
	tests := []struct {
		name string
		a, b gobspect.Value
	}{
		{"same NaN bits", gobspect.FloatValue{V: nan}, gobspect.FloatValue{V: nan}},
		{
			"map entry order",
			gobspect.MapValue{KeyType: "string", ElemType: "int", Entries: []gobspect.MapEntry{
				{Key: gobspect.StringValue{V: "a"}, Value: gobspect.IntValue{V: 1}},
				{Key: gobspect.StringValue{V: "b"}, Value: gobspect.IntValue{V: 2}},
			}},
			gobspect.MapValue{KeyType: "string", ElemType: "int", Entries: []gobspect.MapEntry{
				{Key: gobspect.StringValue{V: "b"}, Value: gobspect.IntValue{V: 2}},
				{Key: gobspect.StringValue{V: "a"}, Value: gobspect.IntValue{V: 1}},
			}},
		},
		{
			"type IDs ignored",
			gobspect.StructValue{TypeName: "T", GobTypeID: 64},
			gobspect.StructValue{TypeName: "T", GobTypeID: 99},
		},
		{
			"decoded form ignored",
			gobspect.OpaqueValue{TypeName: "T", Raw: []byte{1}, Decoded: "one"},
			gobspect.OpaqueValue{TypeName: "T", Raw: []byte{1}},
		},
		{
			"decoder provenance ignored",
			gobspect.OpaqueValue{TypeName: "T", Raw: []byte{1}, Decoded: "one", DecodedBy: "pkg.T", Guessed: true},
			gobspect.OpaqueValue{TypeName: "T", Raw: []byte{1}, DecodeErr: "bad blob"},
		},
		{
			"key and element type IDs ignored",
			gobspect.MapValue{KeyType: "K", ElemType: "E", KeyTypeID: 65, ElemTypeID: 66},
			gobspect.MapValue{KeyType: "K", ElemType: "E", KeyTypeID: 70, ElemTypeID: 71},
		},
		{
			"composite keys in any order",
			gobspect.MapValue{KeyType: "P", ElemType: "int", Entries: []gobspect.MapEntry{
				{Key: point(1, -2), Value: gobspect.IntValue{V: 1}},
				{Key: point(1, 3), Value: gobspect.IntValue{V: 2}},
				{Key: point(-1, 0), Value: gobspect.IntValue{V: 3}},
			}},
			gobspect.MapValue{KeyType: "P", ElemType: "int", Entries: []gobspect.MapEntry{
				{Key: point(-1, 0), Value: gobspect.IntValue{V: 3}},
				{Key: point(1, 3), Value: gobspect.IntValue{V: 2}},
				{Key: point(1, -2), Value: gobspect.IntValue{V: 1}},
			}},
		},
		{
			// Only the bit patterns tell these entries apart.
			"NaN keys with different payloads in any order",
			gobspect.MapValue{KeyType: "float64", ElemType: "int", Entries: []gobspect.MapEntry{
				{Key: gobspect.FloatValue{V: nanWithPayload(1)}, Value: gobspect.IntValue{V: 5}},
				{Key: gobspect.FloatValue{V: nanWithPayload(2)}, Value: gobspect.IntValue{V: 5}},
			}},
			gobspect.MapValue{KeyType: "float64", ElemType: "int", Entries: []gobspect.MapEntry{
				{Key: gobspect.FloatValue{V: nanWithPayload(2)}, Value: gobspect.IntValue{V: 5}},
				{Key: gobspect.FloatValue{V: nanWithPayload(1)}, Value: gobspect.IntValue{V: 5}},
			}},
		},
		{
			"NaN keys in any order",
			gobspect.MapValue{KeyType: "float64", ElemType: "int", Entries: []gobspect.MapEntry{
				{Key: gobspect.FloatValue{V: nan}, Value: gobspect.IntValue{V: -1}},
				{Key: gobspect.FloatValue{V: nan}, Value: gobspect.IntValue{V: 4}},
			}},
			gobspect.MapValue{KeyType: "float64", ElemType: "int", Entries: []gobspect.MapEntry{
				{Key: gobspect.FloatValue{V: nan}, Value: gobspect.IntValue{V: 4}},
				{Key: gobspect.FloatValue{V: nan}, Value: gobspect.IntValue{V: -1}},
			}},
		},
		{"Go nil is NilValue", nil, gobspect.NilValue{}},
		{
			"interface holding Go nil",
			gobspect.InterfaceValue{TypeName: "T"},
			gobspect.InterfaceValue{TypeName: "T", Value: gobspect.NilValue{}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, gobspect.CanonicalKey(tt.a), gobspect.CanonicalKey(tt.b))
		})
	}
}

// point builds a two-field struct, a composite map key.
func point(x, y int64) gobspect.Value {
	return gobspect.StructValue{TypeName: "P", Fields: []gobspect.Field{
		{Name: "X", Value: gobspect.IntValue{V: x}},
		{Name: "Y", Value: gobspect.IntValue{V: y}},
	}}
}
