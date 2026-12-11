package query

import (
	"iter"

	"github.com/codepuke/gobspect"
)

// walker evaluates a compiled path lazily, depth-first, in document order.
// It is the only evaluator: Get, All, AllSeq, Keys, MustGet and MustAll all
// run through it.
type walker struct {
	segs  []segment
	yield func(gobspect.Value) bool

	// deepest is the index of the furthest segment any branch reached with a
	// live node. When nothing matches, segs[deepest] is the segment that
	// stopped every branch; MustGet and MustAll name it in their panic.
	deepest int

	// Chained descents ("..A..B") can reach the same node more than once:
	// a B nested under two A's is inside both A subtrees. Each descent after
	// the first therefore remembers, by node identity, which nodes it has
	// already visited, and skips them (and so their subtrees) the second
	// time. Node identity is the node's position in the tree, interned as
	// (parent id, child index) -> id, and is tracked only when some descent
	// needs it.
	track  bool
	dedupe []bool             // dedupe[i]: segs[i] is a descent after another descent
	seen   []map[int]struct{} // seen[i]: ids already visited by descent segs[i]
	intern map[childKey]int   // (parent id, child index) -> id
	nextID int                // next unused id; 0 is the root
}

type childKey struct{ parent, index int }

func newWalker(segs []segment, yield func(gobspect.Value) bool) *walker {
	w := &walker{segs: segs, yield: yield, nextID: 1}
	sawDescent := false
	for i, s := range segs {
		if _, ok := s.(descentSeg); !ok {
			continue
		}
		if sawDescent {
			if w.dedupe == nil {
				w.dedupe = make([]bool, len(segs))
				w.seen = make([]map[int]struct{}, len(segs))
				w.intern = make(map[childKey]int)
				w.track = true
			}
			w.dedupe[i] = true
		}
		sawDescent = true
	}
	return w
}

// run evaluates the path against root, reporting false if yield stopped it.
func (w *walker) run(root gobspect.Value) bool {
	return w.walk(root, 0, 0)
}

// child returns the identity of the index'th child of node parent.
func (w *walker) child(parent, index int) int {
	if !w.track {
		return 0
	}
	k := childKey{parent, index}
	if id, ok := w.intern[k]; ok {
		return id
	}
	id := w.nextID
	w.nextID++
	w.intern[k] = id
	return id
}

// fresh returns a new identity for a synthetic node (a projection), which
// has no position in the source tree.
func (w *walker) fresh() int {
	if !w.track {
		return 0
	}
	id := w.nextID
	w.nextID++
	return id
}

// walk applies segs[i:] to cur, whose identity is id, and yields every
// result. It returns false as soon as yield does.
func (w *walker) walk(cur gobspect.Value, id, i int) bool {
	cur = gobspect.Unwrap(cur)
	if cur == nil {
		return true
	}
	w.deepest = max(w.deepest, i)
	if i == len(w.segs) {
		return w.yield(cur)
	}

	switch s := w.segs[i].(type) {
	case fieldSeg:
		next, k, ok := stepField(cur, s.name)
		if !ok {
			return true
		}
		return w.walk(next, w.child(id, k), i+1)

	case indexSeg:
		next, k, ok := stepIndex(cur, s)
		if !ok {
			return true
		}
		return w.walk(next, w.child(id, k), i+1)

	case wildcardSeg:
		return w.each(cur, id, i, s.pred)

	case filterSeg:
		if isCollection(cur) {
			return w.each(cur, id, i, s.pred)
		}
		if !s.pred.match(cur) {
			return true
		}
		return w.walk(cur, id, i+1)

	case descentSeg:
		return w.descend(cur, id, i, s)

	case projectSeg:
		projected, ok := buildProjection(cur, s.cols)
		if !ok {
			return true
		}
		return w.walk(projected, w.fresh(), i+1)
	}
	return true
}

// each applies segs[i+1:] to every element of collection cur that satisfies
// pred (every element when pred is nil).
func (w *walker) each(cur gobspect.Value, id, i int, pred predicate) bool {
	for k, elem := range elements(cur) {
		if pred != nil && !pred.match(gobspect.Unwrap(elem)) {
			continue
		}
		if !w.walk(elem, w.child(id, k), i+1) {
			return false
		}
	}
	return true
}

// descend runs descent segment s (segs[i]) over cur and its subtree in
// pre-order: each node is tested before its children.
func (w *walker) descend(start gobspect.Value, startID, i int, s descentSeg) bool {
	var seen map[int]struct{}
	if w.track && w.dedupe[i] {
		if w.seen[i] == nil {
			w.seen[i] = make(map[int]struct{})
		}
		seen = w.seen[i]
	}

	var visit func(v gobspect.Value, id int) bool
	visit = func(v gobspect.Value, id int) bool {
		if seen != nil {
			if _, dup := seen[id]; dup {
				return true // this node and its subtree were already searched
			}
			seen[id] = struct{}{}
		}
		v = gobspect.Unwrap(v)
		if s.pred != nil {
			if s.pred.match(v) && !w.walk(v, id, i+1) {
				return false
			}
		} else if next, k, ok := stepField(v, s.name); ok {
			if !w.walk(next, w.child(id, k), i+1) {
				return false
			}
		}
		for k, c := range children(v) {
			if !visit(c, w.child(id, k)) {
				return false
			}
		}
		return true
	}

	return visit(start, startID)
}

// stepField looks name up as a struct field or a string map key (keys are
// unwrapped first, so map[any]T works). It returns the value and its
// position among v's children.
func stepField(v gobspect.Value, name string) (gobspect.Value, int, bool) {
	switch n := v.(type) {
	case gobspect.StructValue:
		for i, f := range n.Fields {
			if f.Name == name {
				return f.Value, i, true
			}
		}
	case gobspect.MapValue:
		for i, e := range n.Entries {
			if k, ok := keyString(e.Key); ok && k == name {
				return e.Value, i, true
			}
		}
	}
	return nil, 0, false
}

// stepIndex resolves an index segment: a position in a slice or array, or,
// on a map, the token text as a string key.
func stepIndex(v gobspect.Value, s indexSeg) (gobspect.Value, int, bool) {
	switch n := v.(type) {
	case gobspect.SliceValue:
		return elemAt(n.Elems, s.index)
	case gobspect.ArrayValue:
		return elemAt(n.Elems, s.index)
	case gobspect.MapValue:
		return stepField(n, s.raw)
	}
	return nil, 0, false
}

func elemAt(elems []gobspect.Value, index int) (gobspect.Value, int, bool) {
	if index < 0 {
		index += len(elems)
	}
	if index < 0 || index >= len(elems) {
		return nil, 0, false
	}
	return elems[index], index, true
}

// keyString extracts the string form of a map key, unwrapping any
// InterfaceValue wrappers first (interface-keyed maps such as map[any]T
// deliver their keys wrapped). Returns ("", false) for non-string keys.
func keyString(k gobspect.Value) (string, bool) {
	if sv, ok := gobspect.Unwrap(k).(gobspect.StringValue); ok {
		return sv.V, true
	}
	return "", false
}

// isCollection reports whether a filter on v selects among v's elements
// rather than testing v itself.
func isCollection(v gobspect.Value) bool {
	switch v.(type) {
	case gobspect.SliceValue, gobspect.ArrayValue, gobspect.MapValue:
		return true
	}
	return false
}

// elements iterates over the elements of a slice or array, or the values of
// a map, with their positions. Other nodes have none.
func elements(v gobspect.Value) iter.Seq2[int, gobspect.Value] {
	return func(yield func(int, gobspect.Value) bool) {
		switch n := v.(type) {
		case gobspect.SliceValue:
			for i, e := range n.Elems {
				if !yield(i, e) {
					return
				}
			}
		case gobspect.ArrayValue:
			for i, e := range n.Elems {
				if !yield(i, e) {
					return
				}
			}
		case gobspect.MapValue:
			for i, e := range n.Entries {
				if !yield(i, e.Value) {
					return
				}
			}
		}
	}
}

// children iterates over the nodes a descent recurses into: struct field
// values, slice and array elements, and map values. Each child's position
// matches the one stepField reports, so node identities agree.
func children(v gobspect.Value) iter.Seq2[int, gobspect.Value] {
	n, ok := v.(gobspect.StructValue)
	if !ok {
		return elements(v)
	}
	return func(yield func(int, gobspect.Value) bool) {
		for i, f := range n.Fields {
			if !yield(i, f.Value) {
				return
			}
		}
	}
}
