package gobspect_test

import (
	"math"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/codepuke/gobspect"
	"github.com/codepuke/gobspect/internal/valuegen"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEqual(t *testing.T) {
	tests := []struct {
		name string
		a, b gobspect.Value
		want bool
	}{
		{"both nil", gobspect.NilValue{}, gobspect.NilValue{}, true},
		{"nil vs int", gobspect.NilValue{}, gobspect.IntValue{V: 0}, false},
		{"same bool", gobspect.BoolValue{V: true}, gobspect.BoolValue{V: true}, true},
		{"diff bool", gobspect.BoolValue{V: true}, gobspect.BoolValue{V: false}, false},
		{"same int", gobspect.IntValue{V: 42}, gobspect.IntValue{V: 42}, true},
		{"int vs float no coercion", gobspect.IntValue{V: 5}, gobspect.FloatValue{V: 5}, false},
		{"uint vs int no coercion", gobspect.UintValue{V: 5}, gobspect.IntValue{V: 5}, false},
		{"same string", gobspect.StringValue{V: "x"}, gobspect.StringValue{V: "x"}, true},
		{"diff string", gobspect.StringValue{V: "x"}, gobspect.StringValue{V: "y"}, false},
		{"same bytes", gobspect.BytesValue{V: []byte{1, 2}}, gobspect.BytesValue{V: []byte{1, 2}}, true},
		{"diff bytes", gobspect.BytesValue{V: []byte{1, 2}}, gobspect.BytesValue{V: []byte{1, 3}}, false},
		{"same complex", gobspect.ComplexValue{Real: 1, Imag: 2}, gobspect.ComplexValue{Real: 1, Imag: 2}, true},
		{"diff complex imag", gobspect.ComplexValue{Real: 1, Imag: 2}, gobspect.ComplexValue{Real: 1, Imag: 3}, false},
		{
			"same opaque",
			gobspect.OpaqueValue{TypeName: "T", Encoding: "gob", Raw: []byte{1, 2}},
			gobspect.OpaqueValue{TypeName: "T", Encoding: "gob", Raw: []byte{1, 2}},
			true,
		},
		{
			"opaque diff raw",
			gobspect.OpaqueValue{TypeName: "T", Encoding: "gob", Raw: []byte{1, 2}},
			gobspect.OpaqueValue{TypeName: "T", Encoding: "gob", Raw: []byte{1, 3}},
			false,
		},
		{
			"opaque diff type name",
			gobspect.OpaqueValue{TypeName: "A", Encoding: "gob", Raw: []byte{1}},
			gobspect.OpaqueValue{TypeName: "B", Encoding: "gob", Raw: []byte{1}},
			false,
		},
		{
			"same struct ordered",
			gobspect.StructValue{TypeName: "T", Fields: []gobspect.Field{
				{Name: "A", Value: gobspect.IntValue{V: 1}},
				{Name: "B", Value: gobspect.StringValue{V: "x"}},
			}},
			gobspect.StructValue{TypeName: "T", Fields: []gobspect.Field{
				{Name: "A", Value: gobspect.IntValue{V: 1}},
				{Name: "B", Value: gobspect.StringValue{V: "x"}},
			}},
			true,
		},
		{
			// Gob matches struct fields by name, so wire order is not part
			// of the value: a build that reorders fields encodes the same
			// data.
			"struct fields reordered",
			gobspect.StructValue{Fields: []gobspect.Field{
				{Name: "A", Value: gobspect.IntValue{V: 1}},
				{Name: "B", Value: gobspect.IntValue{V: 2}},
			}},
			gobspect.StructValue{Fields: []gobspect.Field{
				{Name: "B", Value: gobspect.IntValue{V: 2}},
				{Name: "A", Value: gobspect.IntValue{V: 1}},
			}},
			true,
		},
		{
			"struct fields differ by name",
			gobspect.StructValue{Fields: []gobspect.Field{{Name: "A", Value: gobspect.IntValue{V: 1}}}},
			gobspect.StructValue{Fields: []gobspect.Field{{Name: "B", Value: gobspect.IntValue{V: 1}}}},
			false,
		},
		{
			"struct diff type name",
			gobspect.StructValue{TypeName: "A"},
			gobspect.StructValue{TypeName: "B"},
			false,
		},
		{
			"map order-insensitive",
			gobspect.MapValue{Entries: []gobspect.MapEntry{
				{Key: gobspect.StringValue{V: "a"}, Value: gobspect.IntValue{V: 1}},
				{Key: gobspect.StringValue{V: "b"}, Value: gobspect.IntValue{V: 2}},
			}},
			gobspect.MapValue{Entries: []gobspect.MapEntry{
				{Key: gobspect.StringValue{V: "b"}, Value: gobspect.IntValue{V: 2}},
				{Key: gobspect.StringValue{V: "a"}, Value: gobspect.IntValue{V: 1}},
			}},
			true,
		},
		{
			"map diff value",
			gobspect.MapValue{Entries: []gobspect.MapEntry{
				{Key: gobspect.StringValue{V: "a"}, Value: gobspect.IntValue{V: 1}},
			}},
			gobspect.MapValue{Entries: []gobspect.MapEntry{
				{Key: gobspect.StringValue{V: "a"}, Value: gobspect.IntValue{V: 2}},
			}},
			false,
		},
		{
			"same slice",
			gobspect.SliceValue{Elems: []gobspect.Value{gobspect.IntValue{V: 1}, gobspect.IntValue{V: 2}}},
			gobspect.SliceValue{Elems: []gobspect.Value{gobspect.IntValue{V: 1}, gobspect.IntValue{V: 2}}},
			true,
		},
		{
			"slice diff order",
			gobspect.SliceValue{Elems: []gobspect.Value{gobspect.IntValue{V: 1}, gobspect.IntValue{V: 2}}},
			gobspect.SliceValue{Elems: []gobspect.Value{gobspect.IntValue{V: 2}, gobspect.IntValue{V: 1}}},
			false,
		},
		{
			"same array",
			gobspect.ArrayValue{Len: 2, Elems: []gobspect.Value{gobspect.IntValue{V: 1}, gobspect.IntValue{V: 2}}},
			gobspect.ArrayValue{Len: 2, Elems: []gobspect.Value{gobspect.IntValue{V: 1}, gobspect.IntValue{V: 2}}},
			true,
		},
		{
			"array diff len",
			gobspect.ArrayValue{Len: 2, Elems: []gobspect.Value{gobspect.IntValue{V: 1}, gobspect.IntValue{V: 2}}},
			gobspect.ArrayValue{Len: 3, Elems: []gobspect.Value{gobspect.IntValue{V: 1}, gobspect.IntValue{V: 2}}},
			false,
		},
		{
			// A one-sided wrapper is a real difference: the field's static
			// type changed. Comparer{IgnoreInterfaceTypeName: true} drops it.
			"interface on one side only",
			gobspect.InterfaceValue{TypeName: "T", Value: gobspect.IntValue{V: 7}},
			gobspect.IntValue{V: 7},
			false,
		},
		{"negative zero differs from zero", gobspect.FloatValue{V: math.Copysign(0, -1)}, gobspect.FloatValue{V: 0}, false},
		{
			"NaN payloads are equal",
			gobspect.FloatValue{V: math.NaN()},
			gobspect.FloatValue{V: math.Float64frombits(0xfff8000000000000)},
			true,
		},
		{
			"empty slices of different element types",
			gobspect.SliceValue{ElemType: "int"},
			gobspect.SliceValue{ElemType: "string"},
			false,
		},
		{"maps of different type names", gobspect.MapValue{TypeName: "A"}, gobspect.MapValue{TypeName: "B"}, false},
		{"maps of different key types", gobspect.MapValue{KeyType: "int"}, gobspect.MapValue{KeyType: "string"}, false},
		{
			"opaque decoded text ignored",
			gobspect.OpaqueValue{TypeName: "T", Raw: []byte{1}, Decoded: "one"},
			gobspect.OpaqueValue{TypeName: "T", Raw: []byte{1}, Decoded: "uno"},
			true,
		},
		{
			"opaque decoders differ",
			gobspect.OpaqueValue{TypeName: "T", Raw: []byte{1}, DecodedBy: "a"},
			gobspect.OpaqueValue{TypeName: "T", Raw: []byte{1}, DecodedBy: "b"},
			false,
		},
		{"go nil is NilValue", nil, gobspect.NilValue{}, true},
		{
			// The concrete type recorded in an interface is part of the value:
			// Miles(7) and Kilos(7) both decode to IntValue{7} and differ only
			// here. Use Comparer{IgnoreInterfaceTypeName: true} to disregard it.
			"interface outer name honored",
			gobspect.InterfaceValue{TypeName: "A", Value: gobspect.IntValue{V: 7}},
			gobspect.InterfaceValue{TypeName: "B", Value: gobspect.IntValue{V: 7}},
			false,
		},
		{
			"interface same name",
			gobspect.InterfaceValue{TypeName: "A", Value: gobspect.IntValue{V: 7}},
			gobspect.InterfaceValue{TypeName: "A", Value: gobspect.IntValue{V: 7}},
			true,
		},
		{
			"nested interface layers",
			gobspect.InterfaceValue{TypeName: "A", Value: gobspect.InterfaceValue{TypeName: "B", Value: gobspect.IntValue{V: 7}}},
			gobspect.InterfaceValue{TypeName: "A", Value: gobspect.InterfaceValue{TypeName: "B", Value: gobspect.IntValue{V: 7}}},
			true,
		},
		{
			"nested interface inner name differs",
			gobspect.InterfaceValue{TypeName: "A", Value: gobspect.InterfaceValue{TypeName: "B", Value: gobspect.IntValue{V: 7}}},
			gobspect.InterfaceValue{TypeName: "A", Value: gobspect.InterfaceValue{TypeName: "C", Value: gobspect.IntValue{V: 7}}},
			false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := gobspect.Equal(tc.a, tc.b)
			assert.Equal(t, tc.want, got)
			// Equal must be symmetric.
			assert.Equal(t, tc.want, gobspect.Equal(tc.b, tc.a), "Equal should be symmetric")
		})
	}
}

func TestCompareValuesCrossKind(t *testing.T) {
	tests := []struct {
		name  string
		a     gobspect.Value
		b     gobspect.Value
		wantA int
	}{
		{"nil < bool", gobspect.NilValue{}, gobspect.BoolValue{}, -1},
		{"bool < int", gobspect.BoolValue{}, gobspect.IntValue{}, -1},
		{"bool < uint", gobspect.BoolValue{V: true}, gobspect.UintValue{V: 0}, -1},
		{"bool < float", gobspect.BoolValue{V: true}, gobspect.FloatValue{V: 0}, -1},
		{"int < string", gobspect.IntValue{}, gobspect.StringValue{}, -1},
		{"uint < string", gobspect.UintValue{}, gobspect.StringValue{}, -1},
		{"float < string", gobspect.FloatValue{}, gobspect.StringValue{}, -1},
		{"string < bytes", gobspect.StringValue{}, gobspect.BytesValue{}, -1},
		{"bytes < opaque", gobspect.BytesValue{}, gobspect.OpaqueValue{}, -1},
		{"opaque < struct", gobspect.OpaqueValue{}, gobspect.StructValue{}, -1},
		{"opaque < map", gobspect.OpaqueValue{}, gobspect.MapValue{}, -1},
		{"opaque < slice", gobspect.OpaqueValue{}, gobspect.SliceValue{}, -1},
		{"opaque < array", gobspect.OpaqueValue{}, gobspect.ArrayValue{}, -1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := gobspect.CompareValues(tc.a, tc.b)
			assert.Equal(t, tc.wantA, got)
			got = gobspect.CompareValues(tc.b, tc.a)
			assert.Equal(t, -tc.wantA, got)
		})
	}
}

func TestCompareValuesTransitivity(t *testing.T) {
	a := gobspect.NilValue{}
	b := gobspect.BoolValue{V: false}
	c := gobspect.StringValue{V: "hello"}

	assert.Equal(t, -1, gobspect.CompareValues(a, b), "a < b")
	assert.Equal(t, -1, gobspect.CompareValues(b, c), "b < c")
	assert.Equal(t, -1, gobspect.CompareValues(a, c), "a < c (transitivity)")
}

func TestCompareValuesSameKind(t *testing.T) {
	tests := []struct {
		name string
		a    gobspect.Value
		b    gobspect.Value
		want int
	}{
		{"bool false < true", gobspect.BoolValue{V: false}, gobspect.BoolValue{V: true}, -1},
		{"bool true > false", gobspect.BoolValue{V: true}, gobspect.BoolValue{V: false}, 1},
		{"bool equal", gobspect.BoolValue{V: true}, gobspect.BoolValue{V: true}, 0},
		{"int less", gobspect.IntValue{V: 1}, gobspect.IntValue{V: 2}, -1},
		{"int greater", gobspect.IntValue{V: 2}, gobspect.IntValue{V: 1}, 1},
		{"int equal", gobspect.IntValue{V: 42}, gobspect.IntValue{V: 42}, 0},
		{"int negative", gobspect.IntValue{V: -1}, gobspect.IntValue{V: 0}, -1},
		{"uint less", gobspect.UintValue{V: 1}, gobspect.UintValue{V: 2}, -1},
		{"uint equal", gobspect.UintValue{V: 5}, gobspect.UintValue{V: 5}, 0},
		{"float less", gobspect.FloatValue{V: 1.5}, gobspect.FloatValue{V: 2.5}, -1},
		{"float equal", gobspect.FloatValue{V: 3.14}, gobspect.FloatValue{V: 3.14}, 0},
		{"string apple < banana", gobspect.StringValue{V: "apple"}, gobspect.StringValue{V: "banana"}, -1},
		{"string equal", gobspect.StringValue{V: "hello"}, gobspect.StringValue{V: "hello"}, 0},
		{"string greater", gobspect.StringValue{V: "z"}, gobspect.StringValue{V: "a"}, 1},
		{"bytes less", gobspect.BytesValue{V: []byte{1}}, gobspect.BytesValue{V: []byte{2}}, -1},
		{"bytes equal", gobspect.BytesValue{V: []byte{0xff}}, gobspect.BytesValue{V: []byte{0xff}}, 0},
		{"bytes greater", gobspect.BytesValue{V: []byte{2}}, gobspect.BytesValue{V: []byte{1}}, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, gobspect.CompareValues(tc.a, tc.b))
		})
	}
}

func TestCompareValuesNumericPrecision(t *testing.T) {
	t.Run("int64 max vs max-1 uses int64 path", func(t *testing.T) {
		a := gobspect.IntValue{V: math.MaxInt64}
		b := gobspect.IntValue{V: math.MaxInt64 - 1}
		assert.Equal(t, 1, gobspect.CompareValues(a, b))
		assert.Equal(t, -1, gobspect.CompareValues(b, a))
		assert.Equal(t, 0, gobspect.CompareValues(a, a))
	})

	t.Run("uint64 max vs max-1 uses uint64 path", func(t *testing.T) {
		a := gobspect.UintValue{V: math.MaxUint64}
		b := gobspect.UintValue{V: math.MaxUint64 - 1}
		assert.Equal(t, 1, gobspect.CompareValues(a, b))
		assert.Equal(t, -1, gobspect.CompareValues(b, a))
	})
}

func TestCompareValuesCrossNumeric(t *testing.T) {
	tests := []struct {
		name string
		a, b gobspect.Value
		want int
	}{
		{"int < float", gobspect.IntValue{V: 2}, gobspect.FloatValue{V: 3}, -1},
		{"uint > float", gobspect.UintValue{V: 5}, gobspect.FloatValue{V: 4.9}, 1},
		{"int < uint", gobspect.IntValue{V: 10}, gobspect.UintValue{V: 20}, -1},
		{"negative int < uint", gobspect.IntValue{V: -1}, gobspect.UintValue{V: 0}, -1},
		{"float fraction above int", gobspect.FloatValue{V: 2.5}, gobspect.IntValue{V: 2}, 1},
		{"negative float fraction below int", gobspect.FloatValue{V: -2.5}, gobspect.IntValue{V: -2}, -1},
		// Exact comparison, not through float64: 2^53+1 is not a float64.
		{"int 2^53+1 > float 2^53", gobspect.IntValue{V: 1<<53 + 1}, gobspect.FloatValue{V: 1 << 53}, 1},
		{"uint 2^64-1 < float 2^64", gobspect.UintValue{V: math.MaxUint64}, gobspect.FloatValue{V: 1 << 64}, -1},
		{"int max < float 2^63", gobspect.IntValue{V: math.MaxInt64}, gobspect.FloatValue{V: 1 << 63}, -1},
		{"int min = float -2^63, int first", gobspect.IntValue{V: math.MinInt64}, gobspect.FloatValue{V: -(1 << 63)}, -1},
		{"uint max > int max", gobspect.UintValue{V: math.MaxUint64}, gobspect.IntValue{V: math.MaxInt64}, 1},
		// Equal values of different kinds order int, uint, float.
		{"int 5 before uint 5", gobspect.IntValue{V: 5}, gobspect.UintValue{V: 5}, -1},
		{"uint 5 before float 5", gobspect.UintValue{V: 5}, gobspect.FloatValue{V: 5}, -1},
		{"int 0 before float -0", gobspect.IntValue{V: 0}, gobspect.FloatValue{V: math.Copysign(0, -1)}, -1},
		{"-0 before 0", gobspect.FloatValue{V: math.Copysign(0, -1)}, gobspect.FloatValue{V: 0}, -1},
		{"-0 after negatives", gobspect.FloatValue{V: math.Copysign(0, -1)}, gobspect.IntValue{V: -1}, 1},
		{"NaN before -Inf", gobspect.FloatValue{V: math.NaN()}, gobspect.FloatValue{V: math.Inf(-1)}, -1},
		{"NaN before int min", gobspect.FloatValue{V: math.NaN()}, gobspect.IntValue{V: math.MinInt64}, -1},
		{"+Inf after uint max", gobspect.FloatValue{V: math.Inf(1)}, gobspect.UintValue{V: math.MaxUint64}, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, gobspect.CompareValues(tc.a, tc.b))
			assert.Equal(t, -tc.want, gobspect.CompareValues(tc.b, tc.a))
		})
	}
}

// TestCompareValuesNumericTransitivity is the sweep's cross-kind case:
// through float64, Int(2^53+1) ~ Float(2^53) ~ Int(2^53) while the two ints
// differ, which is not transitive.
func TestCompareValuesNumericTransitivity(t *testing.T) {
	lo, f, hi := gobspect.IntValue{V: 1 << 53}, gobspect.FloatValue{V: 1 << 53}, gobspect.IntValue{V: 1<<53 + 1}
	assert.Equal(t, -1, gobspect.CompareValues(lo, f), "equal value: int before float")
	assert.Equal(t, -1, gobspect.CompareValues(f, hi))
	assert.Equal(t, -1, gobspect.CompareValues(lo, hi))
}

func TestCompareValuesOpaques(t *testing.T) {
	bigInt := func(raw ...byte) gobspect.OpaqueValue {
		return gobspect.OpaqueValue{Encoding: "gob", Raw: raw, DecodedBy: "math/big.Int"}
	}
	timeAt := func(sec, nsec int64) gobspect.OpaqueValue {
		raw, err := time.Unix(sec, nsec).UTC().MarshalBinary()
		require.NoError(t, err)
		return gobspect.OpaqueValue{Encoding: "gob", Raw: raw, DecodedBy: "time.Time"}
	}
	tests := []struct {
		name string
		a, b gobspect.OpaqueValue
		want int
	}{
		// The sweep's cases: as text, "9" > "10" and "…:05Z" > "…:05.5Z".
		{"big.Int 9 < 10", bigInt(0x02, 0x09), bigInt(0x02, 0x0a), -1},
		{"big.Int -10 < 9", bigInt(0x03, 0x0a), bigInt(0x02, 0x09), -1},
		{"time 5s < 5.5s", timeAt(5, 0), timeAt(5, 5e8), -1},
		{"orderable before malformed", bigInt(0x02, 0x7f), bigInt(0x7f), -1},
		{"malformed by raw", bigInt(0x7f, 0x01), bigInt(0x7f, 0x02), -1},
		{
			"decoder name first",
			gobspect.OpaqueValue{Raw: []byte{9}, DecodedBy: "a"},
			gobspect.OpaqueValue{Raw: []byte{1}, DecodedBy: "b"},
			-1,
		},
		{"undecoded by raw", gobspect.OpaqueValue{TypeName: "T", Raw: []byte{1}}, gobspect.OpaqueValue{TypeName: "T", Raw: []byte{2}}, -1},
		{
			"decoded text ignored",
			gobspect.OpaqueValue{TypeName: "T", Raw: []byte{1}, Decoded: "zzz"},
			gobspect.OpaqueValue{TypeName: "T", Raw: []byte{2}, Decoded: "aaa"},
			-1,
		},
		{"type name breaks ties", gobspect.OpaqueValue{TypeName: "A", Raw: []byte{1}}, gobspect.OpaqueValue{TypeName: "B", Raw: []byte{1}}, -1},
		{"equal", bigInt(0x02, 0x09), bigInt(0x02, 0x09), 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, gobspect.CompareValues(tc.a, tc.b))
			assert.Equal(t, -tc.want, gobspect.CompareValues(tc.b, tc.a))
		})
	}
}

// TestCompareValuesComposites checks that composites compare structurally,
// never by rendered text, which truncates []byte after 64 bytes.
func TestCompareValuesComposites(t *testing.T) {
	long := func(last byte) gobspect.Value {
		b := make([]byte, 100)
		b[99] = last
		return gobspect.StructValue{TypeName: "T", Fields: []gobspect.Field{{Name: "B", Value: gobspect.BytesValue{V: b}}}}
	}
	assert.Equal(t, -1, gobspect.CompareValues(long(1), long(2)), "a difference past the 64-byte render cut")
	assert.False(t, gobspect.Equal(long(1), long(2)))

	slice := func(vs ...int64) gobspect.Value {
		s := gobspect.SliceValue{ElemType: "int"}
		for _, v := range vs {
			s.Elems = append(s.Elems, gobspect.IntValue{V: v})
		}
		return s
	}
	assert.Equal(t, -1, gobspect.CompareValues(slice(9), slice(10)), "elements compare by value, not text")
	assert.Equal(t, -1, gobspect.CompareValues(slice(1), slice(1, 0)), "a prefix sorts first")
	assert.Equal(t, -1, gobspect.CompareValues(gobspect.SliceValue{ElemType: "int"}, gobspect.SliceValue{ElemType: "string"}),
		"empty slices order by element type, as Equal tells them apart")

	m := func(k string, v int64) gobspect.Value {
		return gobspect.MapValue{Entries: []gobspect.MapEntry{
			{Key: gobspect.StringValue{V: "x"}, Value: gobspect.IntValue{V: 0}},
			{Key: gobspect.StringValue{V: k}, Value: gobspect.IntValue{V: v}},
		}}
	}
	assert.Equal(t, -1, gobspect.CompareValues(m("a", 5), m("b", 1)), "entries in key order: a < b decides")
	assert.Equal(t, -1, gobspect.CompareValues(m("a", 1), m("a", 2)))
	assert.Equal(t, 0, gobspect.CompareValues(m("a", 1), gobspect.MapValue{Entries: []gobspect.MapEntry{
		{Key: gobspect.StringValue{V: "a"}, Value: gobspect.IntValue{V: 1}},
		{Key: gobspect.StringValue{V: "x"}, Value: gobspect.IntValue{V: 0}},
	}}), "wire order does not participate")
}

// TestMapEqualIsLinear is the regression test for sweep #22: Equal matched
// map entries in quadratic time, so a 50k-entry map took 2.3 s and diff,
// which called Equal at every level, multiplied that by the depth.
func TestMapEqualIsLinear(t *testing.T) {
	const n = 200_000
	entries := make([]gobspect.MapEntry, n)
	for i := range entries {
		entries[i] = gobspect.MapEntry{Key: gobspect.IntValue{V: int64(i)}, Value: gobspect.StringValue{V: "v"}}
	}
	a := gobspect.MapValue{Entries: entries}
	b := gobspect.MapValue{Entries: slices.Clone(entries)}
	slices.Reverse(b.Entries)

	start := time.Now()
	assert.True(t, gobspect.Equal(a, b))
	assert.True(t, gobspect.Comparer{Fold: true}.Equal(a, b))
	// Quadratic matching takes minutes here; linear takes well under a
	// second, even under the race detector.
	assert.Less(t, time.Since(start), 10*time.Second)
}

func TestCompareValuesInterfaces(t *testing.T) {
	inner1 := gobspect.StringValue{V: "apple"}
	inner2 := gobspect.StringValue{V: "banana"}
	wrapped1 := gobspect.InterfaceValue{TypeName: "string", Value: inner1}
	wrapped2 := gobspect.InterfaceValue{TypeName: "string", Value: inner2}

	t.Run("both wrapped", func(t *testing.T) {
		assert.Equal(t, -1, gobspect.CompareValues(wrapped1, wrapped2))
		assert.Equal(t, 1, gobspect.CompareValues(wrapped2, wrapped1))
		assert.Equal(t, 0, gobspect.CompareValues(wrapped1, wrapped1))
	})

	t.Run("one side wrapped orders by value first", func(t *testing.T) {
		assert.Equal(t, -1, gobspect.CompareValues(wrapped1, inner2))
		assert.Equal(t, 1, gobspect.CompareValues(wrapped2, inner1))
	})

	t.Run("equal values: the bare one first", func(t *testing.T) {
		assert.Equal(t, 1, gobspect.CompareValues(wrapped1, inner1))
		assert.Equal(t, -1, gobspect.CompareValues(inner1, wrapped1))
	})

	t.Run("values in an any field sort by value", func(t *testing.T) {
		// The sweep's gq -sort case: grouped by type name, 1, 100.0, 50
		// and 2.5 sorted as 2.5, 100, 1, 50.
		vals := []gobspect.Value{
			gobspect.InterfaceValue{TypeName: "int", Value: gobspect.IntValue{V: 1}},
			gobspect.InterfaceValue{TypeName: "float64", Value: gobspect.FloatValue{V: 100}},
			gobspect.InterfaceValue{TypeName: "int", Value: gobspect.IntValue{V: 50}},
			gobspect.InterfaceValue{TypeName: "float64", Value: gobspect.FloatValue{V: 2.5}},
		}
		slices.SortFunc(vals, gobspect.CompareValues)
		var got []string
		for _, v := range vals {
			s, _ := gobspect.FormatScalar(gobspect.Unwrap(v))
			got = append(got, s)
		}
		assert.Equal(t, []string{"1", "2.5", "50", "100.0"}, got)
	})
}

func TestComparerFoldOrder(t *testing.T) {
	fold := gobspect.Comparer{Fold: true}
	str := func(s string) gobspect.Value { return gobspect.StringValue{V: s} }
	tests := []struct {
		name  string
		a, b  string
		plain int
		fold  int
	}{
		{"Apple, banana", "Apple", "banana", -1, -1},
		{"Banana, apple", "Banana", "apple", -1, 1},
		{"Hello, hello", "Hello", "hello", -1, 0},
		{"Kelvin sign folds to k", "\u212a", "k", 1, 0},
		{"long s folds to s", "\u017f", "S", 1, 0},
		{"sharp s is not SS", "ß", "SS", 1, 1},
		{"dotted I is not i", "İ", "i", 1, 1},
		{"folded form is lower case", "_", "A", 1, -1},
		{"invalid bytes stay distinct", "\xff", "\xfe", 1, 1},
		{"invalid bytes after characters", "\xff", "\U0010ffff", 1, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.plain, gobspect.CompareValues(str(tc.a), str(tc.b)))
			assert.Equal(t, tc.fold, fold.Compare(str(tc.a), str(tc.b)))
			assert.Equal(t, tc.fold == 0, fold.Equal(str(tc.a), str(tc.b)))
			assert.Equal(t, tc.fold == 0, strings.EqualFold(tc.a, tc.b) && utf8.ValidString(tc.a+tc.b),
				"fold equality is strings.EqualFold on valid UTF-8")
		})
	}
}

// TestComparerFoldReachesNestedStrings is the regression test for Fold
// stopping at the top level: strings inside composites, map keys included,
// compared by rendered text, case and all.
func TestComparerFoldReachesNestedStrings(t *testing.T) {
	fold := gobspect.Comparer{Fold: true}
	str := func(s string) gobspect.Value { return gobspect.StringValue{V: s} }
	tests := []struct {
		name string
		a, b gobspect.Value
	}{
		{"struct field", holder(str("ABC")), holder(str("abc"))},
		{"slice element", gobspect.SliceValue{Elems: []gobspect.Value{str("X")}}, gobspect.SliceValue{Elems: []gobspect.Value{str("x")}}},
		{
			"map key",
			gobspect.MapValue{Entries: []gobspect.MapEntry{{Key: str("Key"), Value: gobspect.IntValue{V: 1}}}},
			gobspect.MapValue{Entries: []gobspect.MapEntry{{Key: str("kEY"), Value: gobspect.IntValue{V: 1}}}},
		},
		{"inside an interface", iface("string", str("Go")), iface("string", str("GO"))},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.True(t, fold.Equal(tc.a, tc.b))
			assert.Zero(t, fold.Compare(tc.a, tc.b))
			assert.Equal(t, fold.Key(tc.a), fold.Key(tc.b))
			assert.False(t, gobspect.Equal(tc.a, tc.b), "without Fold the case differs")
		})
	}
}

// TestCompareMapsInKeyOrder checks that maps compare entry by entry in key
// order, entries with equal keys in value order, whatever the keys are.
// Composite keys used to follow the bytes of their Comparer.Keys, and tied
// keys the bytes of their values' Keys, in which -1 sorts after 5.
func TestCompareMapsInKeyOrder(t *testing.T) {
	t.Parallel()
	entry := func(k gobspect.Value, v int64) gobspect.MapEntry {
		return gobspect.MapEntry{Key: k, Value: gobspect.IntValue{V: v}}
	}
	m := func(es ...gobspect.MapEntry) gobspect.Value {
		return gobspect.MapValue{KeyType: "K", ElemType: "int", Entries: es}
	}
	nan := gobspect.FloatValue{V: math.NaN()}
	tests := []struct {
		name string
		a, b gobspect.Value
		want int
	}{
		{
			"composite keys: the entries under the least key decide",
			m(entry(point(5, 0), 0), entry(point(-1, 0), 1)),
			m(entry(point(7, 0), 9), entry(point(-1, 0), 0)),
			1,
		},
		{
			"tied keys: the entries with the least value decide",
			m(entry(nan, 3), entry(nan, -1)),
			m(entry(nan, 1), entry(nan, 0)),
			-1,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, c := range []gobspect.Comparer{{}, {Fold: true}, {IgnoreInterfaceTypeName: true}} {
				assert.Equal(t, tc.want, c.Compare(tc.a, tc.b))
				assert.Equal(t, -tc.want, c.Compare(tc.b, tc.a))
			}
		})
	}
}

// requireLinearInDepth fails the test unless f, run on two values build
// makes at depth 200, allocates at most about twice what it does at depth
// 100: linear work in the depth doubles, quadratic work quadruples. It
// counts allocation rather than time, which is far steadier, and the work
// that used to grow faster than the depth all allocated. It must not run in
// parallel with other tests, which allocate too.
func requireLinearInDepth(t *testing.T, build func(depth int, leaf string) gobspect.Value, f func(a, b gobspect.Value)) {
	t.Helper()
	var bytes [2]uint64
	for i, depth := range []int{100, 200} {
		a, b := build(depth, "a"), build(depth, "b")
		bytes[i] = allocated(func() { f(a, b) })
	}
	require.LessOrEqual(t, bytes[1], 3*bytes[0]+16<<10,
		"allocated %d bytes at depth 100 and %d at depth 200", bytes[0], bytes[1])
}

// nestedShapes are the values whose maps sort by more than their keys,
// nested: see valuegen.
var nestedShapes = []struct {
	name  string
	build func(depth int, leaf string) gobspect.Value
}{
	{"tied keys", valuegen.TiedKeys},
	{"composite keys", valuegen.CompositeKeys},
}

// TestComparerLinearInDepth is the regression test for comparison,
// keying and CanonicalKey growing faster than the depth of nested maps that
// sort by more than their keys. Each level sorted its entries by the Keys
// of whole subtrees, and Key copied every subtree's encoding into its
// parent, so a 30 KB stream 500 levels deep took 2.8 s in CompareValues,
// and 1000 levels 22 s.
func TestComparerLinearInDepth(t *testing.T) {
	ops := []struct {
		name string
		f    func(a, b gobspect.Value)
	}{
		{"Compare", func(a, b gobspect.Value) { gobspect.CompareValues(a, b) }},
		{"Compare with Fold", func(a, b gobspect.Value) { gobspect.Comparer{Fold: true}.Compare(a, b) }},
		{"Compare ignoring interface names", func(a, b gobspect.Value) {
			gobspect.Comparer{IgnoreInterfaceTypeName: true}.Compare(a, b)
		}},
		{"Equal", func(a, b gobspect.Value) { gobspect.Equal(a, b) }},
		{"Key", func(a, _ gobspect.Value) { gobspect.Comparer{}.Key(a) }},
		{"CanonicalKey", func(a, _ gobspect.Value) { gobspect.CanonicalKey(a) }},
	}
	for _, shape := range nestedShapes {
		for _, op := range ops {
			t.Run(shape.name+"/"+op.name, func(t *testing.T) {
				requireLinearInDepth(t, shape.build, op.f)
			})
		}
	}
}
