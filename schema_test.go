package gobspect_test

import (
	"strings"
	"testing"

	"github.com/codepuke/gobspect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The type tables below are written by hand, mirroring what gob sends for
// real Go types; encoding new Go types here would shift the process-wide gob
// type IDs other tests rely on.

// holderTypes is the type table gob sends for
//
//	type zzKey struct{ A, B int }
//	type Item struct{ N string }
//	type Inner struct{ Q int }
//	type Holder struct {
//		M    map[zzKey]string
//		Items []Item
//		Arr  [2]Inner
//		Anon struct{ X int }
//		PT   *time.Time
//		MS   map[struct{ K int }][]Inner
//	}
//
// gob leaves the map key, the array element and the pointer field's type
// unnamed (Name ""), and gives anonymous composites reflect-style names.
func holderTypes() []gobspect.TypeInfo {
	ref := func(id int) *gobspect.TypeRef { return &gobspect.TypeRef{ID: id} }
	return []gobspect.TypeInfo{
		{ID: 64, Name: "Holder", Kind: gobspect.TypeStruct, Fields: []gobspect.FieldInfo{
			{Name: "M", TypeID: 66}, {Name: "Items", TypeID: 68}, {Name: "Arr", TypeID: 71},
			{Name: "Anon", TypeID: 72}, {Name: "PT", TypeID: 74}, {Name: "MS", TypeID: 77},
		}},
		{ID: 66, Name: "map[main.zzKey]string", Kind: gobspect.TypeMap, Key: ref(65), Elem: ref(6)},
		{ID: 65, Kind: gobspect.TypeStruct, Fields: []gobspect.FieldInfo{{Name: "A", TypeID: 2}, {Name: "B", TypeID: 2}}},
		{ID: 68, Name: "[]main.Item", Kind: gobspect.TypeSlice, Elem: ref(67)},
		{ID: 67, Name: "Item", Kind: gobspect.TypeStruct, Fields: []gobspect.FieldInfo{{Name: "N", TypeID: 6}}},
		{ID: 71, Name: "[2]main.Inner", Kind: gobspect.TypeArray, Elem: ref(70), Len: 2},
		{ID: 70, Kind: gobspect.TypeStruct, Fields: []gobspect.FieldInfo{{Name: "Q", TypeID: 2}}},
		{ID: 72, Name: "struct { X int }", Kind: gobspect.TypeStruct, Fields: []gobspect.FieldInfo{{Name: "X", TypeID: 2}}},
		{ID: 74, Kind: gobspect.TypeGobEncoder},
		{ID: 77, Name: "map[struct { K int }][]main.Inner", Kind: gobspect.TypeMap, Key: ref(75), Elem: ref(76)},
		{ID: 75, Kind: gobspect.TypeStruct, Fields: []gobspect.FieldInfo{{Name: "K", TypeID: 2}}},
		{ID: 76, Kind: gobspect.TypeSlice, Elem: ref(70)},
	}
}

// TestFormatSchema_DeclaresUnnamedStructs checks that struct types gob sends
// without a name get declarations, named after their parent's reflect name,
// and that composite field types refer to declared names consistently.
func TestFormatSchema_DeclaresUnnamedStructs(t *testing.T) {
	t.Parallel()
	got := gobspect.FormatSchema(holderTypes()).String()
	want := strings.Join([]string{
		"type Holder struct {",
		"  M      map[zzKey]string",
		"  Items  []Item",
		"  Arr    [2]Inner",
		"  Anon   struct { X int }",
		"  PT     type74  // GobEncoder",
		"  MS     map[struct { K int }][]Inner",
		"}",
		"",
		"type Inner struct {",
		"  Q  int",
		"}",
		"",
		"type Item struct {",
		"  N  string",
		"}",
		"",
		"type type74 // GobEncoder",
		"",
		"type zzKey struct {",
		"  A  int",
		"  B  int",
		"}",
	}, "\n")
	assert.Equal(t, want, got)
}

// TestFormatSchema_SyntheticNameCollisions checks the fallbacks when a
// hinted name is already declared: the qualified hint, then typeN.
func TestFormatSchema_SyntheticNameCollisions(t *testing.T) {
	t.Parallel()
	ref := func(id int) *gobspect.TypeRef { return &gobspect.TypeRef{ID: id} }
	types := []gobspect.TypeInfo{
		{ID: 64, Name: "Root", Kind: gobspect.TypeStruct, Fields: []gobspect.FieldInfo{
			{Name: "A", TypeID: 66}, {Name: "B", TypeID: 68},
		}},
		{ID: 70, Name: "Key", Kind: gobspect.TypeStruct},
		{ID: 71, Name: "b.Key", Kind: gobspect.TypeStruct},
		{ID: 66, Name: "map[a.Key]int", Kind: gobspect.TypeMap, Key: ref(65), Elem: ref(2)},
		{ID: 65, Kind: gobspect.TypeStruct},
		{ID: 68, Name: "map[b.Key]int", Kind: gobspect.TypeMap, Key: ref(67), Elem: ref(2)},
		{ID: 67, Kind: gobspect.TypeStruct},
	}
	schema := gobspect.FormatSchema(types)
	root, ok := schema.TypeByName("Root")
	require.True(t, ok)
	assert.Equal(t, "map[a.Key]int", root.Fields[0].Type, "bare hint taken: use the qualified one")
	assert.Equal(t, "map[type67]int", root.Fields[1].Type, "both hints taken: use typeN")
	for _, name := range []string{"Key", "b.Key", "a.Key", "type67"} {
		_, ok := schema.TypeByName(name)
		assert.True(t, ok, name)
	}
}

// TestFormatSchema_AnonymousCycles checks that anonymous types that refer
// to themselves, directly or through each other, are declared once and
// referred to by name.
func TestFormatSchema_AnonymousCycles(t *testing.T) {
	t.Parallel()
	ref := func(id int) *gobspect.TypeRef { return &gobspect.TypeRef{ID: id} }
	types := []gobspect.TypeInfo{
		{ID: 64, Name: "Root", Kind: gobspect.TypeStruct, Fields: []gobspect.FieldInfo{
			{Name: "Self", TypeID: 65}, {Name: "Pair", TypeID: 66}, {Name: "Other", TypeID: 67},
		}},
		{ID: 65, Kind: gobspect.TypeSlice, Elem: ref(65)},
		{ID: 66, Kind: gobspect.TypeSlice, Elem: ref(67)},
		{ID: 67, Kind: gobspect.TypeMap, Key: ref(6), Elem: ref(66)},
	}
	got := gobspect.FormatSchema(types).String()
	assert.Equal(t, strings.Join([]string{
		"type Root struct {",
		"  Self   type65",
		"  Pair   type66",
		"  Other  map[string]type66",
		"}",
		"",
		"type type65 []type65",
		"",
		"type type66 []map[string]type66",
	}, "\n"), got)
}

// TestFormatSchema_LongAnonymousChain checks that a long chain of anonymous
// composites is split into declarations rather than written as one huge
// expression.
func TestFormatSchema_LongAnonymousChain(t *testing.T) {
	t.Parallel()
	const n = 500
	types := []gobspect.TypeInfo{
		{ID: 64, Name: "Root", Kind: gobspect.TypeStruct, Fields: []gobspect.FieldInfo{{Name: "F", TypeID: 65}}},
	}
	for i := range n {
		elem := 66 + i
		if i == n-1 {
			elem = 2
		}
		types = append(types, gobspect.TypeInfo{ID: 65 + i, Kind: gobspect.TypeSlice, Elem: &gobspect.TypeRef{ID: elem}})
	}
	schema := gobspect.FormatSchema(types)
	out := schema.String()
	assert.Less(t, len(out), 8*n, "output stays proportional to the type table")
	assert.Greater(t, len(schema.Types), 1)
	for _, line := range strings.Split(out, "\n") {
		assert.LessOrEqual(t, len(line), 300, "no expression is written out at full length")
	}
}

// TestSchema_TypeByName checks the lookup of a declaration by name.
func TestSchema_TypeByName(t *testing.T) {
	t.Parallel()
	schema := gobspect.FormatSchema([]gobspect.TypeInfo{
		{ID: 65, Name: "Alpha", Kind: gobspect.TypeStruct, Fields: []gobspect.FieldInfo{{Name: "X", TypeID: 2}}},
		{ID: 66, Name: "Beta", Kind: gobspect.TypeSlice, Elem: &gobspect.TypeRef{ID: 6, Name: "string"}},
	})
	alpha, ok := schema.TypeByName("Alpha")
	require.True(t, ok)
	assert.Equal(t, "Alpha", alpha.Name)
	assert.Equal(t, gobspect.TypeStruct, alpha.Kind)

	_, ok = schema.TypeByName("Missing")
	assert.False(t, ok)
}
