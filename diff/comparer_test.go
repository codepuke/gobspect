package diff_test

import (
	"bytes"
	"encoding/gob"
	"encoding/json"
	"errors"
	"iter"
	"math"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/codepuke/gobspect"
	"github.com/codepuke/gobspect/diff"
	"github.com/codepuke/gobspect/internal/valuegen"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var allComparers = []gobspect.Comparer{
	{},
	{Fold: true},
	{IgnoreInterfaceTypeName: true},
	{Fold: true, IgnoreInterfaceTypeName: true},
}

// TestDiffAgreesWithEqual checks the package contract over random values
// built to hit the comparer's edges, Go nil Values among them: for every
// comparer, Diff reports no change exactly when the comparer says the
// values are equal.
func TestDiffAgreesWithEqual(t *testing.T) {
	t.Parallel()
	for seed := range uint64(3) {
		vals := append(valuegen.New(seed).Values(150), nil, gobspect.NilValue{})
		for _, c := range allComparers {
			opt := diff.WithComparer(c)
			for _, a := range vals {
				for _, b := range vals {
					d := diff.Diff(a, b, opt)
					require.Equal(t, c.Equal(a, b), d == nil, "under %+v:\n%#v\n%#v\ndelta %#v", c, a, b, d)
				}
			}
		}
	}
}

// Named scalars that gob distinguishes only by the concrete type name it
// records for an interface field.
type Counter interface{ n() int }

type Miles int

func (Miles) n() int { return 0 }

type Kilos int

func (Kilos) n() int { return 0 }

type Holder struct{ V Counter }

func init() {
	gob.Register(Miles(0))
	gob.Register(Kilos(0))
}

func decode(t *testing.T, vs ...any) []gobspect.Value {
	t.Helper()
	var buf bytes.Buffer
	enc := gob.NewEncoder(&buf)
	for _, v := range vs {
		require.NoError(t, enc.Encode(v))
	}
	vals, err := gobspect.New().Stream(&buf).Collect()
	require.NoError(t, err)
	return vals
}

// TestDiffInterfaceTypeChange is the regression test for sweep #5: Equal
// said Holder{Miles(5)} and Holder{Kilos(5)} differ, but Diff peeled the
// interface on both sides, dropping the type names, and found nothing.
func TestDiffInterfaceTypeChange(t *testing.T) {
	vals := decode(t, Holder{V: Miles(5)}, Holder{V: Kilos(5)})
	require.False(t, gobspect.Equal(vals[0], vals[1]))

	d := diff.Diff(vals[0], vals[1])
	require.IsType(t, diff.StructDelta{}, d)
	fields := d.(diff.StructDelta).Fields
	require.Len(t, fields, 1)
	assert.Equal(t, "V", fields[0].Name)
	require.IsType(t, diff.Changed{}, fields[0].Delta)
	text := diff.Format(d)
	assert.Contains(t, text, "diff_test.Miles) 5\n")
	assert.Contains(t, text, "diff_test.Kilos) 5\n")

	ignore := gobspect.Comparer{IgnoreInterfaceTypeName: true}
	assert.Nil(t, diff.Diff(vals[0], vals[1], diff.WithComparer(ignore)))

	// Every layer counts, not just the outermost, and the layers peel
	// together on both sides.
	nested := func(inner string, v int64) gobspect.Value {
		return gobspect.InterfaceValue{TypeName: "A", Value: gobspect.InterfaceValue{TypeName: inner, Value: gobspect.IntValue{V: v}}}
	}
	assert.IsType(t, diff.Changed{}, diff.Diff(nested("B", 1), nested("C", 1)))
	assert.Equal(t, diff.Changed{Before: gobspect.IntValue{V: 1}, After: gobspect.IntValue{V: 2}},
		diff.Diff(nested("B", 1), nested("B", 2)), "same chain: the concrete values change")
	assert.Nil(t, diff.Diff(nested("B", 1), nested("C", 1), diff.WithComparer(ignore)))
}

// TestDiffMapKeyIdentity is the regression test for map keys identified by
// "%T|" + Format(key), which is not injective: rendered text truncates
// []byte, and opaques render their decoded text, which a coarse time layout
// shares between instants. Colliding keys overwrote each other, so unchanged
// entries were reported as changed.
func TestDiffMapKeyIdentity(t *testing.T) {
	longKey := func(last byte) gobspect.Value {
		b := make([]byte, 100)
		b[99] = last
		return gobspect.BytesValue{V: b}
	}
	sameDay := func(raw byte) gobspect.Value {
		return gobspect.OpaqueValue{TypeName: "Time", Encoding: "gob", Raw: []byte{raw}, Decoded: "2024-01-01"}
	}
	tests := []struct {
		name   string
		k1, k2 gobspect.Value
	}{
		{"bytes past the render cut", longKey(1), longKey(2)},
		{"opaques with equal decoded text", sameDay(1), sameDay(2)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			before := gobspect.MapValue{Entries: []gobspect.MapEntry{
				{Key: tc.k1, Value: gobspect.IntValue{V: 1}},
				{Key: tc.k2, Value: gobspect.IntValue{V: 2}},
			}}
			after := gobspect.MapValue{Entries: []gobspect.MapEntry{
				{Key: tc.k2, Value: gobspect.IntValue{V: 2}},
				{Key: tc.k1, Value: gobspect.IntValue{V: 1}},
			}}
			assert.Nil(t, diff.Diff(before, after), "same entries in another wire order")

			after.Entries[0].Value = gobspect.IntValue{V: 3}
			d := diff.Diff(before, after)
			require.IsType(t, diff.MapDelta{}, d)
			entries := d.(diff.MapDelta).Entries
			require.Len(t, entries, 1, "only the changed entry")
			assert.True(t, gobspect.Equal(tc.k2, entries[0].Key))
		})
	}
}

// TestDiffMapOrderIsDeterministic checks that map deltas come out in key
// order, whatever the wire order of either side.
func TestDiffMapOrderIsDeterministic(t *testing.T) {
	entries := func(vals map[int64]int64, order []int64) gobspect.MapValue {
		m := gobspect.MapValue{KeyType: "int", ElemType: "int"}
		for _, k := range order {
			if v, ok := vals[k]; ok {
				m.Entries = append(m.Entries, gobspect.MapEntry{Key: gobspect.IntValue{V: k}, Value: gobspect.IntValue{V: v}})
			}
		}
		return m
	}
	before := map[int64]int64{1: 1, 2: 2, 9: 9, 10: 10, -5: -5}
	after := map[int64]int64{1: 1, 2: 20, 10: 100, 11: 11, -5: 0}
	orders := [][]int64{{1, 2, 9, 10, 11, -5}, {-5, 11, 10, 9, 2, 1}, {10, 1, -5, 11, 2, 9}}

	var want string
	for _, ob := range orders {
		for _, oa := range orders {
			got := diff.Format(diff.Diff(entries(before, ob), entries(after, oa)))
			if want == "" {
				want = got
			}
			require.Equal(t, want, got)
		}
	}
	keys := regexpKeys(want)
	assert.Equal(t, []string{"-5", "2", "9", "10", "11"}, keys, "deltas in key order:\n%s", want)
}

// regexpKeys extracts the "[key]:" lines of a formatted MapDelta.
func regexpKeys(s string) []string {
	var keys []string
	for line := range strings.Lines(s) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]:") {
			keys = append(keys, strings.TrimSuffix(strings.TrimPrefix(line, "["), "]:"))
		}
	}
	return keys
}

// TestDiffRepeatedKeys covers maps whose keys repeat under the comparer:
// Fold makes "A" and "a" one key, and a hostile stream can repeat a key
// outright. Entries match as whole (key, value) pairs.
func TestDiffRepeatedKeys(t *testing.T) {
	m := func(kvs ...any) gobspect.MapValue {
		var out gobspect.MapValue
		for i := 0; i < len(kvs); i += 2 {
			out.Entries = append(out.Entries, gobspect.MapEntry{
				Key: gobspect.StringValue{V: kvs[i].(string)}, Value: gobspect.IntValue{V: int64(kvs[i+1].(int))},
			})
		}
		return out
	}
	fold := diff.WithComparer(gobspect.Comparer{Fold: true})

	assert.Nil(t, diff.Diff(m("A", 1, "a", 2), m("a", 1, "A", 2), fold))
	assert.NotNil(t, diff.Diff(m("A", 1, "a", 2), m("a", 1, "A", 2)))

	d := diff.Diff(m("A", 1, "a", 2), m("a", 1, "a", 3), fold)
	require.IsType(t, diff.MapDelta{}, d)
	got := d.(diff.MapDelta).Entries
	require.Len(t, got, 2)
	assert.Equal(t, diff.MapEntryDelta{Key: gobspect.StringValue{V: "a"}, Delta: diff.Removed{Value: gobspect.IntValue{V: 2}}}, got[0])
	assert.Equal(t, diff.MapEntryDelta{Key: gobspect.StringValue{V: "a"}, Delta: diff.Added{Value: gobspect.IntValue{V: 3}}}, got[1])

	// An outright repeated key, unchanged and changed.
	assert.Nil(t, diff.Diff(m("k", 1, "k", 2), m("k", 2, "k", 1)))
	assert.NotNil(t, diff.Diff(m("k", 1, "k", 2), m("k", 2, "k", 2)))

	// A Go map can hold many NaN keys, since NaN != NaN, and gob sends
	// them all; they are one key to the comparer.
	nan := func(payload uint64, v int64) gobspect.MapEntry {
		return gobspect.MapEntry{Key: gobspect.FloatValue{V: math.Float64frombits(0x7ff8000000000000 | payload)}, Value: gobspect.IntValue{V: v}}
	}
	before := gobspect.MapValue{Entries: []gobspect.MapEntry{nan(1, 1), nan(2, 2)}}
	assert.Nil(t, diff.Diff(before, gobspect.MapValue{Entries: []gobspect.MapEntry{nan(3, 2), nan(1, 1)}}))
	d = diff.Diff(before, gobspect.MapValue{Entries: []gobspect.MapEntry{nan(3, 2), nan(1, 3)}})
	require.IsType(t, diff.MapDelta{}, d)
	got = d.(diff.MapDelta).Entries
	require.Len(t, got, 2)
	assert.Equal(t, diff.Removed{Value: gobspect.IntValue{V: 1}}, got[0].Delta)
	assert.Equal(t, diff.Added{Value: gobspect.IntValue{V: 3}}, got[1].Delta)
}

// TestDiffStructFieldsByName checks that fields match by name, so a build
// that reorders a struct's fields encodes no difference, as gob decodes it.
func TestDiffStructFieldsByName(t *testing.T) {
	a := structVal("T", intField("A", 1), intField("B", 2))
	b := structVal("T", intField("B", 2), intField("A", 1))
	assert.True(t, gobspect.Equal(a, b))
	assert.Nil(t, diff.Diff(a, b))

	b.Fields[0].Value = gobspect.IntValue{V: 3}
	d := diff.Diff(a, b)
	require.IsType(t, diff.StructDelta{}, d)
	assert.Equal(t, []diff.FieldDelta{{Name: "B", Delta: diff.Changed{
		Before: gobspect.IntValue{V: 2}, After: gobspect.IntValue{V: 3},
	}}}, d.(diff.StructDelta).Fields)
}

// TestDiffLabelsChange checks that composites whose type labels differ are
// a change, as Equal says, even when their contents match.
func TestDiffLabelsChange(t *testing.T) {
	tests := []struct {
		name string
		a, b gobspect.Value
	}{
		{"slice element type", gobspect.SliceValue{ElemType: "int"}, gobspect.SliceValue{ElemType: "string"}},
		{"map key type", gobspect.MapValue{KeyType: "int"}, gobspect.MapValue{KeyType: "string"}},
		{"map type name", gobspect.MapValue{TypeName: "A"}, gobspect.MapValue{TypeName: "B"}},
		{"array length", gobspect.ArrayValue{Len: 2}, gobspect.ArrayValue{Len: 3}},
		{"negative zero", gobspect.FloatValue{V: math.Copysign(0, -1)}, gobspect.FloatValue{V: 0}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.False(t, gobspect.Equal(tc.a, tc.b))
			assert.Equal(t, diff.Changed{Before: tc.a, After: tc.b}, diff.Diff(tc.a, tc.b))
		})
	}
}

// TestDiffZeroValuedFieldIsRemoved pins the documented consequence of gob
// omitting zero-valued struct fields from the wire.
func TestDiffZeroValuedFieldIsRemoved(t *testing.T) {
	type Account struct {
		Name    string
		Balance int
	}
	vals := decode(t, Account{Name: "a", Balance: 5}, Account{Name: "a", Balance: 0})
	assert.Equal(t, "~ Account {\n  Balance:\n    - 5\n}\n", diff.Format(diff.Diff(vals[0], vals[1])))
}

// TestDiffIsLinear is the regression test for sweep #22: Diff called Equal
// at every level, and map Equal was quadratic, so a large map nested a few
// levels down took time proportional to depth times its size squared.
func TestDiffIsLinear(t *testing.T) {
	const n = 100_000
	build := func(changed int64) gobspect.Value {
		entries := make([]gobspect.MapEntry, n)
		for i := range entries {
			entries[i] = gobspect.MapEntry{Key: gobspect.IntValue{V: int64(i)}, Value: gobspect.IntValue{V: int64(i)}}
		}
		entries[n/2].Value = gobspect.IntValue{V: changed}
		var v gobspect.Value = gobspect.MapValue{Entries: entries}
		for range 8 {
			v = structVal("Level", gobspect.Field{Name: "Inner", Value: v})
		}
		return v
	}
	a, b := build(0), build(1)
	start := time.Now()
	d := diff.Diff(a, b)
	elapsed := time.Since(start)
	require.NotNil(t, d)
	assert.Contains(t, diff.Format(d), "[50000]:")
	// Quadratic matching takes minutes here; linear well under a second,
	// even under the race detector.
	assert.Less(t, elapsed, 10*time.Second)
}

// TestDiffLinearInDepth is the regression test for Diff growing faster than
// the depth of nested maps that sort by more than their keys: matching
// entries took the Comparer.Key of each key, or of each whole entry when
// keys repeat, and Key copied every subtree's encoding into its parent.
// Rendering the delta sorted the maps inside it the same way. It compares
// allocation at two depths, which is steadier than time, so it must not run
// in parallel with other tests.
func TestDiffLinearInDepth(t *testing.T) {
	shapes := []struct {
		name  string
		build func(depth int, leaf string) gobspect.Value
	}{
		{"tied keys", valuegen.TiedKeys},
		{"composite keys", valuegen.CompositeKeys},
	}
	ops := []struct {
		name string
		f    func(a, b gobspect.Value)
	}{
		{"different leaves", func(a, b gobspect.Value) { diff.Diff(a, b) }},
		{"equal", func(a, _ gobspect.Value) { diff.Diff(a, a) }},
		{"folding", func(a, b gobspect.Value) { diff.Diff(a, b, diff.WithComparer(gobspect.Comparer{Fold: true})) }},
		{"rendered", func(a, _ gobspect.Value) { _ = diff.Format(diff.Diff(gobspect.NilValue{}, a)) }},
	}
	for _, shape := range shapes {
		for _, op := range ops {
			t.Run(shape.name+"/"+op.name, func(t *testing.T) {
				var bytes [2]uint64
				for i, depth := range []int{100, 200} {
					a, b := shape.build(depth, "a"), shape.build(depth, "b")
					var before, after runtime.MemStats
					runtime.ReadMemStats(&before)
					op.f(a, b)
					runtime.ReadMemStats(&after)
					bytes[i] = after.TotalAlloc - before.TotalAlloc
				}
				// Linear work doubles with the depth; quadratic quadruples.
				require.LessOrEqual(t, bytes[1], 3*bytes[0]+16<<10,
					"allocated %d bytes at depth 100 and %d at depth 200", bytes[0], bytes[1])
			})
		}
	}
}

// TestDiffJSONPrecision is the regression test for diff JSON decoding each
// value's JSON into an any and re-encoding it, which turned every number
// into a float64: 9007199254740993 became …992, and MaxUint64
// 1.8446744073709552e+19.
func TestDiffJSONPrecision(t *testing.T) {
	values := []gobspect.Value{
		gobspect.IntValue{V: 1<<53 + 1},
		gobspect.UintValue{V: math.MaxUint64},
		gobspect.IntValue{V: math.MinInt64},
	}
	for _, v := range values {
		want, err := gobspect.ToJSON(v)
		require.NoError(t, err)

		for _, d := range []diff.Delta{
			diff.Added{Value: v},
			diff.Changed{Before: gobspect.IntValue{V: 0}, After: v},
			diff.MapDelta{Entries: []diff.MapEntryDelta{{Key: v, Delta: diff.Removed{Value: v}}}},
		} {
			for _, render := range []func() ([]byte, error){
				func() ([]byte, error) { return diff.ToJSON(d) },
				func() ([]byte, error) { return diff.ToJSONIndent(d, "", "  ") },
				func() ([]byte, error) {
					return diff.StreamToJSON(diff.StreamDelta{Entries: []diff.ElemDelta{{Index: 3, Delta: d}}})
				},
			} {
				doc, err := render()
				require.NoError(t, err)
				var compact bytes.Buffer
				require.NoError(t, json.Compact(&compact, doc))
				assert.Contains(t, compact.String(), string(want), "the value's own JSON, digit for digit")
			}
		}
	}
	doc, err := diff.ToJSON(diff.Added{Value: gobspect.UintValue{V: math.MaxUint64}})
	require.NoError(t, err)
	assert.Contains(t, string(doc), "18446744073709551615")
	assert.NotContains(t, string(doc), "e+19")
}

// seqOf yields vals, then err if it is not nil.
func seqOf(vals []gobspect.Value, err error) iter.Seq2[gobspect.Value, error] {
	return func(yield func(gobspect.Value, error) bool) {
		for _, v := range vals {
			if !yield(v, nil) {
				return
			}
		}
		if err != nil {
			yield(nil, err)
		}
	}
}

func collect(t *testing.T, seq iter.Seq2[diff.ElemDelta, error]) ([]diff.ElemDelta, error) {
	t.Helper()
	var out []diff.ElemDelta
	for d, err := range seq {
		if err != nil {
			return out, err
		}
		out = append(out, d)
	}
	return out, nil
}

func TestDiffSeq(t *testing.T) {
	a := []gobspect.Value{gobspect.IntValue{V: 1}, gobspect.IntValue{V: 2}, gobspect.IntValue{V: 3}}
	b := []gobspect.Value{gobspect.IntValue{V: 1}, gobspect.IntValue{V: 20}}

	t.Run("matches DiffStreams", func(t *testing.T) {
		for _, pair := range [][2][]gobspect.Value{{a, b}, {b, a}, {a, a}, {nil, a}, {a, nil}} {
			got, err := collect(t, diff.DiffSeq(seqOf(pair[0], nil), seqOf(pair[1], nil)))
			require.NoError(t, err)
			assert.Equal(t, diff.DiffStreams(pair[0], pair[1]).Entries, got)
		}
	})

	t.Run("comparer", func(t *testing.T) {
		x := []gobspect.Value{gobspect.StringValue{V: "A"}}
		y := []gobspect.Value{gobspect.StringValue{V: "a"}}
		got, err := collect(t, diff.DiffSeq(seqOf(x, nil), seqOf(y, nil), diff.WithComparer(gobspect.Comparer{Fold: true})))
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("errors from either side", func(t *testing.T) {
		boom := errors.New("boom")
		got, err := collect(t, diff.DiffSeq(seqOf(a, boom), seqOf(b, nil)))
		assert.ErrorIs(t, err, boom)
		assert.Len(t, got, 2, "the deltas at indexes 1 and 2 came before the error")

		_, err = collect(t, diff.DiffSeq(seqOf(a, nil), seqOf(b, boom)))
		assert.ErrorIs(t, err, boom)
	})

	t.Run("stops reading when the consumer stops", func(t *testing.T) {
		pulled := 0
		counting := func(yield func(gobspect.Value, error) bool) {
			for i := range 1000 {
				pulled++
				if !yield(gobspect.IntValue{V: int64(i)}, nil) {
					return
				}
			}
		}
		for range diff.DiffSeq(counting, seqOf(nil, nil)) {
			break
		}
		assert.Equal(t, 1, pulled)
	})
}

// TestWriteStream checks that the streaming writers produce exactly what
// the StreamDelta renderers do.
func TestWriteStream(t *testing.T) {
	cases := []diff.StreamDelta{
		{},
		diff.DiffStreams(
			[]gobspect.Value{gobspect.IntValue{V: 1}, structVal("T", strField("S", "x")), gobspect.IntValue{V: 1 << 60}},
			[]gobspect.Value{gobspect.IntValue{V: 2}, structVal("T", strField("S", "y"))},
		),
	}
	for _, sd := range cases {
		seq := func(yield func(diff.ElemDelta, error) bool) {
			for _, e := range sd.Entries {
				if !yield(e, nil) {
					return
				}
			}
		}
		var text bytes.Buffer
		n, err := diff.WriteStream(&text, seq, diff.WithColor(diff.ANSIColorScheme))
		require.NoError(t, err)
		assert.Equal(t, len(sd.Entries), n)
		assert.Equal(t, diff.FormatStream(sd, diff.WithColor(diff.ANSIColorScheme)), text.String())

		for _, indent := range []string{"", "  ", "\t"} {
			var doc bytes.Buffer
			n, err := diff.WriteStreamJSON(&doc, seq, indent)
			require.NoError(t, err)
			assert.Equal(t, len(sd.Entries), n)
			var want []byte
			if indent == "" {
				want, err = diff.StreamToJSON(sd)
			} else {
				want, err = diff.StreamToJSONIndent(sd, "", indent)
			}
			require.NoError(t, err)
			assert.Equal(t, string(want), doc.String(), "indent %q", indent)
		}
	}
}
