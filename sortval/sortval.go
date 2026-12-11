// Package sortval sorts sequences of gobspect.Value nodes by keys that query
// paths select from each value.
package sortval

import (
	"errors"
	"fmt"
	"iter"
	"slices"
	"strings"

	"github.com/codepuke/gobspect"
	"github.com/codepuke/gobspect/query"
)

// SortKey selects one sort key from each value, with its own direction.
// Path is resolved against each value as [query.GetPath] resolves it: the
// empty Path selects the value itself, "Name" a field, "Address.Zip" a
// nested field. A path that matches several values sorts by the first.
type SortKey struct {
	Path query.Path
	Desc bool
}

// SortSpec describes how to sort a sequence of [gobspect.Value] nodes. Keys
// apply in priority order, each in its own direction, and Comparer orders
// the values they select; the zero Comparer orders as
// [gobspect.CompareValues] does, with every number by magnitude whatever
// its kind and whatever interface it sits in. DropMissing applies to the
// spec as a whole.
type SortSpec struct {
	Keys        []SortKey
	Comparer    gobspect.Comparer
	DropMissing bool // exclude rows missing ALL sort keys when true
}

// ParseOptions configures [ParseSortSpec].
type ParseOptions struct {
	// Desc is the direction of keys written without an :asc or :desc
	// suffix.
	Desc bool
	// Comparer and DropMissing are copied into the SortSpec.
	Comparer    gobspect.Comparer
	DropMissing bool
}

// ParseSortSpec parses a comma-separated list of sort keys, the syntax of
// gq's -sort flag. Each key is a [query] path expression, with an optional
// leading '.' ("." alone selects the whole value), and may end in a
// direction suffix of ":asc" or ":desc" (case-insensitive). Keys without a
// suffix take opts.Desc.
//
// Examples:
//
//	ParseSortSpec("Name", ParseOptions{})               → Name ascending
//	ParseSortSpec("Name,Score:desc", ParseOptions{})    → Name asc, Score desc
//	ParseSortSpec("Name,Score", ParseOptions{Desc: true}) → both descending
//	ParseSortSpec("Address.Zip", ParseOptions{})        → a nested field
//	ParseSortSpec(".", ParseOptions{})                  → the values themselves
//
// Commas and colons inside a filter ("Tags[Name=a,b]", "[At=12:30]") or a
// quoted pattern do not split keys or start a suffix. Returns an error if
// expr is empty, a key is empty, a suffix is not a direction, or a path
// does not parse.
func ParseSortSpec(expr string, opts ParseOptions) (SortSpec, error) {
	if strings.TrimSpace(expr) == "" {
		return SortSpec{}, errors.New("sort keys must not be empty")
	}
	parts := splitKeys(expr)
	keys := make([]SortKey, 0, len(parts))
	for _, p := range parts {
		raw := strings.TrimSpace(p)
		if raw == "" {
			return SortSpec{}, errors.New("sort keys must not contain empty keys")
		}
		text, desc := raw, opts.Desc
		if colon := strings.LastIndexByte(raw, ':'); colon >= 0 && isDirection(raw[colon+1:]) {
			switch suffix := strings.ToLower(strings.TrimSpace(raw[colon+1:])); suffix {
			case "asc":
				desc = false
			case "desc":
				desc = true
			default:
				return SortSpec{}, fmt.Errorf("sort key %q: unknown direction %q (want asc or desc)", raw, raw[colon+1:])
			}
			text = strings.TrimSpace(raw[:colon])
			if text == "" {
				return SortSpec{}, fmt.Errorf("sort key %q: path before direction is empty", raw)
			}
		}
		path, err := query.Parse(query.NormalizeQuery(text))
		if err != nil {
			return SortSpec{}, fmt.Errorf("sort key %q: %w", raw, err)
		}
		keys = append(keys, SortKey{Path: path, Desc: desc})
	}
	return SortSpec{Keys: keys, Comparer: opts.Comparer, DropMissing: opts.DropMissing}, nil
}

// splitKeys splits expr at the commas outside brackets and quotes.
func splitKeys(expr string) []string {
	var parts []string
	depth, quoted, start := 0, false, 0
	for i := 0; i < len(expr); i++ {
		switch c := expr[i]; {
		case quoted && c == '\\':
			i++ // skip the escaped byte
		case c == '"':
			quoted = !quoted
		case quoted:
		case c == '[':
			depth++
		case c == ']':
			depth = max(depth-1, 0)
		case c == ',' && depth == 0:
			parts = append(parts, expr[start:i])
			start = i + 1
		}
	}
	return append(parts, expr[start:])
}

// isDirection reports whether the text after a key's last colon is meant
// as a direction: empty or letters only. Anything else, such as "30]" in
// "[At=12:30]", belongs to the path.
func isDirection(s string) bool {
	for _, c := range strings.TrimSpace(s) {
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z') {
			return false
		}
	}
	return true
}

// keys appends the spec's keys resolved against v to dst, a missing key as
// NilValue{}. present reports whether at least one key was found.
func (s SortSpec) keys(v gobspect.Value, dst []gobspect.Value) (keys []gobspect.Value, present bool) {
	for _, k := range s.Keys {
		kv, ok := query.GetPath(v, k.Path)
		if !ok {
			kv = gobspect.NilValue{}
		}
		present = present || ok
		dst = append(dst, kv)
	}
	return dst, present
}

// compareKeys orders two rows' resolved keys.
func (s SortSpec) compareKeys(a, b []gobspect.Value) int {
	for i, key := range s.Keys {
		if r := s.Comparer.Compare(a[i], b[i]); r != 0 {
			if key.Desc {
				return -r
			}
			return r
		}
	}
	return 0
}

// Compare compares two [gobspect.Value] nodes by the spec's keys, returning
// -1, 0, or +1. Each key's direction is applied independently. Missing keys
// compare as NilValue{}, whatever DropMissing says. Compare resolves the
// keys on every call; SortMatches resolves them once per value.
func (s SortSpec) Compare(a, b gobspect.Value) int {
	ka, _ := s.keys(a, nil)
	kb, _ := s.keys(b, nil)
	return s.compareKeys(ka, kb)
}

// SortMatches drains matches into a slice, drops the values missing every
// sort key when spec.DropMissing is set, and sorts the rest stably by the
// spec. Each value's keys are resolved once.
func SortMatches(matches iter.Seq[gobspect.Value], spec SortSpec) []gobspect.Value {
	type row struct {
		v    gobspect.Value
		keys []gobspect.Value
	}
	var rows []row
	var flat []gobspect.Value // every row's keys, back to back
	for v := range matches {
		start := len(flat)
		var present bool
		flat, present = spec.keys(v, flat)
		if spec.DropMissing && !present {
			flat = flat[:start]
			continue
		}
		rows = append(rows, row{v: v})
	}
	n := len(spec.Keys)
	for i := range rows {
		rows[i].keys = flat[i*n : (i+1)*n : (i+1)*n]
	}
	slices.SortStableFunc(rows, func(a, b row) int { return spec.compareKeys(a.keys, b.keys) })

	out := make([]gobspect.Value, len(rows))
	for i, r := range rows {
		out[i] = r.v
	}
	return out
}

// SeqOf converts a []gobspect.Value slice into an iter.Seq[gobspect.Value].
func SeqOf(vals []gobspect.Value) iter.Seq[gobspect.Value] {
	return slices.Values(vals)
}
