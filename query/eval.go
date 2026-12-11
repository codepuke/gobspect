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

	// A descent yields nodes at every depth, a node and its ancestors
	// alike, so the segments after it can reach one node more than once.
	// Two kinds of segment can: a later descent ("..A..B": a B nested under
	// two A's is inside both A subtrees), and a filter, which keeps a
	// non-collection node itself but a collection's elements
	// ("..B[B!!]": a map found as B, and its entry keyed B, both reach
	// that entry). Every such segment therefore remembers, by node
	// identity, the nodes it has already passed on, and skips them (a
	// descent, their subtrees too) the second time. Other segments step
	// from distinct nodes to distinct children, and without a descent the
	// nodes at each segment never include a node and its ancestor, so no
	// path without one needs this.
	//
	// Node identity is the node's position in the tree, interned as
	// (parent id, child index) -> id. It is tracked only when some segment
	// needs it, and computed lazily: the walk keeps the route to the
	// current node, and interns it only when a dedupe check asks, so a
	// filter that keeps few nodes interns few.
	track  bool
	dedupe []bool             // dedupe[i]: segs[i] is a descent or filter after a descent
	seen   []map[int]struct{} // seen[i]: ids already passed on by segs[i]
	intern map[childKey]int   // (parent id, child index) -> id
	nextID int                // next unused id; 0 is the root

	// route holds the child index of each step from the root to the
	// current node; a synthetic node (a projection), which has no
	// position, steps with a negative index unique to it. ids[j] is the
	// id of the node route[:j] leads to, or -1 until it is interned, so
	// ids[0] is the root's, 0.
	route    []int
	ids      []int
	nextSynt int // next unused synthetic index, counting down from -1
}

type childKey struct{ parent, index int }

func newWalker(segs []segment, yield func(gobspect.Value) bool) *walker {
	w := &walker{segs: segs, yield: yield}
	sawDescent := false
	for i, s := range segs {
		switch s.(type) {
		case descentSeg, filterSeg:
		default:
			continue
		}
		if sawDescent {
			if w.dedupe == nil {
				w.dedupe = make([]bool, len(segs))
				w.seen = make([]map[int]struct{}, len(segs))
				w.intern = make(map[childKey]int)
				w.ids = []int{0}
				w.nextID, w.nextSynt = 1, -1
				w.track = true
			}
			w.dedupe[i] = true
		}
		_, isDescent := s.(descentSeg)
		sawDescent = sawDescent || isDescent
	}
	return w
}

// run evaluates the path against root, reporting false if yield stopped it.
func (w *walker) run(root gobspect.Value) bool {
	return w.walk(root, 0)
}

// push steps the route to the index'th child of the current node.
func (w *walker) push(index int) {
	if w.track {
		w.route = append(w.route, index)
		w.ids = append(w.ids, -1)
	}
}

// pushSynthetic steps the route to a synthetic node, which has no position
// in the source tree.
func (w *walker) pushSynthetic() {
	if w.track {
		w.push(w.nextSynt)
		w.nextSynt--
	}
}

// pop steps the route back to the parent.
func (w *walker) pop() {
	if w.track {
		w.route = w.route[:len(w.route)-1]
		w.ids = w.ids[:len(w.ids)-1]
	}
}

// id returns the identity of the current node, interning the route to it
// as far as it is not interned already.
func (w *walker) id() int {
	j := len(w.ids) - 1
	for w.ids[j] < 0 {
		j--
	}
	for j++; j < len(w.ids); j++ {
		k := childKey{w.ids[j-1], w.route[j-1]}
		id, ok := w.intern[k]
		if !ok {
			id = w.nextID
			w.nextID++
			w.intern[k] = id
		}
		w.ids[j] = id
	}
	return w.ids[len(w.ids)-1]
}

// firstVisit reports whether segs[i] meets the current node for the first
// time, recording the visit. It is always true for a segment that needs no
// dedupe.
func (w *walker) firstVisit(i int) bool {
	if !w.track || !w.dedupe[i] {
		return true
	}
	if w.seen[i] == nil {
		w.seen[i] = make(map[int]struct{})
	}
	id := w.id()
	if _, dup := w.seen[i][id]; dup {
		return false
	}
	w.seen[i][id] = struct{}{}
	return true
}

// walk applies segs[i:] to cur, the node the route leads to, and yields
// every result. It returns false as soon as yield does.
func (w *walker) walk(cur gobspect.Value, i int) bool {
	cur = gobspect.Unwrap(cur)
	if cur == nil {
		// A Go nil Value, which only a hand-built tree holds, is a nil node,
		// as gobspect.Children and gobspect.Walk yield it.
		cur = gobspect.NilValue{}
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
		return w.walkChild(next, k, i+1)

	case indexSeg:
		next, k, ok := stepIndex(cur, s)
		if !ok {
			return true
		}
		return w.walkChild(next, k, i+1)

	case wildcardSeg:
		return w.each(cur, i, s.pred)

	case filterSeg:
		if isCollection(cur) {
			return w.each(cur, i, s.pred)
		}
		if !s.pred.match(cur) || !w.firstVisit(i) {
			return true
		}
		return w.walk(cur, i+1)

	case descentSeg:
		return w.descend(cur, i, s)

	case projectSeg:
		projected, ok := buildProjection(cur, s.cols)
		if !ok {
			return true
		}
		w.pushSynthetic()
		more := w.walk(projected, i+1)
		w.pop()
		return more
	}
	return true
}

// walkChild applies segs[i:] to next, the index'th child of the current
// node.
func (w *walker) walkChild(next gobspect.Value, index, i int) bool {
	w.push(index)
	more := w.walk(next, i)
	w.pop()
	return more
}

// each applies segs[i+1:] to every element of collection cur that satisfies
// pred (every element when pred is nil).
func (w *walker) each(cur gobspect.Value, i int, pred predicate) bool {
	for k, elem := range elements(cur) {
		if pred != nil && !pred.match(gobspect.Unwrap(elem)) {
			continue
		}
		w.push(k)
		more := !w.firstVisit(i) || w.walk(elem, i+1)
		w.pop()
		if !more {
			return false
		}
	}
	return true
}

// descend runs descent segment s (segs[i]) over cur and its subtree in
// pre-order: each node is tested before its children.
func (w *walker) descend(start gobspect.Value, i int, s descentSeg) bool {
	var visit func(v gobspect.Value) bool
	visit = func(v gobspect.Value) bool {
		if !w.firstVisit(i) {
			return true // this node and its subtree were already searched
		}
		v = gobspect.Unwrap(v)
		if s.pred != nil {
			if s.pred.match(v) && !w.walk(v, i+1) {
				return false
			}
		} else if next, k, ok := stepField(v, s.name); ok {
			if !w.walkChild(next, k, i+1) {
				return false
			}
		}
		for k, c := range children(v) {
			w.push(k)
			more := visit(c)
			w.pop()
			if !more {
				return false
			}
		}
		return true
	}

	return visit(start)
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
	if v == nil {
		return false
	}
	switch v.Kind() {
	case gobspect.KindSlice, gobspect.KindArray, gobspect.KindMap:
		return true
	}
	return false
}

// elements iterates over the elements of a slice or array, or the values of
// a map, with their positions. Other nodes have none.
func elements(v gobspect.Value) iter.Seq2[int, gobspect.Value] {
	if !isCollection(v) {
		return func(func(int, gobspect.Value) bool) {}
	}
	return children(v)
}

// children iterates over the nodes a descent recurses into: struct field
// values, slice and array elements, and map values, but not map keys. Each
// child's position is its index in the parent, the one stepField reports,
// so node identities agree.
func children(v gobspect.Value) iter.Seq2[int, gobspect.Value] {
	return func(yield func(int, gobspect.Value) bool) {
		for st, c := range gobspect.Children(v) {
			if st.Kind != gobspect.StepMapKey && !yield(st.Index, c) {
				return
			}
		}
	}
}
