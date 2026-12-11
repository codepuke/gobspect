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
		{gobspect.KindInvalid, "invalid"},
		{gobspect.KindStruct, "struct"},
		{gobspect.KindMap, "map"},
		{gobspect.KindSlice, "slice"},
		{gobspect.KindArray, "array"},
		{gobspect.KindGobEncoder, "gob-encoder"},
		{gobspect.KindBinaryMarshaler, "binary-marshaler"},
		{gobspect.KindTextMarshaler, "text-marshaler"},
		{gobspect.KindBuiltin, "builtin"},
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
	assert.Equal(t, gobspect.KindInvalid, k)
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

// TestTypeInfo_JSON checks the JSON shape of TypeInfo: lowercase keys like
// Schema.JSON's, the kind as a string, and kind-specific keys omitted where
// they do not apply.
func TestTypeInfo_JSON(t *testing.T) {
	t.Parallel()
	types := []gobspect.TypeInfo{
		{ID: 65, Name: "Point", Kind: gobspect.KindStruct, Fields: []gobspect.FieldInfo{{Name: "X", TypeID: 2}}},
		{ID: 66, Name: "map[string]int", Kind: gobspect.KindMap,
			Key: &gobspect.TypeRef{ID: 6, Name: "string"}, Elem: &gobspect.TypeRef{ID: 2, Name: "int"}},
		{ID: 67, Name: "[2]Point", Kind: gobspect.KindArray, Elem: &gobspect.TypeRef{ID: 65, Name: "Point"}, Len: 2},
		{ID: 68, Name: "Time", Kind: gobspect.KindGobEncoder},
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
