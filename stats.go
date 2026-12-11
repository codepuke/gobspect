package gobspect

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
)

// Stats is a population-level summary of a gob stream: message counts, byte
// consumption, type distribution, struct-field presence rates, and opaque
// decoder coverage. Obtain one with [Stream.Stats].
//
// A Stats describes the complete stream after Stream.Stats has drained it;
// partial stats from an aborted pass are not exposed.
//
// Message counts and byte totals cover every message, including the
// continuation messages a value with interface fields pulls in: the type
// definitions for its concrete types, and the message holding the rest of
// the value. Each message counts once, as a type-definition message, as a
// value message, or, belonging to a value skipped under
// [WithSkipCorruptValues], as neither. So TotalMessages equals
// TypeDefMessages plus ValueMessages unless values were skipped, and
// TotalBodyBytes equals the type-definition messages' bytes plus the sum of
// ByType's BodyBytes on the same terms.
type Stats struct {
	// TotalMessages counts every length-prefixed message in the stream.
	TotalMessages int `json:"totalMessages"`
	// TotalBodyBytes is the sum of every message body's length in bytes
	// (excluding the length prefix itself). It is a close approximation of
	// "bytes on the wire" for the stream.
	TotalBodyBytes int64 `json:"totalBodyBytes"`
	// TypeDefMessages counts messages that carry a type definition,
	// whether they arrive between values or inside one.
	TypeDefMessages int `json:"typeDefMessages"`
	// ValueMessages counts the messages holding the values that decoded
	// successfully: each value's first message and its continuation
	// messages other than type definitions.
	ValueMessages int `json:"valueMessages"`

	// ByType summarises top-level values grouped by their wire type ID.
	// Entries are sorted by ValueCount descending, then by Name and TypeID
	// ascending.
	ByType []TypeStats `json:"byType"`

	// DecodedOpaques is the number of opaque values (anywhere in the tree)
	// whose registered decoder returned a non-nil Decoded value.
	DecodedOpaques int `json:"decodedOpaques"`
	// UndecodedOpaques is the number of opaque values (anywhere in the tree)
	// for which no decoder matched — their Decoded field is nil.
	UndecodedOpaques int `json:"undecodedOpaques"`

	// Skipped is the count of corrupt values silently skipped because
	// [WithSkipCorruptValues] was enabled. Zero in strict mode.
	Skipped int `json:"skipped"`
}

// TypeStats describes how a single top-level type contributed to the stream.
type TypeStats struct {
	// TypeID is the wire type ID of the top-level values: a type the stream
	// defines, or a builtin one such as int (2) or string (6).
	TypeID int `json:"typeId"`
	// Name is the type's name; for a builtin type, its gob name, such as
	// "int" or "[]byte".
	Name string `json:"name"`
	// Kind is the type's kind; TypeBuiltin for a builtin type.
	Kind       TypeKind `json:"kind"`
	ValueCount int      `json:"valueCount"`
	// BodyBytes is the total body-byte count of the value messages of this
	// type, continuation messages other than type definitions included
	// (excluding length prefixes). Useful for spotting which types dominate
	// the stream.
	BodyBytes int64 `json:"bodyBytes"`
	// FieldPresence counts the number of values of this type in which each
	// struct field was present (gob omits zero-valued fields). Keyed by
	// field name; non-struct types leave it nil.
	FieldPresence map[string]int `json:"fieldPresence,omitempty"`
}

// Stats drains the stream, accumulating per-type and per-field statistics.
// On error it returns (nil, err): a Stats always describes a completely
// drained stream, never an aborted pass. Value-level decode failures count
// toward Skipped when [WithSkipCorruptValues] is enabled and otherwise abort
// the pass.
//
// Stats reads the stream from its start, so it needs an unused Stream; on
// any other it returns [ErrStreamConsumed]. Each value is discarded once it
// has been counted, so memory does not grow with the number of values.
func (s *Stream) Stats() (*Stats, error) {
	if err := s.begin(modeDecode, true); err != nil {
		return nil, err
	}

	out := &Stats{}
	byID := make(map[int]*TypeStats)
	// The value messages read since the last record: the messages of the
	// value next returns, if it decodes.
	var valueMsgs int
	var valueBytes int64
	s.d.onMessage = func(m MessageInfo) {
		out.TotalMessages++
		out.TotalBodyBytes += int64(m.BodyLen)
		if m.IsTypeDef() {
			out.TypeDefMessages++
			return
		}
		valueMsgs++
		valueBytes += int64(m.BodyLen)
	}
	defer func() { s.d.onMessage = nil }()

	for rec, err := range s.records() {
		if err != nil {
			return nil, err
		}
		if rec.kind == recordValue {
			ts, ok := byID[rec.info.TypeID]
			if !ok {
				ts = s.newTypeStats(rec.info.TypeID)
				byID[rec.info.TypeID] = ts
			}
			out.ValueMessages += valueMsgs
			ts.ValueCount++
			ts.BodyBytes += valueBytes
			accumulateFieldPresence(ts, rec.value)
			accumulateOpaques(out, rec.value)
		}
		valueMsgs, valueBytes = 0, 0
	}

	out.ByType = make([]TypeStats, 0, len(byID))
	for _, ts := range byID {
		out.ByType = append(out.ByType, *ts)
	}
	slices.SortFunc(out.ByType, func(a, b TypeStats) int {
		return cmp.Or(
			cmp.Compare(b.ValueCount, a.ValueCount),
			cmp.Compare(a.Name, b.Name),
			cmp.Compare(a.TypeID, b.TypeID),
		)
	})
	out.Skipped = s.d.skipCount
	return out, nil
}

// newTypeStats returns the TypeStats for top-level values of wire type id,
// named after the stream's definition or the builtin type.
func (s *Stream) newTypeStats(id int) *TypeStats {
	ts := &TypeStats{TypeID: id}
	if ti, ok := s.TypeByID(id); ok {
		ts.Name, ts.Kind = ti.Name, ti.Kind
	} else if name, ok := builtinTypeName(id); ok {
		ts.Name, ts.Kind = name, TypeBuiltin
	}
	return ts
}

// accumulateFieldPresence credits each present field of a top-level struct
// value to the corresponding TypeStats counter.
func accumulateFieldPresence(ts *TypeStats, v Value) {
	sv, ok := v.(StructValue)
	if !ok {
		return
	}
	if ts.FieldPresence == nil {
		ts.FieldPresence = map[string]int{}
	}
	// Count each field name at most once per value: a hostile type definition
	// can list the same name repeatedly, which would push presence above 100%.
	seen := make(map[string]bool, len(sv.Fields))
	for _, f := range sv.Fields {
		if seen[f.Name] {
			continue
		}
		seen[f.Name] = true
		ts.FieldPresence[f.Name]++
	}
}

// accumulateOpaques walks v recursively and updates DecodedOpaques /
// UndecodedOpaques counters.
func accumulateOpaques(out *Stats, v Value) {
	switch n := v.(type) {
	case OpaqueValue:
		if n.Decoded != nil {
			out.DecodedOpaques++
		} else {
			out.UndecodedOpaques++
		}
	case InterfaceValue:
		accumulateOpaques(out, n.Value)
	case StructValue:
		for _, f := range n.Fields {
			accumulateOpaques(out, f.Value)
		}
	case MapValue:
		for _, e := range n.Entries {
			accumulateOpaques(out, e.Key)
			accumulateOpaques(out, e.Value)
		}
	case SliceValue:
		for _, el := range n.Elems {
			accumulateOpaques(out, el)
		}
	case ArrayValue:
		for _, el := range n.Elems {
			accumulateOpaques(out, el)
		}
	}
}

// Format writes a human-readable summary of s to w. The output is a small
// number of lines — total message and byte counts, then a per-type table,
// then opaque coverage.
func (s *Stats) Format(w io.Writer) error {
	var b strings.Builder
	fmt.Fprintf(&b, "messages: %d (values: %d, type defs: %d)\n",
		s.TotalMessages, s.ValueMessages, s.TypeDefMessages)
	fmt.Fprintf(&b, "body bytes: %d\n", s.TotalBodyBytes)
	if s.Skipped > 0 {
		fmt.Fprintf(&b, "skipped corrupt values: %d\n", s.Skipped)
	}
	fmt.Fprintf(&b, "opaque values: %d decoded, %d undecoded\n", s.DecodedOpaques, s.UndecodedOpaques)

	if len(s.ByType) > 0 {
		fmt.Fprintln(&b)
		fmt.Fprintln(&b, "by type:")
		for _, ts := range s.ByType {
			name := ts.Name
			if name == "" {
				name = fmt.Sprintf("type%d", ts.TypeID)
			}
			fmt.Fprintf(&b, "  %-24s  %6d values  %10d bytes  (%s)\n",
				name, ts.ValueCount, ts.BodyBytes, ts.Kind)
			if len(ts.FieldPresence) > 0 {
				names := make([]string, 0, len(ts.FieldPresence))
				for name := range ts.FieldPresence {
					names = append(names, name)
				}
				slices.Sort(names)
				for _, n := range names {
					count := ts.FieldPresence[n]
					pct := 0.0
					if ts.ValueCount > 0 {
						pct = 100.0 * float64(count) / float64(ts.ValueCount)
					}
					fmt.Fprintf(&b, "    %-22s  %6d (%5.1f%%)\n", n, count, pct)
				}
			}
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// JSON returns the stats as a JSON document. Convenient for downstream tools
// that want to aggregate stats across many files.
func (s *Stats) JSON() ([]byte, error) { return json.Marshal(s) }

// JSONIndent is like [Stats.JSON] but with indentation.
func (s *Stats) JSONIndent(prefix, indent string) ([]byte, error) {
	return json.MarshalIndent(s, prefix, indent)
}
