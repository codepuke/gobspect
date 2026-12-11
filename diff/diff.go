// Package diff computes structural differences between two gobspect.Value
// trees or two streams of gobspect.Values.
//
// Diff produces a Delta AST that mirrors the structure of the inputs: struct
// field-by-field deltas, map entry-by-key deltas, slice/array element-by-
// position deltas. A [gobspect.Comparer], set with [WithComparer], decides
// what counts as a difference; the default is the zero Comparer, so
// Diff(a, b) is nil exactly when gobspect.Equal(a, b), and for any comparer
// c, Diff(a, b, WithComparer(c)) is nil exactly when c.Equal(a, b).
//
// Gob omits zero-valued struct fields from the wire, so a field whose value
// changed to the zero value of its type (0, "", false, a nil slice) is
// absent from the after side and shows as [Removed], and one that changed
// from the zero value shows as [Added].
//
// Slices, arrays and streams are aligned by position, not by content: an
// element inserted near the front shows as a change at every later position
// and an addition at the end.
//
// DiffSeq pairs two sequences of top-level Values by position and yields a
// delta for each position that differs, holding neither sequence in memory;
// DiffStreams does the same for two slices.
package diff

import (
	"cmp"
	"iter"
	"slices"

	"github.com/codepuke/gobspect"
)

// Delta describes the difference between two Values. Concrete types:
//
//   - [Added]: the Value is present only in the "after" side.
//   - [Removed]: the Value is present only in the "before" side.
//   - [Changed]: the two sides differ and the difference is not described
//     part by part: leaves that differ, values of different kinds, and
//     composites whose type labels differ.
//   - [StructDelta]: a struct with per-field deltas.
//   - [MapDelta]: a map with per-key deltas.
//   - [SliceDelta]: a slice with per-position deltas.
//   - [ArrayDelta]: an array with per-position deltas.
//
// When the two sides are equal under the comparer, Diff returns nil.
type Delta interface {
	delta()
}

// Added indicates the value exists only in the "after" side.
type Added struct{ Value gobspect.Value }

// Removed indicates the value exists only in the "before" side.
type Removed struct{ Value gobspect.Value }

// Changed indicates two values differ as a whole. When the two sides sit in
// the same chain of interface layers, Before and After are the concrete
// values inside; when the chains differ (a value's concrete type changed),
// they are the values with their interface layers, so the change shows.
type Changed struct{ Before, After gobspect.Value }

// StructDelta holds the per-field changes for two structs whose TypeName
// matches. Fields are matched by name, and only changed fields appear in
// Fields: in the order they appear in "before", then fields new in "after".
type StructDelta struct {
	TypeName string
	Fields   []FieldDelta
}

// FieldDelta describes the change for a single struct field.
type FieldDelta struct {
	Name  string
	Delta Delta
}

// MapDelta holds the per-key changes between two maps whose type labels
// match, ordered by key under the comparer.
type MapDelta struct {
	Entries []MapEntryDelta
}

// MapEntryDelta describes the change for a single map entry. For a changed
// entry, Key is the before side's key.
type MapEntryDelta struct {
	Key   gobspect.Value
	Delta Delta
}

// SliceDelta holds position-aligned deltas. Elements present in only one side
// appear as Added or Removed at the corresponding index.
type SliceDelta struct {
	Elems []ElemDelta
}

// ArrayDelta mirrors SliceDelta for gobspect.ArrayValue.
type ArrayDelta struct {
	Elems []ElemDelta
}

// ElemDelta pairs an index with the delta at that position.
type ElemDelta struct {
	Index int
	Delta Delta
}

func (Added) delta()       {}
func (Removed) delta()     {}
func (Changed) delta()     {}
func (StructDelta) delta() {}
func (MapDelta) delta()    {}
func (SliceDelta) delta()  {}
func (ArrayDelta) delta()  {}

// Option configures [Diff], [DiffStreams] and [DiffSeq].
type Option func(*differ)

// WithComparer sets the comparer that decides equality. The default is the
// zero [gobspect.Comparer]. With IgnoreInterfaceTypeName set, a change of
// the concrete type held in an interface is not a difference; with Fold
// set, strings and map keys that differ only in case are not.
func WithComparer(c gobspect.Comparer) Option {
	return func(d *differ) { d.c = c }
}

// differ computes deltas under one comparer.
type differ struct{ c gobspect.Comparer }

func newDiffer(opts []Option) differ {
	var d differ
	for _, o := range opts {
		o(&d)
	}
	return d
}

// Diff computes the structural difference between a and b. It returns nil
// when the two sides are equal under the comparer.
//
// Values of different kinds, such as IntValue{1} and FloatValue{1}, differ
// as a whole ([Changed]). So do two composites whose type labels differ: a
// struct's TypeName; a map's TypeName, KeyType or ElemType; a slice's
// TypeName or ElemType; an array's TypeName, ElemType or Len. Unless the
// comparer ignores interface type names, so do two values in different
// chains of interface layers.
//
// A Go nil Value, as a or b or anywhere inside them, counts as NilValue, as
// it does for [gobspect.Unwrap] and the comparer: Diff(nil, NilValue{}) is
// nil, and Diff(nil, v) is a [Changed] from NilValue{}. No delta holds a Go
// nil Value. An absent value is not a nil one: [Added] and [Removed] report
// struct fields, map entries, elements and stream positions that only one
// side has.
//
// Diff matches struct fields and map entries by hashing their names and
// the comparer's Keys, never pairwise, and keys each value it does not
// descend into once, so it runs in time close to linear in the size of the
// values, however deeply they nest: sorting a map's changed entries into
// key order adds logarithmic factors.
func Diff(a, b gobspect.Value, opts ...Option) Delta {
	return newDiffer(opts).diff(a, b)
}

// orNil returns v, or NilValue for a Go nil Value.
func orNil(v gobspect.Value) gobspect.Value {
	if v == nil {
		return gobspect.NilValue{}
	}
	return v
}

// diff computes the delta between two present values.
func (d differ) diff(a, b gobspect.Value) Delta {
	a, b = orNil(a), orNil(b)
	if !d.c.IgnoreInterfaceTypeName && !sameChain(a, b) {
		return Changed{Before: a, After: b}
	}
	a, b = concrete(a), concrete(b)
	switch av := a.(type) {
	case gobspect.StructValue:
		if bv, ok := b.(gobspect.StructValue); ok && av.TypeName == bv.TypeName {
			return d.diffStruct(av, bv)
		}
	case gobspect.MapValue:
		if bv, ok := b.(gobspect.MapValue); ok && av.TypeName == bv.TypeName &&
			av.KeyType == bv.KeyType && av.ElemType == bv.ElemType {
			return d.diffMap(av, bv)
		}
	case gobspect.SliceValue:
		if bv, ok := b.(gobspect.SliceValue); ok && av.TypeName == bv.TypeName && av.ElemType == bv.ElemType {
			if elems := d.diffElems(av.Elems, bv.Elems); elems != nil {
				return SliceDelta{Elems: elems}
			}
			return nil
		}
	case gobspect.ArrayValue:
		if bv, ok := b.(gobspect.ArrayValue); ok && av.TypeName == bv.TypeName &&
			av.ElemType == bv.ElemType && av.Len == bv.Len {
			if elems := d.diffElems(av.Elems, bv.Elems); elems != nil {
				return ArrayDelta{Elems: elems}
			}
			return nil
		}
	default:
		// A scalar on the a side: comparing it costs no recursion.
		if d.c.Equal(a, b) {
			return nil
		}
	}
	return Changed{Before: a, After: b}
}

// sameChain reports whether a and b are wrapped in the same chain of
// interface type names.
func sameChain(a, b gobspect.Value) bool {
	for {
		ai, aok := a.(gobspect.InterfaceValue)
		bi, bok := b.(gobspect.InterfaceValue)
		if aok != bok {
			return false
		}
		if !aok {
			return true
		}
		if ai.TypeName != bi.TypeName {
			return false
		}
		a, b = ai.Value, bi.Value
	}
}

// concrete returns v with every interface layer removed, and a Go nil as
// NilValue.
func concrete(v gobspect.Value) gobspect.Value { return orNil(gobspect.Unwrap(v)) }

func (d differ) diffStruct(a, b gobspect.StructValue) Delta {
	var out []FieldDelta
	if aligned(a.Fields, b.Fields) {
		// The common case: two values of one type from one stream.
		for i, f := range a.Fields {
			if delta := d.diff(f.Value, b.Fields[i].Value); delta != nil {
				out = append(out, FieldDelta{Name: f.Name, Delta: delta})
			}
		}
	} else {
		type group struct{ as, bs []gobspect.Value }
		groups := make(map[string]*group, len(a.Fields)+len(b.Fields))
		var names []string // in order of first appearance, a's fields first
		add := func(name string, v gobspect.Value, before bool) {
			g := groups[name]
			if g == nil {
				g = &group{}
				groups[name] = g
				names = append(names, name)
			}
			if before {
				g.as = append(g.as, v)
			} else {
				g.bs = append(g.bs, v)
			}
		}
		for _, f := range a.Fields {
			add(f.Name, f.Value, true)
		}
		for _, f := range b.Fields {
			add(f.Name, f.Value, false)
		}
		for _, name := range names {
			g := groups[name]
			if len(g.as) == 1 && len(g.bs) == 1 {
				if delta := d.diff(g.as[0], g.bs[0]); delta != nil {
					out = append(out, FieldDelta{Name: name, Delta: delta})
				}
				continue
			}
			removed, added := d.unmatched(g.as, g.bs)
			for _, v := range removed {
				out = append(out, FieldDelta{Name: name, Delta: Removed{Value: orNil(v)}})
			}
			for _, v := range added {
				out = append(out, FieldDelta{Name: name, Delta: Added{Value: orNil(v)}})
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return StructDelta{TypeName: a.TypeName, Fields: out}
}

// aligned reports whether two field lists carry the same names in the same
// order, with no name repeated.
func aligned(a, b []gobspect.Field) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name != b[i].Name {
			return false
		}
	}
	if len(a) <= 8 {
		for i := range a {
			for j := i + 1; j < len(a); j++ {
				if a[i].Name == a[j].Name {
					return false
				}
			}
		}
		return true
	}
	seen := make(map[string]bool, len(a))
	for _, f := range a {
		if seen[f.Name] {
			return false
		}
		seen[f.Name] = true
	}
	return true
}

// unmatched pairs off the values of as and bs that are equal under the
// comparer and returns the rest of each, in the comparer's order. It
// serves names and keys that repeat, which only hand-built values, hostile
// streams and folding produce.
func (d differ) unmatched(as, bs []gobspect.Value) (removed, added []gobspect.Value) {
	counts := make(map[string]int, len(bs))
	for _, v := range bs {
		counts[d.c.Key(v)]++
	}
	for _, v := range as {
		k := d.c.Key(v)
		if counts[k] > 0 {
			counts[k]--
			continue
		}
		removed = append(removed, v)
	}
	for _, v := range bs {
		k := d.c.Key(v)
		if counts[k] > 0 {
			counts[k]--
			added = append(added, v)
		}
	}
	slices.SortStableFunc(removed, d.c.Compare)
	slices.SortStableFunc(added, d.c.Compare)
	return removed, added
}

// diffMap matches entries by the comparer's Key of their keys: a hash join,
// linear in the number of entries.
func (d differ) diffMap(a, b gobspect.MapValue) Delta {
	type group struct{ as, bs []gobspect.MapEntry }
	groups := make(map[string]*group, max(len(a.Entries), len(b.Entries)))
	var order []*group
	add := func(e gobspect.MapEntry, before bool) {
		k := d.c.Key(e.Key)
		g := groups[k]
		if g == nil {
			g = &group{}
			groups[k] = g
			order = append(order, g)
		}
		if before {
			g.as = append(g.as, e)
		} else {
			g.bs = append(g.bs, e)
		}
	}
	for _, e := range a.Entries {
		add(e, true)
	}
	for _, e := range b.Entries {
		add(e, false)
	}

	var out []MapEntryDelta
	for _, g := range order {
		if len(g.as) == 1 && len(g.bs) == 1 {
			if delta := d.diff(g.as[0].Value, g.bs[0].Value); delta != nil {
				out = append(out, MapEntryDelta{Key: orNil(g.as[0].Key), Delta: delta})
			}
			continue
		}
		// A key on one side only, or a key that repeats: compare whole
		// entries, which keeps each leftover's own key.
		removed, added := d.unmatchedEntries(g.as, g.bs)
		for _, e := range removed {
			out = append(out, MapEntryDelta{Key: orNil(e.Key), Delta: Removed{Value: orNil(e.Value)}})
		}
		for _, e := range added {
			out = append(out, MapEntryDelta{Key: orNil(e.Key), Delta: Added{Value: orNil(e.Value)}})
		}
	}
	if len(out) == 0 {
		return nil
	}
	// Order by key, so that the delta does not depend on wire order. Keys
	// tie only within a group of repeated keys, which holds only Removed
	// and Added entries.
	exact := gobspect.Comparer{}
	slices.SortStableFunc(out, func(x, y MapEntryDelta) int {
		if r := d.c.Compare(x.Key, y.Key); r != 0 {
			return r
		}
		if r := exact.Compare(x.Key, y.Key); r != 0 {
			return r
		}
		if r := cmp.Compare(deltaRank(x.Delta), deltaRank(y.Delta)); r != 0 {
			return r
		}
		return d.c.Compare(deltaValue(x.Delta), deltaValue(y.Delta))
	})
	return MapDelta{Entries: out}
}

// unmatchedEntries is unmatched for map entries: it pairs off entries whose
// keys and values are both equal.
func (d differ) unmatchedEntries(as, bs []gobspect.MapEntry) (removed, added []gobspect.MapEntry) {
	pair := func(e gobspect.MapEntry) gobspect.Value {
		return gobspect.SliceValue{Elems: []gobspect.Value{e.Key, e.Value}}
	}
	toValues := func(es []gobspect.MapEntry) []gobspect.Value {
		vs := make([]gobspect.Value, len(es))
		for i, e := range es {
			vs[i] = pair(e)
		}
		return vs
	}
	rv, av := d.unmatched(toValues(as), toValues(bs))
	toEntries := func(vs []gobspect.Value) []gobspect.MapEntry {
		es := make([]gobspect.MapEntry, len(vs))
		for i, v := range vs {
			p := v.(gobspect.SliceValue).Elems
			es[i] = gobspect.MapEntry{Key: p[0], Value: p[1]}
		}
		return es
	}
	return toEntries(rv), toEntries(av)
}

// deltaRank orders the deltas of entries whose keys tie.
func deltaRank(d Delta) int {
	switch d.(type) {
	case Removed:
		return 0
	case Added:
		return 2
	}
	return 1
}

// deltaValue returns the value an Added or Removed delta carries.
func deltaValue(d Delta) gobspect.Value {
	switch d := d.(type) {
	case Removed:
		return d.Value
	case Added:
		return d.Value
	}
	return nil
}

func (d differ) diffElems(a, b []gobspect.Value) []ElemDelta {
	var out []ElemDelta
	for i := range max(len(a), len(b)) {
		var delta Delta
		switch {
		case i >= len(a):
			delta = Added{Value: orNil(b[i])}
		case i >= len(b):
			delta = Removed{Value: orNil(a[i])}
		default:
			delta = d.diff(a[i], b[i])
		}
		if delta != nil {
			out = append(out, ElemDelta{Index: i, Delta: delta})
		}
	}
	return out
}

// StreamDelta is the result of DiffStreams: one entry per position that
// differs. If one stream is longer, its extra values appear as Added or
// Removed at the trailing positions.
type StreamDelta struct {
	Entries []ElemDelta
}

// DiffStreams pairs the two slices by index and returns a StreamDelta. Only
// positions that actually differ are included; an unchanged pair contributes
// nothing. It is DiffSeq over two slices.
func DiffStreams(a, b []gobspect.Value, opts ...Option) StreamDelta {
	return StreamDelta{Entries: newDiffer(opts).diffElems(a, b)}
}

// DiffSeq pairs the values of two sequences by position, as DiffStreams
// pairs two slices, and yields an [ElemDelta] for each position that
// differs, as soon as both sides of it are read. It holds one value of each
// side at a time, so it suits streams too large to collect. When either
// sequence yields an error, DiffSeq yields that error with a zero ElemDelta
// and stops.
//
// A typical use diffs two decoded streams:
//
//	for d, err := range diff.DiffSeq(before.Values(), after.Values()) {
//		if err != nil {
//			return err
//		}
//		fmt.Print(diff.FormatStream(diff.StreamDelta{Entries: []diff.ElemDelta{d}}))
//	}
func DiffSeq(a, b iter.Seq2[gobspect.Value, error], opts ...Option) iter.Seq2[ElemDelta, error] {
	d := newDiffer(opts)
	return func(yield func(ElemDelta, error) bool) {
		nextA, stopA := iter.Pull2(a)
		defer stopA()
		nextB, stopB := iter.Pull2(b)
		defer stopB()
		for i := 0; ; i++ {
			va, err, okA := nextA()
			if okA && err != nil {
				yield(ElemDelta{}, err)
				return
			}
			vb, err, okB := nextB()
			if okB && err != nil {
				yield(ElemDelta{}, err)
				return
			}
			var delta Delta
			switch {
			case !okA && !okB:
				return
			case !okA:
				delta = Added{Value: orNil(vb)}
			case !okB:
				delta = Removed{Value: orNil(va)}
			default:
				delta = d.diff(va, vb)
			}
			if delta != nil && !yield(ElemDelta{Index: i, Delta: delta}, nil) {
				return
			}
		}
	}
}

// HasChanges reports whether a Delta represents any actual change. Nil delta
// means equal; non-nil always means some difference.
func HasChanges(d Delta) bool { return d != nil }

// StreamHasChanges reports whether any top-level pair differs.
func StreamHasChanges(sd StreamDelta) bool { return len(sd.Entries) > 0 }
