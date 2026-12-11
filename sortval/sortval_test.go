package sortval_test

import (
	"testing"

	"github.com/codepuke/gobspect"
	"github.com/codepuke/gobspect/query"
	"github.com/codepuke/gobspect/sortval"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func makeStruct(fields ...gobspect.Field) gobspect.Value {
	return gobspect.StructValue{Fields: fields}
}

func strStruct(name string) gobspect.Value {
	return gobspect.StructValue{
		Fields: []gobspect.Field{
			{Name: "Name", Value: gobspect.StringValue{V: name}},
		},
	}
}

// key returns a SortKey for the query path expr.
func key(expr string, desc bool) sortval.SortKey {
	p, err := query.Parse(expr)
	if err != nil {
		panic(err) // a constant expression in the test
	}
	return sortval.SortKey{Path: p, Desc: desc}
}

func ascKeys(exprs ...string) []sortval.SortKey {
	keys := make([]sortval.SortKey, len(exprs))
	for i, e := range exprs {
		keys[i] = key(e, false)
	}
	return keys
}

func descKeys(exprs ...string) []sortval.SortKey {
	keys := make([]sortval.SortKey, len(exprs))
	for i, e := range exprs {
		keys[i] = key(e, true)
	}
	return keys
}

// keyStrings renders a spec's keys as "path" or "path:desc".
func keyStrings(keys []sortval.SortKey) []string {
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = k.Path.String()
		if k.Desc {
			out[i] += ":desc"
		}
	}
	return out
}

// — ParseSortSpec tests ——————————————————————————————————————————————————————

func TestParseSortSpec(t *testing.T) {
	tests := []struct {
		name string
		expr string
		opts sortval.ParseOptions
		want []string
	}{
		{name: "single key", expr: "Name", want: []string{"Name"}},
		{name: "multiple keys with whitespace", expr: " Name , Date ", want: []string{"Name", "Date"}},
		{name: "default desc applies to bare keys", expr: "Name", opts: sortval.ParseOptions{Desc: true}, want: []string{"Name:desc"}},
		{name: "per-key desc suffix", expr: "Name,Score:desc", want: []string{"Name", "Score:desc"}},
		{
			name: "explicit asc overrides default desc", expr: "Name:asc,Score",
			opts: sortval.ParseOptions{Desc: true}, want: []string{"Name", "Score:desc"},
		},
		{name: "direction case-insensitive", expr: "Name:DESC", want: []string{"Name:desc"}},
		{name: "nested path", expr: "Address.Zip:desc", want: []string{"Address.Zip:desc"}},
		{name: "leading dot", expr: ".Name", want: []string{"Name"}},
		{name: "the value itself", expr: ".", want: []string{""}},
		{name: "the value itself, descending", expr: ".:desc", want: []string{":desc"}},
		{name: "colon inside a filter", expr: "Items[At=12:30].Qty", want: []string{"Items[At=12:30].Qty"}},
		{name: "comma inside a filter", expr: `Tags[Name="a,b"].N,Score`, want: []string{"Tags[Name=a,b].N", "Score"}},
		{name: "quote inside an unquoted pattern", expr: `[A=x"y],B:desc`, want: []string{`[A="x\"y"]`, "B:desc"}},
		{name: "whitespace around the direction", expr: "Name : desc", want: []string{"Name:desc"}},
		{name: "mixed-case direction", expr: "Name:Asc", opts: sortval.ParseOptions{Desc: true}, want: []string{"Name"}},
		{name: "colon in a map key", expr: "Labels.app:tier", want: []string{"Labels.app:tier"}},
		{name: "colon in a map key, with a direction", expr: "Labels.app:tier:desc", want: []string{"Labels.app:tier:desc"}},
		{name: "a suffix that is not a direction is path", expr: "M.a:b,Name:sideways", want: []string{"M.a:b", "Name:sideways"}},
		{name: "trailing colon is path", expr: "Name:", want: []string{"Name:"}},
		{name: "key ending in a direction word", expr: "Labels.x:desc:asc", opts: sortval.ParseOptions{Desc: true}, want: []string{"Labels.x:desc"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := sortval.ParseSortSpec(tc.expr, tc.opts)
			require.NoError(t, err)
			assert.Equal(t, tc.want, keyStrings(got.Keys))
		})
	}

	t.Run("options carried into the spec", func(t *testing.T) {
		c := gobspect.Comparer{Fold: true}
		got, err := sortval.ParseSortSpec("Name", sortval.ParseOptions{Comparer: c, DropMissing: true})
		require.NoError(t, err)
		assert.Equal(t, c, got.Comparer)
		assert.True(t, got.DropMissing)
	})
}

func TestParseSortSpecErrors(t *testing.T) {
	tests := []struct {
		name, expr, wantErr string
	}{
		{"empty", "", "must not be empty"},
		{"blank", "  ", "must not be empty"},
		{"leading comma", ",Name", "empty keys"},
		{"trailing comma", "Name,", "empty keys"},
		{"empty path before colon", ":desc", "path before direction is empty"},
		{"empty path before colon, spaced", " : ASC ", "path before direction is empty"},
		{"bad path", "Name[", `sort key "Name["`},
		{"unclosed quoted pattern", `Name,[A="x,B`, `sort key "[A=\"x,B"`},
		{"projection in a key", "A,B c", `sort key "B c"`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := sortval.ParseSortSpec(tc.expr, sortval.ParseOptions{})
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

// — SortSpec.Compare tests ——————————————————————————————————————————————————

func TestSortSpecCompare(t *testing.T) {
	tests := []struct {
		name string
		spec sortval.SortSpec
		a    gobspect.Value
		b    gobspect.Value
		want int
	}{
		{
			name: "single key ascending",
			spec: sortval.SortSpec{Keys: ascKeys("Name")},
			a:    makeStruct(gobspect.Field{Name: "Name", Value: gobspect.StringValue{V: "Alice"}}),
			b:    makeStruct(gobspect.Field{Name: "Name", Value: gobspect.StringValue{V: "Bob"}}),
			want: -1,
		},
		{
			name: "single key descending",
			spec: sortval.SortSpec{Keys: descKeys("Name")},
			a:    makeStruct(gobspect.Field{Name: "Name", Value: gobspect.StringValue{V: "Alice"}}),
			b:    makeStruct(gobspect.Field{Name: "Name", Value: gobspect.StringValue{V: "Bob"}}),
			want: 1,
		},
		{
			name: "multi-key tie on first resolved by second",
			spec: sortval.SortSpec{Keys: ascKeys("Status", "Date")},
			a: makeStruct(
				gobspect.Field{Name: "Status", Value: gobspect.StringValue{V: "open"}},
				gobspect.Field{Name: "Date", Value: gobspect.StringValue{V: "2024-01"}},
			),
			b: makeStruct(
				gobspect.Field{Name: "Status", Value: gobspect.StringValue{V: "open"}},
				gobspect.Field{Name: "Date", Value: gobspect.StringValue{V: "2024-02"}},
			),
			want: -1,
		},
		{
			name: "mixed directions A asc B desc",
			spec: sortval.SortSpec{Keys: []sortval.SortKey{key("A", false), key("B", true)}},
			a: makeStruct(
				gobspect.Field{Name: "A", Value: gobspect.StringValue{V: "same"}},
				gobspect.Field{Name: "B", Value: gobspect.IntValue{V: 1}},
			),
			b: makeStruct(
				gobspect.Field{Name: "A", Value: gobspect.StringValue{V: "same"}},
				gobspect.Field{Name: "B", Value: gobspect.IntValue{V: 2}},
			),
			// A ties, B desc: 1 should come AFTER 2, so a > b → 1
			want: 1,
		},
		{
			name: "no-fold B before a by byte value",
			spec: sortval.SortSpec{Keys: ascKeys("Name")},
			a:    makeStruct(gobspect.Field{Name: "Name", Value: gobspect.StringValue{V: "Banana"}}),
			b:    makeStruct(gobspect.Field{Name: "Name", Value: gobspect.StringValue{V: "apple"}}),
			want: -1,
		},
		{
			name: "fold banana after apple",
			spec: sortval.SortSpec{Keys: ascKeys("Name"), Comparer: gobspect.Comparer{Fold: true}},
			a:    makeStruct(gobspect.Field{Name: "Name", Value: gobspect.StringValue{V: "Banana"}}),
			b:    makeStruct(gobspect.Field{Name: "Name", Value: gobspect.StringValue{V: "apple"}}),
			want: 1,
		},
		{
			name: "missing field defaults to NilValue sorts first",
			spec: sortval.SortSpec{Keys: ascKeys("Name")},
			a:    makeStruct(),
			b:    makeStruct(gobspect.Field{Name: "Name", Value: gobspect.StringValue{V: "Alice"}}),
			want: -1,
		},
		{
			name: "DropMissing does not change Compare behavior",
			spec: sortval.SortSpec{Keys: ascKeys("Name"), DropMissing: true},
			a:    makeStruct(),
			b:    makeStruct(gobspect.Field{Name: "Name", Value: gobspect.StringValue{V: "Alice"}}),
			want: -1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.spec.Compare(tc.a, tc.b)
			assert.Equal(t, tc.want, got)
		})
	}
}

// — Key resolution tests —————————————————————————————————————————————————————

// TestSortKeyPaths checks that a key is a query path: it reaches through
// every interface layer and into nested fields and map keys, and the empty
// path sorts the values themselves, which a field-name key could not.
func TestSortKeyPaths(t *testing.T) {
	iface := func(v gobspect.Value) gobspect.Value { return gobspect.InterfaceValue{TypeName: "T", Value: v} }
	order := func(zip string) gobspect.Value {
		return gobspect.StructValue{TypeName: "Order", Fields: []gobspect.Field{
			{Name: "Addr", Value: gobspect.StructValue{Fields: []gobspect.Field{
				{Name: "Zip", Value: gobspect.StringValue{V: zip}},
			}}},
		}}
	}
	asMap := gobspect.MapValue{Entries: []gobspect.MapEntry{
		{Key: gobspect.StringValue{V: "Addr"}, Value: gobspect.MapValue{Entries: []gobspect.MapEntry{
			{Key: gobspect.StringValue{V: "Zip"}, Value: gobspect.StringValue{V: "2"}},
		}}},
	}}
	noAddr := gobspect.StructValue{TypeName: "Order"}

	rows := []gobspect.Value{order("4"), iface(iface(order("1"))), noAddr, asMap, iface(order("3"))}
	got := sortval.SortMatches(sortval.SeqOf(rows), sortval.SortSpec{Keys: ascKeys("Addr.Zip")})
	assert.Equal(t, []gobspect.Value{noAddr, rows[1], asMap, rows[4], rows[0]}, got, "missing first, then by Zip")

	got = sortval.SortMatches(sortval.SeqOf(rows), sortval.SortSpec{Keys: ascKeys("Addr.Zip"), DropMissing: true})
	assert.Equal(t, []gobspect.Value{rows[1], asMap, rows[4], rows[0]}, got)

	// Scalar results, such as those of ".Items.*.Price", sort by the empty
	// path; the sweep found they silently stayed in stream order.
	scalars := []gobspect.Value{gobspect.IntValue{V: 3}, gobspect.FloatValue{V: 1.5}, gobspect.UintValue{V: 2}}
	got = sortval.SortMatches(sortval.SeqOf(scalars), sortval.SortSpec{Keys: ascKeys("")})
	assert.Equal(t, []gobspect.Value{scalars[1], scalars[2], scalars[0]}, got)
}

// TestSortByMapKeyWithColon checks that ParseSortSpec reads a colon that
// does not start a direction as part of the path, so a map key such as
// "app:tier" can be a sort key, with or without a direction after it.
func TestSortByMapKeyWithColon(t *testing.T) {
	row := func(tier string) gobspect.Value {
		return gobspect.StructValue{Fields: []gobspect.Field{
			{Name: "Labels", Value: gobspect.MapValue{Entries: []gobspect.MapEntry{
				{Key: gobspect.StringValue{V: "app:tier"}, Value: gobspect.StringValue{V: tier}},
			}}},
		}}
	}
	rows := []gobspect.Value{row("b"), row("c"), row("a")}
	for expr, want := range map[string][]gobspect.Value{
		"Labels.app:tier":      {rows[2], rows[0], rows[1]},
		"Labels.app:tier:DESC": {rows[1], rows[0], rows[2]},
	} {
		spec, err := sortval.ParseSortSpec(expr, sortval.ParseOptions{})
		require.NoError(t, err, expr)
		assert.Equal(t, want, sortval.SortMatches(sortval.SeqOf(rows), spec), expr)
	}
}

// TestSortMixedNumbersInInterface is the sweep's gq -sort case: an any
// field holding 1, 100.0, 50 and 2.5 sorted as 2.5, 100, 1, 50, grouped by
// the interface's type name. Numbers sort by magnitude whatever their kind.
func TestSortMixedNumbersInInterface(t *testing.T) {
	row := func(name string, v gobspect.Value) gobspect.Value {
		return gobspect.StructValue{TypeName: "R", Fields: []gobspect.Field{
			{Name: "K", Value: gobspect.InterfaceValue{TypeName: name, Value: v}},
		}}
	}
	rows := []gobspect.Value{
		row("int", gobspect.IntValue{V: 1}),
		row("float64", gobspect.FloatValue{V: 100}),
		row("int", gobspect.IntValue{V: 50}),
		row("float64", gobspect.FloatValue{V: 2.5}),
		row("uint64", gobspect.UintValue{V: 1<<63 + 1}),
		row("int64", gobspect.IntValue{V: -(1 << 62)}),
	}
	got := sortval.SortMatches(sortval.SeqOf(rows), sortval.SortSpec{Keys: ascKeys("K")})
	assert.Equal(t, []gobspect.Value{rows[5], rows[0], rows[3], rows[2], rows[1], rows[4]}, got)
}

// TestSortOpaquesByValue is the sweep's opaque case: big.Int and time.Time
// keys sorted by their decoded text, so 10 came before 9.
func TestSortOpaquesByValue(t *testing.T) {
	row := func(raw ...byte) gobspect.Value {
		return gobspect.StructValue{TypeName: "R", Fields: []gobspect.Field{{Name: "N", Value: gobspect.OpaqueValue{
			Encoding: "gob", Raw: raw, DecodedBy: "math/big.Int",
		}}}}
	}
	rows := []gobspect.Value{row(0x02, 0x0a), row(0x02, 0x09), row(0x03, 0x0b), row(0x02, 0x01, 0x00)}
	got := sortval.SortMatches(sortval.SeqOf(rows), sortval.SortSpec{Keys: ascKeys("N")})
	assert.Equal(t, []gobspect.Value{rows[2], rows[1], rows[0], rows[3]}, got, "-11, 9, 10, 256")
}

// — SortMatches tests —————————————————————————————————————————————————————————

func TestSortMatchesSingleKeyAscending(t *testing.T) {
	input := []gobspect.Value{
		strStruct("Charlie"),
		strStruct("Alice"),
		strStruct("Eve"),
		strStruct("Bob"),
		strStruct("Dave"),
	}
	spec := sortval.SortSpec{Keys: ascKeys("Name")}

	got := sortval.SortMatches(sortval.SeqOf(input), spec)

	assert.Len(t, got, 5)
	assert.Equal(t, "Alice", got[0].(gobspect.StructValue).Fields[0].Value.(gobspect.StringValue).V)
	assert.Equal(t, "Bob", got[1].(gobspect.StructValue).Fields[0].Value.(gobspect.StringValue).V)
	assert.Equal(t, "Charlie", got[2].(gobspect.StructValue).Fields[0].Value.(gobspect.StringValue).V)
	assert.Equal(t, "Dave", got[3].(gobspect.StructValue).Fields[0].Value.(gobspect.StringValue).V)
	assert.Equal(t, "Eve", got[4].(gobspect.StructValue).Fields[0].Value.(gobspect.StringValue).V)
}

func TestSortMatchesSingleKeyDescending(t *testing.T) {
	input := []gobspect.Value{
		strStruct("Charlie"),
		strStruct("Alice"),
		strStruct("Eve"),
		strStruct("Bob"),
		strStruct("Dave"),
	}
	spec := sortval.SortSpec{Keys: descKeys("Name")}

	got := sortval.SortMatches(sortval.SeqOf(input), spec)

	assert.Len(t, got, 5)
	assert.Equal(t, "Eve", got[0].(gobspect.StructValue).Fields[0].Value.(gobspect.StringValue).V)
	assert.Equal(t, "Dave", got[1].(gobspect.StructValue).Fields[0].Value.(gobspect.StringValue).V)
	assert.Equal(t, "Charlie", got[2].(gobspect.StructValue).Fields[0].Value.(gobspect.StringValue).V)
	assert.Equal(t, "Bob", got[3].(gobspect.StructValue).Fields[0].Value.(gobspect.StringValue).V)
	assert.Equal(t, "Alice", got[4].(gobspect.StructValue).Fields[0].Value.(gobspect.StringValue).V)
}

func TestSortMatchesMixedDirections(t *testing.T) {
	// Status ascending, Date descending.
	mk := func(status, date string) gobspect.Value {
		return gobspect.StructValue{Fields: []gobspect.Field{
			{Name: "Status", Value: gobspect.StringValue{V: status}},
			{Name: "Date", Value: gobspect.StringValue{V: date}},
		}}
	}
	input := []gobspect.Value{
		mk("open", "2024-01"),
		mk("closed", "2024-03"),
		mk("open", "2024-03"),
		mk("closed", "2024-01"),
		mk("open", "2024-02"),
	}
	spec := sortval.SortSpec{Keys: []sortval.SortKey{key("Status", false), key("Date", true)}}
	got := sortval.SortMatches(sortval.SeqOf(input), spec)

	statuses := make([]string, 0, len(got))
	dates := make([]string, 0, len(got))
	for _, v := range got {
		sv := v.(gobspect.StructValue)
		statuses = append(statuses, sv.Fields[0].Value.(gobspect.StringValue).V)
		dates = append(dates, sv.Fields[1].Value.(gobspect.StringValue).V)
	}
	assert.Equal(t, []string{"closed", "closed", "open", "open", "open"}, statuses)
	// Within each status, dates descend.
	assert.Equal(t, []string{"2024-03", "2024-01", "2024-03", "2024-02", "2024-01"}, dates)
}

func TestSortMatchesOffsetAndLimit(t *testing.T) {
	input := []gobspect.Value{
		strStruct("F"), strStruct("B"), strStruct("H"), strStruct("A"),
		strStruct("J"), strStruct("D"), strStruct("G"), strStruct("C"),
		strStruct("I"), strStruct("E"),
	}
	spec := sortval.SortSpec{Keys: ascKeys("Name")}

	sorted := sortval.SortMatches(sortval.SeqOf(input), spec)
	sliced := sorted[2:5]

	assert.Equal(t, "C", sliced[0].(gobspect.StructValue).Fields[0].Value.(gobspect.StringValue).V)
	assert.Equal(t, "D", sliced[1].(gobspect.StructValue).Fields[0].Value.(gobspect.StringValue).V)
	assert.Equal(t, "E", sliced[2].(gobspect.StructValue).Fields[0].Value.(gobspect.StringValue).V)
}

func TestSortMatchesDropMissingTrue(t *testing.T) {
	withName := strStruct("Alice")
	withName2 := strStruct("Bob")
	withName3 := strStruct("Charlie")
	noName := gobspect.StructValue{
		Fields: []gobspect.Field{
			{Name: "Age", Value: gobspect.IntValue{V: 30}},
		},
	}

	input := []gobspect.Value{withName, noName, withName2, withName3}
	spec := sortval.SortSpec{Keys: ascKeys("Name"), DropMissing: true}

	got := sortval.SortMatches(sortval.SeqOf(input), spec)

	assert.Len(t, got, 3)
	for _, v := range got {
		sv := v.(gobspect.StructValue)
		found := false
		for _, f := range sv.Fields {
			if f.Name == "Name" {
				found = true
				break
			}
		}
		assert.True(t, found, "expected row to have Name field")
	}
}

func TestSortMatchesDropMissingFalse(t *testing.T) {
	withName := strStruct("Alice")
	withName2 := strStruct("Bob")
	withName3 := strStruct("Charlie")
	noName := gobspect.StructValue{
		Fields: []gobspect.Field{
			{Name: "Age", Value: gobspect.IntValue{V: 30}},
		},
	}

	input := []gobspect.Value{withName, noName, withName2, withName3}
	spec := sortval.SortSpec{Keys: ascKeys("Name"), DropMissing: false}

	got := sortval.SortMatches(sortval.SeqOf(input), spec)

	assert.Len(t, got, 4)
	sv := got[0].(gobspect.StructValue)
	hasName := false
	for _, f := range sv.Fields {
		if f.Name == "Name" {
			hasName = true
			break
		}
	}
	assert.False(t, hasName, "expected missing-key row to sort first")
}

func TestSortMatchesEmptyInput(t *testing.T) {
	spec := sortval.SortSpec{Keys: ascKeys("Name")}
	got := sortval.SortMatches(sortval.SeqOf(nil), spec)
	assert.Empty(t, got)
}
