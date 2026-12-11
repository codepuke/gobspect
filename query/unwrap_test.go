package query

import (
	"testing"

	"github.com/codepuke/gobspect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every navigation step, filter, descent, key lookup and projection unwraps
// the full InterfaceValue chain with gobspect.Unwrap, not just one layer: an
// `any` field holding an `any` (or a value re-wrapped by hand) arrives as
// nested InterfaceValues.

// nested wraps v in depth InterfaceValue layers.
func nested(depth int, v gobspect.Value) gobspect.Value {
	for range depth {
		v = wrapped("any", v)
	}
	return v
}

func TestNestedInterfaceNavigation(t *testing.T) {
	t.Parallel()

	rec := makeStruct("Rec",
		makeField("Name", nested(2, makeString("x"))),
		makeField("Tags", nested(2, makeSlice(nested(2, makeString("prod"))))),
		makeField("Count", nested(3, makeInt(7))),
	)
	root := makeStruct("Root",
		makeField("Items", nested(2, makeSlice(nested(2, rec)))),
		makeField("Meta", nested(2, makeMap(entry(nested(2, makeString("k")), nested(2, makeString("v")))))),
	)

	tests := []struct {
		name string
		root gobspect.Value
		expr string
		want []gobspect.Value
	}{
		{"field through nested root", nested(2, rec), "Name", []gobspect.Value{makeString("x")}},
		{"index through nested slice", root, "Items.0.Name", []gobspect.Value{makeString("x")}},
		{"wildcard through nested slice", root, "Items.*.Count", []gobspect.Value{makeInt(7)}},
		{"glob filter on nested string field", root, "Items[Name=x].Count", []gobspect.Value{makeInt(7)}},
		{"numeric filter on nested int field", root, "Items[Count==7].Name", []gobspect.Value{makeString("x")}},
		{"contains filter on nested slice field", root, "Items[Tags~prod].Name", []gobspect.Value{makeString("x")}},
		{"named descent", root, "..Name", []gobspect.Value{makeString("x")}},
		{"wildcard descent", root, "..[Name=x].Count", []gobspect.Value{makeInt(7)}},
		{"nested map key and value", root, "Meta.k", []gobspect.Value{makeString("v")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, All(tt.root, tt.expr))
		})
	}

	t.Run("keys through nested wrappers", func(t *testing.T) {
		t.Parallel()
		keys, ok := Keys(root, "Meta")
		require.True(t, ok)
		assert.Equal(t, []string{"k"}, keys)
	})
}

func TestNilInterfaceBehavesAsNilValue(t *testing.T) {
	t.Parallel()

	nilIV := gobspect.InterfaceValue{TypeName: "", Value: nil}

	v, ok := Get(nilIV, "")
	require.True(t, ok)
	assert.Equal(t, gobspect.NilValue{}, v)

	v, ok = Get(makeStruct("R", makeField("X", nested(2, nilIV))), "X")
	require.True(t, ok)
	assert.Equal(t, gobspect.NilValue{}, v)

	_, ok = Get(makeStruct("R", makeField("X", nilIV)), "X.Y")
	assert.False(t, ok)

	// A nil interface field is present (it was on the wire) but is not a
	// string, so it passes [X!] and fails [X=*].
	recs := makeSlice(makeStruct("R", makeField("X", nilIV)))
	assert.Len(t, All(recs, "[X!]"), 1)
	assert.Empty(t, All(recs, "[X=*]"))
}

func TestProjectionUnwrapsEveryStep(t *testing.T) {
	t.Parallel()

	item := makeStruct("Item",
		makeField("SKU", makeString("A1")),
		makeField("Meta", nested(2, makeStruct("Meta",
			makeField("Owner", nested(1, makeString("ann"))),
		))),
	)

	got := MustGet(nested(2, item), "SKU,Meta/Owner")
	sv, ok := got.(gobspect.StructValue)
	require.True(t, ok)
	require.Len(t, sv.Fields, 2)
	assert.Equal(t, "Owner", sv.Fields[1].Name)
	assert.Equal(t, makeString("ann"), sv.Fields[1].Value)
}

// TestGoNilValueBehavesAsNilValue checks that a Go nil Value, which only a
// hand-built tree holds, is a nil node wherever it sits, as Walk, Format and
// ToJSON treat it. It used to be skipped as if missing.
func TestGoNilValueBehavesAsNilValue(t *testing.T) {
	t.Parallel()
	rec := gobspect.StructValue{TypeName: "R", Fields: []gobspect.Field{{Name: "X"}}}
	list := gobspect.SliceValue{Elems: []gobspect.Value{nil, rec}}
	m := gobspect.MapValue{Entries: []gobspect.MapEntry{{Key: gobspect.StringValue{V: "k"}}}}

	tests := []struct {
		name string
		root gobspect.Value
		expr string
		want []gobspect.Value
	}{
		{"root", nil, "", []gobspect.Value{gobspect.NilValue{}}},
		{"field", rec, "X", []gobspect.Value{gobspect.NilValue{}}},
		{"element by index", list, "0", []gobspect.Value{gobspect.NilValue{}}},
		{"wildcard", list, "*", []gobspect.Value{gobspect.NilValue{}, rec}},
		{"map value", m, "k", []gobspect.Value{gobspect.NilValue{}}},
		{"descent", list, "..X", []gobspect.Value{gobspect.NilValue{}}},
		{"through a nil", rec, "X.Y", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, All(tt.root, tt.expr))
		})
	}
}
