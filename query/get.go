package query

import (
	"fmt"

	"github.com/codepuke/gobspect"
)

// GetPath resolves p against root and returns the first match in document
// order (depth-first pre-order): the same value AllPath would return first.
// Evaluation is lazy and stops at the first match, so a fan-out segment (*,
// a filter, or ..) tries later elements when the rest of the path fails on
// earlier ones.
// Returns (root, true) for an empty path (unwrapped of any interface wrapper).
// Returns (nil, false) if the path matches nothing.
func GetPath(root gobspect.Value, p Path) (gobspect.Value, bool) {
	for v := range AllPathSeq(root, p) {
		return v, true
	}
	return nil, false
}

// Get resolves expr against root and returns the first match, like
// [GetPath]. Returns (nil, false) if the path matches nothing.
//
// Get panics if expr is syntactically invalid, following the
// [regexp.MustCompile] convention for expressions that are constants in the
// caller's code; use [Parse] and [GetPath] to handle syntax errors.
func Get(root gobspect.Value, expr string) (gobspect.Value, bool) {
	return GetPath(root, mustParse("query.Get", expr))
}

// MustGet is like [Get] but also panics if the path matches nothing.
// It is meant for tests and scripts where the data shape is known. The panic
// message names the full expression and the furthest segment any branch of
// the evaluation reached: the one that stopped it.
func MustGet(root gobspect.Value, expr string) gobspect.Value {
	p := mustParse("query.MustGet", expr)
	var got gobspect.Value
	w := newWalker(p.segs, func(v gobspect.Value) bool {
		got = v
		return false
	})
	if w.run(root) {
		panic(missMessage("query.MustGet", "did not resolve", expr, p, w))
	}
	return got
}

// mustParse parses expr, panicking with a message naming fn if it is
// syntactically invalid.
func mustParse(fn, expr string) Path {
	p, err := Parse(expr)
	if err != nil {
		panic(fmt.Sprintf("%s: invalid path expression %q: %v", fn, expr, err))
	}
	return p
}

// missMessage builds the panic message for MustGet and MustAll when the
// walk w matched nothing.
func missMessage(fn, what, expr string, p Path, w *walker) string {
	if w.deepest >= len(p.segs) {
		// Only a nil root can fail without reaching a segment.
		return fmt.Sprintf("%s: path %q %s", fn, expr, what)
	}
	return fmt.Sprintf("%s: path %q %s at segment %q", fn, expr, what, segmentString(p.segs[w.deepest]))
}
