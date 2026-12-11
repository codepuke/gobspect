package gobspect_test

import (
	"testing"

	gobspect "github.com/codepuke/gobspect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ————————————————————————————————————————————————————————————————————————————
// Value.TypeID() tests

func TestValueTypeID_Scalars(t *testing.T) {
	// All scalar and opaque value types must return 0 from TypeID().
	cases := []struct {
		name string
		v    gobspect.Value
	}{
		{"IntValue", gobspect.IntValue{V: 42}},
		{"UintValue", gobspect.UintValue{V: 99}},
		{"FloatValue", gobspect.FloatValue{V: 3.14}},
		{"ComplexValue", gobspect.ComplexValue{Real: 1, Imag: 2}},
		{"BoolValue", gobspect.BoolValue{V: true}},
		{"StringValue", gobspect.StringValue{V: "hello"}},
		{"BytesValue", gobspect.BytesValue{V: []byte{1, 2, 3}}},
		{"NilValue", gobspect.NilValue{}},
		{"InterfaceValue", gobspect.InterfaceValue{TypeName: "T", Value: gobspect.NilValue{}}},
		{"OpaqueValue", gobspect.OpaqueValue{TypeName: "X", Encoding: "gob", Raw: []byte{0x01}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, 0, tc.v.TypeID())
		})
	}
}

func TestValueTypeID_Composites(t *testing.T) {
	// Composite types return their GobTypeID field.
	t.Run("StructValue", func(t *testing.T) {
		v := gobspect.StructValue{TypeName: "S", GobTypeID: 17}
		assert.Equal(t, 17, v.TypeID())
	})
	t.Run("MapValue", func(t *testing.T) {
		v := gobspect.MapValue{TypeName: "M", GobTypeID: 22}
		assert.Equal(t, 22, v.TypeID())
	})
	t.Run("SliceValue", func(t *testing.T) {
		v := gobspect.SliceValue{TypeName: "S", GobTypeID: 33}
		assert.Equal(t, 33, v.TypeID())
	})
	t.Run("ArrayValue", func(t *testing.T) {
		v := gobspect.ArrayValue{TypeName: "A", GobTypeID: 44}
		assert.Equal(t, 44, v.TypeID())
	})
	t.Run("zero GobTypeID returns 0", func(t *testing.T) {
		v := gobspect.StructValue{TypeName: "S"}
		assert.Equal(t, 0, v.TypeID())
	})
}

func TestValueTypeID_FromRealDecode(t *testing.T) {
	// After decoding a real gob stream the composite TypeID must be non-zero.
	vals := decode(t, Point{X: 1, Y: 2})
	sv, ok := vals[0].(gobspect.StructValue)
	require.True(t, ok)
	assert.NotZero(t, sv.TypeID(), "TypeID should be non-zero after real decode")
	assert.Equal(t, sv.GobTypeID, sv.TypeID())
}

// ————————————————————————————————————————————————————————————————————————————
// ValueKind() tests

func TestValueKind(t *testing.T) {
	cases := []struct {
		v    gobspect.Value
		want string
	}{
		{gobspect.StructValue{}, "struct"},
		{gobspect.MapValue{}, "map"},
		{gobspect.SliceValue{}, "slice"},
		{gobspect.ArrayValue{}, "array"},
		{gobspect.IntValue{}, "int"},
		{gobspect.UintValue{}, "uint"},
		{gobspect.FloatValue{}, "float"},
		{gobspect.ComplexValue{}, "complex"},
		{gobspect.BoolValue{}, "bool"},
		{gobspect.StringValue{}, "string"},
		{gobspect.BytesValue{}, "bytes"},
		{gobspect.NilValue{}, "nil"},
		{gobspect.InterfaceValue{}, "interface"},
		{gobspect.OpaqueValue{}, "opaque"},
	}
	for _, tc := range cases {
		t.Run(tc.want, func(t *testing.T) {
			assert.Equal(t, tc.want, gobspect.ValueKind(tc.v))
		})
	}
}
