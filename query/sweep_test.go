package query_test

import (
	"bytes"
	"encoding/gob"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/codepuke/gobspect"
	"github.com/codepuke/gobspect/query"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Regression tests for the query findings of the 2026-12 bug sweep. Each one
// failed before its fix.

func str(s string) gobspect.Value { return gobspect.StringValue{V: s} }
func num(i int64) gobspect.Value  { return gobspect.IntValue{V: i} }

func rec(kv ...any) gobspect.StructValue {
	s := gobspect.StructValue{TypeName: "Rec"}
	for i := 0; i < len(kv); i += 2 {
		s.Fields = append(s.Fields, gobspect.Field{Name: kv[i].(string), Value: kv[i+1].(gobspect.Value)})
	}
	return s
}

func mapRec(kv ...any) gobspect.MapValue {
	var m gobspect.MapValue
	for i := 0; i < len(kv); i += 2 {
		m.Entries = append(m.Entries, gobspect.MapEntry{Key: str(kv[i].(string)), Value: kv[i+1].(gobspect.Value)})
	}
	return m
}

func list(vs ...gobspect.Value) gobspect.SliceValue { return gobspect.SliceValue{Elems: vs} }

// decodeOne gob-encodes v and decodes it back with gobspect.
func decodeOne(t *testing.T, v any) gobspect.Value {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, gob.NewEncoder(&buf).Encode(v))
	vals, err := gobspect.New().Stream(&buf).Collect()
	require.NoError(t, err)
	require.Len(t, vals, 1)
	return vals[0]
}

// #9: '*' matches '/', '?' matches one rune, and malformed globs are parse
// errors instead of patterns that silently never match.
func TestSweepGlob(t *testing.T) {
	t.Parallel()

	r := list(rec("URL", str("http://x/y"), "Path", str("a/c"), "Code", str("é"), "N", num(5)))
	matches := []string{
		"[URL=*]",
		"[URL=http*]",
		"[URL=*/y]",
		"[URL=http://*/*]",
		"[Path=a?c]",
		"[Path=?*]",
		"[Code=?]",
		`[Code="[é]"]`,
		`[Path="[a-c]/[^x]"]`,
		`[URL="http\://x/y"]`,
	}
	for _, expr := range matches {
		t.Run(expr, func(t *testing.T) {
			t.Parallel()
			assert.Len(t, query.All(r, expr), 1)
		})
	}

	misses := []string{
		"[Path=?]",      // one rune, not three
		"[Code=??]",     // é is one rune
		`[Path="a\?c"]`, // escaped: a literal '?'
		"[N=*]",         // globs never match non-string values...
		"[N!=x]",        // ...in either polarity
	}
	for _, expr := range misses {
		t.Run(expr, func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, query.All(r, expr))
		})
	}

	for _, expr := range []string{`[N="[a-"]`, `[N=\]`, `[N~"[]"]`, `[N!="[z-a]"]`} {
		t.Run("malformed "+expr, func(t *testing.T) {
			t.Parallel()
			_, err := query.Parse(expr)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "invalid glob pattern")
		})
	}
}

// #9: globs never match opaque values, even ones whose decoded form is a
// string (time.Time, UUIDs).
func TestSweepGlobOnOpaque(t *testing.T) {
	t.Parallel()

	type Event struct{ At time.Time }
	root := decodeOne(t, []Event{{At: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}})
	assert.Empty(t, query.All(root, "[At=*]"))
	assert.Empty(t, query.All(root, "[At!=x]"))
	assert.Len(t, query.All(root, "[At!]"), 1)
}

// #10: struct records and map records filter the same way; [a][b] is
// [a && b], and a filter after '*' tests each element.
func TestSweepMapRecordFilters(t *testing.T) {
	t.Parallel()

	shapes := map[string]gobspect.Value{
		"structs": rec("Orders", list(
			rec("Status", str("active"), "Region", str("us")),
			rec("Status", str("active"), "Region", str("eu")),
			rec("Status", str("shipped"), "Region", str("us")),
		)),
		"maps": rec("Orders", list(
			mapRec("Status", str("active"), "Region", str("us")),
			mapRec("Status", str("active"), "Region", str("eu")),
			mapRec("Status", str("shipped"), "Region", str("us")),
		)),
	}
	tests := []struct {
		expr string
		want int
	}{
		{"Orders[Status=active]", 2},
		{"Orders[Status=active][Region=us]", 1},
		{"Orders[Status=active][Region=us].Region", 1},
		{"Orders.*[Status=shipped]", 1},
		{"Orders.*[Status=active][Region=eu]", 1},
		{"Orders.*[Status=shipped]|[Region=eu]", 2},
		{"Orders[Region=us][Status=active]|[Status=shipped]", 2},
	}
	for name, root := range shapes {
		for _, tt := range tests {
			t.Run(name+" "+tt.expr, func(t *testing.T) {
				t.Parallel()
				assert.Len(t, query.All(root, tt.expr), tt.want)
			})
		}
	}
}

// #10 on a real stream: the gq README's Orders.*[Status=shipped] over map
// records.
func TestSweepMapRecordFiltersRealStream(t *testing.T) {
	t.Parallel()

	type Doc struct{ Orders []map[string]string }
	root := decodeOne(t, Doc{Orders: []map[string]string{
		{"Status": "shipped", "Customer": "ann"},
		{"Status": "pending", "Customer": "bob"},
	}})
	got := query.All(root, "Orders.*[Status=shipped].Customer")
	assert.Equal(t, []gobspect.Value{str("ann")}, got)
}

// #11: integer-looking segments reach string map keys exactly as written.
func TestSweepNonCanonicalNumericKeys(t *testing.T) {
	t.Parallel()

	m := mapRec("02134", str("zip"), "-1", str("neg"), "-0", str("negzero"), "7", str("seven"))
	for key, want := range map[string]string{"02134": "zip", "-1": "neg", "-0": "negzero", "7": "seven"} {
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			got, ok := query.Get(m, key)
			require.True(t, ok)
			assert.Equal(t, str(want), got)

			p, err := query.Parse(key)
			require.NoError(t, err)
			assert.Equal(t, key, p.String())
		})
	}
	_, ok := query.Get(m, "2134")
	assert.False(t, ok, "2134 is not the key 02134")
}

// Parser edge cases: quoted patterns holding "!]", and descent names
// validated like every other name.
func TestSweepParserEdgeCases(t *testing.T) {
	t.Parallel()

	for _, expr := range []string{`[Note="[urgent!]"]`, `[Note="x!]y"]`, `[Note="a!!]"]`, `[Note="\\[urgent!\\]"]`} {
		_, err := query.Parse(expr)
		assert.NoError(t, err, expr)
	}

	r := list(rec("Note", str("x!]y")), rec("Note", str("[urgent!]")))
	assert.Len(t, query.All(r, `[Note="x!]y"]`), 1)
	assert.Len(t, query.All(r, `[Note="\\[urgent!\\]"]`), 1)

	for _, expr := range []string{"..a b", "..a=b", "..a]", "..a,b", "..SKU,Price"} {
		_, err := query.Parse(expr)
		assert.Error(t, err, expr)
	}

	_, err := query.Parse("A/Zip,B/Zip")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `duplicate projection column "Zip"`)
}

// Hex-float and NaN literals are floats, not overflowed integers; NaN
// compares false under every operator; out-of-range literals saturate.
func TestSweepNumericLiterals(t *testing.T) {
	t.Parallel()

	r := list(
		rec("N", gobspect.IntValue{V: 5}),
		rec("N", gobspect.UintValue{V: 20}),
		rec("N", gobspect.FloatValue{V: 1.5}),
	)
	tests := []struct {
		expr string
		want int
	}{
		{"[N<0x1p4]", 2}, // 5 and 1.5 are below 16; 20 is not
		{"[N>0x1p4]", 1},
		{"[N==0x1p4]", 0},
		{"[N==NaN]", 0},
		{"[N<NaN]", 0},
		{"[N>NaN]", 0},
		{"[N<=NaN]", 0},
		{"[N>=NaN]", 0},
		{"[N<Inf]", 3},
		{"[N>-Inf]", 3},
		{"[N<1e400]", 3},
		{"[N>-1e400]", 3},
		{"[N<" + strings.Repeat("9", 400) + "]", 3},
		{"[N>-" + strings.Repeat("9", 400) + "]", 3},
		{"[N==" + strings.Repeat("9", 400) + "]", 0},
		{"[N<5.5]", 2},
		{"[N>4.5]", 2},
		{"[N==5.0]", 1},
	}
	for _, tt := range tests {
		t.Run(tt.expr, func(t *testing.T) {
			t.Parallel()
			assert.Len(t, query.All(r, tt.expr), tt.want)
		})
	}
}

// Chained descents yield each node once instead of once per enclosing match,
// and stay linear on deep self-similar trees.
func TestSweepChainedDescentDedupe(t *testing.T) {
	t.Parallel()

	// A{B:1, A:{B:2, A:{B:3}}}: ..A..B must find 2 and 3 once each.
	inner := rec("B", num(3))
	mid := rec("B", num(2), "A", inner)
	root := rec("B", num(1), "A", mid)
	assert.Equal(t, []gobspect.Value{num(2), num(3)}, query.All(root, "..A..B"))
	assert.Equal(t, []gobspect.Value{num(3)}, query.All(root, "..A..A..B"))

	// A 200-deep chain of A's: k chained descents used to produce
	// C(depth, k) results.
	var deep gobspect.Value = rec("B", num(0))
	for i := 1; i <= 200; i++ {
		deep = rec("B", num(int64(i)), "A", deep)
	}
	got := query.All(deep, "..A..A..A..A..B")
	assert.Len(t, got, 197, "each B below the fourth A, once")

	// Wildcard descents chain the same way.
	assert.Len(t, query.All(deep, "..[A!]..[A!]..[B==3]"), 1)
	assert.Len(t, query.All(deep, "..[A!]..[A!]..[B!]"), 201, "every B, once")
}

// A filter after a descent could pass one node on twice: once as an element
// of a collection the descent found, and once as itself, found by the
// descent one level down. The audit found "..B[B!!]" yielding it twice.
func TestDescentFilterDedupe(t *testing.T) {
	t.Parallel()

	// {B: map{"B": 1, "x": 1}}: the map is root.B, and its entry 1 is
	// both an element of it and the map's own B. The "x" entry is a
	// different node with an equal value, so it stays.
	m := mapRec("B", num(1), "x", num(1))
	root := rec("B", m)
	assert.Equal(t, []gobspect.Value{num(1), num(1)}, query.All(root, "..B[B!!]"))
	assert.Equal(t, []gobspect.Value{num(1), num(1)}, query.All(root, "..B.*"), "wildcards never needed it")

	// Segments between the descent and the filter: N.B is the map, and
	// the map's own B is its entry.
	inner := mapRec("B", rec("V", num(2)))
	root = rec("B", rec("B", inner))
	assert.Equal(t, []gobspect.Value{rec("V", num(2))}, query.All(root, "..B.B[V==2]"))

	// Get and the count agree with All.
	v, ok := query.Get(root, "..B.B[V==2].V")
	require.True(t, ok)
	assert.Equal(t, num(2), v)
	assert.Len(t, query.All(root, "..B.B[V==2].V"), 1)

	// Projections are fresh nodes every time: equal projections of
	// different records all stay.
	two := list(rec("A", num(1)), rec("A", num(1)))
	assert.Len(t, query.All(rec("L", two), "..[A!].A,B[A==1]"), 2)
}

// MustGet's panic names the furthest segment any branch reached, from the
// lazy walk itself (the eager duplicate evaluator is gone).
func TestSweepMustGetNamesDeepestSegment(t *testing.T) {
	t.Parallel()

	root := rec("Items", list(
		rec("A", rec()),
		rec("A", rec("B", rec())),
	))
	msg := panicMessage(func() { query.MustGet(root, "Items.*.A.B.C") })
	assert.Equal(t, `query.MustGet: path "Items.*.A.B.C" did not resolve at segment "C"`, msg)

	msg = panicMessage(func() { query.MustAll(root, "Items[A!].A.B.C") })
	assert.Equal(t, `query.MustAll: path "Items[A!].A.B.C" matched nothing at segment "C"`, msg)
}

func panicMessage(f func()) (msg string) {
	defer func() { msg = fmt.Sprint(recover()) }()
	f()
	return ""
}

// #8: SchemaAt resolves paths through slices and maps of structs on real
// streams, where composite types carry reflect names ("[]main.LineItem") on
// the wire. FormatSchema writes them in terms of declared names
// ("[]LineItem"), and the results use those.
func TestSweepSchemaAtRealStream(t *testing.T) {
	t.Parallel()

	type SweepItem struct {
		SKU   string
		Price int
	}
	type SweepOrder struct {
		Items []SweepItem
		ByKey map[string]SweepItem
		Meta  any
		Anys  []any
		Count map[int]string
	}
	type SweepNode struct {
		Name string
		Kids []*SweepNode
	}

	schemaOf := func(t *testing.T, v any) *gobspect.Schema {
		t.Helper()
		var buf bytes.Buffer
		require.NoError(t, gob.NewEncoder(&buf).Encode(v))
		s, err := gobspect.New().Stream(&buf).Schema()
		require.NoError(t, err)
		return s
	}
	gob.Register(SweepItem{})
	orders := schemaOf(t, SweepOrder{
		Items: []SweepItem{{"a", 1}},
		ByKey: map[string]SweepItem{"a": {"b", 2}},
		Meta:  SweepItem{"c", 3},
		Anys:  []any{SweepItem{"d", 4}},
		Count: map[int]string{1: "x"},
	})
	nodes := schemaOf(t, SweepNode{Name: "root", Kids: []*SweepNode{{Name: "kid"}}})

	tests := []struct {
		schema *gobspect.Schema
		root   string
		expr   string
		want   string
	}{
		{orders, "SweepOrder", "Items.0.Price", "int"},
		{orders, "SweepOrder", "Items.*.Price", "int"},
		{orders, "SweepOrder", "Items[SKU=a].Price", "int"},
		{orders, "SweepOrder", "ByKey.a.Price", "int"},
		{orders, "SweepOrder", "ByKey.*.SKU", "string"},
		{orders, "SweepOrder", "Items.0", "SweepItem"},
		{orders, "SweepOrder", "Items..Price", "int"},
		// ByKey's keys are data: at runtime "..Price" also matches a ByKey
		// entry keyed "Price", whose value is a SweepItem, and Meta/Anys hold
		// interfaces that could contain anything.
		{orders, "SweepOrder", "..Price", "SweepItem|int|interface{}"},
		{orders, "SweepOrder", "Meta.Price", "interface{}"},
		{orders, "SweepOrder", "Meta.Owner.Name", "interface{}"},
		{orders, "SweepOrder", "Anys.0.Price", "interface{}"},
		{orders, "SweepOrder", "Meta[Price>1]", "interface{}"},
		{orders, "SweepOrder", "Count.*", "string"},
		{nodes, "SweepNode", "Kids.0.Name", "string"},
		{nodes, "SweepNode", "Kids.*.Kids.*.Kids", "[]SweepNode"},
		{nodes, "SweepNode", "..Kids..Name", "string"},
	}
	for _, tt := range tests {
		t.Run(tt.expr, func(t *testing.T) {
			t.Parallel()
			p, err := query.Parse(tt.expr)
			require.NoError(t, err)
			got, err := query.SchemaAt(tt.schema, tt.root, p)
			require.NoError(t, err, "schema:\n%s", tt.schema)
			assert.Equal(t, tt.want, got)
		})
	}

	// An index on a map looks up a string key, so it never matches a
	// map[int]T at runtime, and SchemaAt agrees.
	for _, expr := range []string{"Count.1", "Count.x"} {
		p, err := query.Parse(expr)
		require.NoError(t, err)
		_, err = query.SchemaAt(orders, "SweepOrder", p)
		assert.Error(t, err, expr)
	}
	root := decodeOne(t, SweepOrder{Count: map[int]string{1: "x"}})
	assert.Empty(t, query.All(root, "Count.1"))
}
