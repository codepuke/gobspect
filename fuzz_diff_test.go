// Fuzzing baseline: 2026-12-10, after the byte-cursor decoder. Ran 3m, no
// failures, 416 corpus entries. (Previously: 2026-12-10, 3m, 376.)
package gobspect_test

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/codepuke/gobspect"
)

// Types for FuzzDecodeDifferential. They cover nested interfaces, struct
// fields, maps, slices, arrays, named scalars and a recursive linked list.
type (
	fdLeaf struct {
		S string
		N int
	}
	fdPair struct{ L, R any }
	fdNode struct {
		Val  int
		Next *fdNode
	}
	fdTree struct {
		Name string
		Kids []*fdTree
		Meta map[string]any
	}
	fdInts []int
	fdMap  map[string]float64
	fdArr  [2]string
	fdInt  int
)

// fdNames maps each registered type (pointers stripped) to the name gob
// writes for it inside an interface.
var fdNames = map[reflect.Type]string{}

func fdRegister(name string, v any) {
	gob.RegisterName(name, v)
	t := reflect.TypeOf(v)
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	fdNames[t] = name
}

func init() {
	fdRegister("fd.Leaf", fdLeaf{})
	fdRegister("fd.Pair", fdPair{})
	fdRegister("*fd.Node", &fdNode{})
	fdRegister("fd.Tree", fdTree{})
	fdRegister("fd.Ints", fdInts(nil))
	fdRegister("fd.Map", fdMap(nil))
	fdRegister("fd.Arr", fdArr{})
	fdRegister("fd.Int", fdInt(0))
	gob.Register(map[string]any{})
	gob.Register([]any{})
	gob.Register(map[int]string{})
}

// fdGen builds Go values from fuzz bytes, one choice per byte. Once the
// bytes run out every choice reads as zero, so generation always ends.
type fdGen struct{ b []byte }

const fdMaxDepth = 6

func (g *fdGen) byte() byte {
	if len(g.b) == 0 {
		return 0
	}
	c := g.b[0]
	g.b = g.b[1:]
	return c
}

func (g *fdGen) n(k int) int { return int(g.byte()) % k }

func (g *fdGen) u64() uint64 {
	var tmp [8]byte
	g.b = g.b[copy(tmp[:], g.b):]
	return binary.LittleEndian.Uint64(tmp[:])
}

func (g *fdGen) str() string {
	n := min(g.n(6), len(g.b))
	s := string(g.b[:n])
	g.b = g.b[n:]
	return s
}

// top returns a value to encode at the top level; gob cannot encode nil.
func (g *fdGen) top() any {
	switch g.n(6) {
	case 0:
		return fdPair{L: g.any(1), R: g.any(1)}
	case 1:
		return g.mapAny(1)
	case 2:
		return g.sliceAny(1)
	case 3:
		return g.tree(1)
	case 4:
		return g.list()
	default:
		if v := g.any(1); v != nil {
			return v
		}
		return fdLeaf{}
	}
}

// any returns a value to store in an interface, possibly nil.
func (g *fdGen) any(depth int) any {
	if depth >= fdMaxDepth || len(g.b) == 0 {
		return int(g.byte())
	}
	switch g.n(16) {
	case 0:
		return nil
	case 1:
		return int(int8(g.byte()))
	case 2:
		return g.str()
	case 3:
		return g.sliceAny(depth + 1)
	case 4:
		return g.mapAny(depth + 1)
	case 5:
		return fdLeaf{S: g.str(), N: int(int8(g.byte()))}
	case 6:
		return fdPair{L: g.any(depth + 1), R: g.any(depth + 1)}
	case 7:
		return g.list()
	case 8:
		return g.tree(depth + 1)
	case 9:
		return []byte(g.str())
	case 10:
		return math.Float64frombits(g.u64())
	case 11:
		return fdInts{int(g.byte()), -int(g.byte())}
	case 12:
		return fdMap{g.str(): float64(g.byte())}
	case 13:
		return fdArr{g.str(), g.str()}
	case 14:
		switch g.n(3) {
		case 0:
			return uint8(g.byte())
		case 1:
			return g.byte()%2 == 0
		default:
			return fdInt(int8(g.byte()))
		}
	default:
		m := map[int]string{}
		for range g.n(3) {
			m[int(g.byte())] = g.str()
		}
		return m
	}
}

func (g *fdGen) sliceAny(depth int) []any {
	s := []any{}
	for range g.n(4) {
		s = append(s, g.any(depth))
	}
	return s
}

func (g *fdGen) mapAny(depth int) map[string]any {
	m := map[string]any{}
	for range g.n(4) {
		m[g.str()] = g.any(depth)
	}
	return m
}

func (g *fdGen) list() *fdNode {
	head := &fdNode{Val: int(g.byte())}
	for range g.n(5) {
		head = &fdNode{Val: int(int8(g.byte())), Next: head}
	}
	return head
}

func (g *fdGen) tree(depth int) *fdTree {
	t := &fdTree{Name: g.str()}
	if depth < fdMaxDepth {
		for range g.n(3) {
			t.Kids = append(t.Kids, g.tree(depth+1))
		}
	}
	if g.n(2) == 0 {
		t.Meta = g.mapAny(depth + 1)
	}
	return t
}

// goShape renders the shape gob gives a Go value on the wire, in the same
// notation astShape uses for a decoded value.
func goShape(b *strings.Builder, v reflect.Value) {
	for v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	switch v.Kind() {
	case reflect.Struct:
		b.WriteByte('{')
		for i := range v.NumField() {
			f := v.Type().Field(i)
			if !f.IsExported() || gobOmits(v.Field(i)) {
				continue
			}
			b.WriteString(f.Name + ":")
			goShape(b, v.Field(i))
			b.WriteByte(',')
		}
		b.WriteByte('}')
	case reflect.Map:
		var entries []string
		iter := v.MapRange()
		for iter.Next() {
			var e strings.Builder
			goShape(&e, iter.Key())
			e.WriteString("=>")
			goShape(&e, iter.Value())
			entries = append(entries, e.String())
		}
		writeMap(b, entries)
	case reflect.Slice, reflect.Array:
		if v.Kind() == reflect.Slice && v.Type().Elem().Kind() == reflect.Uint8 {
			fmt.Fprintf(b, "bytes(%x)", v.Bytes())
			return
		}
		b.WriteByte('[')
		for i := range v.Len() {
			goShape(b, v.Index(i))
			b.WriteByte(',')
		}
		b.WriteByte(']')
	case reflect.Interface:
		if v.IsNil() {
			b.WriteString("nil")
			return
		}
		e := v.Elem()
		t := e.Type()
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		name, ok := fdNames[t]
		if !ok {
			name = t.String()
		}
		b.WriteString("(" + name + ")")
		goShape(b, e)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		b.WriteString("i" + strconv.FormatInt(v.Int(), 10))
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		b.WriteString("u" + strconv.FormatUint(v.Uint(), 10))
	case reflect.Float32, reflect.Float64:
		fmt.Fprintf(b, "f%x", math.Float64bits(v.Float()))
	case reflect.Bool:
		b.WriteString(strconv.FormatBool(v.Bool()))
	case reflect.String:
		b.WriteString(strconv.Quote(v.String()))
	default:
		fmt.Fprintf(b, "?%s", v.Kind())
	}
}

// gobOmits reports whether gob leaves a struct field off the wire.
func gobOmits(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map:
		return v.IsNil()
	case reflect.Slice, reflect.String:
		return v.Len() == 0
	case reflect.Struct, reflect.Array:
		return false
	case reflect.Float32, reflect.Float64:
		return v.Float() == 0 // gob omits -0 too
	}
	return v.IsZero()
}

// astShape renders a decoded value in goShape's notation.
func astShape(b *strings.Builder, v gobspect.Value) {
	switch x := v.(type) {
	case gobspect.StructValue:
		b.WriteByte('{')
		for _, f := range x.Fields {
			b.WriteString(f.Name + ":")
			astShape(b, f.Value)
			b.WriteByte(',')
		}
		b.WriteByte('}')
	case gobspect.MapValue:
		var entries []string
		for _, e := range x.Entries {
			var s strings.Builder
			astShape(&s, e.Key)
			s.WriteString("=>")
			astShape(&s, e.Value)
			entries = append(entries, s.String())
		}
		writeMap(b, entries)
	case gobspect.SliceValue:
		writeElems(b, x.Elems)
	case gobspect.ArrayValue:
		writeElems(b, x.Elems)
	case gobspect.InterfaceValue:
		if x.TypeName == "" {
			b.WriteString("nil")
			if _, ok := x.Value.(gobspect.NilValue); !ok {
				fmt.Fprintf(b, "<non-nil %T>", x.Value)
			}
			return
		}
		b.WriteString("(" + x.TypeName + ")")
		astShape(b, x.Value)
	case gobspect.IntValue:
		b.WriteString("i" + strconv.FormatInt(x.V, 10))
	case gobspect.UintValue:
		b.WriteString("u" + strconv.FormatUint(x.V, 10))
	case gobspect.FloatValue:
		fmt.Fprintf(b, "f%x", math.Float64bits(x.V))
	case gobspect.BoolValue:
		b.WriteString(strconv.FormatBool(x.V))
	case gobspect.StringValue:
		b.WriteString(strconv.Quote(x.V))
	case gobspect.BytesValue:
		fmt.Fprintf(b, "bytes(%x)", x.V)
	default:
		fmt.Fprintf(b, "?%T", v)
	}
}

func writeElems(b *strings.Builder, elems []gobspect.Value) {
	b.WriteByte('[')
	for _, e := range elems {
		astShape(b, e)
		b.WriteByte(',')
	}
	b.WriteByte(']')
}

// writeMap writes rendered map entries in sorted order: map order on the
// wire is arbitrary.
func writeMap(b *strings.Builder, entries []string) {
	slices.Sort(entries)
	b.WriteString("map[")
	b.WriteString(strings.Join(entries, ","))
	b.WriteByte(']')
}

// FuzzDecodeDifferential generates nested Go values from the fuzz input,
// encodes one to three of them into a stream with encoding/gob, and requires
// gobspect to decode every value with the shape gob gave it: same struct
// fields present, same elements and entries, same interface concrete type
// names, same scalars bit for bit. Skip mode must agree and skip nothing.
//
// The first seed is the nested-interface stream gobspect used to reject.
func FuzzDecodeDifferential(f *testing.F) {
	// Two values: map[string]any{"a": map[string]any{"b": []any{1}}}, then a
	// pair of empty-input defaults.
	f.Add([]byte{1, 1, 1, 1, 'a', 4, 1, 1, 'b', 3, 1, 1, 1})
	f.Add([]byte{2, 0, 6, 5, 2, 'x', 'y', 3, 8, 2, 1, 'n', 1, 1, 'k', 7, 1})
	f.Add([]byte{0, 3, 2, 1, 'r', 0, 1, 0, 'm', 4, 2, 1, 'a', 3, 2, 9, 3, 1, 2, 'q'})
	f.Add([]byte{2, 4, 3, 5, 9, 6, 8, 1, 2, 3, 10, 1, 2, 3, 4, 5, 6, 7, 8, 13, 1, 'a', 1, 'b'})
	f.Add([]byte{1, 0, 6, 7, 3, 1, 2, 3, 6, 14, 2, 200, 11, 5, 6, 15, 2, 9, 1, 'z', 4, 0})

	strict := gobspect.New()
	lenient := gobspect.New(gobspect.WithSkipCorruptValues(true))

	f.Fuzz(func(t *testing.T, data []byte) {
		g := &fdGen{b: data}
		vals := make([]any, 1+g.n(3))
		for i := range vals {
			vals[i] = g.top()
		}
		var buf bytes.Buffer
		enc := gob.NewEncoder(&buf)
		for _, v := range vals {
			if err := enc.Encode(v); err != nil {
				t.Skipf("encoding/gob cannot encode %#v: %v", v, err)
			}
		}
		stream := buf.Bytes()

		want := make([]string, len(vals))
		for i, v := range vals {
			var b strings.Builder
			goShape(&b, reflect.ValueOf(v))
			want[i] = b.String()
		}

		for _, ins := range []*gobspect.Inspector{strict, lenient} {
			s := ins.Stream(bytes.NewReader(stream))
			got, err := s.Collect()
			if err != nil {
				t.Fatalf("decoding a stdlib stream: %v\nvalues: %#v\nstream: % x", err, vals, stream)
			}
			if s.SkipCount() != 0 {
				t.Fatalf("skipped %d values of a stdlib stream\nvalues: %#v\nstream: % x", s.SkipCount(), vals, stream)
			}
			if len(got) != len(vals) {
				t.Fatalf("decoded %d values, want %d\nvalues: %#v\nstream: % x", len(got), len(vals), vals, stream)
			}
			for i, v := range got {
				var b strings.Builder
				astShape(&b, v)
				if b.String() != want[i] {
					t.Fatalf("value %d shape mismatch\n got: %s\nwant: %s\nstream: % x", i, b.String(), want[i], stream)
				}
			}
		}
	})
}
