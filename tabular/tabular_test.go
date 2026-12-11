package tabular_test

import (
	"bytes"
	"encoding/csv"
	"encoding/gob"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/codepuke/gobspect"
	"github.com/codepuke/gobspect/tabular"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// — CellString tests —————————————————————————————————————————————————————————

func TestCellStringScalars(t *testing.T) {
	tests := []struct {
		name string
		v    gobspect.Value
		want string
	}{
		{"string", gobspect.StringValue{V: "hello"}, "hello"},
		{"int", gobspect.IntValue{V: 42}, "42"},
		{"negative int", gobspect.IntValue{V: -7}, "-7"},
		{"uint", gobspect.UintValue{V: 99}, "99"},
		{"float", gobspect.FloatValue{V: 3.14}, "3.14"},
		{"integer-valued float", gobspect.FloatValue{V: 2}, "2.0"},
		{"NaN", gobspect.FloatValue{V: math.NaN()}, "NaN"},
		{"complex positive imag", gobspect.ComplexValue{Real: 1.5, Imag: 2}, "(1.5+2i)"},
		{"complex negative imag", gobspect.ComplexValue{Real: 1.5, Imag: -2}, "(1.5-2i)"},
		{"bool true", gobspect.BoolValue{V: true}, "true"},
		{"bool false", gobspect.BoolValue{V: false}, "false"},
		{"nil", gobspect.NilValue{}, ""},
		{"bytes", gobspect.BytesValue{V: []byte{0xca, 0xfe}}, "cafe"},
		{"bytes empty", gobspect.BytesValue{V: []byte{}}, "[]"},
		{"string kept raw", gobspect.StringValue{V: "a\x1bb"}, "a\x1bb"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tabular.CellString(tt.v))
		})
	}
}

func TestCellStringComplexTypes(t *testing.T) {
	tests := []struct {
		name string
		v    gobspect.Value
		want string
	}{
		{"struct", gobspect.StructValue{TypeName: "Foo"}, "(struct)"},
		{"slice", gobspect.SliceValue{ElemType: "int"}, "(slice)"},
		{"array", gobspect.ArrayValue{ElemType: "int"}, "(array)"},
		{"map", gobspect.MapValue{KeyType: "string", ElemType: "int"}, "(map)"},
		{"opaque raw", gobspect.OpaqueValue{TypeName: "T", Raw: []byte{1, 2}}, "(T) 0102"},
		{"opaque decoded string", gobspect.OpaqueValue{TypeName: "time.Time", Decoded: "2024-01-01T00:00:00Z"}, "2024-01-01T00:00:00Z"},
		{"opaque decoded int", gobspect.OpaqueValue{TypeName: "big.Int", Decoded: 42}, "42"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tabular.CellString(tt.v))
		})
	}
}

func TestCellStringInterfaceUnwrap(t *testing.T) {
	iv := gobspect.InterfaceValue{
		TypeName: "MyType",
		Value:    gobspect.StringValue{V: "inner"},
	}
	assert.Equal(t, "inner", tabular.CellString(iv))
}

// TestPrinter_InterfaceWrappedBytesHonorFormat verifies that a []byte behind an
// interface-typed field still respects the configured bytes format and
// truncation, rather than falling through to unconditional hex.
func TestPrinter_InterfaceWrappedBytesHonorFormat(t *testing.T) {
	var buf bytes.Buffer
	p := tabular.NewPrinter(&buf, tabular.WithDelimiter(','),
		tabular.WithBytesFormat(gobspect.BytesBase64))

	sv := gobspect.StructValue{Fields: []gobspect.Field{
		{Name: "Blob", Value: gobspect.InterfaceValue{
			TypeName: "[]uint8",
			Value:    gobspect.BytesValue{V: []byte{0xca, 0xfe}},
		}},
	}}
	require.NoError(t, p.WriteValue(sv))
	require.NoError(t, p.Flush())

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	require.Len(t, lines, 2)
	assert.Equal(t, "yv4=", lines[1], "interface-wrapped bytes must use the base64 format, not hex")
}

// TestPrinter_NestedInterfaceUnwrap verifies that every interface layer is
// peeled, not just the outermost one: a struct behind two wrappers still
// becomes a struct row, and bytes behind two wrappers still honor the
// configured format.
func TestPrinter_NestedInterfaceUnwrap(t *testing.T) {
	wrap2 := func(v gobspect.Value) gobspect.Value {
		return gobspect.InterfaceValue{TypeName: "outer", Value: gobspect.InterfaceValue{TypeName: "inner", Value: v}}
	}

	var buf bytes.Buffer
	p := tabular.NewPrinter(&buf, tabular.WithBytesFormat(gobspect.BytesBase64))
	row := gobspect.StructValue{Fields: []gobspect.Field{
		{Name: "Name", Value: gobspect.StringValue{V: "alice"}},
		{Name: "Blob", Value: wrap2(gobspect.BytesValue{V: []byte{0xca, 0xfe}})},
	}}
	require.NoError(t, p.WriteValue(wrap2(row)))
	require.NoError(t, p.Flush())

	assert.Equal(t, "Name,Blob\nalice,yv4=\n", buf.String())
	assert.Equal(t, "inner", tabular.CellString(wrap2(gobspect.StringValue{V: "inner"})))
	assert.Empty(t, tabular.CellString(gobspect.InterfaceValue{TypeName: "nil"}), "a nil interface is an empty cell")
}

// — Printer tests ————————————————————————————————————————————————————————————

func TestPrinterCSVStruct(t *testing.T) {
	var buf bytes.Buffer
	p := tabular.NewPrinter(&buf, tabular.WithDelimiter(','), tabular.WithBytesFormat(gobspect.BytesHex), tabular.WithMaxBytes(64))

	sv := gobspect.StructValue{
		Fields: []gobspect.Field{
			{Name: "SKU", Value: gobspect.StringValue{V: "ABC-123"}},
			{Name: "Price", Value: gobspect.IntValue{V: 42}},
		},
	}

	require.NoError(t, p.WriteValue(sv))
	require.NoError(t, p.Flush())

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	require.Len(t, lines, 2, "should have header + 1 data row")
	assert.Equal(t, "SKU,Price", lines[0])
	assert.Equal(t, "ABC-123,42", lines[1])
}

func TestPrinterTSV(t *testing.T) {
	var buf bytes.Buffer
	p := tabular.NewPrinter(&buf, tabular.WithFormat(tabular.TSV), tabular.WithBytesFormat(gobspect.BytesHex), tabular.WithMaxBytes(64))

	sv := gobspect.StructValue{
		Fields: []gobspect.Field{
			{Name: "A", Value: gobspect.StringValue{V: "x"}},
			{Name: "B", Value: gobspect.IntValue{V: 1}},
		},
	}

	require.NoError(t, p.WriteValue(sv))
	p.Flush()

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	require.Len(t, lines, 2)
	assert.Equal(t, "A\tB", lines[0])
	assert.Equal(t, "x\t1", lines[1])
}

// TestPrinterTSVEscaping pins the TSV dialect: no CSV quoting ever, and the
// four special characters inside a cell become backslash escapes, so each
// record stays on one line with exactly one tab per column boundary.
func TestPrinterTSVEscaping(t *testing.T) {
	tests := []struct {
		name string
		cell string
		want string
	}{
		{name: "quotes stay literal", cell: `say "hi"`, want: `say "hi"`},
		{name: "comma needs no quoting", cell: "a,b", want: "a,b"},
		{name: "leading space needs no quoting", cell: " x", want: " x"},
		{name: "tab", cell: "a\tb", want: `a\tb`},
		{name: "newline", cell: "a\nb", want: `a\nb`},
		{name: "carriage return", cell: "a\r\nb", want: `a\r\nb`},
		{name: "backslash", cell: `C:\dir`, want: `C:\\dir`},
		{name: "escape sequence text is not double-escaped", cell: `\t`, want: `\\t`},
		{name: "escape", cell: "a\x1b[2Jb", want: `a\x1b[2Jb`},
		{name: "bell and NUL", cell: "\x07\x00", want: `\x07\x00`},
		{name: "DEL", cell: "a\x7f", want: `a\x7f`},
		{name: "C1 control", cell: "a\u009bb", want: `a\xc2\x9bb`},
		{name: "invalid UTF-8", cell: "a\x9bb", want: `a\x9bb`},
		{name: "printable unicode", cell: "Größe ✓", want: "Größe ✓"},
		{name: "empty", cell: "", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			p := tabular.NewPrinter(&buf, tabular.WithFormat(tabular.TSV))
			require.NoError(t, p.WriteValue(gobspect.StructValue{Fields: []gobspect.Field{
				{Name: "Key", Value: gobspect.StringValue{V: "k"}},
				{Name: "Val", Value: gobspect.StringValue{V: tt.cell}},
			}}))
			require.NoError(t, p.Flush())
			assert.Equal(t, "Key\tVal\nk\t"+tt.want+"\n", buf.String())
		})
	}
}

// TestPrinterEscapesControlCharacters checks that no cell, header or data,
// carries a terminal escape sequence in either dialect. Field names and
// strings both come from the untrusted stream.
func TestPrinterEscapesControlCharacters(t *testing.T) {
	row := gobspect.StructValue{TypeName: "T", Fields: []gobspect.Field{
		{Name: "A\x1b]0;pwn\x07", Value: gobspect.StringValue{V: "x\x1b[2Jy"}},
		{Name: "B", Value: gobspect.OpaqueValue{TypeName: "Txt", Decoded: "p\x9bq"}},
		{Name: "C", Value: gobspect.StringValue{V: "two\nlines"}},
	}}
	tests := []struct {
		name   string
		format tabular.Format
		want   string
	}{
		{"csv", tabular.CSV, "A\\x1b]0;pwn\\x07,B,C\nx\\x1b[2Jy,p\\x9bq,\"two\nlines\"\n"},
		{"tsv", tabular.TSV, "A\\x1b]0;pwn\\x07\tB\tC\nx\\x1b[2Jy\tp\\x9bq\ttwo\\nlines\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			p := tabular.NewPrinter(&buf, tabular.WithFormat(tt.format))
			require.NoError(t, p.WriteValue(row))
			require.NoError(t, p.Flush())
			assert.Equal(t, tt.want, buf.String())
			assert.NotContains(t, buf.String(), "\x1b")
			assert.NotContains(t, buf.String(), "\x07")
		})
	}
}

// TestPrinterTSVIgnoresDelimiter verifies WithDelimiter only shapes CSV.
func TestPrinterTSVIgnoresDelimiter(t *testing.T) {
	var buf bytes.Buffer
	p := tabular.NewPrinter(&buf, tabular.WithFormat(tabular.TSV), tabular.WithDelimiter(';'))
	require.NoError(t, p.WriteValue(gobspect.StructValue{Fields: []gobspect.Field{
		{Name: "A", Value: gobspect.StringValue{V: "x;y"}},
		{Name: "B", Value: gobspect.IntValue{V: 1}},
	}}))
	require.NoError(t, p.Flush())
	assert.Equal(t, "A\tB\nx;y\t1\n", buf.String())
}

// TestPrinterCSVTabDelimiterStillQuotes documents the CSV-with-tabs dialect
// that WithDelimiter('\t') selects, distinct from TSV.
func TestPrinterCSVTabDelimiterStillQuotes(t *testing.T) {
	var buf bytes.Buffer
	p := tabular.NewPrinter(&buf, tabular.WithDelimiter('\t'))
	require.NoError(t, p.WriteValue(gobspect.StringValue{V: `say "hi"`}))
	require.NoError(t, p.Flush())
	assert.Equal(t, "value\n\"say \"\"hi\"\"\"\n", buf.String())
}

// TestPrinterTSVPartition verifies the partition separator is a bare blank
// line in TSV too.
func TestPrinterTSVPartition(t *testing.T) {
	var buf bytes.Buffer
	p := tabular.NewPrinter(&buf, tabular.WithFormat(tabular.TSV), tabular.WithHeterogeneousMode(tabular.HeterogeneousPartition))
	require.NoError(t, p.WriteValue(gobspect.StructValue{GobTypeID: 65, Fields: []gobspect.Field{{Name: "A", Value: gobspect.IntValue{V: 1}}}}))
	require.NoError(t, p.WriteValue(gobspect.StructValue{GobTypeID: 66, Fields: []gobspect.Field{{Name: "B", Value: gobspect.StringValue{V: "x\ty"}}}}))
	require.NoError(t, p.Flush())
	assert.Equal(t, "A\n1\n\nB\nx\\ty\n", buf.String())
}

// failWriter fails every write with err.
type failWriter struct{ err error }

func (f failWriter) Write([]byte) (int, error) { return 0, f.err }

// TestPrinterWriteErrors verifies both dialects surface the sink's write
// error from Flush.
func TestPrinterWriteErrors(t *testing.T) {
	sentinel := errors.New("disk full")
	for _, f := range []tabular.Format{tabular.CSV, tabular.TSV} {
		p := tabular.NewPrinter(failWriter{err: sentinel}, tabular.WithFormat(f))
		require.NoError(t, p.WriteValue(gobspect.StringValue{V: "x"}), "rows are buffered until Flush")
		assert.ErrorIs(t, p.Flush(), sentinel, "format %d", f)
	}
}

// TestPrinterFormulaGuard pins the opt-in CSV-injection neutralizer.
func TestPrinterFormulaGuard(t *testing.T) {
	tests := []struct {
		name string
		cell string
		want string
	}{
		{name: "equals", cell: "=HYPERLINK(\"http://x\")", want: "'=HYPERLINK(\"http://x\")"},
		{name: "plus formula", cell: "+1+cmd|' /C calc'!A0", want: "'+1+cmd|' /C calc'!A0"},
		{name: "minus formula", cell: "-2+3", want: "'-2+3"},
		{name: "at", cell: "@SUM(A1)", want: "'@SUM(A1)"},
		{name: "leading tab", cell: "\t=1", want: "'\t=1"},
		{name: "leading carriage return", cell: "\r=1", want: "'\r=1"},
		{name: "lone minus", cell: "-", want: "'-"},
		{name: "negative infinity is not a plain number", cell: "-Inf", want: "'-Inf"},
		{name: "negative int untouched", cell: "-5", want: "-5"},
		{name: "signed float untouched", cell: "+1.5e3", want: "+1.5e3"},
		{name: "negative fraction untouched", cell: "-.25", want: "-.25"},
		{name: "plain text untouched", cell: "hello", want: "hello"},
		{name: "inner equals untouched", cell: "a=b", want: "a=b"},
		{name: "empty untouched", cell: "", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			p := tabular.NewPrinter(&buf, tabular.WithFormulaGuard(true), tabular.WithNoHeaders(true))
			require.NoError(t, p.WriteValue(gobspect.StringValue{V: tt.cell}))
			require.NoError(t, p.Flush())

			rows, err := csv.NewReader(strings.NewReader(buf.String())).ReadAll()
			require.NoError(t, err)
			require.Len(t, rows, 1)
			assert.Equal(t, []string{tt.want}, rows[0])
		})
	}
}

// TestPrinterFormulaGuardHeadersAndDefault verifies headers are guarded too
// (field names come from the untrusted stream), the header slice is not
// mutated between rows, and the guard is off by default.
func TestPrinterFormulaGuardHeadersAndDefault(t *testing.T) {
	row := func(name string) gobspect.StructValue {
		return gobspect.StructValue{GobTypeID: 65, Fields: []gobspect.Field{
			{Name: "=evil", Value: gobspect.StringValue{V: name}},
		}}
	}

	var guarded bytes.Buffer
	p := tabular.NewPrinter(&guarded, tabular.WithFormat(tabular.TSV), tabular.WithFormulaGuard(true),
		tabular.WithHeterogeneousMode(tabular.HeterogeneousUnion))
	require.NoError(t, p.WriteValue(row("@a")))
	require.NoError(t, p.WriteValue(row("b")))
	require.NoError(t, p.Flush())
	assert.Equal(t, "'=evil\n'@a\nb\n", guarded.String())

	var plain bytes.Buffer
	p = tabular.NewPrinter(&plain, tabular.WithFormat(tabular.TSV))
	require.NoError(t, p.WriteValue(row("@a")))
	require.NoError(t, p.Flush())
	assert.Equal(t, "=evil\n@a\n", plain.String())
}

func TestPrinterNoHeaders(t *testing.T) {
	var buf bytes.Buffer
	p := tabular.NewPrinter(&buf, tabular.WithDelimiter(','), tabular.WithNoHeaders(true), tabular.WithBytesFormat(gobspect.BytesHex), tabular.WithMaxBytes(64))

	sv := gobspect.StructValue{
		Fields: []gobspect.Field{
			{Name: "SKU", Value: gobspect.StringValue{V: "X"}},
		},
	}

	require.NoError(t, p.WriteValue(sv))
	p.Flush()

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	require.Len(t, lines, 1, "no header, just 1 data row")
	assert.Equal(t, "X", lines[0])
}

func TestPrinterNonStruct(t *testing.T) {
	var buf bytes.Buffer
	p := tabular.NewPrinter(&buf, tabular.WithDelimiter(','), tabular.WithBytesFormat(gobspect.BytesHex), tabular.WithMaxBytes(64))

	require.NoError(t, p.WriteValue(gobspect.StringValue{V: "hello"}))
	require.NoError(t, p.WriteValue(gobspect.IntValue{V: 42}))
	p.Flush()

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	require.Len(t, lines, 3)
	assert.Equal(t, "value", lines[0])
	assert.Equal(t, "hello", lines[1])
	assert.Equal(t, "42", lines[2])
}

func TestPrinterMultipleStructs(t *testing.T) {
	var buf bytes.Buffer
	p := tabular.NewPrinter(&buf, tabular.WithDelimiter(','), tabular.WithBytesFormat(gobspect.BytesHex), tabular.WithMaxBytes(64))

	sv1 := gobspect.StructValue{
		Fields: []gobspect.Field{
			{Name: "Name", Value: gobspect.StringValue{V: "Alice"}},
			{Name: "Age", Value: gobspect.IntValue{V: 30}},
		},
	}
	sv2 := gobspect.StructValue{
		Fields: []gobspect.Field{
			{Name: "Name", Value: gobspect.StringValue{V: "Bob"}},
			{Name: "Age", Value: gobspect.IntValue{V: 25}},
		},
	}

	require.NoError(t, p.WriteValue(sv1))
	require.NoError(t, p.WriteValue(sv2))
	p.Flush()

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	require.Len(t, lines, 3)
	assert.Equal(t, "Name,Age", lines[0])
	assert.Equal(t, "Alice,30", lines[1])
	assert.Equal(t, "Bob,25", lines[2])
}

func TestPrinterCSVQuotesCommas(t *testing.T) {
	var buf bytes.Buffer
	p := tabular.NewPrinter(&buf, tabular.WithDelimiter(','), tabular.WithBytesFormat(gobspect.BytesHex), tabular.WithMaxBytes(64))

	sv := gobspect.StructValue{
		Fields: []gobspect.Field{
			{Name: "Note", Value: gobspect.StringValue{V: "hello, world"}},
		},
	}

	require.NoError(t, p.WriteValue(sv))
	p.Flush()

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	require.Len(t, lines, 2)
	assert.Equal(t, "Note", lines[0])
	assert.Equal(t, `"hello, world"`, lines[1])
}

func TestPrinterNonStructNoHeaders(t *testing.T) {
	var buf bytes.Buffer
	p := tabular.NewPrinter(&buf, tabular.WithDelimiter(','), tabular.WithNoHeaders(true), tabular.WithBytesFormat(gobspect.BytesHex), tabular.WithMaxBytes(64))

	require.NoError(t, p.WriteValue(gobspect.IntValue{V: 7}))
	p.Flush()

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	require.Len(t, lines, 1, "just 1 data row, no header")
	assert.Equal(t, "7", lines[0])
}

// TestPrinterCSVSingleEmptyCellRoundTrips is the regression test for a
// one-column CSV row whose cell is empty: encoding/csv wrote it as an empty
// line, which CSV readers skip, so the row went missing. Every row of every
// shape must read back through encoding/csv.
func TestPrinterCSVSingleEmptyCellRoundTrips(t *testing.T) {
	t.Parallel()
	one := func(name string, v gobspect.Value) gobspect.Value {
		return gobspect.StructValue{TypeName: gobspect.ProjectionTypeName, Fields: []gobspect.Field{{Name: name, Value: v}}}
	}
	tests := []struct {
		name   string
		opts   []tabular.Option
		values []gobspect.Value
		want   [][]string
	}{
		{
			name:   "scalars",
			values: []gobspect.Value{gobspect.StringValue{V: ""}, gobspect.StringValue{V: "x"}, gobspect.StringValue{V: ""}},
			want:   [][]string{{"value"}, {""}, {"x"}, {""}},
		},
		{
			name:   "scalars without headers",
			opts:   []tabular.Option{tabular.WithNoHeaders(true)},
			values: []gobspect.Value{gobspect.StringValue{V: ""}, gobspect.StringValue{V: ""}},
			want:   [][]string{{""}, {""}},
		},
		{
			name:   "one-column projection with empty and missing cells",
			values: []gobspect.Value{one("A", gobspect.StringValue{V: ""}), one("A", gobspect.StringValue{V: "y"}), one("A", gobspect.NilValue{})},
			want:   [][]string{{"A"}, {""}, {"y"}, {""}},
		},
		{
			name:   "an empty header",
			values: []gobspect.Value{one("", gobspect.StringValue{V: "z"})},
			want:   [][]string{{""}, {"z"}},
		},
		{
			name:   "formula guard",
			opts:   []tabular.Option{tabular.WithFormulaGuard(true), tabular.WithNoHeaders(true)},
			values: []gobspect.Value{gobspect.StringValue{V: ""}, gobspect.StringValue{V: "=1"}},
			want:   [][]string{{""}, {"'=1"}},
		},
		{
			name:   "union mode buffers until Flush",
			opts:   []tabular.Option{tabular.WithHeterogeneousMode(tabular.HeterogeneousUnion)},
			values: []gobspect.Value{one("A", gobspect.StringValue{V: ""}), one("A", gobspect.StringValue{V: "u"})},
			want:   [][]string{{"A"}, {""}, {"u"}},
		},
		{
			name:   "two columns are unaffected",
			values: []gobspect.Value{gobspect.StructValue{TypeName: gobspect.ProjectionTypeName, Fields: []gobspect.Field{{Name: "A"}, {Name: "B"}}}},
			want:   [][]string{{"A", "B"}, {"", ""}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			p := tabular.NewPrinter(&buf, tc.opts...)
			for _, v := range tc.values {
				require.NoError(t, p.WriteValue(v))
			}
			require.NoError(t, p.Flush())
			rows, err := csv.NewReader(strings.NewReader(buf.String())).ReadAll()
			require.NoError(t, err)
			assert.Equal(t, tc.want, rows, "%q", buf.String())
		})
	}

	t.Run("a lone empty cell is quoted, other rows unchanged", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		p := tabular.NewPrinter(&buf, tabular.WithNoHeaders(true))
		for _, s := range []string{"a", "", "b"} {
			require.NoError(t, p.WriteValue(gobspect.StringValue{V: s}))
		}
		require.NoError(t, p.Flush())
		assert.Equal(t, "a\n\"\"\nb\n", buf.String())
	})
}

// TestPrinterCSVSingleEmptyCellWriteError checks that a write error while
// writing a quoted empty cell is reported, by Flush at the latest.
func TestPrinterCSVSingleEmptyCellWriteError(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("disk full")
	p := tabular.NewPrinter(failWriter{sentinel}, tabular.WithNoHeaders(true))
	for range 5000 { // more than one buffer's worth
		if err := p.WriteValue(gobspect.StringValue{V: ""}); err != nil {
			require.ErrorIs(t, err, sentinel)
			return
		}
	}
	assert.ErrorIs(t, p.Flush(), sentinel)
}

// — Stream-backed printer tests ——————————————————————————————————————————————

type tabularPoint struct {
	X int
	Y int
	Z int
}

type tabularOrder struct {
	ID    int
	Total float64
}

func gobEncodeTabular(tb testing.TB, vals ...any) *bytes.Buffer {
	tb.Helper()
	var buf bytes.Buffer
	enc := gob.NewEncoder(&buf)
	for _, v := range vals {
		require.NoError(tb, enc.Encode(v))
	}
	return &buf
}

func TestPrinter_SparseStructsFromSameType(t *testing.T) {
	buf := gobEncodeTabular(t,
		tabularPoint{X: 1, Y: 2 /* Z: 0 */},
		tabularPoint{X: 3, Y: 4, Z: 5},
	)

	ins := gobspect.New()
	stream := ins.Stream(buf)

	var out bytes.Buffer
	p := tabular.NewPrinter(&out, tabular.WithDelimiter(','), tabular.WithStream(stream), tabular.WithBytesFormat(gobspect.BytesHex), tabular.WithMaxBytes(64))

	for v, err := range stream.Values() {
		require.NoError(t, err)
		require.NoError(t, p.WriteValue(v))
	}
	require.NoError(t, p.Flush())

	r := csv.NewReader(strings.NewReader(out.String()))
	rows, err := r.ReadAll()
	require.NoError(t, err)
	require.Len(t, rows, 3, "header + 2 data rows")

	header := rows[0]
	assert.Equal(t, []string{"X", "Y", "Z"}, header, "header must use type-definition order")

	assert.Equal(t, "1", rows[1][0])
	assert.Equal(t, "2", rows[1][1])
	assert.Equal(t, "", rows[1][2], "omitted zero field must be empty string")

	assert.Equal(t, "3", rows[2][0])
	assert.Equal(t, "4", rows[2][1])
	assert.Equal(t, "5", rows[2][2])

	for i, row := range rows[1:] {
		assert.Len(t, row, len(header), "row %d must have %d columns", i+1, len(header))
	}
}

func TestPrinter_HeterogeneousStructTypesRejected(t *testing.T) {
	buf := gobEncodeTabular(t,
		tabularPoint{X: 1, Y: 2, Z: 3},
		tabularOrder{ID: 7, Total: 9.99},
	)

	ins := gobspect.New()
	stream := ins.Stream(buf)

	var out bytes.Buffer
	p := tabular.NewPrinter(&out, tabular.WithDelimiter(','), tabular.WithStream(stream), tabular.WithBytesFormat(gobspect.BytesHex), tabular.WithMaxBytes(64), tabular.WithHeterogeneousMode(tabular.HeterogeneousReject))

	var writeErr error
	for v, err := range stream.Values() {
		require.NoError(t, err)
		if writeErr = p.WriteValue(v); writeErr != nil {
			break
		}
	}
	require.Error(t, writeErr, "heterogeneous types must produce an error")
	assert.Contains(t, writeErr.Error(), "projection", "error must mention projection as the escape hatch")
}

func TestPrinter_HeterogeneousTypesAllowedWithProjection(t *testing.T) {
	sv1 := gobspect.StructValue{
		TypeName: gobspect.ProjectionTypeName,
		Fields: []gobspect.Field{
			{Name: "Name", Value: gobspect.StringValue{V: "Alice"}},
			{Name: "Score", Value: gobspect.IntValue{V: 99}},
		},
	}
	sv2 := gobspect.StructValue{
		TypeName: gobspect.ProjectionTypeName,
		Fields: []gobspect.Field{
			{Name: "Name", Value: gobspect.StringValue{V: "Bob"}},
			{Name: "Score", Value: gobspect.IntValue{V: 42}},
		},
	}

	var out bytes.Buffer
	p := tabular.NewPrinter(&out, tabular.WithDelimiter(','), tabular.WithBytesFormat(gobspect.BytesHex), tabular.WithMaxBytes(64))
	require.NoError(t, p.WriteValue(sv1))
	require.NoError(t, p.WriteValue(sv2))
	p.Flush()

	r := csv.NewReader(strings.NewReader(out.String()))
	rows, err := r.ReadAll()
	require.NoError(t, err)
	require.Len(t, rows, 3, "header + 2 data rows")
	assert.Equal(t, []string{"Name", "Score"}, rows[0])
	assert.Equal(t, []string{"Alice", "99"}, rows[1])
	assert.Equal(t, []string{"Bob", "42"}, rows[2])
}

func TestPrinter_BytesRespectsFormat(t *testing.T) {
	payload := []byte{0xde, 0xad, 0xbe, 0xef, 0x00, 0x01}

	tests := []struct {
		name     string
		format   gobspect.BytesFormat
		maxBytes int
		want     string
	}{
		{"hex default no truncation", gobspect.BytesHex, 0, "deadbeef0001"},
		{"hex truncated to 3 bytes", gobspect.BytesHex, 3, "deadbe…"},
		{"base64", gobspect.BytesBase64, 0, "3q2+7wAB"},
		{"literal", gobspect.BytesLiteral, 0, "[]byte{0xde, 0xad, 0xbe, 0xef, 0x00, 0x01}"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			p := tabular.NewPrinter(&buf, tabular.WithDelimiter(','), tabular.WithBytesFormat(tt.format), tabular.WithMaxBytes(tt.maxBytes))

			sv := gobspect.StructValue{
				Fields: []gobspect.Field{
					{Name: "Data", Value: gobspect.BytesValue{V: payload}},
				},
			}
			require.NoError(t, p.WriteValue(sv))
			require.NoError(t, p.Flush())

			r := csv.NewReader(strings.NewReader(buf.String()))
			rows, err := r.ReadAll()
			require.NoError(t, err)
			require.Len(t, rows, 2, "header + 1 data row")
			assert.Equal(t, "Data", rows[0][0], "header cell")
			assert.Equal(t, tt.want, rows[1][0], "data cell")
		})
	}
}

// — Heterogeneous mode tests —————————————————————————————————————————————————

func makePoint(typeID int, x, y, z int) gobspect.StructValue {
	return gobspect.StructValue{
		TypeName:  "tabularPoint",
		GobTypeID: typeID,
		Fields: []gobspect.Field{
			{Name: "X", Value: gobspect.IntValue{V: int64(x)}},
			{Name: "Y", Value: gobspect.IntValue{V: int64(y)}},
			{Name: "Z", Value: gobspect.IntValue{V: int64(z)}},
		},
	}
}

func makeOrder(typeID int, id int, total float64) gobspect.StructValue {
	return gobspect.StructValue{
		TypeName:  "tabularOrder",
		GobTypeID: typeID,
		Fields: []gobspect.Field{
			{Name: "ID", Value: gobspect.IntValue{V: int64(id)}},
			{Name: "Total", Value: gobspect.FloatValue{V: total}},
		},
	}
}

func TestPrinter_FirstWins(t *testing.T) {
	var buf bytes.Buffer
	p := tabular.NewPrinter(&buf, tabular.WithDelimiter(','))

	require.NoError(t, p.WriteValue(makePoint(100, 1, 2, 3)))
	require.NoError(t, p.WriteValue(makeOrder(200, 7, 9.99)))
	require.NoError(t, p.WriteValue(makePoint(100, 4, 5, 6)))
	require.NoError(t, p.Flush())

	r := csv.NewReader(strings.NewReader(buf.String()))
	rows, err := r.ReadAll()
	require.NoError(t, err)
	require.Len(t, rows, 3, "header + 2 point rows; order row must be dropped")
	assert.Equal(t, []string{"X", "Y", "Z"}, rows[0])
	assert.Equal(t, []string{"1", "2", "3"}, rows[1])
	assert.Equal(t, []string{"4", "5", "6"}, rows[2])
}

func TestPrinter_Reject(t *testing.T) {
	var buf bytes.Buffer
	p := tabular.NewPrinter(&buf, tabular.WithDelimiter(','), tabular.WithHeterogeneousMode(tabular.HeterogeneousReject))

	require.NoError(t, p.WriteValue(makePoint(100, 1, 2, 3)))
	err := p.WriteValue(makeOrder(200, 7, 9.99))
	require.Error(t, err, "second type must return an error in Reject mode")
	assert.Contains(t, err.Error(), "tabularOrder")
	assert.Contains(t, err.Error(), "tabularPoint")
}

func TestPrinter_Union(t *testing.T) {
	var buf bytes.Buffer
	p := tabular.NewPrinter(&buf, tabular.WithDelimiter(','), tabular.WithHeterogeneousMode(tabular.HeterogeneousUnion))

	require.NoError(t, p.WriteValue(makePoint(100, 1, 2, 3)))
	require.NoError(t, p.WriteValue(makeOrder(200, 7, 9.99)))
	require.NoError(t, p.WriteValue(makePoint(100, 4, 5, 6)))
	require.NoError(t, p.Flush())

	// Union output must be one rectangular table: a single header carrying the
	// union of all columns, and every row padded with empty cells for columns
	// its type lacks. encoding/csv's Reader enforces the rectangle.
	r := csv.NewReader(&buf)
	rows, err := r.ReadAll()
	require.NoError(t, err, "union output must be rectangular CSV")
	require.Len(t, rows, 4, "header + 3 rows")
	assert.Equal(t, []string{"X", "Y", "Z", "ID", "Total"}, rows[0])
	assert.Equal(t, []string{"1", "2", "3", "", ""}, rows[1])
	assert.Equal(t, []string{"", "", "", "7", "9.99"}, rows[2])
	assert.Equal(t, []string{"4", "5", "6", "", ""}, rows[3])
}

func TestPrinter_Partition(t *testing.T) {
	var buf bytes.Buffer
	p := tabular.NewPrinter(&buf, tabular.WithDelimiter(','), tabular.WithHeterogeneousMode(tabular.HeterogeneousPartition))

	require.NoError(t, p.WriteValue(makePoint(100, 1, 2, 3)))
	require.NoError(t, p.WriteValue(makePoint(100, 4, 5, 6)))
	require.NoError(t, p.WriteValue(makeOrder(200, 7, 9.99)))
	require.NoError(t, p.WriteValue(makeOrder(200, 8, 19.50)))
	require.NoError(t, p.Flush())

	output := buf.String()

	assert.Contains(t, output, "\n\n", "blank line must separate the two tables")

	sections := strings.Split(strings.TrimRight(output, "\n"), "\n\n")
	require.Len(t, sections, 2, "output must have exactly two sections separated by a blank line")

	s1Lines := strings.Split(strings.TrimSpace(sections[0]), "\n")
	require.Len(t, s1Lines, 3, "first section: header + 2 rows")
	assert.Equal(t, "X,Y,Z", s1Lines[0])
	assert.Equal(t, "1,2,3", s1Lines[1])
	assert.Equal(t, "4,5,6", s1Lines[2])

	s2Lines := strings.Split(strings.TrimSpace(sections[1]), "\n")
	require.Len(t, s2Lines, 3, "second section: header + 2 rows")
	assert.Equal(t, "ID,Total", s2Lines[0])
	assert.Equal(t, "7,9.99", s2Lines[1])
	assert.Equal(t, "8,19.5", s2Lines[2])
}

func TestProjectionBypassesHeteroCheck(t *testing.T) {
	modes := []struct {
		name string
		mode tabular.HeterogeneousMode
	}{
		{"first wins", tabular.HeterogeneousFirstWins},
		{"reject", tabular.HeterogeneousReject},
		{"union", tabular.HeterogeneousUnion},
		{"partition", tabular.HeterogeneousPartition},
	}

	for _, mm := range modes {
		t.Run(mm.name, func(t *testing.T) {
			sv1 := gobspect.StructValue{
				TypeName: gobspect.ProjectionTypeName,
				Fields: []gobspect.Field{
					{Name: "Name", Value: gobspect.StringValue{V: "Alice"}},
					{Name: "Score", Value: gobspect.IntValue{V: 99}},
				},
			}
			sv2 := gobspect.StructValue{
				TypeName: gobspect.ProjectionTypeName,
				Fields: []gobspect.Field{
					{Name: "Name", Value: gobspect.StringValue{V: "Bob"}},
					{Name: "Score", Value: gobspect.IntValue{V: 42}},
				},
			}

			var out bytes.Buffer
			p := tabular.NewPrinter(&out, tabular.WithDelimiter(','), tabular.WithHeterogeneousMode(mm.mode))
			require.NoError(t, p.WriteValue(sv1), "first projection row must not error")
			require.NoError(t, p.WriteValue(sv2), "second projection row must not error")
			require.NoError(t, p.Flush())

			r := csv.NewReader(strings.NewReader(out.String()))
			rows, err := r.ReadAll()
			require.NoError(t, err)
			require.GreaterOrEqual(t, len(rows), 3, "must have at least header + 2 data rows")
		})
	}
}

func TestPrinterHeterogeneousModeAccessor(t *testing.T) {
	var out bytes.Buffer

	p := tabular.NewPrinter(&out)
	assert.Equal(t, tabular.HeterogeneousFirstWins, p.HeterogeneousMode(), "default mode")

	p = tabular.NewPrinter(&out, tabular.WithHeterogeneousMode(tabular.HeterogeneousPartition))
	assert.Equal(t, tabular.HeterogeneousPartition, p.HeterogeneousMode())
}
