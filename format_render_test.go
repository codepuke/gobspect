package gobspect_test

import (
	"bytes"
	"encoding/gob"
	"io"
	"math"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/codepuke/gobspect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestFormat_NonFiniteFloats checks that NaN and the infinities render
// without the ".0" suffix that marks integer-valued floats.
func TestFormat_NonFiniteFloats(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		v    gobspect.Value
		want string
	}{
		{"NaN", gobspect.FloatValue{V: math.NaN()}, "NaN"},
		{"+Inf", gobspect.FloatValue{V: math.Inf(1)}, "+Inf"},
		{"-Inf", gobspect.FloatValue{V: math.Inf(-1)}, "-Inf"},
		{"integer-valued keeps .0", gobspect.FloatValue{V: -3}, "-3.0"},
		{"large keeps exponent", gobspect.FloatValue{V: 1e21}, "1e+21"},
		{"complex NaN and Inf", gobspect.ComplexValue{Real: math.NaN(), Imag: math.Inf(1)}, "(NaN+Infi)"},
		{"complex -Inf imag", gobspect.ComplexValue{Real: 1, Imag: math.Inf(-1)}, "(1-Infi)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, gobspect.Format(tt.v))
			got, ok := gobspect.FormatScalar(tt.v)
			assert.True(t, ok)
			assert.Equal(t, tt.want, got)
		})
	}
}

// TestFormat_GoNilValue checks that a Go nil Value in a hand-built tree
// renders as nil, the way Unwrap normalises it, instead of as an unknown
// node.
func TestFormat_GoNilValue(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		v    gobspect.Value
		want string
	}{
		{"top level", nil, "nil"},
		{"interface holding nil", gobspect.InterfaceValue{TypeName: "T"}, "nil"},
		{
			"struct field",
			gobspect.StructValue{TypeName: "S", Fields: []gobspect.Field{{Name: "X"}}},
			"S{\n  X: nil\n}",
		},
		{
			"slice element",
			gobspect.SliceValue{ElemType: "any", Elems: []gobspect.Value{nil, gobspect.InterfaceValue{}}},
			"[]any{nil, nil}",
		},
		{
			"map key and value",
			gobspect.MapValue{KeyType: "any", ElemType: "any", Entries: []gobspect.MapEntry{{}}},
			"map[any]any{nil: nil}",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, gobspect.Format(tt.v))
		})
	}
}

// permutations returns every ordering of entries.
func permutations(entries []gobspect.MapEntry) [][]gobspect.MapEntry {
	if len(entries) <= 1 {
		return [][]gobspect.MapEntry{append([]gobspect.MapEntry(nil), entries...)}
	}
	var out [][]gobspect.MapEntry
	for i := range entries {
		rest := append(append([]gobspect.MapEntry(nil), entries[:i]...), entries[i+1:]...)
		for _, p := range permutations(rest) {
			out = append(out, append([]gobspect.MapEntry{entries[i]}, p...))
		}
	}
	return out
}

// TestFormat_MapOrderIgnoresWireOrderOnTies checks that map entries whose
// keys render identically still come out in one order, whatever their wire
// order. Sorting by rendered key alone left such ties in wire order.
func TestFormat_MapOrderIgnoresWireOrderOnTies(t *testing.T) {
	t.Parallel()
	nan := func(payload uint64) gobspect.Value { return gobspect.FloatValue{V: nanWithPayload(payload)} }
	tests := []struct {
		name    string
		keyType string
		entries []gobspect.MapEntry
		opts    []gobspect.FormatOption
	}{
		{
			name:    "NaN keys",
			keyType: "float",
			entries: []gobspect.MapEntry{
				{Key: nan(1), Value: gobspect.IntValue{V: 1}},
				{Key: nan(2), Value: gobspect.IntValue{V: 2}},
				{Key: nan(1), Value: gobspect.IntValue{V: 3}},
				{Key: gobspect.FloatValue{V: 1.5}, Value: gobspect.IntValue{V: 4}},
			},
		},
		{
			name:    "opaque keys with equal decoded text",
			keyType: "Ver",
			entries: []gobspect.MapEntry{
				{Key: gobspect.OpaqueValue{TypeName: "Ver", Raw: []byte{1}, Decoded: "v1"}, Value: gobspect.IntValue{V: 1}},
				{Key: gobspect.OpaqueValue{TypeName: "Ver", Raw: []byte{2}, Decoded: "v1"}, Value: gobspect.IntValue{V: 2}},
				{Key: gobspect.OpaqueValue{TypeName: "Ver", Raw: []byte{3}, Decoded: "v1"}, Value: gobspect.IntValue{V: 3}},
			},
		},
		{
			name:    "keys equal up to truncation",
			keyType: "Blob",
			entries: []gobspect.MapEntry{
				{Key: gobspect.OpaqueValue{TypeName: "Blob", Raw: []byte{9, 9, 1}}, Value: gobspect.IntValue{V: 1}},
				{Key: gobspect.OpaqueValue{TypeName: "Blob", Raw: []byte{9, 9, 2}}, Value: gobspect.IntValue{V: 2}},
				{Key: gobspect.OpaqueValue{TypeName: "Blob", Raw: []byte{9, 9, 3}}, Value: gobspect.IntValue{V: 3}},
			},
			opts: []gobspect.FormatOption{gobspect.WithMaxBytes(2)},
		},
		{
			name:    "duplicate keys",
			keyType: "string",
			entries: []gobspect.MapEntry{
				{Key: gobspect.StringValue{V: "k"}, Value: gobspect.IntValue{V: 1}},
				{Key: gobspect.StringValue{V: "k"}, Value: gobspect.IntValue{V: 2}},
				{Key: gobspect.StringValue{V: "k"}, Value: gobspect.IntValue{V: 3}},
			},
		},
		{
			name:    "redacted values",
			keyType: "string",
			entries: []gobspect.MapEntry{
				{Key: gobspect.StringValue{V: "pw"}, Value: gobspect.StringValue{V: "aaa"}},
				{Key: gobspect.StringValue{V: "pw"}, Value: gobspect.StringValue{V: "bbbbbb"}},
			},
			opts: []gobspect.FormatOption{gobspect.WithRedactKeys(gobspect.RedactConfig{Keys: []string{"pw"}})},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var first string
			for i, p := range permutations(tt.entries) {
				m := gobspect.MapValue{KeyType: tt.keyType, ElemType: "int", Entries: p}
				got := gobspect.Format(m, tt.opts...)
				if i == 0 {
					first = got
					continue
				}
				require.Equal(t, first, got, "wire order %d changed the output", i)
			}
		})
	}
}

// TestFormat_MapOrderSortPrefix checks that map entries sort by the first
// 256 bytes of their keys' renderings, and by structure past them. Here the
// two orders disagree: a quote renders as \" and sorts after '#', while the
// raw byte sorts before it.
func TestFormat_MapOrderSortPrefix(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		prefixLen int
		quoteKey  bool // whether the key ending in a quote comes first
	}{
		{"keys that differ early sort by rendering", 10, false},
		{"keys that differ past 256 bytes sort by structure", 300, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			prefix := strings.Repeat("k", tt.prefixLen)
			quote, hash := prefix+`"`, prefix+"#"
			m := gobspect.MapValue{KeyType: "string", ElemType: "int", Entries: []gobspect.MapEntry{
				{Key: gobspect.StringValue{V: hash}, Value: gobspect.IntValue{V: 1}},
				{Key: gobspect.StringValue{V: quote}, Value: gobspect.IntValue{V: 2}},
			}}
			out := gobspect.Format(m)
			quoteAt, hashAt := strings.Index(out, `\"": 2`), strings.Index(out, `#": 1`)
			require.True(t, quoteAt >= 0 && hashAt >= 0, out)
			assert.Equal(t, tt.quoteKey, quoteAt < hashAt, out)
		})
	}
}

// TestFormat_MapKeysLinearInDepth is the regression test for rendering
// growing faster than its output on nested maps that sort by more than
// their keys. Each key was rendered whole into a string to sort by, and
// every enclosing key copied that text again, and keys that rendered alike
// were ordered by the CanonicalKeys of whole subtrees: a 19.7 KB chain of
// map[*Node]int 2000 levels deep took 31 s, allocated 99 GB and wrote 40 MB.
func TestFormat_MapKeysLinearInDepth(t *testing.T) {
	options := []struct {
		name string
		opts []gobspect.FormatOption
	}{
		{"default", nil},
		{"color", []gobspect.FormatOption{gobspect.WithColor(gobspect.ANSIColorScheme)}},
		{"wire order", []gobspect.FormatOption{gobspect.WithMapOrder(gobspect.MapOrderInsertion)}},
		{"one line", []gobspect.FormatOption{gobspect.WithInlineWidth(1 << 30)}},
		{"redacted", []gobspect.FormatOption{gobspect.WithRedactKeys(gobspect.RedactConfig{Keys: []string{"N"}})}},
	}
	for _, shape := range nestedShapes {
		for _, o := range options {
			t.Run(shape.name+"/"+o.name, func(t *testing.T) {
				requireLinearInDepth(t, shape.build, func(a, _ gobspect.Value) {
					require.NoError(t, gobspect.FormatTo(io.Discard, a, o.opts...))
				})
			})
		}
	}
}

// TestFormat_EscapesWireNames checks every place Format writes a name or
// decoded string taken from the stream: control characters and newlines are
// escaped, so the output carries no terminal escape sequence and no forged
// line.
func TestFormat_EscapesWireNames(t *testing.T) {
	t.Parallel()
	const evil = "x\x1b[2J\x1b]0;pwn\x07\nforged: 1"
	const quoted = `"x\x1b[2J\x1b]0;pwn\a\nforged: 1"`
	tests := []struct {
		name string
		v    gobspect.Value
		want string
	}{
		{
			"struct type and field names",
			gobspect.StructValue{TypeName: evil, Fields: []gobspect.Field{{Name: evil, Value: gobspect.IntValue{V: 5}}}},
			quoted + "{\n  " + quoted + ": 5\n}",
		},
		{
			"empty struct type name",
			gobspect.StructValue{TypeName: evil},
			quoted + "{}",
		},
		{
			"map key and element types",
			gobspect.MapValue{KeyType: evil, ElemType: "\x1b", Entries: []gobspect.MapEntry{
				{Key: gobspect.IntValue{V: 1}, Value: gobspect.IntValue{V: 2}},
			}},
			"map[" + quoted + `]"\x1b"{1: 2}`,
		},
		{
			"slice element type",
			gobspect.SliceValue{ElemType: evil},
			"[]" + quoted + "{}",
		},
		{
			"array element type",
			gobspect.ArrayValue{ElemType: evil, Len: 1, Elems: []gobspect.Value{gobspect.IntValue{V: 1}}},
			"[1]" + quoted + "{1}",
		},
		{
			"interface prefix",
			gobspect.InterfaceValue{TypeName: evil, Value: gobspect.IntValue{V: 1}},
			"(" + quoted + ") 1",
		},
		{
			"opaque prefix",
			gobspect.OpaqueValue{TypeName: evil, Raw: []byte{0xab}},
			"(" + quoted + ") ab",
		},
		{
			"opaque decoded string",
			gobspect.OpaqueValue{TypeName: "T", Raw: []byte(evil), Decoded: evil},
			quoted,
		},
		{
			"opaque decoded non-string",
			gobspect.OpaqueValue{TypeName: "T", Decoded: []string{"a\x1bb"}},
			`"[a\x1bb]"`,
		},
		{
			"printable names stay bare",
			gobspect.StructValue{TypeName: "Größe", Fields: []gobspect.Field{{Name: `a"b\c`, Value: gobspect.IntValue{V: 1}}}},
			"Größe{\n  a\"b\\c: 1\n}",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := gobspect.Format(tt.v)
			assert.Equal(t, tt.want, got)
			assert.NotContains(t, got, "\x1b")
			assert.NotContains(t, got, "\x07")

			colored := gobspect.Format(tt.v, gobspect.WithColor(gobspect.ANSIColorScheme))
			assert.NotContains(t, strings.ReplaceAll(colored, "\x1b[", ""), "\x1b", "only the scheme's own SGR sequences")
			assert.Equal(t, strings.Count(got, "\n"), strings.Count(colored, "\n"))
		})
	}
}

// TestFormatSchema_EscapesWireNames checks the Go-style schema rendering:
// names are escaped when written, and the Schema data keeps them raw.
func TestFormatSchema_EscapesWireNames(t *testing.T) {
	t.Parallel()
	types := []gobspect.TypeInfo{
		{ID: 64, Name: "T\x1b[2J", Kind: gobspect.TypeStruct, Fields: []gobspect.FieldInfo{
			{Name: "A\x1b]0;pwn\x07\nB", TypeID: 2},
			{Name: "E", TypeID: 65},
		}},
		{ID: 65, Name: "Enc\n", Kind: gobspect.TypeGobEncoder},
	}
	schema := gobspect.FormatSchema(types)
	got := schema.String()
	assert.Equal(t,
		"type \"Enc\\n\" // GobEncoder\n\n"+
			"type \"T\\x1b[2J\" struct {\n"+
			"  \"A\\x1b]0;pwn\\a\\nB\"  int\n"+
			"  E"+strings.Repeat(" ", 19)+"\"Enc\\n\"  // GobEncoder\n"+
			"}",
		got)
	assert.NotContains(t, got, "\x1b")

	decl, ok := schema.TypeByName("T\x1b[2J")
	require.True(t, ok, "Schema keeps raw names")
	assert.Equal(t, "A\x1b]0;pwn\x07\nB", decl.Fields[0].Name)
}

// TestFormat_RedactTypesNames checks that WithRedactTypes bridges the bare
// name gob gives a directly encoded value and the qualified name of an
// interface value.
func TestFormat_RedactTypesNames(t *testing.T) {
	t.Parallel()
	direct := gobspect.OpaqueValue{TypeName: "Time", Raw: []byte{1}, Decoded: "2024-01-02T03:04:05Z"}
	wrapped := gobspect.InterfaceValue{TypeName: "time.Time", Value: direct}
	pointer := gobspect.InterfaceValue{TypeName: "*time.Time", Value: direct}
	point := gobspect.StructValue{TypeName: "Point", Fields: []gobspect.Field{{Name: "X", Value: gobspect.IntValue{V: 1}}}}
	wrappedPoint := gobspect.InterfaceValue{TypeName: "main.Point", Value: point}
	miles := gobspect.InterfaceValue{TypeName: "main.Miles", Value: gobspect.IntValue{V: 5}}

	tests := []struct {
		name     string
		types    []string
		v        gobspect.Value
		redacted bool
	}{
		{"qualified name, direct value", []string{"time.Time"}, direct, true},
		{"qualified name, interface value", []string{"time.Time"}, wrapped, true},
		{"qualified name, pointer interface", []string{"time.Time"}, pointer, true},
		{"short name, direct value", []string{"Time"}, direct, true},
		{"short name, interface value", []string{"Time"}, wrapped, true},
		{"other package, interface value", []string{"mytime.Time"}, wrapped, false},
		{"other package, direct value", []string{"mytime.Time"}, direct, true},
		{"struct, qualified name", []string{"main.Point"}, point, true},
		{"struct, short name, interface", []string{"Point"}, wrappedPoint, true},
		{"named scalar in interface", []string{"Miles"}, miles, true},
		{"unrelated name", []string{"Date"}, wrapped, false},
		{"empty name", []string{""}, direct, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := gobspect.Format(tt.v, gobspect.WithRedactTypes(gobspect.RedactTypesConfig{Types: tt.types, Char: '#'}))
			assert.Equal(t, tt.redacted, strings.Contains(got, "#"), "got %q", got)
		})
	}
}

// TestFormat_RedactTypesDecodedBy checks that WithRedactTypes matches an
// opaque value by the decoder that recognized it. gob leaves a *time.Time
// field unnamed, so its time used to print whatever the configured name.
func TestFormat_RedactTypesDecodedBy(t *testing.T) {
	t.Parallel()
	type stamped struct{ At *time.Time }
	at := time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)
	var buf bytes.Buffer
	require.NoError(t, gob.NewEncoder(&buf).Encode(stamped{At: &at}))
	vals, err := gobspect.New().Stream(&buf).Collect()
	require.NoError(t, err)
	require.Len(t, vals, 1)
	v := vals[0]
	ov, ok := gobspect.Unwrap(v.(gobspect.StructValue).Fields[0].Value).(gobspect.OpaqueValue)
	require.True(t, ok)
	require.Empty(t, ov.TypeName, "the fixture needs an unnamed opaque")
	require.Equal(t, "time.Time", ov.DecodedBy)

	tests := []struct {
		name     string
		types    []string
		redacted bool
	}{
		{"qualified name", []string{"time.Time"}, true},
		{"bare name", []string{"Time"}, true},
		{"pointer name", []string{"*time.Time"}, true},
		{"other package", []string{"mytime.Time"}, false},
		{"unrelated name", []string{"Date"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := gobspect.Format(v, gobspect.WithRedactTypes(gobspect.RedactTypesConfig{Types: tt.types, Char: '#'}))
			assert.Equal(t, tt.redacted, !strings.Contains(got, "2024-06-01"), "got %q", got)
			assert.Equal(t, tt.redacted, strings.Contains(got, "#"), "got %q", got)
		})
	}
}

// TestFormat_RedactKeysMatchesRawMapKeys checks that map entries are
// selected by a string key's raw value, and by the rendering of a numeric or
// bool key.
func TestFormat_RedactKeysMatchesRawMapKeys(t *testing.T) {
	t.Parallel()
	m := gobspect.MapValue{KeyType: "any", ElemType: "string", Entries: []gobspect.MapEntry{
		{Key: gobspect.StringValue{V: "password"}, Value: gobspect.StringValue{V: "hunter2"}},
		{Key: gobspect.InterfaceValue{TypeName: "string", Value: gobspect.StringValue{V: "token"}}, Value: gobspect.StringValue{V: "t0k"}},
		{Key: gobspect.IntValue{V: 42}, Value: gobspect.StringValue{V: "answer"}},
		{Key: gobspect.StringValue{V: "user"}, Value: gobspect.StringValue{V: "alice"}},
	}}
	got := gobspect.Format(m, gobspect.WithRedactKeys(gobspect.RedactConfig{Keys: []string{"password", "token", "42"}}))
	assert.NotContains(t, got, "hunter2")
	assert.NotContains(t, got, "t0k")
	assert.NotContains(t, got, "answer")
	assert.Contains(t, got, "alice")

	quotedKey := gobspect.Format(m, gobspect.WithRedactKeys(gobspect.RedactConfig{Keys: []string{`"password"`}}))
	assert.Contains(t, quotedKey, "hunter2", "the quoted rendering is not the key")
}

// TestFormat_RedactTypesWidth checks that a type-redacted value's placeholder
// follows the documented TextLength 0 rule, like key redaction.
func TestFormat_RedactTypesWidth(t *testing.T) {
	t.Parallel()
	opaque := gobspect.OpaqueValue{TypeName: "Secret", Decoded: "abcde"}
	s := gobspect.StructValue{TypeName: "Secret", Fields: []gobspect.Field{{Name: "X", Value: gobspect.IntValue{V: 1}}}}
	cfg := gobspect.RedactTypesConfig{Types: []string{"Secret"}}
	assert.Equal(t, "*****", gobspect.Format(opaque, gobspect.WithRedactTypes(cfg)))
	assert.Equal(t, "***", gobspect.Format(s, gobspect.WithRedactTypes(cfg)))
	cfg.TextLength = 2
	assert.Equal(t, "**", gobspect.Format(opaque, gobspect.WithRedactTypes(cfg)))
}

// TestFormatScalar checks that FormatScalar renders scalars exactly as
// Format does and declines composites.
func TestFormatScalar(t *testing.T) {
	t.Parallel()
	scalars := []gobspect.Value{
		nil,
		gobspect.NilValue{},
		gobspect.BoolValue{V: true},
		gobspect.IntValue{V: -7},
		gobspect.UintValue{V: 7},
		gobspect.FloatValue{V: 2},
		gobspect.ComplexValue{Real: 1, Imag: -2},
		gobspect.StringValue{V: "say \"hi\"\n"},
		gobspect.BytesValue{V: []byte{0xde, 0xad}},
		gobspect.OpaqueValue{TypeName: "T", Raw: []byte{1, 2}},
		gobspect.OpaqueValue{TypeName: "T", Decoded: "decoded"},
		gobspect.InterfaceValue{TypeName: "main.Miles", Value: gobspect.IntValue{V: 5}},
	}
	for _, v := range scalars {
		for _, opts := range [][]gobspect.FormatOption{nil, {gobspect.WithColor(gobspect.ANSIColorScheme)}} {
			got, ok := gobspect.FormatScalar(v, opts...)
			assert.True(t, ok, "%#v", v)
			assert.Equal(t, gobspect.Format(v, opts...), got)
		}
	}

	composites := []gobspect.Value{
		gobspect.StructValue{TypeName: "S"},
		gobspect.MapValue{},
		gobspect.SliceValue{},
		gobspect.ArrayValue{},
		gobspect.InterfaceValue{TypeName: "S", Value: gobspect.StructValue{TypeName: "S"}},
	}
	for _, v := range composites {
		got, ok := gobspect.FormatScalar(v)
		assert.False(t, ok, "%#v", v)
		assert.Empty(t, got)
	}
}

// TestFormatScalar_UnquotedStrings checks the cell-style rendering: strings
// and decoded text are written bare and unescaped, for a writer that escapes
// them itself, while names are still escaped.
func TestFormatScalar_UnquotedStrings(t *testing.T) {
	t.Parallel()
	bare := gobspect.WithUnquotedStrings(true)
	tests := []struct {
		name string
		v    gobspect.Value
		want string
	}{
		{"plain string", gobspect.StringValue{V: `say "hi"`}, `say "hi"`},
		{"controls kept", gobspect.StringValue{V: "a\x1b[2Jb\tc\nd"}, "a\x1b[2Jb\tc\nd"},
		{"empty", gobspect.StringValue{}, ""},
		{"decoded text", gobspect.OpaqueValue{TypeName: "T", Decoded: "x y"}, "x y"},
		{"empty decoded text", gobspect.OpaqueValue{TypeName: "T", Decoded: ""}, ""},
		{"names still escaped", gobspect.OpaqueValue{TypeName: "T\x1b", Raw: []byte{1}}, `("T\x1b") 01`},
		{"numbers unaffected", gobspect.FloatValue{V: 1}, "1.0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, ok := gobspect.FormatScalar(tt.v, bare)
			require.True(t, ok)
			assert.Equal(t, tt.want, got)
		})
	}
}

// deepList builds a linked list nested depth levels deep, the Value a
// `type L struct{ Next *L; V int }` chain decodes to.
func deepList(depth int) gobspect.Value {
	v := gobspect.StructValue{TypeName: "L", Fields: []gobspect.Field{{Name: "V", Value: gobspect.IntValue{V: 1}}}}
	for range depth {
		v = gobspect.StructValue{TypeName: "L", Fields: []gobspect.Field{
			{Name: "Next", Value: v},
			{Name: "V", Value: gobspect.IntValue{V: 1}},
		}}
	}
	return v
}

// countingWriter counts the bytes written to it.
type countingWriter struct{ n int }

func (w *countingWriter) Write(p []byte) (int, error) {
	w.n += len(p)
	return len(p), nil
}

// TestFormatTo_StreamsDeepNesting checks that FormatTo writes a deeply
// nested value as it goes. The output of a nested list is quadratic in its
// depth because of the indentation, but rendering used to build every
// subtree as a string and copy it into its parent, which made the cost cubic:
// 12 KB of input took 12 s and allocated 86 GB.
func TestFormatTo_StreamsDeepNesting(t *testing.T) {
	v := deepList(2000)
	var w countingWriter
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	require.NoError(t, gobspect.FormatTo(&w, v))
	runtime.ReadMemStats(&after)

	assert.Greater(t, w.n, 8<<20, "the output itself is large")
	assert.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(2<<20), "rendering allocates far less than its output")
	require.NoError(t, gobspect.FormatTo(io.Discard, v))
}

// TestFormat_GuessedOpaqueMarker checks that a value decoded by content
// sniffing is marked as a guess, while a name-matched value and a tabular
// cell are not.
func TestFormat_GuessedOpaqueMarker(t *testing.T) {
	t.Parallel()
	guessed := gobspect.OpaqueValue{Decoded: "2024-06-01T12:00:00Z", DecodedBy: "time.Time", Guessed: true}
	named := guessed
	named.Guessed = false

	tests := []struct {
		name string
		v    gobspect.OpaqueValue
		opts []gobspect.FormatOption
		want string
	}{
		{"guessed", guessed, nil, "(time.Time?) 2024-06-01T12:00:00Z"},
		{"named", named, nil, "2024-06-01T12:00:00Z"},
		{"guessed unquoted cell", guessed, []gobspect.FormatOption{gobspect.WithUnquotedStrings(true)}, "2024-06-01T12:00:00Z"},
		{"guessed raw", gobspect.OpaqueValue{Raw: []byte{1}, Decoded: "x", DecodedBy: "time.Time", Guessed: true}, []gobspect.FormatOption{gobspect.WithRawOpaques(true)}, "01"},
		{"escaped decoder name", gobspect.OpaqueValue{Decoded: "1", DecodedBy: "a\x1bb", Guessed: true}, nil, `("a\x1bb"?) 1`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, gobspect.Format(tt.v, tt.opts...))
		})
	}
}

type panickyStringer struct{}

func (panickyStringer) String() string { panic("boom") }

// TestFormat_HandBuiltDecoded checks that a Decoded field set by hand, which
// no decoder normalized, renders as a decoder's result would: through
// pointers, and as the raw bytes when it has no usable text.
func TestFormat_HandBuiltDecoded(t *testing.T) {
	t.Parallel()
	raw := []byte{0xab}
	tests := []struct {
		name    string
		decoded any
		want    string
	}{
		{"pointer to string", new("x"), "x"},
		{"pointer to pointer to int", new(new(42)), "42"},
		{"nil pointer", (*string)(nil), "(T) ab"},
		{"panicking Stringer", panickyStringer{}, "(T) ab"},
		{"float", 1.5, "1.5"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			v := gobspect.OpaqueValue{TypeName: "T", Raw: raw, Decoded: tt.decoded}
			assert.Equal(t, tt.want, gobspect.Format(v))
		})
	}
}
