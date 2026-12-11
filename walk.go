package gobspect

import (
	"iter"
	"strconv"
	"strings"
)

// StepKind identifies the kind of edge a [Step] follows from a value to one
// of its children.
type StepKind uint8

// The kinds of edge in a Value tree. The zero StepKind is none of them.
const (
	// StepField leads from a StructValue to the value of one of its fields.
	StepField StepKind = iota + 1
	// StepIndex leads from a SliceValue or ArrayValue to one of its
	// elements.
	StepIndex
	// StepMapKey leads from a MapValue to the key of one of its entries.
	StepMapKey
	// StepMapValue leads from a MapValue to the value of one of its
	// entries.
	StepMapValue
	// StepInterface leads from an InterfaceValue to its concrete value.
	StepInterface
)

// stepKindNames holds the String form of each StepKind, indexed by kind.
var stepKindNames = [...]string{
	StepField:     "field",
	StepIndex:     "index",
	StepMapKey:    "map-key",
	StepMapValue:  "map-value",
	StepInterface: "interface",
}

// String returns the kind's lowercase name, such as "field" or "map-key", or
// "StepKind(n)" for a value outside the defined kinds.
func (k StepKind) String() string {
	if k == 0 {
		return "StepKind(0)"
	}
	return enumString(stepKindNames[:], k, "StepKind")
}

// Step is one edge of a Value tree: how a child is reached from its parent.
// [Children] yields one Step with each child, and a [Path] is the sequence
// of Steps from a root to a node.
type Step struct {
	// Kind is the kind of edge.
	Kind StepKind
	// Name is the field name for StepField, and the interface's concrete
	// type name (InterfaceValue.TypeName) for StepInterface. It is empty for
	// the other kinds.
	Name string
	// Index is the child's position in its parent: the index into
	// StructValue.Fields for StepField, into Elems for StepIndex, and into
	// MapValue.Entries for StepMapKey and StepMapValue. It is 0 for
	// StepInterface. Index identifies a child even when a crafted stream
	// repeats a field name or a map key.
	Index int
	// Key is the entry's key for StepMapKey and StepMapValue, and nil for
	// the other kinds.
	Key Value
}

// String renders the step in the syntax of [DecodeError.Path]: ".Name" for
// a field, "[3]" for an element, `["key"]` for the value under a string,
// integer or bool map key, "{value 3}" for the value of the fourth entry
// under any other key, "{key 3}" for that entry's key, and ".(T)" for an
// interface's concrete value. Names that are not printable are quoted.
func (s Step) String() string {
	var b strings.Builder
	s.write(&b)
	return b.String()
}

func (s Step) write(b *strings.Builder) {
	switch s.Kind {
	case StepField:
		b.WriteByte('.')
		b.WriteString(pathName(s.Name))
	case StepIndex:
		b.WriteByte('[')
		b.WriteString(strconv.Itoa(s.Index))
		b.WriteByte(']')
	case StepMapKey:
		b.WriteString("{key ")
		b.WriteString(strconv.Itoa(s.Index))
		b.WriteByte('}')
	case StepMapValue:
		if label := mapKeyLabel(Unwrap(s.Key)); label != "" {
			b.WriteByte('[')
			b.WriteString(label)
			b.WriteByte(']')
			return
		}
		b.WriteString("{value ")
		b.WriteString(strconv.Itoa(s.Index))
		b.WriteByte('}')
	case StepInterface:
		b.WriteString(".(")
		b.WriteString(pathName(s.Name))
		b.WriteByte(')')
	default:
		b.WriteString("{" + s.Kind.String() + "}")
	}
}

// Path is the sequence of [Step]s that leads from the root of a Value tree
// to one of its nodes, outermost first. The root's own Path is empty.
//
// A Path names exactly one node, by position, and records every edge on the
// way, including the StepInterface edge into each interface value. It is a
// record of where a node was found, as yielded by [Walk]. That makes it
// different from query.Path in the query subpackage, which is a parsed
// query expression: a pattern with wildcards, filters and recursive descent
// that can match many nodes, that steps into map values by key rather than
// position, and that looks through interfaces without naming them.
type Path []Step

// String renders the path in the syntax of [DecodeError.Path], such as
// `.Orders[2].Tags["region"]`; see [Step.String]. The empty Path renders as
// "".
func (p Path) String() string {
	var b strings.Builder
	for _, s := range p {
		s.write(&b)
	}
	return b.String()
}

// childFrame iterates over the children of one node. Walk keeps a stack of
// them, so it is kept small: the node itself, the kind of edge to its
// children, and the position of the next child.
type childFrame struct {
	node Value
	kind StepKind // the kind of edge to each child; StepMapKey for a map
	next int      // for a map, 2*i for entry i's key and 2*i+1 for its value
}

// edgeKind returns the kind of edge from v to its children, or 0 when v
// cannot have children.
func edgeKind(v Value) StepKind {
	switch v.(type) {
	case StructValue:
		return StepField
	case MapValue:
		return StepMapKey
	case SliceValue, ArrayValue:
		return StepIndex
	case InterfaceValue:
		return StepInterface
	}
	return 0
}

// advance returns the next child and sets *st to the step that reaches
// it, or returns nil when there are no more children. A map's children are
// each entry's key followed by its value. A Go nil child is returned as
// NilValue, so nil always means the end.
func (f *childFrame) advance(st *Step) Value {
	var c Value
	i := f.next
	switch f.kind {
	case StepField:
		fields := f.node.(StructValue).Fields
		if i >= len(fields) {
			return nil
		}
		*st = Step{Kind: StepField, Name: fields[i].Name, Index: i}
		c = fields[i].Value
	case StepMapKey:
		entries := f.node.(MapValue).Entries
		if i >= 2*len(entries) {
			return nil
		}
		e := &entries[i/2]
		if i%2 == 0 {
			*st = Step{Kind: StepMapKey, Index: i / 2, Key: e.Key}
			c = e.Key
		} else {
			*st = Step{Kind: StepMapValue, Index: i / 2, Key: e.Key}
			c = e.Value
		}
	case StepIndex:
		var elems []Value
		if sv, ok := f.node.(SliceValue); ok {
			elems = sv.Elems
		} else {
			elems = f.node.(ArrayValue).Elems
		}
		if i >= len(elems) {
			return nil
		}
		*st = Step{Kind: StepIndex, Index: i}
		c = elems[i]
	case StepInterface:
		if i > 0 {
			return nil
		}
		iv := f.node.(InterfaceValue)
		*st = Step{Kind: StepInterface, Name: iv.TypeName}
		c = iv.Value
	default:
		return nil
	}
	f.next++
	if c == nil {
		c = NilValue{}
	}
	return c
}

// Children returns an iterator over the direct children of v, each with the
// [Step] that reaches it:
//
//   - a StructValue's field values, in order (StepField);
//   - a SliceValue's or ArrayValue's elements, in order (StepIndex);
//   - for each entry of a MapValue, in wire order, its key (StepMapKey) and
//     then its value (StepMapValue);
//   - an InterfaceValue's concrete value (StepInterface), which is NilValue
//     for a nil interface.
//
// Scalar and opaque values, and a Go nil v, have no children. A Go nil
// child, which only a hand-built tree can hold, is yielded as NilValue, as
// [Unwrap] treats it, so a yielded Value is never nil.
func Children(v Value) iter.Seq2[Step, Value] {
	return func(yield func(Step, Value) bool) {
		f := childFrame{node: v, kind: edgeKind(v)}
		var st Step
		for {
			c := f.advance(&st)
			if c == nil || !yield(st, c) {
				return
			}
		}
	}
}

// Walk returns an iterator over every node of the tree rooted at v, in
// depth-first pre-order (each node before its children, children in the
// order [Children] yields them, so map keys are visited too), with the
// [Path] from v to the node. The root comes first, with an empty Path. A Go
// nil v, like a Go nil child, is visited as NilValue.
//
// Walk keeps its own stack rather than recursing, so it handles trees of any
// depth, and breaking out of the loop early is safe. The yielded Path shares
// its backing array with Walk and changes as the walk goes on: it is valid
// only until the next iteration. Clone it with slices.Clone to keep it.
func Walk(v Value) iter.Seq2[Path, Value] {
	return func(yield func(Path, Value) bool) {
		if v == nil {
			v = NilValue{}
		}
		if !yield(nil, v) {
			return
		}
		k := edgeKind(v)
		if k == 0 {
			return
		}
		// Room for typical depths up front: the stack stays off the heap
		// and the path needs one allocation. Only nodes with children are
		// pushed; below the root's frame, each frame has its step on the
		// path.
		path := make(Path, 0, 8)
		stack := make([]childFrame, 1, 32)
		stack[0] = childFrame{node: v, kind: k}
		for len(stack) > 0 {
			path = append(path, Step{})
			c := stack[len(stack)-1].advance(&path[len(path)-1])
			if c == nil {
				// The node is done: drop the unused slot, its frame and
				// the step that reached it.
				stack = stack[:len(stack)-1]
				path = path[:max(len(path)-2, 0)]
				continue
			}
			// A full slice expression, so a caller's append cannot write
			// into the steps Walk is about to reuse.
			if !yield(path[:len(path):len(path)], c) {
				return
			}
			if k := edgeKind(c); k != 0 {
				stack = append(stack, childFrame{node: c, kind: k})
			} else {
				path = path[:len(path)-1]
			}
		}
	}
}
