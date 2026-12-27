package gobspect

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/codepuke/gobspect/internal/escape"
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
	// GuessedOpaques is how many of the DecodedOpaques were decoded by a
	// built-in chosen by the blob's content alone ([OpaqueValue.Guessed]).
	GuessedOpaques int `json:"guessedOpaques"`
	// UndecodedOpaques is the number of opaque values (anywhere in the tree)
	// for which no decoder matched — their Decoded field is nil.
	UndecodedOpaques int `json:"undecodedOpaques"`

	// Skipped is the count of corrupt values silently skipped because
	// [WithSkipCorruptValues] was enabled. Zero in strict mode.
	Skipped int `json:"skipped"`
}

// TypeStats describes how a single top-level type contributed to the stream.
//
// In JSON, a Name that is not valid UTF-8 is written as base64, followed by a
// "nameEncoding" key with the value "base64", as [ToJSON] writes names. A
// field name that is not valid UTF-8 cannot carry a marker, being an object
// key, so it is counted under its standard base64 encoding in a separate
// object, "fieldPresenceBase64", which appears only when there is such a
// name; "fieldPresence" holds the others. TypeStats unmarshals the same form.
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
	// field name. For a top-level interface value it counts the fields of
	// the struct inside, through every interface layer, whatever that
	// struct's type. Types whose values hold no struct leave it nil.
	FieldPresence map[string]int `json:"fieldPresence,omitempty"`
}

// typeStatsJSON is the JSON form of a TypeStats.
type typeStatsJSON struct {
	TypeID              int            `json:"typeId"`
	Name                string         `json:"name"`
	NameEncoding        string         `json:"nameEncoding,omitempty"`
	Kind                TypeKind       `json:"kind"`
	ValueCount          int            `json:"valueCount"`
	BodyBytes           int64          `json:"bodyBytes"`
	FieldPresence       map[string]int `json:"fieldPresence,omitempty"`
	FieldPresenceBase64 map[string]int `json:"fieldPresenceBase64,omitempty"`
}

// MarshalJSON implements [json.Marshaler]; see [TypeStats].
func (ts TypeStats) MarshalJSON() ([]byte, error) {
	j := typeStatsJSON{
		TypeID:        ts.TypeID,
		Kind:          ts.Kind,
		ValueCount:    ts.ValueCount,
		BodyBytes:     ts.BodyBytes,
		FieldPresence: ts.FieldPresence,
	}
	j.Name, j.NameEncoding = textForJSON(ts.Name)
	for name := range ts.FieldPresence {
		if !utf8.ValidString(name) {
			j.FieldPresence, j.FieldPresenceBase64 = splitFieldPresence(ts.FieldPresence)
			break
		}
	}
	return json.Marshal(j)
}

// splitFieldPresence splits presence counts into those of field names that
// are valid UTF-8, and those of the others, keyed by their base64.
func splitFieldPresence(fp map[string]int) (valid, encoded map[string]int) {
	valid, encoded = make(map[string]int), make(map[string]int)
	for name, n := range fp {
		if utf8.ValidString(name) {
			valid[name] = n
		} else {
			encoded[base64.StdEncoding.EncodeToString([]byte(name))] = n
		}
	}
	return valid, encoded
}

// UnmarshalJSON implements [json.Unmarshaler]; see [TypeStats].
func (ts *TypeStats) UnmarshalJSON(data []byte) error {
	var j typeStatsJSON
	if err := json.Unmarshal(data, &j); err != nil {
		return err
	}
	name, err := textFromJSON(j.Name, j.NameEncoding)
	if err != nil {
		return fmt.Errorf("unmarshaling type name: %w", err)
	}
	*ts = TypeStats{
		TypeID:        j.TypeID,
		Name:          name,
		Kind:          j.Kind,
		ValueCount:    j.ValueCount,
		BodyBytes:     j.BodyBytes,
		FieldPresence: j.FieldPresence,
	}
	for key, n := range j.FieldPresenceBase64 {
		name, err := textFromJSON(key, "base64")
		if err != nil {
			return fmt.Errorf("unmarshaling field presence: %w", err)
		}
		if ts.FieldPresence == nil {
			ts.FieldPresence = make(map[string]int)
		}
		ts.FieldPresence[name] = n
	}
	return nil
}

// Stats drains the stream, accumulating per-type and per-field statistics.
// On error it returns (nil, err): a Stats always describes a completely
// drained stream, never an aborted pass. Value-level decode failures count
// toward Skipped when [WithSkipCorruptValues] is enabled and otherwise abort
// the pass.
//
// Stats reads the stream from its start, so it needs an unused Stream; on
// any other it returns [ErrStreamConsumed]. Like [Stream.Schema], it decodes
// and checks every value without keeping it, apart from the field names of
// the struct at the top of each value, so memory grows neither with the
// number of values nor with their size, beyond the message being read. The
// opaque decoders still run, for the opaque counts.
func (s *Stream) Stats() (*Stats, error) { return s.stats(true) }

// stats is Stats; discard says whether to decode values without keeping
// them, which a test turns off to check the results are the same.
func (s *Stream) stats(discard bool) (*Stats, error) {
	if err := s.begin(modeDecode, true); err != nil {
		return nil, err
	}
	s.d.discard = discard

	out := &Stats{}
	byID := make(map[int]*TypeStats)
	var fp fieldPresence
	// The value messages read since the last record: the messages of the
	// value next returns, if it decodes.
	var valueMsgs int
	var valueBytes int64
	// The opaque values decoded since the last record, counted as the
	// decoder produces them, so no value is walked a second time.
	var opaques struct{ decoded, guessed, undecoded int }
	s.d.onOpaque = func(ov *OpaqueValue) {
		switch {
		case ov.Decoded == nil:
			opaques.undecoded++
		case ov.Guessed:
			opaques.guessed++
			fallthrough
		default:
			opaques.decoded++
		}
	}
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
	defer func() { s.d.onMessage, s.d.onOpaque, s.d.discard = nil, nil, false }()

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
			s.countFields(&fp, ts, rec.value)
			out.DecodedOpaques += opaques.decoded
			out.GuessedOpaques += opaques.guessed
			out.UndecodedOpaques += opaques.undecoded
		}
		valueMsgs, valueBytes = 0, 0
		opaques.decoded, opaques.guessed, opaques.undecoded = 0, 0, 0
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

// fieldPresence is the scratch state for counting field presence, reused
// across the values of one Stats pass so that counting allocates nothing
// per value.
type fieldPresence struct {
	// repeats caches, per struct type ID, whether the type's definition
	// lists some field name more than once.
	repeats map[int]bool
	// seen and gen dedupe the field names of one value of such a type: a
	// name was already counted for the current value when seen[name] ==
	// gen.
	seen map[string]uint64
	gen  uint64
}

// countFields credits each field present in the struct inside the
// top-level value v, through any interface layers, to ts.FieldPresence.
func (s *Stream) countFields(fp *fieldPresence, ts *TypeStats, v Value) {
	sv, ok := Unwrap(v).(StructValue)
	if !ok {
		return
	}
	if ts.FieldPresence == nil {
		ts.FieldPresence = map[string]int{}
	}
	if !s.repeatsFieldNames(fp, sv.GobTypeID) {
		for _, f := range sv.Fields {
			ts.FieldPresence[f.Name]++
		}
		return
	}
	// A hostile type definition can list the same name repeatedly, which
	// would push presence above 100%: count each name once per value.
	if fp.seen == nil {
		fp.seen = make(map[string]uint64)
	}
	fp.gen++
	for _, f := range sv.Fields {
		if fp.seen[f.Name] == fp.gen {
			continue
		}
		fp.seen[f.Name] = fp.gen
		ts.FieldPresence[f.Name]++
	}
}

// repeatsFieldNames reports whether the struct type id may list a field
// name more than once: its definition does, or the stream has no definition
// for it. A value's fields follow its type's definition, so only such a type
// can repeat a name within one value.
func (s *Stream) repeatsFieldNames(fp *fieldPresence, id int) bool {
	if r, ok := fp.repeats[id]; ok {
		return r
	}
	repeats := true
	if idx, ok := s.d.byID[id]; ok {
		fields := s.d.types[idx].Fields
		names := make(map[string]struct{}, len(fields))
		for _, f := range fields {
			names[f.Name] = struct{}{}
		}
		repeats = len(names) < len(fields)
	}
	if fp.repeats == nil {
		fp.repeats = make(map[int]bool)
	}
	fp.repeats[id] = repeats
	return repeats
}

// Format writes a human-readable summary of s to w. The output is a small
// number of lines — total message and byte counts, then a per-type table,
// then opaque coverage.
func (s *Stats) Format(w io.Writer) error {
	var b strings.Builder
	fmt.Fprintf(&b, "messages: %d (value messages: %d, type defs: %d)\n",
		s.TotalMessages, s.ValueMessages, s.TypeDefMessages)
	fmt.Fprintf(&b, "body bytes: %d\n", s.TotalBodyBytes)
	if s.Skipped > 0 {
		fmt.Fprintf(&b, "skipped corrupt values: %d\n", s.Skipped)
	}
	fmt.Fprintf(&b, "opaque values: %d decoded", s.DecodedOpaques)
	if s.GuessedOpaques > 0 {
		fmt.Fprintf(&b, " (%d guessed)", s.GuessedOpaques)
	}
	fmt.Fprintf(&b, ", %d undecoded\n", s.UndecodedOpaques)

	if len(s.ByType) > 0 {
		fmt.Fprintln(&b)
		fmt.Fprintln(&b, "by type:")
		for _, ts := range s.ByType {
			name := escape.Name(ts.Name)
			if ts.Name == "" {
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
					fmt.Fprintf(&b, "    %-22s  %6d (%5.1f%%)\n", escape.Name(n), count, pct)
				}
			}
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// JSON returns the stats as a JSON document. Convenient for downstream tools
// that want to aggregate stats across many files. Names that are not valid
// UTF-8 are written as [TypeStats] describes, so distinct names stay
// distinct.
func (s *Stats) JSON() ([]byte, error) { return json.Marshal(s) }

// JSONIndent is like [Stats.JSON] but with indentation.
func (s *Stats) JSONIndent(prefix, indent string) ([]byte, error) {
	return json.MarshalIndent(s, prefix, indent)
}
