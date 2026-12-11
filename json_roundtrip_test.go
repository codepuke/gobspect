package gobspect_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/codepuke/gobspect"
	"github.com/codepuke/gobspect/internal/jsoncheck"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// — A JSON reader for round trips ————————————————————————————————————————————

// fromJSON rebuilds the Value that ToJSON serialized as data. It reads
// every key ToJSON writes, markers included, so a round trip that preserves
// CanonicalKey and re-serializes to the same bytes shows the JSON lost
// nothing.
func fromJSON(tb testing.TB, data []byte) gobspect.Value {
	tb.Helper()
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var doc any
	require.NoError(tb, dec.Decode(&doc))
	v, err := valueFromJSON(doc)
	require.NoError(tb, err)
	return v
}

func valueFromJSON(x any) (gobspect.Value, error) {
	m, ok := x.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("node is %T, not an object", x)
	}
	switch m["kind"] {
	case "bool":
		return gobspect.BoolValue{V: m["v"].(bool)}, nil
	case "int":
		n, err := strconv.ParseInt(numberText(m["v"]), 10, 64)
		return gobspect.IntValue{V: n}, err
	case "uint":
		n, err := strconv.ParseUint(numberText(m["v"]), 10, 64)
		return gobspect.UintValue{V: n}, err
	case "float":
		return gobspect.FloatValue{V: floatFromJSON(m["v"])}, nil
	case "complex":
		return gobspect.ComplexValue{Real: floatFromJSON(m["real"]), Imag: floatFromJSON(m["imag"])}, nil
	case "string":
		s := m["v"].(string)
		if m["encoding"] == "base64" {
			s = unbase64(s)
		}
		return gobspect.StringValue{V: s}, nil
	case "bytes":
		return gobspect.BytesValue{V: []byte(unbase64(m["v"].(string)))}, nil
	case "nil":
		return gobspect.NilValue{}, nil
	case "interface":
		inner, err := valueFromJSON(m["value"])
		return gobspect.InterfaceValue{TypeName: nameFromJSON(m, "typeName"), Value: inner}, err
	case "opaque":
		ov := gobspect.OpaqueValue{
			TypeName:  nameFromJSON(m, "typeName"),
			GobTypeID: intFromJSON(m["typeId"]),
			Encoding:  gobspect.OpaqueEncoding(nameFromJSON(m, "encoding")),
			Raw:       []byte(unbase64(m["raw"].(string))),
			DecodedBy: nameFromJSON(m, "decodedBy"),
			Guessed:   m["guessed"] == true,
			DecodeErr: nameFromJSON(m, "decodeErr"),
			Decoded:   decodedFromJSON(m),
		}
		return ov, nil
	case "struct":
		sv := gobspect.StructValue{TypeName: nameFromJSON(m, "typeName"), GobTypeID: intFromJSON(m["typeId"])}
		for _, f := range m["fields"].([]any) {
			fm := f.(map[string]any)
			fv, err := valueFromJSON(fm["value"])
			if err != nil {
				return nil, err
			}
			sv.Fields = append(sv.Fields, gobspect.Field{Name: nameFromJSON(fm, "name"), Value: fv})
		}
		return sv, nil
	case "map":
		mv := gobspect.MapValue{
			TypeName: nameFromJSON(m, "typeName"), GobTypeID: intFromJSON(m["typeId"]),
			KeyType: nameFromJSON(m, "keyType"), ElemType: nameFromJSON(m, "elemType"),
			KeyTypeID: intFromJSON(m["keyTypeId"]), ElemTypeID: intFromJSON(m["elemTypeId"]),
		}
		for _, e := range m["entries"].([]any) {
			em := e.(map[string]any)
			k, err := valueFromJSON(em["key"])
			if err != nil {
				return nil, err
			}
			val, err := valueFromJSON(em["value"])
			if err != nil {
				return nil, err
			}
			mv.Entries = append(mv.Entries, gobspect.MapEntry{Key: k, Value: val})
		}
		return mv, nil
	case "slice", "array":
		var elems []gobspect.Value
		for _, e := range m["elems"].([]any) {
			ev, err := valueFromJSON(e)
			if err != nil {
				return nil, err
			}
			elems = append(elems, ev)
		}
		name, id := nameFromJSON(m, "typeName"), intFromJSON(m["typeId"])
		label, elemID := nameFromJSON(m, "elemType"), intFromJSON(m["elemTypeId"])
		if m["kind"] == "slice" {
			return gobspect.SliceValue{TypeName: name, GobTypeID: id, ElemType: label, ElemTypeID: elemID, Elems: elems}, nil
		}
		return gobspect.ArrayValue{TypeName: name, GobTypeID: id, ElemType: label, ElemTypeID: elemID, Len: intFromJSON(m["len"]), Elems: elems}, nil
	}
	return nil, fmt.Errorf("unknown kind %v", m["kind"])
}

// nameFromJSON reads the name under key, decoding it when its marker key
// says it is base64.
func nameFromJSON(m map[string]any, key string) string {
	s, _ := m[key].(string)
	if m[key+"Encoding"] == "base64" {
		return unbase64(s)
	}
	return s
}

func unbase64(s string) string {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// numberText returns a JSON number's text, or a large integer's string.
func numberText(x any) string {
	if n, ok := x.(json.Number); ok {
		return n.String()
	}
	return x.(string)
}

func intFromJSON(x any) int {
	n, err := strconv.Atoi(numberText(x))
	if err != nil {
		panic(err)
	}
	return n
}

func floatFromJSON(x any) float64 {
	switch x {
	case "NaN":
		return math.NaN()
	case "+Inf":
		return math.Inf(1)
	case "-Inf":
		return math.Inf(-1)
	}
	f, err := strconv.ParseFloat(numberText(x), 64)
	if err != nil {
		panic(err)
	}
	return f
}

// decodedFromJSON rebuilds an opaque's Decoded from the object m: a number
// of the Go type its "decodedType" marker names, whether it was written as
// a number, as a string ("NaN", or a large integer), or as null (a
// non-finite float under WithNonFiniteAsNull, rebuilt as NaN); otherwise a
// string, decoded from base64 under the "decodedEncoding" marker, a bool or
// nil.
func decodedFromJSON(m map[string]any) any {
	d := m["decoded"]
	goType, _ := m["decodedType"].(string)
	switch goType {
	case "":
		if s, ok := d.(string); ok && m["decodedEncoding"] == "base64" {
			return unbase64(s)
		}
		return d
	case "float32", "float64":
		f := math.NaN()
		if d != nil {
			f = floatFromJSON(d)
		}
		if goType == "float32" {
			return float32(f)
		}
		return f
	case "uint", "uint8", "uint16", "uint32", "uint64", "uintptr":
		u, err := strconv.ParseUint(numberText(d), 10, 64)
		if err != nil {
			panic(err)
		}
		return map[string]any{"uint": uint(u), "uint8": uint8(u), "uint16": uint16(u), "uint32": uint32(u),
			"uint64": u, "uintptr": uintptr(u)}[goType]
	}
	n, err := strconv.ParseInt(numberText(d), 10, 64)
	if err != nil {
		panic(err)
	}
	return map[string]any{"int": int(n), "int8": int8(n), "int16": int16(n), "int32": int32(n), "int64": n}[goType]
}

// assertJSONRoundTrip checks that ToJSON(v) is valid JSON from which v can
// be rebuilt exactly.
func assertJSONRoundTrip(t *testing.T, v gobspect.Value, opts ...gobspect.JSONOption) {
	t.Helper()
	out, err := gobspect.ToJSON(v, opts...)
	require.NoError(t, err)
	require.True(t, json.Valid(out), "invalid JSON: %s", out)
	back := fromJSON(t, out)
	assert.Equal(t, gobspect.CanonicalKey(v), gobspect.CanonicalKey(back), "structure changed: %s", out)
	again, err := gobspect.ToJSON(back, opts...)
	require.NoError(t, err)
	assert.Equal(t, string(out), string(again), "metadata changed")
}

// — Round trips ——————————————————————————————————————————————————————————————

// TestToJSON_RoundTripFixtures round-trips every value of every fixture and
// of the hostile streams that decode.
func TestToJSON_RoundTripFixtures(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("testdata/*.gob")
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			t.Parallel()
			data, err := os.ReadFile(f)
			require.NoError(t, err)
			vals, err := gobspect.New().Stream(bytes.NewReader(data)).Collect()
			require.NoError(t, err)
			for _, v := range vals {
				assertJSONRoundTrip(t, v)
				assertJSONRoundTrip(t, v, gobspect.WithLargeIntsAsStrings(true))
			}
		})
	}
}

// hostileNames is a set of names and strings JSON cannot carry as is, or
// that need escaping.
var hostileNames = []string{"", "plain", "\xff\xfe", "a\x00b", "<&>", "  ", "q\"uote\\", "\x1b[2J", "日本\xe6"}

// TestToJSON_RoundTripHostile round-trips hand-built values whose names,
// strings and decoded text hold invalid UTF-8 and characters that need
// escaping, along with extreme numbers.
func TestToJSON_RoundTripHostile(t *testing.T) {
	t.Parallel()
	var vals []gobspect.Value
	for _, s := range hostileNames {
		vals = append(vals,
			gobspect.StringValue{V: s},
			gobspect.BytesValue{V: []byte(s)},
			gobspect.InterfaceValue{TypeName: s, Value: gobspect.IntValue{V: 1}},
			gobspect.StructValue{TypeName: s, GobTypeID: 65, Fields: []gobspect.Field{{Name: s, Value: gobspect.StringValue{V: s}}}},
			gobspect.MapValue{TypeName: s, KeyType: s, ElemType: s, KeyTypeID: 6, ElemTypeID: 66, Entries: []gobspect.MapEntry{
				{Key: gobspect.StringValue{V: s}, Value: gobspect.BoolValue{V: true}},
			}},
			gobspect.SliceValue{TypeName: s, ElemType: s, ElemTypeID: 2, Elems: []gobspect.Value{gobspect.IntValue{V: -1}}},
			gobspect.ArrayValue{TypeName: s, ElemType: s, Len: 1, Elems: []gobspect.Value{gobspect.UintValue{V: 1}}},
			gobspect.OpaqueValue{TypeName: s, GobTypeID: 70, Encoding: gobspect.OpaqueEncoding(s), Raw: []byte(s),
				Decoded: s, DecodedBy: s, Guessed: true, DecodeErr: s},
		)
	}
	for _, n := range []int64{0, 1, -1, 1<<53 - 1, 1 << 53, -(1 << 53), math.MaxInt64, math.MinInt64} {
		vals = append(vals, gobspect.IntValue{V: n}, gobspect.OpaqueValue{Decoded: n})
	}
	for _, n := range []uint64{0, 1<<53 - 1, 1 << 53, math.MaxUint64} {
		vals = append(vals, gobspect.UintValue{V: n}, gobspect.OpaqueValue{Decoded: n})
	}
	// JSON spells every NaN "NaN", so only math.NaN's bits round-trip.
	for _, f := range []float64{0, math.Copysign(0, -1), 1e-7, 1e21, math.MaxFloat64, math.SmallestNonzeroFloat64, math.Inf(1)} {
		vals = append(vals, gobspect.FloatValue{V: f}, gobspect.ComplexValue{Real: f, Imag: -f})
	}
	vals = append(vals, gobspect.FloatValue{V: math.NaN()}, gobspect.ComplexValue{Real: math.NaN(), Imag: 1})
	// A decoded value of every type Decoded may hold, and strings that read
	// like the strings some numbers are written as.
	for _, d := range []any{int(-5), int8(-8), int16(16), int32(-32), uint(5), uint8(8), uint16(16), uint32(32), uintptr(7),
		float32(1.5), float32(0.1), float32(math.Inf(-1)), float32(math.NaN()), 0.1, math.Inf(1), math.NaN(), true, false,
		"NaN", "+Inf", "1.5", "18446744073709551615", "-9223372036854775808"} {
		vals = append(vals, gobspect.OpaqueValue{Decoded: d, DecodedBy: "d"})
	}
	for _, v := range vals {
		assertJSONRoundTrip(t, v)
		assertJSONRoundTrip(t, v, gobspect.WithLargeIntsAsStrings(true))
	}
}

// — The fixes ————————————————————————————————————————————————————————————————

// TestToJSON_DeepValues serializes values nested to the decoder's depth
// limit. ToJSON used to fail at about 3400 levels, because each level cost
// encoding/json three levels of its own 10000-level budget.
func TestToJSON_DeepValues(t *testing.T) {
	t.Parallel()
	list := func(depth int) gobspect.Value {
		var v gobspect.Value = gobspect.NilValue{}
		for i := range depth {
			v = gobspect.StructValue{TypeName: "Node", Fields: []gobspect.Field{
				{Name: "V", Value: gobspect.IntValue{V: int64(i)}},
				{Name: "Next", Value: v},
			}}
		}
		return v
	}
	out, err := gobspect.ToJSON(list(10_000))
	require.NoError(t, err)
	assert.True(t, jsoncheck.Valid(out), "invalid JSON")
	assert.Equal(t, 10_000, bytes.Count(out, []byte(`"Node"`)))

	// Indented output grows with the square of the depth; an empty indent
	// string keeps the line breaks but not the growth.
	out, err = gobspect.ToJSONIndent(list(10_000), "", "")
	require.NoError(t, err)
	assert.True(t, jsoncheck.Valid(out), "invalid indented JSON")
	assert.Equal(t, 10_000, bytes.Count(out, []byte(`"Node"`)))
}

// TestToJSON_DeepDecodedStream decodes a gob linked list deeper than the
// old limit, then serializes it.
func TestToJSON_DeepDecodedStream(t *testing.T) {
	t.Parallel()
	type node struct {
		V    int
		Next *node
	}
	var head *node
	for i := range 4000 {
		head = &node{V: i + 1, Next: head}
	}
	v := decodeFirst(t, head)
	out, err := gobspect.ToJSON(v)
	require.NoError(t, err)
	assert.True(t, jsoncheck.Valid(out))
	assert.Equal(t, 4000, bytes.Count(out, []byte(`"name":"V"`)))
}

// TestToJSON_InvalidUTF8Names checks that names JSON strings cannot carry
// are written as base64 with a marker key, instead of being replaced with
// U+FFFD.
func TestToJSON_InvalidUTF8Names(t *testing.T) {
	t.Parallel()
	bad := "T\xff"
	b64 := base64.StdEncoding.EncodeToString([]byte(bad))
	tests := []struct {
		name string
		v    gobspect.Value
		want []string
	}{
		{"struct and field", gobspect.StructValue{TypeName: bad, Fields: []gobspect.Field{{Name: bad, Value: gobspect.NilValue{}}}}, []string{
			`{"name":"` + b64 + `","nameEncoding":"base64","value":{"kind":"nil"}}`,
			`"typeName":"` + b64 + `","typeNameEncoding":"base64"}`,
		}},
		{"interface", gobspect.InterfaceValue{TypeName: bad, Value: gobspect.NilValue{}}, []string{
			`{"kind":"interface","typeName":"` + b64 + `","typeNameEncoding":"base64","value":{"kind":"nil"}}`,
		}},
		{"map labels", gobspect.MapValue{KeyType: bad, ElemType: bad}, []string{
			`"elemType":"` + b64 + `","elemTypeEncoding":"base64","elemTypeId":0,`,
			`"keyType":"` + b64 + `","keyTypeEncoding":"base64","keyTypeId":0,`,
		}},
		{"opaque", gobspect.OpaqueValue{TypeName: bad, DecodedBy: bad, DecodeErr: bad, Decoded: bad}, []string{
			`{"decodeErr":"` + b64 + `","decodeErrEncoding":"base64","decoded":"` + b64 +
				`","decodedBy":"` + b64 + `","decodedByEncoding":"base64","decodedEncoding":"base64",`,
			`"typeName":"` + b64 + `","typeNameEncoding":"base64"}`,
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			out, err := gobspect.ToJSON(tt.v)
			require.NoError(t, err)
			assert.NotContains(t, string(out), "�")
			for _, w := range tt.want {
				assert.Contains(t, string(out), w)
			}
			assertJSONRoundTrip(t, tt.v)
		})
	}
}

// TestToJSON_OpaqueDecodedMarker checks that a decoded string that is not
// valid UTF-8 carries a marker, so it cannot be mistaken for a decoded
// string that merely looks like base64, and that a valid one carries none.
func TestToJSON_OpaqueDecodedMarker(t *testing.T) {
	t.Parallel()
	invalid, err := gobspect.ToJSON(gobspect.OpaqueValue{Decoded: "\xff"})
	require.NoError(t, err)
	assert.Contains(t, string(invalid), `"decoded":"/w==","decodedEncoding":"base64"`)

	lookalike, err := gobspect.ToJSON(gobspect.OpaqueValue{Decoded: "/w=="})
	require.NoError(t, err)
	assert.Contains(t, string(lookalike), `"decoded":"/w==",`)
	assert.NotContains(t, string(lookalike), "decodedEncoding")
}

// TestToJSON_OpaqueDecodedNonFinite checks that a float decoded value
// follows WithNonFiniteAsNull. It used to be "NaN" whatever the option.
func TestToJSON_OpaqueDecodedNonFinite(t *testing.T) {
	t.Parallel()
	for _, d := range []any{math.NaN(), math.Inf(1), float32(math.Inf(-1))} {
		out, err := gobspect.ToJSON(gobspect.OpaqueValue{Decoded: d}, gobspect.WithNonFiniteAsNull(true))
		require.NoError(t, err)
		assert.Contains(t, string(out), `"decoded":null,`, "%v", d)

		out, err = gobspect.ToJSON(gobspect.OpaqueValue{Decoded: d})
		require.NoError(t, err)
		assert.Contains(t, string(out), fmt.Sprintf(`"decoded":%q,`, strings.Replace(fmt.Sprint(d), "Inf", "Inf", 1)))
	}
}

// TestToJSON_OpaqueDecodedType checks that a decoded number carries the
// "decodedType" marker, so that it never reads like a decoded string: a NaN
// float was written exactly as the string "NaN" was, and under
// WithLargeIntsAsStrings a large uint exactly as its digits were.
func TestToJSON_OpaqueDecodedType(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		decoded any
		opts    []gobspect.JSONOption
		want    string
	}{
		{"NaN", math.NaN(), nil, `"decoded":"NaN","decodedType":"float64",`},
		{"the string NaN", "NaN", nil, `"decoded":"NaN","encoding"`},
		{"infinity as null", float32(math.Inf(1)), []gobspect.JSONOption{gobspect.WithNonFiniteAsNull(true)},
			`"decoded":null,"decodedType":"float32",`},
		{"large uint as a string", uint64(math.MaxUint64), []gobspect.JSONOption{gobspect.WithLargeIntsAsStrings(true)},
			`"decoded":"18446744073709551615","decodedType":"uint64",`},
		{"the string of its digits", "18446744073709551615", []gobspect.JSONOption{gobspect.WithLargeIntsAsStrings(true)},
			`"decoded":"18446744073709551615","encoding"`},
		{"an int", int8(-3), nil, `"decoded":-3,"decodedType":"int8",`},
		{"a float that is an integer", 3.0, nil, `"decoded":3,"decodedType":"float64",`},
		{"a bool", true, nil, `"decoded":true,"encoding"`},
		{"nothing decoded", nil, nil, `"decoded":null,"encoding"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out, err := gobspect.ToJSON(gobspect.OpaqueValue{Decoded: tc.decoded}, tc.opts...)
			require.NoError(t, err)
			assert.Contains(t, string(out), tc.want)
		})
	}
}

// TestToJSON_LargeInts checks WithLargeIntsAsStrings: integers beyond
// ±(2^53-1) become strings, smaller ones stay numbers, and without the
// option every integer is a number.
func TestToJSON_LargeInts(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		v           gobspect.Value
		number, str string
	}{
		{"safe int", gobspect.IntValue{V: 1<<53 - 1}, `"v":9007199254740991}`, `"v":9007199254740991}`},
		{"unsafe int", gobspect.IntValue{V: 1 << 53}, `"v":9007199254740992}`, `"v":"9007199254740992"}`},
		{"safe negative", gobspect.IntValue{V: -(1<<53 - 1)}, `"v":-9007199254740991}`, `"v":-9007199254740991}`},
		{"min int64", gobspect.IntValue{V: math.MinInt64}, `"v":-9223372036854775808}`, `"v":"-9223372036854775808"}`},
		{"max uint64", gobspect.UintValue{V: math.MaxUint64}, `"v":18446744073709551615}`, `"v":"18446744073709551615"}`},
		{"opaque decoded", gobspect.OpaqueValue{Decoded: uint64(1 << 60)}, `"decoded":1152921504606846976,`, `"decoded":"1152921504606846976",`},
		{"float stays a number", gobspect.FloatValue{V: 1e20}, `"v":100000000000000000000}`, `"v":100000000000000000000}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			out, err := gobspect.ToJSON(tt.v)
			require.NoError(t, err)
			assert.Contains(t, string(out), tt.number)
			out, err = gobspect.ToJSON(tt.v, gobspect.WithLargeIntsAsStrings(true))
			require.NoError(t, err)
			assert.Contains(t, string(out), tt.str)
		})
	}
}

// TestToJSON_GoNilValues checks that a Go nil Value serializes as a nil
// node, as Unwrap and Format treat it. ToJSON used to fail on one.
func TestToJSON_GoNilValues(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		v    gobspect.Value
		want string
	}{
		{"root", nil, `{"kind":"nil"}`},
		{"interface", gobspect.InterfaceValue{TypeName: "T"}, `{"kind":"interface","typeName":"T","value":{"kind":"nil"}}`},
		{"field", gobspect.StructValue{Fields: []gobspect.Field{{Name: "F"}}},
			`{"fields":[{"name":"F","value":{"kind":"nil"}}],"kind":"struct","typeId":0,"typeName":""}`},
		{"element", gobspect.SliceValue{Elems: []gobspect.Value{nil}},
			`{"elemType":"","elemTypeId":0,"elems":[{"kind":"nil"}],"kind":"slice","typeId":0,"typeName":""}`},
		{"map key and value", gobspect.MapValue{Entries: []gobspect.MapEntry{{}}},
			`{"elemType":"","elemTypeId":0,"entries":[{"key":{"kind":"nil"},"value":{"kind":"nil"}}],"keyType":"","keyTypeId":0,"kind":"map","typeId":0,"typeName":""}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			out, err := gobspect.ToJSON(tt.v)
			require.NoError(t, err)
			assert.Equal(t, tt.want, string(out))
		})
	}
}

// TestToJSON_MatchesEncodingJSON checks that indentation, strings and floats
// come out exactly as encoding/json writes them.
func TestToJSON_MatchesEncodingJSON(t *testing.T) {
	t.Parallel()
	v := gobspect.StructValue{TypeName: "R", Fields: []gobspect.Field{
		{Name: "M", Value: gobspect.MapValue{KeyType: "string", ElemType: "int"}},
		{Name: "S", Value: gobspect.SliceValue{ElemType: "float", Elems: []gobspect.Value{
			gobspect.FloatValue{V: 1e-7}, gobspect.FloatValue{V: 123456789e15}, gobspect.FloatValue{V: -0.5},
		}}},
		{Name: "I", Value: gobspect.InterfaceValue{TypeName: "<b>&", Value: gobspect.StringValue{V: "a \x01\"\\\b\f\n\r\t"}}},
		{Name: "O", Value: gobspect.OpaqueValue{Decoded: float32(0.1), Raw: []byte{1, 2}}},
	}}
	compact, err := gobspect.ToJSON(v)
	require.NoError(t, err)
	var doc any
	require.NoError(t, json.Unmarshal(compact, &doc))
	want, err := json.Marshal(doc)
	require.NoError(t, err)
	assert.Equal(t, string(want), string(compact), "map key order, strings and numbers")

	for _, ind := range [][2]string{{"", "  "}, {"> ", "\t"}, {"", ""}} {
		got, err := gobspect.ToJSONIndent(v, ind[0], ind[1])
		require.NoError(t, err)
		var buf bytes.Buffer
		require.NoError(t, json.Indent(&buf, compact, ind[0], ind[1]))
		assert.Equal(t, buf.String(), string(got), "indent %q", ind)
	}
}

// FuzzToJSON_String checks string escaping against encoding/json.
func FuzzToJSON_String(f *testing.F) {
	for _, s := range hostileNames {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		out, err := gobspect.ToJSON(gobspect.StringValue{V: s})
		require.NoError(t, err)
		require.True(t, json.Valid(out))
		var back struct{ V, Encoding string }
		require.NoError(t, json.Unmarshal(out, &back))
		if back.Encoding == "base64" {
			back.V = unbase64(back.V)
		} else {
			want, err := json.Marshal(map[string]string{"kind": "string", "v": s})
			require.NoError(t, err)
			require.Equal(t, string(want), string(out))
		}
		require.Equal(t, s, back.V)
	})
}

// FuzzToJSON_Float checks float formatting against encoding/json.
func FuzzToJSON_Float(f *testing.F) {
	for _, x := range []float64{0, 1, -1.5, 1e-7, 1e-6, 1e21, 1e20, math.MaxFloat64, math.SmallestNonzeroFloat64, 123456789.125} {
		f.Add(x)
	}
	f.Fuzz(func(t *testing.T, x float64) {
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return
		}
		out, err := gobspect.ToJSON(gobspect.FloatValue{V: x})
		require.NoError(t, err)
		want, err := json.Marshal(map[string]any{"kind": "float", "v": x})
		require.NoError(t, err)
		require.Equal(t, string(want), string(out))

		out32, err := gobspect.ToJSON(gobspect.OpaqueValue{Decoded: float32(x)})
		require.NoError(t, err)
		want32, err := json.Marshal(float32(x))
		if err == nil { // float32(x) may overflow to ±Inf
			require.Contains(t, string(out32), `"decoded":`+string(want32)+",")
		}
	})
}

// — ToJSONTo —————————————————————————————————————————————————————————————————

// chunkWriter counts its writes and fails after limit bytes, if set.
type chunkWriter struct {
	buf    bytes.Buffer
	writes int
	limit  int
}

var errWriteLimit = errors.New("write limit")

func (w *chunkWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.limit > 0 && w.buf.Len()+len(p) > w.limit {
		return 0, errWriteLimit
	}
	return w.buf.Write(p)
}

func TestToJSONTo(t *testing.T) {
	t.Parallel()
	var elems []gobspect.Value
	for i := range 20_000 {
		elems = append(elems, gobspect.StringValue{V: strings.Repeat("x", i%50)})
	}
	v := gobspect.SliceValue{ElemType: "string", Elems: elems}
	want, err := gobspect.ToJSON(v)
	require.NoError(t, err)

	t.Run("streams the same bytes", func(t *testing.T) {
		t.Parallel()
		var w chunkWriter
		require.NoError(t, gobspect.ToJSONTo(&w, v))
		assert.Equal(t, string(want), w.buf.String())
		assert.Greater(t, w.writes, 1, "a large document is written in chunks")
	})
	t.Run("indent", func(t *testing.T) {
		t.Parallel()
		var w chunkWriter
		require.NoError(t, gobspect.ToJSONTo(&w, v, gobspect.WithJSONIndent("", "  ")))
		indented, err := gobspect.ToJSONIndent(v, "", "  ")
		require.NoError(t, err)
		assert.Equal(t, string(indented), w.buf.String())
	})
	t.Run("write error", func(t *testing.T) {
		t.Parallel()
		w := chunkWriter{limit: 1000}
		assert.ErrorIs(t, gobspect.ToJSONTo(&w, v), errWriteLimit)
	})
}

// maxWriter discards what it is given, recording the total and the largest
// single write.
type maxWriter struct{ total, max int }

func (w *maxWriter) Write(p []byte) (int, error) {
	w.total += len(p)
	w.max = max(w.max, len(p))
	return len(p), nil
}

// TestToJSONTo_DeepValuesStream checks that a deep value is written as it
// is produced. ToJSONTo flushed only when a node closed, so it held the
// whole opening text of a deep descent: a 9 KB stream nesting a slice type
// 9000 deep took 2.78 GB under gq -format json.
func TestToJSONTo_DeepValuesStream(t *testing.T) {
	t.Parallel()
	const flushSize = 32 << 10 // json.go's jsonFlushSize
	nest := func(depth int) gobspect.Value {
		var v gobspect.Value = gobspect.NilValue{}
		for range depth {
			v = gobspect.SliceValue{ElemType: "S", Elems: []gobspect.Value{v}}
		}
		return v
	}
	cases := []struct {
		name  string
		depth int
		opts  []gobspect.JSONOption
		// line is the longest line the output holds; a write may run a few
		// lines past the flush size.
		line int
	}{
		{"compact", 5000, nil, 0},
		{"indented", 1000, []gobspect.JSONOption{gobspect.WithJSONIndent("", "  ")}, 2 * 2 * 1000},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			v := nest(tc.depth)
			var w maxWriter
			require.NoError(t, gobspect.ToJSONTo(&w, v, tc.opts...))
			whole, err := gobspect.ToJSON(v, tc.opts...)
			require.NoError(t, err)
			assert.Equal(t, len(whole), w.total)
			assert.Greater(t, w.total, 8*flushSize, "the test value is too small to tell")
			assert.LessOrEqual(t, w.max, flushSize+4*tc.line+256)
		})
	}
}
