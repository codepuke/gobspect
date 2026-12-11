package gobspect_test

import (
	"encoding/json"
	"testing"

	"github.com/codepuke/gobspect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTypeKind_Text checks that every kind has a lowercase name and
// round-trips through MarshalText and UnmarshalText.
func TestTypeKind_Text(t *testing.T) {
	t.Parallel()
	tests := []struct {
		kind gobspect.TypeKind
		want string
	}{
		{gobspect.TypeInvalid, "invalid"},
		{gobspect.TypeStruct, "struct"},
		{gobspect.TypeMap, "map"},
		{gobspect.TypeSlice, "slice"},
		{gobspect.TypeArray, "array"},
		{gobspect.TypeGobEncoder, "gob-encoder"},
		{gobspect.TypeBinaryMarshaler, "binary-marshaler"},
		{gobspect.TypeTextMarshaler, "text-marshaler"},
		{gobspect.TypeBuiltin, "builtin"},
	}
	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, tt.kind.String())
			text, err := tt.kind.MarshalText()
			require.NoError(t, err)
			assert.Equal(t, tt.want, string(text))
			var back gobspect.TypeKind
			require.NoError(t, back.UnmarshalText(text))
			assert.Equal(t, tt.kind, back)
		})
	}
}

// TestTypeKind_ZeroIsInvalid guards against the zero value naming a real
// kind: an unset Kind used to read as a struct.
func TestTypeKind_ZeroIsInvalid(t *testing.T) {
	t.Parallel()
	var k gobspect.TypeKind
	assert.Equal(t, gobspect.TypeInvalid, k)
	assert.Equal(t, "invalid", gobspect.TypeInfo{}.Kind.String())
}

// TestTypeKind_TextErrors covers values outside the defined kinds.
func TestTypeKind_TextErrors(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "TypeKind(99)", gobspect.TypeKind(99).String())
	assert.Equal(t, "TypeKind(-1)", gobspect.TypeKind(-1).String())
	for _, k := range []gobspect.TypeKind{99, -1} {
		_, err := k.MarshalText()
		assert.Error(t, err, "kind %d", int(k))
	}
	var k gobspect.TypeKind
	for _, text := range []string{"", "Struct", "unknown", "7"} {
		assert.Error(t, k.UnmarshalText([]byte(text)), "text %q", text)
	}
}

// TestValue_Kind checks that every node type reports its own kind, with a
// String form that round-trips through MarshalText and UnmarshalText.
func TestValue_Kind(t *testing.T) {
	t.Parallel()
	tests := []struct {
		v    gobspect.Value
		kind gobspect.Kind
		want string
	}{
		{gobspect.StructValue{}, gobspect.KindStruct, "struct"},
		{gobspect.MapValue{}, gobspect.KindMap, "map"},
		{gobspect.SliceValue{}, gobspect.KindSlice, "slice"},
		{gobspect.ArrayValue{}, gobspect.KindArray, "array"},
		{gobspect.IntValue{}, gobspect.KindInt, "int"},
		{gobspect.UintValue{}, gobspect.KindUint, "uint"},
		{gobspect.FloatValue{}, gobspect.KindFloat, "float"},
		{gobspect.ComplexValue{}, gobspect.KindComplex, "complex"},
		{gobspect.BoolValue{}, gobspect.KindBool, "bool"},
		{gobspect.StringValue{}, gobspect.KindString, "string"},
		{gobspect.BytesValue{}, gobspect.KindBytes, "bytes"},
		{gobspect.NilValue{}, gobspect.KindNil, "nil"},
		{gobspect.InterfaceValue{}, gobspect.KindInterface, "interface"},
		{gobspect.OpaqueValue{}, gobspect.KindOpaque, "opaque"},
	}
	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.kind, tt.v.Kind())
			assert.Equal(t, tt.want, tt.kind.String())
			text, err := tt.kind.MarshalText()
			require.NoError(t, err)
			assert.Equal(t, tt.want, string(text))
			var back gobspect.Kind
			require.NoError(t, back.UnmarshalText(text))
			assert.Equal(t, tt.kind, back)
			composite := tt.kind == gobspect.KindStruct || tt.kind == gobspect.KindMap ||
				tt.kind == gobspect.KindSlice || tt.kind == gobspect.KindArray
			assert.Equal(t, composite, tt.kind.IsComposite())
		})
	}
}

// TestKind_InvalidAndJSON covers the zero Kind, values outside the defined
// kinds, and the JSON form.
func TestKind_InvalidAndJSON(t *testing.T) {
	t.Parallel()
	var zero gobspect.Kind
	assert.Equal(t, gobspect.KindInvalid, zero)
	assert.Equal(t, "invalid", zero.String())
	assert.Equal(t, "Kind(200)", gobspect.Kind(200).String())
	_, err := gobspect.Kind(200).MarshalText()
	assert.Error(t, err)
	var k gobspect.Kind
	for _, text := range []string{"", "Struct", "unknown", "3"} {
		assert.Error(t, k.UnmarshalText([]byte(text)), "text %q", text)
	}

	out, err := json.Marshal(map[string]gobspect.Kind{"k": gobspect.KindOpaque})
	require.NoError(t, err)
	assert.JSONEq(t, `{"k":"opaque"}`, string(out))
}

// TestTypeInfo_JSON checks the JSON shape of TypeInfo: lowercase keys like
// Schema.JSON's, the kind as a string, and kind-specific keys omitted where
// they do not apply.
func TestTypeInfo_JSON(t *testing.T) {
	t.Parallel()
	types := []gobspect.TypeInfo{
		{ID: 65, Name: "Point", Kind: gobspect.TypeStruct, Fields: []gobspect.FieldInfo{{Name: "X", TypeID: 2}}},
		{ID: 66, Name: "map[string]int", Kind: gobspect.TypeMap,
			Key: &gobspect.TypeRef{ID: 6, Name: "string"}, Elem: &gobspect.TypeRef{ID: 2, Name: "int"}},
		{ID: 67, Name: "[2]Point", Kind: gobspect.TypeArray, Elem: &gobspect.TypeRef{ID: 65, Name: "Point"}, Len: 2},
		{ID: 68, Name: "Time", Kind: gobspect.TypeGobEncoder},
	}
	got, err := json.Marshal(types)
	require.NoError(t, err)
	want := `[
		{"id":65,"name":"Point","kind":"struct","fields":[{"name":"X","typeId":2}]},
		{"id":66,"name":"map[string]int","kind":"map","key":{"id":6,"name":"string"},"elem":{"id":2,"name":"int"}},
		{"id":67,"name":"[2]Point","kind":"array","elem":{"id":65,"name":"Point"},"len":2},
		{"id":68,"name":"Time","kind":"gob-encoder"}
	]`
	assert.JSONEq(t, want, string(got))

	var back []gobspect.TypeInfo
	require.NoError(t, json.Unmarshal(got, &back))
	assert.Equal(t, types, back)
}

// TestOpaqueEncoding_Values pins the string values of the encodings, which
// JSON output and untyped comparisons rely on.
func TestOpaqueEncoding_Values(t *testing.T) {
	t.Parallel()
	assert.Equal(t, gobspect.OpaqueEncoding("gob"), gobspect.EncodingGob)
	assert.Equal(t, gobspect.OpaqueEncoding("binary"), gobspect.EncodingBinary)
	assert.Equal(t, gobspect.OpaqueEncoding("text"), gobspect.EncodingText)

	out, err := gobspect.ToJSON(gobspect.OpaqueValue{Encoding: gobspect.EncodingBinary, Raw: []byte{1}})
	require.NoError(t, err)
	assert.Contains(t, string(out), `"encoding":"binary"`)
}

// TestValue_TypeID checks that composite and opaque values report their
// GobTypeID, and that scalars and interface values report 0.
func TestValue_TypeID(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		v    gobspect.Value
		want int
	}{
		{"struct", gobspect.StructValue{TypeName: "S", GobTypeID: 17}, 17},
		{"map", gobspect.MapValue{TypeName: "M", GobTypeID: 22}, 22},
		{"slice", gobspect.SliceValue{TypeName: "S", GobTypeID: 33}, 33},
		{"array", gobspect.ArrayValue{TypeName: "A", GobTypeID: 44}, 44},
		{"opaque", gobspect.OpaqueValue{TypeName: "X", GobTypeID: 55, Encoding: gobspect.EncodingGob}, 55},
		{"struct without ID", gobspect.StructValue{TypeName: "S"}, 0},
		{"int", gobspect.IntValue{V: 42}, 0},
		{"uint", gobspect.UintValue{V: 99}, 0},
		{"float", gobspect.FloatValue{V: 3.14}, 0},
		{"complex", gobspect.ComplexValue{Real: 1, Imag: 2}, 0},
		{"bool", gobspect.BoolValue{V: true}, 0},
		{"string", gobspect.StringValue{V: "hello"}, 0},
		{"bytes", gobspect.BytesValue{V: []byte{1, 2, 3}}, 0},
		{"nil", gobspect.NilValue{}, 0},
		{"interface", gobspect.InterfaceValue{TypeName: "T", Value: gobspect.StructValue{GobTypeID: 70}}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, tt.v.TypeID())
		})
	}

	t.Run("decoded", func(t *testing.T) {
		vals := decode(t, Point{X: 1, Y: 2})
		sv, ok := vals[0].(gobspect.StructValue)
		require.True(t, ok)
		assert.NotZero(t, sv.TypeID(), "a decoded struct carries its stream type ID")
		assert.Equal(t, sv.GobTypeID, sv.TypeID())
	})
}
