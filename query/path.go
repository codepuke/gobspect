package query

import (
	"strings"
)

// Path is a compiled, reusable path expression. Obtain one with [Parse].
// The zero value is a valid empty path (identity: resolves to the root).
type Path struct {
	segs []segment
}

// segment is one compiled step of a Path. The implementations are the
// *Seg types below; the unexported method seals the set.
type segment interface {
	// appendTo writes the segment's canonical text. first is true for the
	// first segment of a path, which takes no leading '.'.
	appendTo(b *strings.Builder, first bool)
}

// fieldSeg navigates to a struct field or a string map key.
type fieldSeg struct{ name string }

// indexSeg indexes a slice or array (negative counts from the end). On a map
// it falls back to looking up the token text as a string key, so raw keeps
// the token exactly as written: "02134" and "-0" stay distinct from 2134 and 0.
type indexSeg struct {
	index int
	raw   string
}

// wildcardSeg expands to every element of a slice or array and every value
// of a map. A non-nil pred keeps only the elements that satisfy it ("*[p]").
type wildcardSeg struct{ pred predicate }

// filterSeg is a filter run that does not follow '*' or '..'. On a slice,
// array or map it keeps the elements that satisfy pred; on any other node it
// keeps or drops that node.
type filterSeg struct{ pred predicate }

// descentSeg searches the current node and its whole subtree in pre-order.
// With a name it yields every value of a field (or string map key) with that
// name; otherwise it yields every node that satisfies pred ("..[p]").
type descentSeg struct {
	name string
	pred predicate
}

// projectSeg builds a synthetic struct from the named columns ("A,B/C").
type projectSeg struct{ cols []projCol }

// projCol is one projection column: a '/'-separated field path whose last
// component names the column.
type projCol struct {
	path []string
}

func (c projCol) name() string { return c.path[len(c.path)-1] }

func (s fieldSeg) appendTo(b *strings.Builder, first bool) {
	dot(b, first)
	b.WriteString(s.name)
}

func (s indexSeg) appendTo(b *strings.Builder, first bool) {
	dot(b, first)
	b.WriteString(s.raw)
}

func (s wildcardSeg) appendTo(b *strings.Builder, first bool) {
	dot(b, first)
	b.WriteByte('*')
	if s.pred != nil {
		s.pred.appendTo(b)
	}
}

func (s filterSeg) appendTo(b *strings.Builder, _ bool) {
	// A filter attaches directly to the preceding segment: no '.'.
	s.pred.appendTo(b)
}

func (s descentSeg) appendTo(b *strings.Builder, _ bool) {
	// '..' carries its own separator.
	b.WriteString("..")
	if s.pred != nil {
		s.pred.appendTo(b)
		return
	}
	b.WriteString(s.name)
}

func (s projectSeg) appendTo(b *strings.Builder, first bool) {
	dot(b, first)
	for i, c := range s.cols {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strings.Join(c.path, "/"))
	}
}

func dot(b *strings.Builder, first bool) {
	if !first {
		b.WriteByte('.')
	}
}

// segmentString returns the canonical text of one segment, as used in
// MustGet's panic message.
func segmentString(s segment) string {
	var b strings.Builder
	s.appendTo(&b, true)
	return b.String()
}

// String returns the canonical string representation of the path.
// The zero-value Path (no segments) returns "".
// The output is the canonical form that round-trips through [Parse].
func (p Path) String() string {
	var b strings.Builder
	for i, s := range p.segs {
		s.appendTo(&b, i == 0)
	}
	return b.String()
}

// IsEmpty reports whether the path has no segments (identity path).
func (p Path) IsEmpty() bool { return len(p.segs) == 0 }

// emitPattern writes p to b, quoting it if necessary.
func emitPattern(b *strings.Builder, p string) {
	if needsQuoting(p) {
		b.WriteString(quotePattern(p))
	} else {
		b.WriteString(p)
	}
}

// needsQuoting reports whether a filter pattern must be emitted in quoted
// form. An unquoted pattern runs to the next ']', so a ']' or a leading '"'
// forces quoting; operator characters and control characters are quoted too
// so the canonical form reads unambiguously.
func needsQuoting(p string) bool {
	if p != "" && p[0] == '"' {
		return true
	}
	for i := range len(p) {
		switch p[i] {
		case ']', '"', '\\', '!', '~', '=', '<', '>':
			return true
		}
		if p[i] < 0x20 {
			return true
		}
	}
	return false
}

// quotePattern emits the pattern in quoted form with special characters escaped.
func quotePattern(p string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := range len(p) {
		switch p[i] {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\t':
			b.WriteString(`\t`)
		case '\r':
			b.WriteString(`\r`)
		default:
			b.WriteByte(p[i])
		}
	}
	b.WriteByte('"')
	return b.String()
}
