package query

import (
	"fmt"
	"slices"
	"strings"

	"github.com/codepuke/gobspect"
)

// SchemaAt evaluates a path statically against a schema and returns the type
// expression of the values it can produce. rootTypeExpr is the type of the
// root value (e.g. "Order" or "[]main.LineItem").
//
// Type expressions are read the way gob renders them: composite types carry
// reflect-style names ("[]main.LineItem", "map[string]*main.Node") while
// struct declarations use the bare name ("LineItem"). SchemaAt strips
// pointers (gob flattens them) and falls back to the unqualified name when
// the package-qualified one is not declared, so paths through slices and maps
// of structs resolve on real streams.
//
// The result follows the runtime: an index on a map looks up a string key,
// so it needs string (or interface) keys; a step into an interface{} yields
// "interface{}", since the concrete type is known only per value. When more
// than one type is possible — typically after a recursive descent ("..") —
// SchemaAt returns a pipe-joined union (e.g. "int|string") in sorted order.
//
// A projection yields a synthetic struct type, written as a Go anonymous
// struct: "SKU,Address/Zip" on an Order gives "struct { SKU string; Zip
// string }". Later segments navigate it like any struct. A column whose
// path cannot resolve on the type is always nil at runtime, so its type is
// "nil".
func SchemaAt(schema *gobspect.Schema, rootTypeExpr string, p Path) (string, error) {
	r := newResolver(schema)
	cands := []string{r.canonical(rootTypeExpr)}
	for _, seg := range p.segs {
		next, err := r.advance(cands, seg)
		if err != nil {
			return "", err
		}
		cands = next
	}
	return strings.Join(cands, "|"), nil
}

const (
	ifaceType = "interface{}"
	nilType   = "nil" // a projection column that never resolves
)

// resolver answers structural questions about the type expressions in one
// schema.
type resolver struct {
	byName map[string]*gobspect.TypeDecl

	// projections holds the fields of the synthetic struct types that
	// projections produce, keyed by their type expressions.
	projections map[string][]gobspect.FieldDecl
}

func newResolver(schema *gobspect.Schema) *resolver {
	r := &resolver{
		byName:      make(map[string]*gobspect.TypeDecl),
		projections: make(map[string][]gobspect.FieldDecl),
	}
	if schema != nil {
		for i := range schema.Types {
			d := &schema.Types[i]
			if _, dup := r.byName[d.Name]; !dup {
				r.byName[d.Name] = d
			}
		}
	}
	return r
}

// lookup finds the declaration of a named type, falling back from a
// package-qualified reflect name ("main.LineItem", "main.Pair[main.X]") to
// the bare name gob declares the type under ("LineItem", "Pair[main.X]").
func (r *resolver) lookup(name string) (*gobspect.TypeDecl, bool) {
	if d, ok := r.byName[name]; ok {
		return d, true
	}
	head := name
	if i := strings.IndexByte(name, '['); i >= 0 {
		head = name[:i]
	}
	if dot := strings.LastIndexByte(head, '.'); dot >= 0 {
		d, ok := r.byName[name[dot+1:]]
		return d, ok
	}
	return nil, false
}

// basicNames maps the reflect names of Go's basic types, which appear inside
// composite type names, to the names gob uses for its builtin types.
var basicNames = map[string]string{
	"int8": "int", "int16": "int", "int32": "int", "int64": "int",
	"uint8": "uint", "uint16": "uint", "uint32": "uint", "uint64": "uint", "uintptr": "uint",
	"float32": "float", "float64": "float",
	"complex64": "complex", "complex128": "complex",
	"[]uint8":      "[]byte",
	"interface {}": ifaceType,
}

// canonical normalizes a type expression: pointers are dropped (gob flattens
// them), reflect basic names become gob builtin names, and a named type is
// replaced by the name it is declared under. Composite expressions are
// otherwise kept as written, matching the schema's own rendering.
func (r *resolver) canonical(expr string) string {
	if _, ok := r.projections[expr]; ok {
		return expr
	}
	expr = strings.TrimLeft(expr, "*")
	if b, ok := basicNames[expr]; ok {
		return b
	}
	if strings.HasPrefix(expr, "[") || strings.HasPrefix(expr, "map[") {
		return expr
	}
	if d, ok := r.lookup(expr); ok {
		return d.Name
	}
	return expr
}

type shapeKind uint8

const (
	shapeOther  shapeKind = iota // a builtin scalar, an opaque type, or an unknown name
	shapeStruct                  // fields
	shapeList                    // slice or array: elem
	shapeMap                     // key and elem
	shapeIface                   // interface{}: unknown until runtime
)

// shape is the outermost structure of a type.
type shape struct {
	kind   shapeKind
	fields []gobspect.FieldDecl // shapeStruct
	key    string               // shapeMap, canonical
	elem   string               // shapeList, shapeMap, canonical
}

// stringKeys reports whether a path segment can look up keys of this map:
// lookups match string keys, including interface-wrapped ones.
func (s shape) stringKeys() bool { return s.key == "string" || s.key == ifaceType }

// shapeOf works out the structure of a canonical type expression.
func (r *resolver) shapeOf(expr string) shape {
	var s shape
	target := expr
	if fields, ok := r.projections[expr]; ok {
		s.kind, s.fields = shapeStruct, fields
		return s
	}
	if expr == ifaceType {
		s.kind = shapeIface
		return s
	}
	if expr == "[]byte" {
		return s // a builtin: decodes as bytes, not as a slice
	}
	if !strings.HasPrefix(expr, "[") && !strings.HasPrefix(expr, "map[") {
		d, ok := r.lookup(expr)
		if !ok {
			return s
		}
		switch d.Kind {
		case gobspect.TypeStruct:
			s.kind, s.fields = shapeStruct, d.Fields
			return s
		case gobspect.TypeSlice, gobspect.TypeArray, gobspect.TypeMap:
			target = d.TargetType
		default:
			return s
		}
	}
	switch {
	case strings.HasPrefix(target, "map["):
		if key, val, ok := splitMapType(target); ok {
			s.kind, s.key, s.elem = shapeMap, r.canonical(key), r.canonical(val)
		}
	case strings.HasPrefix(target, "["):
		if end := matchingBracket(target, 0); end > 0 {
			s.kind, s.elem = shapeList, r.canonical(target[end+1:])
		}
	}
	return s
}

// splitMapType splits "map[K]V" into K and V, matching brackets so composite
// keys such as "map[[4]byte]string" split correctly.
func splitMapType(expr string) (key, val string, ok bool) {
	end := matchingBracket(expr, len("map"))
	if end < 0 {
		return "", "", false
	}
	return expr[len("map["):end], expr[end+1:], true
}

// matchingBracket returns the index of the ']' matching the '[' at open, or
// -1 if there is none.
func matchingBracket(s string, open int) int {
	if open >= len(s) || s[open] != '[' {
		return -1
	}
	depth := 0
	for i := open; i < len(s); i++ {
		switch s[i] {
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// advance applies one segment to every candidate type and returns the sorted
// union of the results. It fails only if no candidate yields anything.
func (r *resolver) advance(cands []string, seg segment) ([]string, error) {
	if d, ok := seg.(descentSeg); ok {
		return r.descend(cands, d)
	}
	var (
		out      []string
		firstErr error
	)
	for _, c := range cands {
		got, err := r.step(c, seg)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		out = append(out, got)
	}
	if len(out) == 0 {
		return nil, firstErr
	}
	return sortedSet(out), nil
}

// step applies one non-descent segment to the type t.
func (r *resolver) step(t string, seg segment) (string, error) {
	s := r.shapeOf(t)
	switch seg := seg.(type) {
	case fieldSeg:
		switch s.kind {
		case shapeStruct:
			for _, f := range s.fields {
				if f.Name == seg.name {
					return r.canonical(f.Type), nil
				}
			}
			return "", fmt.Errorf("schema lookup: field %q not found in struct %q", seg.name, t)
		case shapeMap:
			if !s.stringKeys() {
				return "", fmt.Errorf("schema lookup: cannot navigate field %q on map with non-string keys (%q)", seg.name, t)
			}
			return s.elem, nil
		case shapeList:
			return "", fmt.Errorf("schema lookup: cannot navigate field %q on slice/array type %q — use an index or wildcard first", seg.name, t)
		case shapeIface:
			return ifaceType, nil
		}
		return "", fmt.Errorf("schema lookup: type %q not found or not a struct/map", t)

	case indexSeg:
		switch s.kind {
		case shapeList:
			return s.elem, nil
		case shapeMap:
			if !s.stringKeys() {
				return "", fmt.Errorf("schema lookup: cannot index map %q: an index on a map looks up a string key, and its keys are %q", t, s.key)
			}
			return s.elem, nil
		case shapeIface:
			return ifaceType, nil
		}
		return "", fmt.Errorf("schema lookup: cannot index type %q: not a slice, array or string-keyed map", t)

	case wildcardSeg:
		switch s.kind {
		case shapeList, shapeMap:
			return r.keepIfMatch(s.elem, seg.pred)
		case shapeIface:
			return ifaceType, nil
		}
		return "", fmt.Errorf("schema lookup: wildcard needs a slice, array or map; %q is not one", t)

	case filterSeg:
		switch s.kind {
		case shapeList, shapeMap:
			return r.keepIfMatch(s.elem, seg.pred)
		}
		// Any other node is kept or dropped as a whole: its type is unchanged.
		return r.keepIfMatch(t, seg.pred)

	case projectSeg:
		switch s.kind {
		case shapeStruct, shapeMap, shapeIface:
			return r.projection(t, seg.cols), nil
		}
		return "", fmt.Errorf("schema lookup: projection needs a struct or map; %q is not one", t)
	}
	return "", fmt.Errorf("schema lookup: unsupported segment %q", segmentString(seg))
}

// projection returns the type expression of the struct that projecting a
// value of type t onto cols produces, as in "struct { SKU string; Zip
// string }", and records its fields so that later segments can navigate
// it. Each column follows its path from t with field steps; a column whose
// path cannot resolve is always nil at runtime, so its type is nilType.
func (r *resolver) projection(t string, cols []projCol) string {
	fields := make([]gobspect.FieldDecl, len(cols))
	var b strings.Builder
	b.WriteString("struct {")
	for i, c := range cols {
		typ := t
		for _, name := range c.path {
			next, err := r.step(typ, fieldSeg{name: name})
			if err != nil {
				typ = nilType
				break
			}
			typ = next
		}
		fields[i] = gobspect.FieldDecl{Name: c.name(), Type: typ}
		if i > 0 {
			b.WriteByte(';')
		}
		fmt.Fprintf(&b, " %s %s", c.name(), typ)
	}
	b.WriteString(" }")
	expr := b.String()
	r.projections[expr] = fields
	return expr
}

// keepIfMatch returns t if a value of type t could satisfy pred (always, for
// a nil pred).
func (r *resolver) keepIfMatch(t string, pred predicate) (string, error) {
	if pred != nil && !r.couldMatch(t, pred) {
		var b strings.Builder
		pred.appendTo(&b)
		return "", fmt.Errorf("schema lookup: no value of type %q can match filter %s", t, b.String())
	}
	return t, nil
}

// couldMatch reports whether a value of type t could satisfy pred. A filter
// naming a field can match struct types declaring that field, string-keyed
// maps (any runtime key could equal the name) and interfaces; "[F!!]" can
// match anything, since every node lacking the field passes.
func (r *resolver) couldMatch(t string, pred predicate) bool {
	var field string
	switch p := pred.(type) {
	case andPred:
		for _, q := range p {
			if !r.couldMatch(t, q) {
				return false
			}
		}
		return true
	case orPred:
		return slices.ContainsFunc(p, func(q predicate) bool { return r.couldMatch(t, q) })
	case existsPred:
		if p.negate {
			return true
		}
		field = p.field
	case globPred:
		field = p.field
	case containsPred:
		field = p.field
	case cmpPred:
		field = p.field
	}
	s := r.shapeOf(t)
	switch s.kind {
	case shapeStruct:
		return slices.ContainsFunc(s.fields, func(f gobspect.FieldDecl) bool { return f.Name == field })
	case shapeMap:
		return s.stringKeys()
	case shapeIface:
		return true
	}
	return false
}

// descend applies a recursive-descent segment to the candidate set. The
// runtime visits every node in each candidate's subtree, so the search
// widens to every type reachable from the candidates.
func (r *resolver) descend(cands []string, seg descentSeg) ([]string, error) {
	var out []string
	for _, t := range r.reachable(cands) {
		if seg.pred != nil {
			if r.couldMatch(t, seg.pred) {
				out = append(out, t)
			}
			continue
		}
		s := r.shapeOf(t)
		switch s.kind {
		case shapeStruct:
			for _, f := range s.fields {
				if f.Name == seg.name {
					out = append(out, r.canonical(f.Type))
				}
			}
		case shapeMap:
			if s.stringKeys() {
				out = append(out, s.elem) // any runtime key could be seg.name
			}
		case shapeIface:
			out = append(out, ifaceType)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("schema lookup: no type reachable by recursive descent %q can match", segmentString(seg))
	}
	return sortedSet(out), nil
}

// reachable returns every type a descent from cands can visit, cands
// included: struct field types, slice and array elements, and map values
// (descent never visits map keys).
func (r *resolver) reachable(cands []string) []string {
	seen := make(map[string]bool)
	var out []string
	stack := slices.Clone(cands)
	for len(stack) > 0 {
		t := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
		s := r.shapeOf(t)
		switch s.kind {
		case shapeStruct:
			for _, f := range s.fields {
				stack = append(stack, r.canonical(f.Type))
			}
		case shapeList, shapeMap:
			stack = append(stack, s.elem)
		}
	}
	return out
}

// sortedSet sorts and deduplicates in place.
func sortedSet(in []string) []string {
	slices.Sort(in)
	return slices.Compact(in)
}
