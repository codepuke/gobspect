// Package valuegen generates random gobspect Values for property tests of
// comparison, diffing and sorting. It aims at the edges those depend on:
// NaN payloads, signed zeros, integers past 2^53, mixed numeric kinds,
// case-folding collisions, invalid UTF-8, nested and one-sided interface
// wrapping, orderable and malformed opaque blobs, duplicate map keys and
// field names, and container metadata.
package valuegen

import (
	"math"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/codepuke/gobspect"
)

// Gen is a deterministic Value generator.
type Gen struct{ r *rand.Rand }

// New returns a generator seeded with seed.
func New(seed uint64) *Gen { return &Gen{r: rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))} }

// Values returns n values. About a third of them are reshuffled copies of
// earlier ones (see [Gen.Reorder]), so that equal pairs are common.
func (g *Gen) Values(n int) []gobspect.Value {
	out := make([]gobspect.Value, 0, n)
	for len(out) < n {
		if len(out) > 0 && g.r.IntN(3) == 0 {
			out = append(out, g.Reorder(out[g.r.IntN(len(out))]))
			continue
		}
		out = append(out, g.Value(3))
	}
	return out
}

// Value returns a random value nested at most depth levels.
func (g *Gen) Value(depth int) gobspect.Value {
	v := g.concrete(depth)
	switch g.r.IntN(6) {
	case 0:
		v = gobspect.InterfaceValue{TypeName: g.pick(ifaceNames), Value: v}
	case 1:
		v = gobspect.InterfaceValue{TypeName: g.pick(ifaceNames),
			Value: gobspect.InterfaceValue{TypeName: g.pick(ifaceNames), Value: v}}
	}
	return v
}

var ifaceNames = []string{"int", "float64", "pkg.Miles", "pkg.Kilos", ""}

func (g *Gen) pick(xs []string) string { return xs[g.r.IntN(len(xs))] }

func (g *Gen) concrete(depth int) gobspect.Value {
	if depth <= 0 || g.r.IntN(3) > 0 {
		return g.scalar()
	}
	switch g.r.IntN(4) {
	case 0:
		return g.structValue(depth)
	case 1:
		return g.mapValue(depth)
	case 2:
		return gobspect.SliceValue{TypeName: g.pick(typeNames), ElemType: g.pick(elemTypes), Elems: g.list(depth)}
	default:
		elems := g.list(depth)
		n := len(elems)
		if g.r.IntN(8) == 0 {
			n++ // a Len that disagrees with the elements, as a hand-built value may have
		}
		return gobspect.ArrayValue{TypeName: g.pick(typeNames), ElemType: g.pick(elemTypes), Len: n, Elems: elems}
	}
}

var (
	typeNames  = []string{"", "T", "U"}
	elemTypes  = []string{"int", "string"}
	fieldNames = []string{"A", "B", "C"}
)

func (g *Gen) list(depth int) []gobspect.Value {
	elems := make([]gobspect.Value, g.r.IntN(4))
	for i := range elems {
		if g.r.IntN(20) == 0 {
			continue // a Go nil element, which counts as NilValue
		}
		elems[i] = g.Value(depth - 1)
	}
	return elems
}

func (g *Gen) structValue(depth int) gobspect.Value {
	fields := make([]gobspect.Field, g.r.IntN(4))
	for i := range fields {
		fields[i] = gobspect.Field{Name: g.pick(fieldNames), Value: g.Value(depth - 1)}
	}
	return gobspect.StructValue{TypeName: g.pick(typeNames), GobTypeID: g.r.IntN(3), Fields: fields}
}

func (g *Gen) mapValue(depth int) gobspect.Value {
	entries := make([]gobspect.MapEntry, g.r.IntN(4))
	for i := range entries {
		var key gobspect.Value
		if g.r.IntN(6) == 0 {
			key = g.Value(depth - 1) // a composite key, as a hostile stream may send
		} else {
			key = g.mapKey()
		}
		entries[i] = gobspect.MapEntry{Key: key, Value: g.Value(depth - 1)}
	}
	return gobspect.MapValue{
		TypeName: g.pick(typeNames), KeyType: g.pick(elemTypes), ElemType: g.pick(elemTypes),
		GobTypeID: g.r.IntN(3), Entries: entries,
	}
}

// mapKey draws from a small pool so that maps share and repeat keys.
func (g *Gen) mapKey() gobspect.Value {
	switch g.r.IntN(4) {
	case 0:
		return gobspect.IntValue{V: int64(g.r.IntN(3))}
	case 1:
		return gobspect.FloatValue{V: g.float()}
	default:
		return gobspect.StringValue{V: g.pick(strs[:8])}
	}
}

func (g *Gen) scalar() gobspect.Value {
	switch g.r.IntN(10) {
	case 0:
		return gobspect.NilValue{}
	case 1:
		return gobspect.BoolValue{V: g.r.IntN(2) == 0}
	case 2:
		return gobspect.IntValue{V: ints[g.r.IntN(len(ints))]}
	case 3:
		return gobspect.UintValue{V: uints[g.r.IntN(len(uints))]}
	case 4, 5:
		return gobspect.FloatValue{V: g.float()}
	case 6:
		return gobspect.ComplexValue{Real: g.float(), Imag: g.float()}
	case 7:
		return gobspect.StringValue{V: g.pick(strs)}
	case 8:
		return gobspect.BytesValue{V: []byte(g.pick(strs))}
	default:
		return g.opaque()
	}
}

var (
	ints = []int64{
		0, 1, -1, 2, 5, 9, 10, 1 << 53, 1<<53 + 1, 1<<53 - 1,
		math.MaxInt64, math.MaxInt64 - 1, math.MinInt64, math.MinInt64 + 1,
	}
	uints = []uint64{
		0, 1, 5, 9, 1 << 53, 1<<53 + 1, 1<<63 - 1, 1 << 63, 1<<63 + 1,
		math.MaxUint64, math.MaxUint64 - 1,
	}
	floats = []float64{
		0, math.Copysign(0, -1), 1, -1, 0.5, -0.5, 2.5, 5, 9.5, 10,
		1 << 53, 1<<53 + 2, 1 << 63, -(1 << 63), 1 << 64, 1e300, -1e300,
		math.SmallestNonzeroFloat64, math.Inf(1), math.Inf(-1),
		math.NaN(), math.Float64frombits(0x7ff8000000000000), math.Float64frombits(0xfff8000000000000),
	}
	strs = []string{
		"a", "A", "b", "B", "k", "K", "K", "",
		"ab", "aB", "ß", "SS", "ss", "\xff", "\xfe", "�", "é", "É", "_", "z", "Z", "İ", "i",
	}
)

func (g *Gen) float() float64 { return floats[g.r.IntN(len(floats))] }

// opaque returns a blob that the big.Int or time.Time built-in can order,
// a malformed blob claiming one of those decoders, or an unordered blob.
func (g *Gen) opaque() gobspect.Value {
	v := gobspect.OpaqueValue{TypeName: g.pick([]string{"", "Int", "Time"}), Encoding: "gob"}
	switch g.r.IntN(5) {
	case 0:
		v.DecodedBy = "math/big.Int"
		v.Raw = bigIntBlobs[g.r.IntN(len(bigIntBlobs))]
	case 1:
		v.DecodedBy = "time.Time"
		v.Raw = timeBlobs[g.r.IntN(len(timeBlobs))]
	case 2:
		v.DecodedBy = g.pick([]string{"math/big.Int", "time.Time"})
		v.Raw = []byte{0x7f, byte(g.r.IntN(3))} // malformed for both
	case 3:
		v.DecodedBy = "github.com/google/uuid.UUID" // decoded but unordered
		v.Raw = []byte{byte(g.r.IntN(3)), 1}
	default:
		v.Raw = []byte{byte(g.r.IntN(3))}
	}
	if v.DecodedBy != "" {
		v.Decoded = "rendered"
	}
	return v
}

var (
	bigIntBlobs = [][]byte{
		{0x02}, {0x02, 0x09}, {0x02, 0x0a}, {0x03, 0x01}, {0x03, 0x0a}, {0x02, 0x01, 0x00},
	}
	timeBlobs = func() [][]byte {
		var out [][]byte
		for _, t := range []time.Time{
			time.Unix(5, 0).UTC(), time.Unix(5, 5e8).UTC(), time.Unix(10, 0).UTC(),
			time.Unix(5, 0).In(time.FixedZone("", 3600)),
		} {
			// MarshalBinary fails only for zone offsets beyond ±32767
			// minutes; these are whole hours.
			b, _ := t.MarshalBinary()
			out = append(out, b)
		}
		return out
	}()
)

// Reorder returns a value equal to v under every Comparer setting that
// differs from it only in ways equality ignores: map entries and struct
// fields shuffled, NaN payloads swapped, Go nil and NilValue exchanged,
// GobTypeIDs and opaque Decoded text changed.
func (g *Gen) Reorder(v gobspect.Value) gobspect.Value {
	switch v := v.(type) {
	case nil:
		return gobspect.NilValue{}
	case gobspect.NilValue:
		if g.r.IntN(2) == 0 {
			return nil
		}
		return v
	case gobspect.FloatValue:
		if math.IsNaN(v.V) {
			return gobspect.FloatValue{V: math.Float64frombits(0x7ff8000000000000 | uint64(g.r.IntN(7)+1))}
		}
		return v
	case gobspect.OpaqueValue:
		v.GobTypeID++
		v.Decoded = nil
		v.Guessed = !v.Guessed
		return v
	case gobspect.InterfaceValue:
		if v.Value == nil {
			return gobspect.InterfaceValue{TypeName: v.TypeName, Value: gobspect.NilValue{}}
		}
		return gobspect.InterfaceValue{TypeName: v.TypeName, Value: g.Reorder(v.Value)}
	case gobspect.StructValue:
		fields := make([]gobspect.Field, len(v.Fields))
		for i, f := range v.Fields {
			fields[i] = gobspect.Field{Name: f.Name, Value: g.Reorder(f.Value)}
		}
		g.r.Shuffle(len(fields), func(i, j int) { fields[i], fields[j] = fields[j], fields[i] })
		return gobspect.StructValue{TypeName: v.TypeName, GobTypeID: v.GobTypeID + 7, Fields: fields}
	case gobspect.MapValue:
		entries := make([]gobspect.MapEntry, len(v.Entries))
		for i, e := range v.Entries {
			entries[i] = gobspect.MapEntry{Key: g.Reorder(e.Key), Value: g.Reorder(e.Value)}
		}
		g.r.Shuffle(len(entries), func(i, j int) { entries[i], entries[j] = entries[j], entries[i] })
		v.Entries = entries
		return v
	case gobspect.SliceValue:
		v.Elems = g.reorderList(v.Elems)
		return v
	case gobspect.ArrayValue:
		v.Elems = g.reorderList(v.Elems)
		return v
	}
	return v
}

func (g *Gen) reorderList(elems []gobspect.Value) []gobspect.Value {
	out := slices.Clone(elems)
	for i, e := range out {
		out[i] = g.Reorder(e)
	}
	return out
}
