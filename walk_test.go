package gobspect_test

import (
	"slices"
	"testing"

	"github.com/codepuke/gobspect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// collectChildren gathers Children(v) as rendered steps and child values.
func collectChildren(v gobspect.Value) ([]string, []gobspect.Value) {
	var steps []string
	var vals []gobspect.Value
	for st, c := range gobspect.Children(v) {
		steps = append(steps, st.String())
		vals = append(vals, c)
	}
	return steps, vals
}

func TestChildren(t *testing.T) {
	t.Parallel()
	key := gobspect.StructValue{TypeName: "K", Fields: []gobspect.Field{{Name: "A", Value: gobspect.IntValue{V: 1}}}}
	tests := []struct {
		name      string
		v         gobspect.Value
		wantSteps []string
		wantVals  []gobspect.Value
	}{
		{
			name: "struct",
			v: gobspect.StructValue{Fields: []gobspect.Field{
				{Name: "A", Value: gobspect.IntValue{V: 1}},
				{Name: "B", Value: gobspect.StringValue{V: "x"}},
			}},
			wantSteps: []string{".A", ".B"},
			wantVals:  []gobspect.Value{gobspect.IntValue{V: 1}, gobspect.StringValue{V: "x"}},
		},
		{
			name: "map keys then values, entry by entry",
			v: gobspect.MapValue{Entries: []gobspect.MapEntry{
				{Key: gobspect.StringValue{V: "a"}, Value: gobspect.IntValue{V: 1}},
				{Key: key, Value: gobspect.IntValue{V: 2}},
			}},
			wantSteps: []string{"{key 0}", `["a"]`, "{key 1}", "{value 1}"},
			wantVals: []gobspect.Value{
				gobspect.StringValue{V: "a"}, gobspect.IntValue{V: 1},
				key, gobspect.IntValue{V: 2},
			},
		},
		{
			name:      "slice",
			v:         gobspect.SliceValue{Elems: []gobspect.Value{gobspect.BoolValue{V: true}, gobspect.NilValue{}}},
			wantSteps: []string{"[0]", "[1]"},
			wantVals:  []gobspect.Value{gobspect.BoolValue{V: true}, gobspect.NilValue{}},
		},
		{
			name:      "array",
			v:         gobspect.ArrayValue{Len: 1, Elems: []gobspect.Value{gobspect.UintValue{V: 7}}},
			wantSteps: []string{"[0]"},
			wantVals:  []gobspect.Value{gobspect.UintValue{V: 7}},
		},
		{
			name:      "interface",
			v:         gobspect.InterfaceValue{TypeName: "main.T", Value: gobspect.IntValue{V: 3}},
			wantSteps: []string{".(main.T)"},
			wantVals:  []gobspect.Value{gobspect.IntValue{V: 3}},
		},
		{
			name:      "nil interface",
			v:         gobspect.InterfaceValue{},
			wantSteps: []string{".(\"\")"},
			wantVals:  []gobspect.Value{gobspect.NilValue{}},
		},
		{
			name:      "go nil children become NilValue",
			v:         gobspect.StructValue{Fields: []gobspect.Field{{Name: "A"}}},
			wantSteps: []string{".A"},
			wantVals:  []gobspect.Value{gobspect.NilValue{}},
		},
		{name: "scalar", v: gobspect.IntValue{V: 1}},
		{name: "opaque", v: gobspect.OpaqueValue{Raw: []byte{1}}},
		{name: "go nil", v: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			steps, vals := collectChildren(tt.v)
			assert.Equal(t, tt.wantSteps, steps)
			assert.Equal(t, tt.wantVals, vals)
		})
	}
}

func TestChildren_StepFields(t *testing.T) {
	t.Parallel()
	k := gobspect.IntValue{V: 9}
	m := gobspect.MapValue{Entries: []gobspect.MapEntry{{Key: k, Value: gobspect.StringValue{V: "v"}}}}
	var steps []gobspect.Step
	for st := range gobspect.Children(m) {
		steps = append(steps, st)
	}
	assert.Equal(t, []gobspect.Step{
		{Kind: gobspect.StepMapKey, Index: 0, Key: k},
		{Kind: gobspect.StepMapValue, Index: 0, Key: k},
	}, steps)

	// Stopping after the first child yields nothing more.
	n := 0
	for range gobspect.Children(m) {
		n++
		break
	}
	assert.Equal(t, 1, n)
}

func TestWalk_PreOrderWithPaths(t *testing.T) {
	t.Parallel()
	root := gobspect.StructValue{TypeName: "Order", Fields: []gobspect.Field{
		{Name: "ID", Value: gobspect.IntValue{V: 1}},
		{Name: "Tags", Value: gobspect.MapValue{Entries: []gobspect.MapEntry{
			{Key: gobspect.StringValue{V: "region"}, Value: gobspect.StringValue{V: "eu"}},
		}}},
		{Name: "Lines", Value: gobspect.SliceValue{Elems: []gobspect.Value{
			gobspect.InterfaceValue{TypeName: "main.Line", Value: gobspect.StructValue{Fields: []gobspect.Field{
				{Name: "Qty", Value: gobspect.IntValue{V: 2}},
			}}},
		}}},
	}}
	var paths []string
	var kinds []gobspect.Kind
	for p, v := range gobspect.Walk(root) {
		paths = append(paths, p.String())
		kinds = append(kinds, v.Kind())
	}
	assert.Equal(t, []string{
		"",
		".ID",
		".Tags",
		".Tags{key 0}",
		`.Tags["region"]`,
		".Lines",
		".Lines[0]",
		".Lines[0].(main.Line)",
		".Lines[0].(main.Line).Qty",
	}, paths)
	assert.Equal(t, []gobspect.Kind{
		gobspect.KindStruct, gobspect.KindInt, gobspect.KindMap, gobspect.KindString,
		gobspect.KindString, gobspect.KindSlice, gobspect.KindInterface,
		gobspect.KindStruct, gobspect.KindInt,
	}, kinds)
}

func TestWalk_EarlyBreak(t *testing.T) {
	t.Parallel()
	root := gobspect.SliceValue{Elems: []gobspect.Value{
		gobspect.IntValue{V: 1}, gobspect.IntValue{V: 2}, gobspect.IntValue{V: 3},
	}}
	var seen []gobspect.Value
	for _, v := range gobspect.Walk(root) {
		seen = append(seen, v)
		if len(seen) == 2 {
			break
		}
	}
	assert.Equal(t, []gobspect.Value{root, gobspect.IntValue{V: 1}}, seen)

	// Breaking on the root yields nothing else.
	n := 0
	for range gobspect.Walk(root) {
		n++
		break
	}
	assert.Equal(t, 1, n)
}

func TestWalk_NilRoot(t *testing.T) {
	t.Parallel()
	var got []gobspect.Value
	for p, v := range gobspect.Walk(nil) {
		assert.Empty(t, p)
		got = append(got, v)
	}
	assert.Equal(t, []gobspect.Value{gobspect.NilValue{}}, got)
}

// TestWalk_PathReuse checks the documented contract: the yielded Path is
// reused, a clone survives, and appending to a yielded Path cannot corrupt
// later ones.
func TestWalk_PathReuse(t *testing.T) {
	t.Parallel()
	root := gobspect.StructValue{Fields: []gobspect.Field{
		{Name: "A", Value: gobspect.StructValue{Fields: []gobspect.Field{{Name: "X", Value: gobspect.IntValue{}}}}},
		{Name: "B", Value: gobspect.StructValue{Fields: []gobspect.Field{{Name: "Y", Value: gobspect.IntValue{}}}}},
	}}
	var kept []gobspect.Path
	var rendered []string
	for p := range gobspect.Walk(root) {
		_ = append(p, gobspect.Step{Kind: gobspect.StepField, Name: "junk"})
		kept = append(kept, slices.Clone(p))
		rendered = append(rendered, p.String())
	}
	want := []string{"", ".A", ".A.X", ".B", ".B.Y"}
	assert.Equal(t, want, rendered)
	for i, p := range kept {
		assert.Equal(t, want[i], p.String())
	}
}

// TestWalk_Deep walks a hand-built chain far deeper than the decoder allows,
// which a recursive walk would handle only with a very large stack.
func TestWalk_Deep(t *testing.T) {
	t.Parallel()
	const depth = 200_000
	var v gobspect.Value = gobspect.IntValue{V: 1}
	for range depth {
		v = gobspect.InterfaceValue{TypeName: "T", Value: v}
	}
	n, maxLen := 0, 0
	for p := range gobspect.Walk(v) {
		n++
		maxLen = max(maxLen, len(p))
	}
	assert.Equal(t, depth+1, n)
	assert.Equal(t, depth, maxLen)
}

// TestWalk_DecodedStream checks that Walk reaches every node of a decoded
// value, map keys included, by counting the opaques in a stream.
func TestWalk_DecodedStream(t *testing.T) {
	t.Parallel()
	type withTimes struct {
		ByTime map[string]int
		Items  []int
	}
	vals := decode(t, withTimes{ByTime: map[string]int{"a": 1, "b": 2}, Items: []int{4, 5, 6}})
	require.Len(t, vals, 1)
	counts := map[gobspect.Kind]int{}
	for _, v := range gobspect.Walk(vals[0]) {
		counts[v.Kind()]++
	}
	assert.Equal(t, map[gobspect.Kind]int{
		gobspect.KindStruct: 1,
		gobspect.KindMap:    1,
		gobspect.KindString: 2,
		gobspect.KindSlice:  1,
		gobspect.KindInt:    5,
	}, counts)
}

func TestStepAndPath_String(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		path gobspect.Path
		want string
	}{
		{"empty", nil, ""},
		{"field", gobspect.Path{{Kind: gobspect.StepField, Name: "Name"}}, ".Name"},
		{"unprintable field", gobspect.Path{{Kind: gobspect.StepField, Name: "a\x1bb"}}, `."a\x1bb"`},
		{"index", gobspect.Path{{Kind: gobspect.StepIndex, Index: 12}}, "[12]"},
		{"int key", gobspect.Path{{Kind: gobspect.StepMapValue, Index: 3, Key: gobspect.IntValue{V: -4}}}, "[-4]"},
		{"interface key", gobspect.Path{{Kind: gobspect.StepMapValue, Key: gobspect.InterfaceValue{TypeName: "string", Value: gobspect.StringValue{V: "k"}}}}, `["k"]`},
		{"float key", gobspect.Path{{Kind: gobspect.StepMapValue, Index: 2, Key: gobspect.FloatValue{V: 1.5}}}, "{value 2}"},
		{"map key", gobspect.Path{{Kind: gobspect.StepMapKey, Index: 1, Key: gobspect.StringValue{V: "k"}}}, "{key 1}"},
		{"interface", gobspect.Path{{Kind: gobspect.StepInterface, Name: "*big.Int"}}, ".(*big.Int)"},
		{
			"nested",
			gobspect.Path{
				{Kind: gobspect.StepField, Name: "Orders"},
				{Kind: gobspect.StepIndex, Index: 2},
				{Kind: gobspect.StepField, Name: "Tags"},
				{Kind: gobspect.StepMapValue, Key: gobspect.StringValue{V: "region"}},
			},
			`.Orders[2].Tags["region"]`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, tt.path.String())
		})
	}
	assert.Equal(t, "map-key", gobspect.StepMapKey.String())
	assert.Equal(t, "StepKind(0)", gobspect.StepKind(0).String())
	assert.Equal(t, "StepKind(9)", gobspect.StepKind(9).String())
}
