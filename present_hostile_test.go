package gobspect

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The tests in this file feed the presentation layer (Format, FormatTo,
// FormatSchema) values and type tables that a small hostile stream can
// produce, and check that rendering stays proportional to its output. Each
// shape here once took time exponential in its nesting depth.

// renderBudget is the wall-clock time a rendering test may take. The shapes
// below render in milliseconds; without the fixes they take hours.
const renderBudget = 10 * time.Second

// hostileDepth is how deep the nested shapes go: 2^30 steps is beyond any
// budget, while the linear renderer handles it instantly.
const hostileDepth = 30

// requireWithin runs f and fails the test if it has not returned within
// budget. On a timeout the goroutine is abandoned, still running.
func requireWithin(t *testing.T, budget time.Duration, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	select {
	case <-done:
	case <-time.After(budget):
		t.Fatalf("still running after %v", budget)
	}
}

// The value builders below construct, by hand, the Value trees that
// decoding these real Go types produces:
//
//	type keyNode struct {
//		M map[*keyNode]int // a pointer key decodes as a struct: multi-line
//		N int
//	}
//	type redactNode struct {
//		Secret *redactNode
//		N      int
//	}
//	type mapNode struct {
//		Kids map[string]*mapNode
//		N    int
//	}
//
// Building them by hand keeps this file from gob-encoding types of its own:
// gob numbers types process-wide, and other tests in the package depend on
// the type IDs they get.

// keyNodeValue chains keyNode depth levels deep through map keys.
func keyNodeValue(depth int) Value {
	v := StructValue{TypeName: "keyNode", Fields: []Field{{Name: "N", Value: IntValue{V: 1}}}}
	for range depth {
		v = StructValue{TypeName: "keyNode", Fields: []Field{
			{Name: "M", Value: MapValue{KeyType: "keyNode", ElemType: "int", Entries: []MapEntry{
				{Key: v, Value: IntValue{V: 1}},
			}}},
			{Name: "N", Value: IntValue{V: 1}},
		}}
	}
	return v
}

// redactNodeValue chains redactNode depth levels deep through its Secret
// field.
func redactNodeValue(depth int) Value {
	v := StructValue{TypeName: "redactNode", Fields: []Field{{Name: "N", Value: IntValue{V: 1}}}}
	for range depth {
		v = StructValue{TypeName: "redactNode", Fields: []Field{
			{Name: "Secret", Value: v},
			{Name: "N", Value: IntValue{V: 1}},
		}}
	}
	return v
}

// mapNodeValue chains mapNode depth levels deep through the "secret" entry
// of its Kids map.
func mapNodeValue(depth int) Value {
	v := StructValue{TypeName: "mapNode", Fields: []Field{{Name: "N", Value: IntValue{V: 1}}}}
	for range depth {
		v = StructValue{TypeName: "mapNode", Fields: []Field{
			{Name: "Kids", Value: MapValue{KeyType: "string", ElemType: "mapNode", Entries: []MapEntry{
				{Key: StringValue{V: "secret"}, Value: v},
			}}},
			{Name: "N", Value: IntValue{V: 1}},
		}}
	}
	return v
}

// schemaSelfMapStream defines an anonymous map type whose key and element
// are both itself, then a named struct with a field of that type. It is 41
// bytes long, and schema rendering used to recurse into both key and element
// at every level, 2^100 times before the depth cap applied.
func schemaSelfMapStream() []byte {
	anonMap := structBody(
		fieldEntry(1, structBody(fieldEntry(1, gobStr("")), fieldEntry(2, gobInt(64)))),
		fieldEntry(2, gobInt(64)),
		fieldEntry(3, gobInt(64)),
	)
	anonDef := append(gobInt(-64), structBody(fieldEntry(4, anonMap))...)

	holder := structBody(
		fieldEntry(1, structBody(fieldEntry(1, gobStr("S")), fieldEntry(2, gobInt(65)))),
		fieldEntry(2, append(gobUint(1), structBody(fieldEntry(1, gobStr("F")), fieldEntry(2, gobInt(64)))...)),
	)
	holderDef := append(gobInt(-65), structBody(fieldEntry(3, holder))...)
	return append(frame(anonDef), frame(holderDef)...)
}

// schemaDAGStream defines a chain of distinct anonymous maps, each using
// the next one as both key and element: map[T1]T1, T1 = map[T2]T2, and so
// on. There is no cycle, but writing the whole expression inline doubles
// its length per level.
func schemaDAGStream(depth int) []byte {
	var out []byte
	base := 64
	for i := range depth {
		id := int64(base + i)
		next := id + 1
		if i == depth-1 {
			next = 2 // int
		}
		m := structBody(
			fieldEntry(1, structBody(fieldEntry(1, gobStr("")), fieldEntry(2, gobInt(id)))),
			fieldEntry(2, gobInt(next)),
			fieldEntry(3, gobInt(next)),
		)
		out = append(out, frame(append(gobInt(-id), structBody(fieldEntry(4, m))...))...)
	}
	holderID := int64(base + depth)
	holder := structBody(
		fieldEntry(1, structBody(fieldEntry(1, gobStr("S")), fieldEntry(2, gobInt(holderID)))),
		fieldEntry(2, append(gobUint(1), structBody(fieldEntry(1, gobStr("F")), fieldEntry(2, gobInt(int64(base))))...)),
	)
	return append(out, frame(append(gobInt(-holderID), structBody(fieldEntry(3, holder))...))...)
}

// escapeNamesStream defines a struct type named "T\x1b[2J" with one int field
// named "A\x1b]0;pwn\x07\nB", then a value {5} of it.
func escapeNamesStream() []byte {
	def := structBody(
		fieldEntry(1, structBody(fieldEntry(1, gobStr("T\x1b[2J")), fieldEntry(2, gobInt(64)))),
		fieldEntry(2, append(gobUint(1), structBody(fieldEntry(1, gobStr("A\x1b]0;pwn\x07\nB")), fieldEntry(2, gobInt(2)))...)),
	)
	value := append(gobInt(64), structBody(fieldEntry(1, gobInt(5)))...)
	return append(frame(append(gobInt(-64), structBody(fieldEntry(3, def))...)), frame(value)...)
}

// presentHostileStreams returns every stream this file builds, for seeding
// fuzz targets (see fuzz_present_test.go).
func presentHostileStreams() [][]byte {
	return [][]byte{
		schemaSelfMapStream(),
		schemaDAGStream(hostileDepth),
		escapeNamesStream(),
	}
}

// PresentHostileStreams exposes presentHostileStreams to the external test
// package.
var PresentHostileStreams = presentHostileStreams

// TestFormat_MultiLineMapKeysLinear covers a map whose keys are themselves
// multi-line. Each key used to be rendered twice, once for display and once
// for the sort key, so the cost doubled per level: a 179-byte stream took
// 373 ms at depth 18, and a 220-byte one 25 s.
func TestFormat_MultiLineMapKeysLinear(t *testing.T) {
	v := keyNodeValue(hostileDepth)
	for _, opts := range [][]FormatOption{
		nil,
		{WithColor(ANSIColorScheme)},
		{WithMapOrder(MapOrderInsertion)},
	} {
		var out string
		requireWithin(t, renderBudget, func() { out = Format(v, opts...) })
		assert.Equal(t, hostileDepth+1, strings.Count(stripANSI(out), "keyNode{"))
	}
}

// TestFormat_RedactedSelfNestingLinear covers WithRedactKeys on a field that
// nests the same field. A redacted value used to be rendered for display
// and then again to measure the redaction width, doubling per level.
func TestFormat_RedactedSelfNestingLinear(t *testing.T) {
	v := redactNodeValue(hostileDepth)
	var out string
	requireWithin(t, renderBudget, func() {
		out = Format(v, WithRedactKeys(RedactConfig{Keys: []string{"Secret"}}))
	})
	assert.Equal(t, "redactNode{\n  Secret: ***\n  N: 1\n}", out)

	m := mapNodeValue(hostileDepth)
	requireWithin(t, renderBudget, func() {
		out = Format(m, WithRedactKeys(RedactConfig{Keys: []string{"secret"}}), WithColor(ANSIColorScheme))
	})
	assert.Contains(t, out, "***")
}

// TestFormat_ColorNestedMapsLinear covers colored rendering of nested maps:
// every map value used to be rendered once in color and once plain to
// measure it.
func TestFormat_ColorNestedMapsLinear(t *testing.T) {
	v := mapNodeValue(hostileDepth)
	var plain, colored string
	requireWithin(t, renderBudget, func() {
		plain = Format(v)
		colored = Format(v, WithColor(ANSIColorScheme))
	})
	assert.Equal(t, hostileDepth+1, strings.Count(plain, "N: 1"))
	assert.Equal(t, plain, stripANSI(colored))
}

// stripANSI removes the SGR sequences ANSIColorScheme emits.
func stripANSI(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b {
			for i < len(s) && s[i] != 'm' {
				i++
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// TestFormatSchema_SelfReferentialAnonymousMap covers an anonymous map type
// whose key and element are itself. Rendering used to recurse into both
// without memoization, so the depth cap of 100 still allowed 2^100 calls.
func TestFormatSchema_SelfReferentialAnonymousMap(t *testing.T) {
	s := New().Stream(bytes.NewReader(schemaSelfMapStream()))
	_, _ = s.Collect()
	var out string
	requireWithin(t, renderBudget, func() { out = FormatSchema(s.Types()).String() })
	assert.Equal(t, "type S struct {\n  F  type64\n}\n\ntype type64 map[type64]type64", out)
}

// TestFormatSchema_SharedAnonymousTypesStayLinear covers a chain of distinct
// anonymous maps that each use the next as both key and element. With no
// cycle to break, the inline expression doubled in length per level.
func TestFormatSchema_SharedAnonymousTypesStayLinear(t *testing.T) {
	s := New().Stream(bytes.NewReader(schemaDAGStream(hostileDepth)))
	_, err := s.Collect()
	require.NoError(t, err)
	var out string
	requireWithin(t, renderBudget, func() { out = FormatSchema(s.Types()).String() })
	assert.Less(t, len(out), 64*hostileDepth*hostileDepth, "schema output must stay small")
	assert.Contains(t, out, "type S struct")
}

// TestFormat_CraftedNamesCannotInject decodes a stream whose struct type is
// named "T\x1b[2J" (clear screen) and whose field is named
// "A\x1b]0;pwn\x07\nB" (set the terminal title, then start a forged line).
// Neither Format nor the schema may emit the raw ESC or BEL, or an extra
// line.
func TestFormat_CraftedNamesCannotInject(t *testing.T) {
	s := New().Stream(bytes.NewReader(escapeNamesStream()))
	vals, err := s.Collect()
	require.NoError(t, err)
	require.Len(t, vals, 1)

	for _, opts := range [][]FormatOption{nil, {WithColor(ANSIColorScheme)}} {
		out := stripANSI(Format(vals[0], opts...))
		assert.Equal(t, `"T\x1b[2J"{`+"\n"+`  "A\x1b]0;pwn\a\nB": 5`+"\n}", out)
	}

	schema := FormatSchema(s.Types()).String()
	assert.Equal(t, `type "T\x1b[2J" struct {`+"\n"+`  "A\x1b]0;pwn\a\nB"  int`+"\n}", schema)
}

// TestStats_FormatEscapesNames checks that Stats.Format escapes the type and
// field names it takes from the stream, as Format does.
func TestStats_FormatEscapesNames(t *testing.T) {
	st, err := New().Stream(bytes.NewReader(escapeNamesStream())).Stats()
	require.NoError(t, err)
	var sb strings.Builder
	require.NoError(t, st.Format(&sb))
	out := sb.String()
	assert.NotContains(t, out, "\x1b")
	assert.NotContains(t, out, "\a")
	assert.Contains(t, out, `  "T\x1b[2J"  `)
	assert.Contains(t, out, `    "A\x1b]0;pwn\a\nB"  `)
	assert.Equal(t, 7, strings.Count(out, "\n"), "no forged lines:\n%s", out)
}

// repeatedFieldStream defines a struct type "R" whose fields are named A,
// A and B, then the values {A: 1, A: 2} and {B: 3}.
func repeatedFieldStream() []byte {
	field := func(name string) []byte {
		return structBody(fieldEntry(1, gobStr(name)), fieldEntry(2, gobInt(2)))
	}
	fields := append(gobUint(3), field("A")...)
	fields = append(fields, field("A")...)
	fields = append(fields, field("B")...)
	def := structBody(
		fieldEntry(1, structBody(fieldEntry(1, gobStr("R")), fieldEntry(2, gobInt(64)))),
		fieldEntry(2, fields),
	)
	v1 := append(gobInt(64), structBody(fieldEntry(1, gobInt(1)), fieldEntry(2, gobInt(2)))...)
	v2 := append(gobInt(64), structBody(fieldEntry(3, gobInt(3)))...)
	out := frame(append(gobInt(-64), structBody(fieldEntry(3, def))...))
	out = append(out, frame(v1)...)
	return append(out, frame(v2)...)
}

// TestStats_RepeatedFieldNames checks that a field name a crafted type
// lists twice counts once per value, so presence never exceeds the value
// count.
func TestStats_RepeatedFieldNames(t *testing.T) {
	data := repeatedFieldStream()
	vals, err := New().Stream(bytes.NewReader(data)).Collect()
	require.NoError(t, err)
	require.Len(t, vals, 2)
	require.Len(t, vals[0].(StructValue).Fields, 2, "both A fields decode")

	st, err := New().Stream(bytes.NewReader(data)).Stats()
	require.NoError(t, err)
	require.Len(t, st.ByType, 1)
	assert.Equal(t, map[string]int{"A": 1, "B": 1}, st.ByType[0].FieldPresence)
}
