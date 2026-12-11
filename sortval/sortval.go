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
// Keys are split as [query.SplitPaths] splits them, at the commas outside
// filters, so "Tags[Name=a,b]" is one key. Only ":asc" and ":desc" are
// directions; any other colon is part of the path, where it is an ordinary
// name character: "Labels.app:tier" selects the map key "app:tier", and
// "Name:dsc" the field "Name:dsc". A key whose last name itself ends in
// ":asc" or ":desc" needs an explicit direction after it, as in
// "Labels.x:desc:asc". A map key containing a comma cannot be a sort key.
//
// Returns an error if expr is empty, a key is empty, a direction has no
// path before it, or a path does not parse.
func ParseSortSpec(expr string, opts ParseOptions) (SortSpec, error) {
	if strings.TrimSpace(expr) == "" {
		return SortSpec{}, errors.New("sort keys must not be empty")
	}
	parts := query.SplitPaths(expr)
	keys := make([]SortKey, 0, len(parts))
	for _, p := range parts {
		raw := strings.TrimSpace(p)
		if raw == "" {
			return SortSpec{}, errors.New("sort keys must not contain empty keys")
		}
		text, desc := raw, opts.Desc
		if before, d, ok := cutDirection(raw); ok {
			if before == "" {
				return SortSpec{}, fmt.Errorf("sort key %q: path before direction is empty", raw)
			}
			text, desc = before, d
		}
		path, err := query.Parse(query.NormalizeQuery(text))
		if err != nil {
			return SortSpec{}, fmt.Errorf("sort key %q: %w", raw, err)
		}
		keys = append(keys, SortKey{Path: path, Desc: desc})
	}
	return SortSpec{Keys: keys, Comparer: opts.Comparer, DropMissing: opts.DropMissing}, nil
}

// cutDirection cuts a ":asc" or ":desc" suffix (in any letter case, with
// optional whitespace around it) off key. ok is false when key has neither;
// any other colon belongs to the path.
func cutDirection(key string) (path string, desc, ok bool) {
	colon := strings.LastIndexByte(key, ':')
	if colon < 0 {
		return key, false, false
	}
	switch suffix := strings.TrimSpace(key[colon+1:]); {
	case strings.EqualFold(suffix, "asc"):
		return strings.TrimSpace(key[:colon]), false, true
	case strings.EqualFold(suffix, "desc"):
		return strings.TrimSpace(key[:colon]), true, true
	}
	return key, false, false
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
