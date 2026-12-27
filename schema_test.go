package gobspect_test

import (
	"bytes"
	"encoding/gob"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/codepuke/gobspect"
	"github.com/codepuke/gobspect/query"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Most type tables below are written by hand, mirroring what gob sends for
// real Go types, so that expected output can name types by their IDs. gob
// assigns IDs process-wide, so the tests that encode real Go types assert
// nothing that depends on them.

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

// genericTypes is the type table gob sends for
//
//	type Box[T any] struct{ V T; Note string }
//	type Envelope[T any] struct{ Kind string; Payload T }
//	type List[T any] []T
//	type Page[K comparable, V any] struct{ Items map[K]V; Next string }
//	type Holder struct {
//		L List[any]
//		P Page[string, any]
//		S Box[struct{ X int }]
//	}
//
// with a Box[any] and an Envelope[any] encoded on their own. gob names a
// generic instantiation after its type arguments, spaces included.
func genericTypes() []gobspect.TypeInfo {
	ref := func(id int) *gobspect.TypeRef { return &gobspect.TypeRef{ID: id} }
	return []gobspect.TypeInfo{
		{ID: 64, Name: "Box[interface {}]", Kind: gobspect.TypeStruct, Fields: []gobspect.FieldInfo{
			{Name: "V", TypeID: 8}, {Name: "Note", TypeID: 6},
		}},
		{ID: 65, Name: "Envelope[interface {}]", Kind: gobspect.TypeStruct, Fields: []gobspect.FieldInfo{
			{Name: "Kind", TypeID: 6}, {Name: "Payload", TypeID: 8},
		}},
		{ID: 66, Name: "Holder", Kind: gobspect.TypeStruct, Fields: []gobspect.FieldInfo{
			{Name: "L", TypeID: 67}, {Name: "P", TypeID: 68}, {Name: "S", TypeID: 70},
		}},
		{ID: 67, Name: "List[interface {}]", Kind: gobspect.TypeSlice, Elem: ref(8)},
		{ID: 68, Name: "Page[string,interface {}]", Kind: gobspect.TypeStruct, Fields: []gobspect.FieldInfo{
			{Name: "Items", TypeID: 69}, {Name: "Next", TypeID: 6},
		}},
		{ID: 69, Name: "map[string]interface {}", Kind: gobspect.TypeMap, Key: ref(6), Elem: ref(8)},
		{ID: 70, Name: "Box[struct { X int }]", Kind: gobspect.TypeStruct, Fields: []gobspect.FieldInfo{
			{Name: "V", TypeID: 71}, {Name: "Note", TypeID: 6},
		}},
		{ID: 71, Name: "struct { X int }", Kind: gobspect.TypeStruct, Fields: []gobspect.FieldInfo{{Name: "X", TypeID: 2}}},
	}
}

// TestFormatSchema_GenericNamesWithSpaces checks that generic
// instantiations whose names contain a space are declared like any other
// named type, referenced or not, and referred to by name. They used to be
// mistaken for anonymous struct literals and dropped.
func TestFormatSchema_GenericNamesWithSpaces(t *testing.T) {
	t.Parallel()
	got := gobspect.FormatSchema(genericTypes()).String()
	assert.Equal(t, strings.Join([]string{
		"type Box[interface {}] struct {",
		"  V     interface{}",
		"  Note  string",
		"}",
		"",
		"type Box[struct { X int }] struct {",
		"  V     struct { X int }",
		"  Note  string",
		"}",
		"",
		"type Envelope[interface {}] struct {",
		"  Kind     string",
		"  Payload  interface{}",
		"}",
		"",
		"type Holder struct {",
		"  L  List[interface {}]",
		"  P  Page[string,interface {}]",
		"  S  Box[struct { X int }]",
		"}",
		"",
		"type List[interface {}] []interface{}",
		"",
		"type Page[string,interface {}] struct {",
		"  Items  map[string]interface{}",
		"  Next   string",
		"}",
	}, "\n"), got)
}

// TestIsMechanicalTypeName checks which names the schema takes for
// reflect's names of anonymous types, written inline, rather than names of
// declared types: exactly those that begin like a type literal.
func TestIsMechanicalTypeName(t *testing.T) {
	t.Parallel()
	anonymous := []string{
		"[]main.Item", "[4]int", "map[string]int", "*main.Node", "struct { X int }",
		"struct {}", "interface {}", "interface { M() }", "func(int) string", "chan int",
		"<-chan int",
	}
	named := []string{
		"Item", "Box[interface {}]", "Envelope[interface {}]", "Page[string,interface {}]",
		"Box[struct { X int }]", "List[interface {}]", "Pair[int,string]", "chanFoo", "funcs", "structure",
	}
	for _, name := range anonymous {
		assert.True(t, gobspect.IsMechanicalTypeName(name), name)
	}
	for _, name := range named {
		assert.False(t, gobspect.IsMechanicalTypeName(name), name)
	}
}

// Generic types for TestSchema_GenericInstantiations.
type (
	schemaBox[T any] struct {
		V    T
		Note string
	}
	schemaEnvelope[T any] struct {
		Kind    string
		Payload T
	}
	schemaList[T any]               []T
	schemaPage[K comparable, V any] struct{ Items map[K]V }
	schemaGenericHolder             struct {
		L schemaList[any]
		P schemaPage[string, any]
		S schemaBox[struct{ X int }]
	}
)

// TestSchema_GenericInstantiations encodes generic types with a real
// encoder and checks that every instantiation is declared under its gob
// name, including one nothing else refers to, and that fields refer to
// them by name.
func TestSchema_GenericInstantiations(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	enc := gob.NewEncoder(&buf)
	for _, v := range []any{
		schemaBox[any]{V: 1, Note: "n"},
		schemaEnvelope[any]{Kind: "k", Payload: 1},
		schemaGenericHolder{L: schemaList[any]{"x"}, P: schemaPage[string, any]{Items: map[string]any{"a": 1}}},
	} {
		require.NoError(t, enc.Encode(v))
	}
	schema, err := gobspect.New().Stream(&buf).Schema()
	require.NoError(t, err)
	for _, name := range []string{
		"schemaBox[interface {}]", "schemaEnvelope[interface {}]", "schemaList[interface {}]",
		"schemaPage[string,interface {}]", "schemaBox[struct { X int }]",
	} {
		_, ok := schema.TypeByName(name)
		assert.True(t, ok, "%s is declared", name)
	}
	holder, ok := schema.TypeByName("schemaGenericHolder")
	require.True(t, ok)
	require.Len(t, holder.Fields, 3)
	assert.Equal(t, "schemaList[interface {}]", holder.Fields[0].Type)
	assert.Equal(t, "schemaPage[string,interface {}]", holder.Fields[1].Type)
	assert.Equal(t, "schemaBox[struct { X int }]", holder.Fields[2].Type)
}

// duplicateNameTypes is the type table gob sends for an Order{Items []Item}
// and an Invoice{Lines []Item} whose Item types are different types of the
// same name, declared in different packages or functions.
func duplicateNameTypes() []gobspect.TypeInfo {
	ref := func(id int) *gobspect.TypeRef { return &gobspect.TypeRef{ID: id} }
	return []gobspect.TypeInfo{
		{ID: 64, Name: "Order", Kind: gobspect.TypeStruct, Fields: []gobspect.FieldInfo{{Name: "Items", TypeID: 66}}},
		{ID: 65, Name: "Item", Kind: gobspect.TypeStruct, Fields: []gobspect.FieldInfo{{Name: "A", TypeID: 2}}},
		{ID: 66, Name: "[]main.Item", Kind: gobspect.TypeSlice, Elem: ref(65)},
		{ID: 70, Name: "Invoice", Kind: gobspect.TypeStruct, Fields: []gobspect.FieldInfo{{Name: "Lines", TypeID: 72}}},
		{ID: 71, Name: "Item", Kind: gobspect.TypeStruct, Fields: []gobspect.FieldInfo{{Name: "B", TypeID: 6}}},
		{ID: 72, Name: "[]main.Item", Kind: gobspect.TypeSlice, Elem: ref(71)},
	}
}

// TestFormatSchema_DuplicateNames checks that two types with the same gob
// name get distinct declarations: the lower ID keeps the name, the other is
// declared as name_ID, and each reference uses the declaration it means.
// Both used to be declared as "Item", and both fields read []Item.
func TestFormatSchema_DuplicateNames(t *testing.T) {
	t.Parallel()
	schema := gobspect.FormatSchema(duplicateNameTypes())
	assert.Equal(t, strings.Join([]string{
		"type Invoice struct {",
		"  Lines  []Item_71",
		"}",
		"",
		"type Item struct {",
		"  A  int",
		"}",
		"",
		"type Item_71 struct {",
		"  B  string",
		"}",
		"",
		"type Order struct {",
		"  Items  []Item",
		"}",
	}, "\n"), schema.String())

	item, ok := schema.TypeByName("Item")
	require.True(t, ok)
	assert.Equal(t, 65, item.ID)
	other, ok := schema.TypeByName("Item_71")
	require.True(t, ok)
	assert.Equal(t, 71, other.ID)

	for _, tt := range []struct{ root, path, want string }{
		{"Order", "Items.0.A", "int"},
		{"Invoice", "Lines.0.B", "string"},
		{"Item_71", "B", "string"},
	} {
		p, err := query.Parse(tt.path)
		require.NoError(t, err)
		got, err := query.SchemaAt(schema, tt.root, p)
		require.NoError(t, err, "%s %s", tt.root, tt.path)
		assert.Equal(t, tt.want, got, "%s %s", tt.root, tt.path)
	}
	p, err := query.Parse("Lines.0.A")
	require.NoError(t, err)
	_, err = query.SchemaAt(schema, "Invoice", p)
	assert.Error(t, err, "Invoice's Item has no field A")
}

// TestFormatSchema_DuplicateNameFallback checks that a duplicate whose
// name_ID is itself a type's gob name falls back to typeN: gob names take
// precedence.
func TestFormatSchema_DuplicateNameFallback(t *testing.T) {
	t.Parallel()
	types := append(duplicateNameTypes(),
		gobspect.TypeInfo{ID: 80, Name: "Item_71", Kind: gobspect.TypeStruct})
	schema := gobspect.FormatSchema(types)
	invoice, ok := schema.TypeByName("Invoice")
	require.True(t, ok)
	assert.Equal(t, "[]type71", invoice.Fields[0].Type)
	decl, ok := schema.TypeByName("Item_71")
	require.True(t, ok)
	assert.Equal(t, 80, decl.ID)
	decl, ok = schema.TypeByName("type71")
	require.True(t, ok)
	assert.Equal(t, 71, decl.ID)
}

// TestSchema_DuplicateNamesFromEncoder checks the same for a stream a real
// encoder writes, holding two function-local types named Item.
func TestSchema_DuplicateNamesFromEncoder(t *testing.T) {
	t.Parallel()
	order := func() any {
		type Item struct{ A int }
		type Order struct{ Items []Item }
		return Order{Items: []Item{{1}}}
	}
	invoice := func() any {
		type Item struct{ B string }
		type Invoice struct{ Lines []Item }
		return Invoice{Lines: []Item{{"x"}}}
	}
	var buf bytes.Buffer
	enc := gob.NewEncoder(&buf)
	require.NoError(t, enc.Encode(order()))
	require.NoError(t, enc.Encode(invoice()))
	s := gobspect.New().Stream(&buf)
	schema, err := s.Schema()
	require.NoError(t, err)

	var ids []int
	for _, ti := range s.Types() {
		if ti.Name == "Item" {
			ids = append(ids, ti.ID)
		}
	}
	require.Len(t, ids, 2)
	lo, hi := min(ids[0], ids[1]), max(ids[0], ids[1])
	hiName := fmt.Sprintf("Item_%d", hi)

	item, ok := schema.TypeByName("Item")
	require.True(t, ok)
	assert.Equal(t, lo, item.ID)
	other, ok := schema.TypeByName(hiName)
	require.True(t, ok)
	assert.Equal(t, hi, other.ID)

	refs := map[string]string{}
	for _, d := range schema.Types {
		for _, f := range d.Fields {
			refs[d.Name+"."+f.Name] = f.Type
		}
	}
	assert.ElementsMatch(t, []string{"[]Item", "[]" + hiName}, []string{refs["Order.Items"], refs["Invoice.Lines"]})
	assert.NotEqual(t, refs["Order.Items"], refs["Invoice.Lines"])
}

// TestSchema_JSONIncludesID checks that each declaration's JSON names the
// stream type ID behind it.
func TestSchema_JSONIncludesID(t *testing.T) {
	t.Parallel()
	out, err := gobspect.FormatSchema(duplicateNameTypes()).JSON()
	require.NoError(t, err)
	var decls []struct {
		Name string `json:"name"`
		ID   int    `json:"id"`
	}
	require.NoError(t, json.Unmarshal(out, &decls))
	got := map[string]int{}
	for _, d := range decls {
		got[d.Name] = d.ID
	}
	assert.Equal(t, map[string]int{"Invoice": 70, "Item": 65, "Item_71": 71, "Order": 64}, got)
}

// TestFormatSchema_NamedContainerHint checks that a named container gob
// sends unnamed, such as a List []*Item reached as a map value, does not
// lend its own name to its element type: only the reflect name of an
// anonymous container names its parts. The element was declared "List".
func TestFormatSchema_NamedContainerHint(t *testing.T) {
	t.Parallel()
	ref := func(id int) *gobspect.TypeRef { return &gobspect.TypeRef{ID: id} }
	schema := gobspect.FormatSchema([]gobspect.TypeInfo{
		{ID: 64, Name: "Root", Kind: gobspect.TypeStruct, Fields: []gobspect.FieldInfo{{Name: "M", TypeID: 65}}},
		{ID: 65, Name: "map[string]main.List", Kind: gobspect.TypeMap, Key: ref(6), Elem: ref(66)},
		{ID: 66, Kind: gobspect.TypeSlice, Elem: ref(67)},
		{ID: 67, Kind: gobspect.TypeStruct, Fields: []gobspect.FieldInfo{{Name: "N", TypeID: 6}}},
	})
	root, ok := schema.TypeByName("Root")
	require.True(t, ok)
	assert.Equal(t, "map[string][]type67", root.Fields[0].Type)
	_, ok = schema.TypeByName("List")
	assert.False(t, ok)
}
