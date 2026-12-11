package query

import (
	"iter"
	"slices"

	"github.com/codepuke/gobspect"
)

// AllPathSeq returns an iterator over all values matched by p against root,
// in document order (depth-first pre-order), expanding fan-out segments
// lazily. The caller may break early; the iterator stops producing values as
// soon as yield returns false.
func AllPathSeq(root gobspect.Value, p Path) iter.Seq[gobspect.Value] {
	return func(yield func(gobspect.Value) bool) {
		newWalker(p.segs, yield).run(root)
	}
}

// AllSeq returns an iterator over all values matched by expr against root,
// like [AllPathSeq]. It panics if expr is syntactically invalid (see [Get]).
func AllSeq(root gobspect.Value, expr string) iter.Seq[gobspect.Value] {
	return AllPathSeq(root, mustParse("query.AllSeq", expr))
}

// AllPath returns all values matched by p against root, in document order.
// Returns nil when nothing matches.
func AllPath(root gobspect.Value, p Path) []gobspect.Value {
	return slices.Collect(AllPathSeq(root, p))
}

// All returns all values matched by expr against root, like [AllPath].
// It panics if expr is syntactically invalid (see [Get]). Returns nil if
// nothing matches.
func All(root gobspect.Value, expr string) []gobspect.Value {
	return AllPath(root, mustParse("query.All", expr))
}

// MustAll is like [All] but also panics if the path matches nothing.
// It is meant for tests and scripts where the data shape is known. The panic
// message names the full expression and the furthest segment any branch of
// the evaluation reached.
func MustAll(root gobspect.Value, expr string) []gobspect.Value {
	p := mustParse("query.MustAll", expr)
	var out []gobspect.Value
	w := newWalker(p.segs, func(v gobspect.Value) bool {
		out = append(out, v)
		return true
	})
	w.run(root)
	if len(out) == 0 {
		panic(missMessage("query.MustAll", "matched nothing", expr, p, w))
	}
	return out
}
