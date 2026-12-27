package gobspect

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The tests in this file check that the JSON forms of type information,
// Stats and Schema keep names that are not valid UTF-8 apart, as ToJSON
// does: encoding/json replaces each invalid byte with U+FFFD, so distinct
// names used to collapse into one.

// b64 is the standard base64 encoding of s.
func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

// invalidNamesStream defines struct type 65, named "T\xff", with int
// fields "\xff" and "\xfe", and sends one value with both fields set.
func invalidNamesStream() []byte {
	common := structBody(fieldEntry(1, gobStr("T\xff")), fieldEntry(2, gobInt(65)))
	f1 := structBody(fieldEntry(1, gobStr("\xff")), fieldEntry(2, gobInt(2)))
	f2 := structBody(fieldEntry(1, gobStr("\xfe")), fieldEntry(2, gobInt(2)))
	fields := append(gobUint(2), f1...)
	fields = append(fields, f2...)
	structT := structBody(fieldEntry(1, common), fieldEntry(2, fields))
	def := append(gobInt(-65), structBody(fieldEntry(3, structT))...)
	val := append(gobInt(65), gobUint(1)...)
	val = append(val, gobInt(1)...)
	val = append(val, gobUint(1)...)
	val = append(val, gobInt(2)...)
	val = append(val, gobUint(0)...)
	return append(frame(def), frame(val)...)
}

func TestStatsJSON_InvalidUTF8Names(t *testing.T) {
	t.Parallel()
	st, err := New().Stream(bytes.NewReader(invalidNamesStream())).Stats()
	require.NoError(t, err)
	require.Len(t, st.ByType, 1)
	require.Len(t, st.ByType[0].FieldPresence, 2)

	out, err := st.JSON()
	require.NoError(t, err)
	require.True(t, json.Valid(out), "%s", out)
	var got struct {
		ByType []map[string]any `json:"byType"`
	}
	require.NoError(t, json.Unmarshal(out, &got))
	require.Len(t, got.ByType, 1)
	ts := got.ByType[0]
	assert.Equal(t, b64("T\xff"), ts["name"])
	assert.Equal(t, "base64", ts["nameEncoding"])
	assert.NotContains(t, ts, "fieldPresence", "no field name is valid UTF-8")
	assert.Equal(t, map[string]any{b64("\xff"): 1.0, b64("\xfe"): 1.0}, ts["fieldPresenceBase64"])

	var back Stats
	require.NoError(t, json.Unmarshal(out, &back))
	assert.Equal(t, *st, back, "the JSON reads back to the same Stats")
}

// TestStatsJSON_MixedFieldNames checks that valid field names stay in
// fieldPresence, and that fieldPresenceBase64 appears only when needed.
func TestStatsJSON_MixedFieldNames(t *testing.T) {
	t.Parallel()
	st := Stats{ByType: []TypeStats{
		{TypeID: 65, Name: "A", Kind: TypeStruct, ValueCount: 2, FieldPresence: map[string]int{"X": 2, "\xff": 1}},
		{TypeID: 66, Name: "B", Kind: TypeStruct, ValueCount: 1, FieldPresence: map[string]int{"Y": 1}},
	}}
	out, err := st.JSON()
	require.NoError(t, err)
	assert.Contains(t, string(out), `"name":"A","kind":"struct","valueCount":2,"bodyBytes":0,"fieldPresence":{"X":2},"fieldPresenceBase64":{"/w==":1}}`)
	assert.Contains(t, string(out), `"name":"B","kind":"struct","valueCount":1,"bodyBytes":0,"fieldPresence":{"Y":1}}`)
	var back Stats
	require.NoError(t, json.Unmarshal(out, &back))
	assert.Equal(t, st, back)
}

func TestTypesJSON_InvalidUTF8Names(t *testing.T) {
	t.Parallel()
	s := New().Stream(bytes.NewReader(invalidNamesStream()))
	_, err := s.Collect()
	require.NoError(t, err)
	types := append(s.Types(), TypeInfo{
		ID: 66, Name: "[]T\xff", Kind: TypeSlice, Elem: &TypeRef{ID: 65, Name: "T\xff"},
	})

	out, err := json.Marshal(types)
	require.NoError(t, err)
	require.True(t, json.Valid(out), "%s", out)
	assert.JSONEq(t, `[
		{"id":65,"name":"`+b64("T\xff")+`","nameEncoding":"base64","kind":"struct","fields":[
			{"name":"`+b64("\xff")+`","nameEncoding":"base64","typeId":2},
			{"name":"`+b64("\xfe")+`","nameEncoding":"base64","typeId":2}
		]},
		{"id":66,"name":"`+b64("[]T\xff")+`","nameEncoding":"base64","kind":"slice",
			"elem":{"id":65,"name":"`+b64("T\xff")+`","nameEncoding":"base64"}}
	]`, string(out))

	var back []TypeInfo
	require.NoError(t, json.Unmarshal(out, &back))
	assert.Equal(t, types, back, "the JSON reads back to the same types")
}

func TestTypeInfoJSON_RejectsBadEncoding(t *testing.T) {
	t.Parallel()
	for _, doc := range []string{
		`{"id":65,"name":"x","nameEncoding":"hex","kind":"struct"}`,
		`{"id":65,"name":"!!","nameEncoding":"base64","kind":"struct"}`,
	} {
		var ti TypeInfo
		assert.Error(t, json.Unmarshal([]byte(doc), &ti), doc)
	}
}

func TestSchemaJSON_InvalidUTF8Names(t *testing.T) {
	t.Parallel()
	schema := FormatSchema([]TypeInfo{
		{ID: 65, Name: "T\xff", Kind: TypeStruct, Fields: []FieldInfo{
			{Name: "\xff", TypeID: 2}, {Name: "\xfe", TypeID: 2}, {Name: "Self", TypeID: 67},
		}},
		{ID: 66, Name: "L\xfe", Kind: TypeSlice, Elem: &TypeRef{ID: 65}},
		{ID: 67, Name: "O\xff", Kind: TypeGobEncoder},
	})
	out, err := schema.JSON()
	require.NoError(t, err)
	require.True(t, json.Valid(out), "%s", out)
	assert.JSONEq(t, `[
		{"name":"`+b64("L\xfe")+`","nameEncoding":"base64","id":66,"kind":"slice",
			"target":"`+b64("[]T\xff")+`","targetEncoding":"base64"},
		{"name":"`+b64("O\xff")+`","nameEncoding":"base64","id":67,"kind":"gob-encoder","annotation":"GobEncoder"},
		{"name":"`+b64("T\xff")+`","nameEncoding":"base64","id":65,"kind":"struct","fields":[
			{"name":"`+b64("\xff")+`","nameEncoding":"base64","type":"int"},
			{"name":"`+b64("\xfe")+`","nameEncoding":"base64","type":"int"},
			{"name":"Self","type":"`+b64("O\xff")+`","typeEncoding":"base64","annotation":"GobEncoder"}
		]}
	]`, string(out))

	indented, err := schema.JSONIndent("", "  ")
	require.NoError(t, err)
	assert.JSONEq(t, string(out), string(indented))
}

// TestSchemaJSON_InvalidUTF8Annotation checks the marker for an
// annotation, which a hand-built Schema can hold.
func TestSchemaJSON_InvalidUTF8Annotation(t *testing.T) {
	t.Parallel()
	schema := &Schema{Types: []TypeDecl{
		{Name: "O", Kind: TypeGobEncoder, Annotation: "A\xff"},
		{Name: "S", Kind: TypeStruct, Fields: []FieldDecl{{Name: "F", Type: "O", Annotation: "A\xfe"}}},
	}}
	out, err := schema.JSON()
	require.NoError(t, err)
	assert.Contains(t, string(out), `"annotation":"`+b64("A\xff")+`","annotationEncoding":"base64"`)
	assert.Contains(t, string(out), `"annotation":"`+b64("A\xfe")+`","annotationEncoding":"base64"`)
}
