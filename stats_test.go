package gobspect_test

import (
	"bytes"
	"encoding/gob"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/codepuke/gobspect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// frameTotals sums what Messages reports about a stream.
type frameTotals struct {
	messages, typeDefs, values int
	bytes, valueBytes          int64
}

func countFrames(t *testing.T, data []byte) frameTotals {
	t.Helper()
	var ft frameTotals
	for m, err := range gobspect.New().Stream(bytes.NewReader(data)).Messages() {
		require.NoError(t, err)
		ft.messages++
		ft.bytes += int64(m.BodyLen)
		if m.IsTypeDef() {
			ft.typeDefs++
		} else {
			ft.values++
			ft.valueBytes += int64(m.BodyLen)
		}
	}
	return ft
}

// statsStreams returns streams mixing interface values that continue into
// later messages, several type definitions, and top-level scalars.
func statsStreams(t *testing.T) map[string][]byte {
	return map[string][]byte{
		"interfaces": encodeStream(t,
			CreatureHolder{Pet: Hound{Name: "Rex", Breed: "lab"}},
			CreatureHolder{Pet: Labelled{Tags: []Label{{Key: "k", Value: "v"}}, Score: 3}},
			CreatureHolder{Pet: Hound{Name: "Fido"}},
			map[string]any{"a": map[string]any{"b": []any{1, "s"}}},
		).Bytes(),
		"type defs": encodeStream(t,
			streamPoint{1, 2}, streamOrder{ID: 1, Total: 2.5},
			NamedPoint{Name: "p", Pt: Point{X: 1}}, streamPoint{3, 4},
		).Bytes(),
		"scalars": encodeStream(t, 1, 2, "a", 1.5, true, []byte("xy"), streamPoint{5, 6}, "b").Bytes(),
	}
}

// TestStats_MatchesMessages checks Stats' message and byte totals against
// the frames Messages reports. Stats used to count only the first message
// of a value whose interface fields pulled in continuation messages.
func TestStats_MatchesMessages(t *testing.T) {
	t.Parallel()
	for name, data := range statsStreams(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ft := countFrames(t, data)
			vals, err := gobspect.New().Stream(bytes.NewReader(data)).Collect()
			require.NoError(t, err)

			st, err := gobspect.New().Stream(bytes.NewReader(data)).Stats()
			require.NoError(t, err)
			assert.Equal(t, ft.messages, st.TotalMessages, "TotalMessages")
			assert.Equal(t, ft.bytes, st.TotalBodyBytes, "TotalBodyBytes")
			assert.Equal(t, ft.typeDefs, st.TypeDefMessages, "TypeDefMessages")
			assert.Equal(t, ft.values, st.ValueMessages, "ValueMessages")

			var count int
			var valueBytes int64
			for _, ts := range st.ByType {
				count += ts.ValueCount
				valueBytes += ts.BodyBytes
				assert.NotEqual(t, gobspect.TypeInvalid, ts.Kind, "type %d", ts.TypeID)
			}
			assert.Equal(t, len(vals), count, "values across ByType")
			assert.Equal(t, ft.valueBytes, valueBytes, "BodyBytes across ByType")
		})
	}
}

// TestStats_ContinuationsWithSkippedValue checks the totals when a value
// that spans several messages is skipped: every message still counts in
// TotalMessages, its type definitions in TypeDefMessages, and the rest of
// it nowhere else.
func TestStats_ContinuationsWithSkippedValue(t *testing.T) {
	t.Parallel()
	msgs := splitGobMessages(t, encodeStream(t,
		CreatureHolder{Pet: Hound{Name: "Rex"}},
		CreatureHolder{Pet: Labelled{Tags: []Label{{Key: "k"}}, Score: 2}},
	).Bytes())
	// The last message ends the second value; its final byte is the
	// holder's struct terminator. An out-of-range delta there fails the
	// value after all its continuation messages have been read.
	last := len(msgs) - 1
	msgs[last] = bytes.Clone(msgs[last])
	msgs[last][len(msgs[last])-1] = 0x7F
	data := reassembleStream(msgs)
	ft := countFrames(t, data)

	s := gobspect.New(gobspect.WithSkipCorruptValues(true)).Stream(bytes.NewReader(data))
	st, err := s.Stats()
	require.NoError(t, err)
	assert.Equal(t, 1, st.Skipped)
	assert.Equal(t, ft.messages, st.TotalMessages)
	assert.Equal(t, ft.bytes, st.TotalBodyBytes)
	assert.Equal(t, ft.typeDefs, st.TypeDefMessages)
	assert.Less(t, st.ValueMessages, ft.values, "the skipped value's messages are not value messages")
	require.Len(t, st.ByType, 1)
	assert.Equal(t, 1, st.ByType[0].ValueCount)
}

// TestStats_ScalarsByWireType checks that top-level scalars are grouped by
// their builtin wire type. They used to be lumped into one "type0 (struct)"
// entry.
func TestStats_ScalarsByWireType(t *testing.T) {
	t.Parallel()
	st, err := gobspect.New().Stream(bytes.NewReader(statsStreams(t)["scalars"])).Stats()
	require.NoError(t, err)

	type entry struct {
		id    int
		name  string
		kind  gobspect.TypeKind
		count int
	}
	require.Len(t, st.ByType, 6)
	var got []entry
	for _, ts := range st.ByType {
		got = append(got, entry{ts.TypeID, ts.Name, ts.Kind, ts.ValueCount})
	}
	assert.Equal(t, []entry{
		{2, "int", gobspect.TypeBuiltin, 2},
		{6, "string", gobspect.TypeBuiltin, 2},
		{5, "[]byte", gobspect.TypeBuiltin, 1},
		{1, "bool", gobspect.TypeBuiltin, 1},
		{4, "float", gobspect.TypeBuiltin, 1},
		{st.ByType[5].TypeID, "streamPoint", gobspect.TypeStruct, 1},
	}, got)

	var sb strings.Builder
	require.NoError(t, st.Format(&sb))
	assert.NotContains(t, sb.String(), "type0")
	assert.Contains(t, sb.String(), "(builtin)")
}

// TestStats_ByTypeOrderIsDeterministic encodes two distinct types with the
// same name and value count. Their order used to follow map iteration.
func TestStats_ByTypeOrderIsDeterministic(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	enc := gob.NewEncoder(&buf)
	func() {
		type rec struct{ A int }
		require.NoError(t, enc.Encode(rec{A: 1}))
	}()
	func() {
		type rec struct{ B string }
		require.NoError(t, enc.Encode(rec{B: "x"}))
	}()
	data := buf.Bytes()

	for range 20 {
		st, err := gobspect.New().Stream(bytes.NewReader(data)).Stats()
		require.NoError(t, err)
		require.Len(t, st.ByType, 2)
		assert.Equal(t, st.ByType[0].Name, st.ByType[1].Name)
		require.Less(t, st.ByType[0].TypeID, st.ByType[1].TypeID, "ties break on TypeID")
	}
}

// TestStats_DoesNotRetainValues checks that Stats discards each value once
// it has been counted.
func TestStats_DoesNotRetainValues(t *testing.T) {
	payload := strings.Repeat("x", 1024)
	var vals []any
	for range 4000 {
		vals = append(vals, streamOrder{ID: 1, Total: 2}, WrapString{V: payload})
	}
	r := &heapAtEOFReader{r: bytes.NewReader(encodeStream(t, vals...).Bytes())}

	before := liveHeap()
	st, err := gobspect.New().Stream(r).Stats()
	require.NoError(t, err)
	require.NotZero(t, r.heap)
	assert.Less(t, int64(r.heap)-int64(before), int64(1<<20),
		"the decoder held %d bytes at end of stream", int64(r.heap)-int64(before))
	assert.Equal(t, 8000, st.ValueMessages)
}

// TestStats_JSON checks the JSON keys and that kinds are strings, in the
// compact and the indented form.
func TestStats_JSON(t *testing.T) {
	t.Parallel()
	st, err := gobspect.New().Stream(bytes.NewReader(statsStreams(t)["scalars"])).Stats()
	require.NoError(t, err)
	got, err := st.JSON()
	require.NoError(t, err)
	for _, key := range []string{
		`"totalMessages":`, `"totalBodyBytes":`, `"typeDefMessages":`, `"valueMessages":`,
		`"byType":[`, `"decodedOpaques":`, `"undecodedOpaques":`, `"skipped":`,
		`"typeId":2,"name":"int","kind":"builtin","valueCount":2,"bodyBytes":`,
		`"kind":"struct"`, `"fieldPresence":{"X":1,"Y":1}`,
	} {
		assert.Contains(t, string(got), key)
	}

	indented, err := st.JSONIndent("", "  ")
	require.NoError(t, err)
	assert.Contains(t, string(indented), "\n  \"valueMessages\": 8,\n")
	assert.JSONEq(t, string(got), string(indented))
}

// TestStats_FieldPresenceCountsSentFields checks that field presence counts
// the fields each value carries on the wire. gob omits zero-valued fields, so
// a field set to its zero value is not present.
func TestStats_FieldPresenceCountsSentFields(t *testing.T) {
	t.Parallel()
	type rec struct {
		A int
		B string
		C int
	}
	data := encodeStream(t,
		rec{A: 1, B: "x", C: 2},
		rec{A: 0, B: "y", C: 3}, // A is zero, so not sent
		rec{A: 4},               // only A is sent
	).Bytes()

	st, err := gobspect.New().Stream(bytes.NewReader(data)).Stats()
	require.NoError(t, err)
	assert.Equal(t, 3, st.ValueMessages)
	assert.Equal(t, 1, st.TypeDefMessages)
	assert.Equal(t, 4, st.TotalMessages)
	require.Len(t, st.ByType, 1)
	assert.Equal(t, 3, st.ByType[0].ValueCount)
	assert.Equal(t, map[string]int{"A": 2, "B": 2, "C": 2}, st.ByType[0].FieldPresence)

	var sb strings.Builder
	require.NoError(t, st.Format(&sb))
	assert.Contains(t, sb.String(), "messages: 4 (value messages: 3, type defs: 1)\n")
}

// TestStats_FormatCountsValueMessages checks that the text summary labels
// ValueMessages as messages, not values: a value whose interface field
// pulls in continuation messages spans several of them. The line used to
// read "values: 2" for a stream of one value.
func TestStats_FormatCountsValueMessages(t *testing.T) {
	t.Parallel()
	data := encodeStream(t, CreatureHolder{Pet: Hound{Name: "Rex"}}).Bytes()
	st, err := gobspect.New().Stream(bytes.NewReader(data)).Stats()
	require.NoError(t, err)
	require.Len(t, st.ByType, 1)
	require.Equal(t, 1, st.ByType[0].ValueCount)
	require.Greater(t, st.ValueMessages, 1, "the value spans several messages")

	var sb strings.Builder
	require.NoError(t, st.Format(&sb))
	want := fmt.Sprintf("messages: %d (value messages: %d, type defs: %d)\n",
		st.TotalMessages, st.ValueMessages, st.TypeDefMessages)
	assert.True(t, strings.HasPrefix(sb.String(), want), "got %q", sb.String())
}

// statsStamped holds an opaque pointer field. gob sends a pointer field's
// type without a name, so its decoding is always a guess.
type statsStamped struct {
	Ptr *time.Time
	N   int
}

// TestStats_FieldPresenceThroughInterfaces checks that field presence is
// counted for top-level interface values, through to the struct inside.
// Stats used to count fields only for top-level struct values.
func TestStats_FieldPresenceThroughInterfaces(t *testing.T) {
	t.Parallel()
	gob.Register(streamPoint{})
	var buf bytes.Buffer
	enc := gob.NewEncoder(&buf)
	for _, p := range []any{streamPoint{X: 1}, streamPoint{X: 2, Y: 3}} {
		require.NoError(t, enc.Encode(&p))
	}
	st, err := gobspect.New().Stream(&buf).Stats()
	require.NoError(t, err)
	require.Len(t, st.ByType, 1)
	assert.Equal(t, "interface{}", st.ByType[0].Name)
	assert.Equal(t, map[string]int{"X": 2, "Y": 1}, st.ByType[0].FieldPresence)
}

// TestStats_OpaqueCounts checks the opaque counters, Guessed included, and
// that the opaques of a skipped value are not counted.
func TestStats_OpaqueCounts(t *testing.T) {
	t.Parallel()
	ts := time.Date(2024, 5, 6, 7, 8, 9, 0, time.UTC)
	data := encodeStream(t,
		statsStamped{Ptr: &ts, N: 1},
		statsStamped{Ptr: &ts, N: 2},
		statsStamped{N: 3},
	).Bytes()

	st, err := gobspect.New().Stream(bytes.NewReader(data)).Stats()
	require.NoError(t, err)
	assert.Equal(t, 2, st.DecodedOpaques)
	assert.Equal(t, 2, st.GuessedOpaques)
	assert.Equal(t, 0, st.UndecodedOpaques)
	var sb strings.Builder
	require.NoError(t, st.Format(&sb))
	assert.Contains(t, sb.String(), "opaque values: 2 decoded (2 guessed), 0 undecoded\n")

	st, err = gobspect.New(gobspect.WithoutBuiltins()).Stream(bytes.NewReader(data)).Stats()
	require.NoError(t, err)
	assert.Equal(t, 0, st.DecodedOpaques)
	assert.Equal(t, 2, st.UndecodedOpaques)

	// Break the first value after its opaques: its last byte is the struct
	// terminator, and an out-of-range field delta there fails the value.
	msgs := splitGobMessages(t, data)
	first := slices.IndexFunc(msgs, func(m []byte) bool { return !isTypeDefMessage(m) })
	require.GreaterOrEqual(t, first, 0)
	msgs[first] = bytes.Clone(msgs[first])
	msgs[first][len(msgs[first])-1] = 0x7F
	st, err = gobspect.New(gobspect.WithSkipCorruptValues(true)).Stream(bytes.NewReader(reassembleStream(msgs))).Stats()
	require.NoError(t, err)
	assert.Equal(t, 1, st.Skipped)
	assert.Equal(t, 1, st.DecodedOpaques, "the skipped value's opaque does not count")
	assert.Equal(t, 1, st.GuessedOpaques)
}

// isTypeDefMessage reports whether a message body (without its length
// prefix) starts with a negative type ID.
func isTypeDefMessage(body []byte) bool {
	// A gob int is negative when the low bit of its unsigned encoding is
	// set; a single-byte uint is the byte itself, a longer one is a
	// negated byte count followed by big-endian bytes.
	if len(body) == 0 {
		return false
	}
	if body[0] <= 0x7F {
		return body[0]&1 == 1
	}
	n := int(-int8(body[0]))
	return n < len(body) && body[n]&1 == 1
}
