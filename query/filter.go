package query

import (
	"strings"

	"github.com/codepuke/gobspect"
)

// predicate is a compiled filter run. The implementations are andPred,
// orPred, existsPred, globPred, containsPred and cmpPred; the unexported
// methods seal the set.
//
// Grouping is explicit in the tree: adjacent bracket groups AND together
// ("[a][b]" is andPred{a, b}), and '|' binds tighter than adjacency
// ("[a][b]|[c]" is andPred{a, orPred{b, c}}). An orPred's alternatives are
// always single bracket atoms.
type predicate interface {
	// match reports whether node v satisfies the predicate. v has already
	// been unwrapped with gobspect.Unwrap.
	match(v gobspect.Value) bool
	// appendTo writes the canonical bracket text.
	appendTo(b *strings.Builder)
}

// andPred holds when every operand holds: "[a][b]".
type andPred []predicate

// orPred holds when any alternative holds: "[a]|[b]".
type orPred []predicate

// existsPred tests whether a field is present: "[F!]", or absent when
// negate is set: "[F!!]".
type existsPred struct {
	field  string
	negate bool
}

// globPred tests a string field against a glob: "[F=g]", or "[F!=g]" when
// negate is set. Both forms require the field to be present and a string;
// any other field fails both.
type globPred struct {
	field  string
	g      glob
	negate bool
}

// containsPred tests whether a collection field holds a string matching the
// glob: "[F~g]", or holds none when negate is set: "[F!~g]". For a map the
// keys are tested. Both forms require the field to be a slice, array or map.
type containsPred struct {
	field  string
	g      glob
	negate bool
}

// cmpPred compares a numeric or bool field with a literal: "[F==x]",
// "[F<x]", and so on.
type cmpPred struct {
	field string
	op    cmpOp
	lit   numLit
}

func (p andPred) match(v gobspect.Value) bool {
	for _, q := range p {
		if !q.match(v) {
			return false
		}
	}
	return true
}

func (p orPred) match(v gobspect.Value) bool {
	for _, q := range p {
		if q.match(v) {
			return true
		}
	}
	return false
}

func (p existsPred) match(v gobspect.Value) bool {
	_, _, ok := stepField(v, p.field)
	return ok != p.negate
}

func (p globPred) match(v gobspect.Value) bool {
	fv, _, ok := stepField(v, p.field)
	if !ok {
		return false
	}
	sv, ok := gobspect.Unwrap(fv).(gobspect.StringValue)
	if !ok {
		return false
	}
	return p.g.match(sv.V) != p.negate
}

func (p containsPred) match(v gobspect.Value) bool {
	fv, _, ok := stepField(v, p.field)
	if !ok {
		return false
	}
	var found bool
	switch col := gobspect.Unwrap(fv).(type) {
	case gobspect.SliceValue:
		found = anyStringMatches(col.Elems, p.g)
	case gobspect.ArrayValue:
		found = anyStringMatches(col.Elems, p.g)
	case gobspect.MapValue:
		for _, e := range col.Entries {
			if k, ok := keyString(e.Key); ok && p.g.match(k) {
				found = true
				break
			}
		}
	default:
		return false
	}
	return found != p.negate
}

func (p cmpPred) match(v gobspect.Value) bool {
	fv, _, ok := stepField(v, p.field)
	if !ok {
		return false
	}
	c, ok := p.lit.compare(gobspect.Unwrap(fv))
	return ok && p.op.holds(c)
}

// anyStringMatches reports whether any element is a string (after
// unwrapping) that matches g. Non-string elements are skipped.
func anyStringMatches(elems []gobspect.Value, g glob) bool {
	for _, e := range elems {
		if sv, ok := gobspect.Unwrap(e).(gobspect.StringValue); ok && g.match(sv.V) {
			return true
		}
	}
	return false
}

func (p andPred) appendTo(b *strings.Builder) {
	for _, q := range p {
		q.appendTo(b)
	}
}

func (p orPred) appendTo(b *strings.Builder) {
	for i, q := range p {
		if i > 0 {
			b.WriteByte('|')
		}
		q.appendTo(b)
	}
}

func (p existsPred) appendTo(b *strings.Builder) {
	b.WriteByte('[')
	b.WriteString(p.field)
	if p.negate {
		b.WriteString("!!]")
		return
	}
	b.WriteString("!]")
}

func (p globPred) appendTo(b *strings.Builder) {
	op := "="
	if p.negate {
		op = "!="
	}
	appendAtom(b, p.field, op, p.g.src)
}

func (p containsPred) appendTo(b *strings.Builder) {
	op := "~"
	if p.negate {
		op = "!~"
	}
	appendAtom(b, p.field, op, p.g.src)
}

func (p cmpPred) appendTo(b *strings.Builder) {
	appendAtom(b, p.field, p.op.String(), p.lit.src)
}

func appendAtom(b *strings.Builder, field, op, pattern string) {
	b.WriteByte('[')
	b.WriteString(field)
	b.WriteString(op)
	emitPattern(b, pattern)
	b.WriteByte(']')
}
