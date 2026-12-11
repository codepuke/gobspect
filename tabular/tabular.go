// Package tabular writes gobspect.Value nodes as CSV or TSV rows.
package tabular

import (
	"bufio"
	"encoding/csv"
	"encoding/hex"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/codepuke/gobspect"
	"github.com/codepuke/gobspect/query"
)

// HeterogeneousMode controls what the Printer does when a row with a different
// struct type arrives after the first row has locked the schema.
type HeterogeneousMode int

const (
	// HeterogeneousFirstWins silently drops rows whose type differs from the
	// first row's type.
	HeterogeneousFirstWins HeterogeneousMode = iota

	// HeterogeneousReject returns an error when a row with a different type
	// arrives after the schema has been locked.
	HeterogeneousReject

	// HeterogeneousUnion collects the union of all column names and emits one
	// rectangular table: every row receives empty cells for columns its type
	// lacks. Because the final column set is unknown until the last row, union
	// output is buffered and written on [Printer.Flush] rather than streamed.
	HeterogeneousUnion

	// HeterogeneousPartition emits a blank line followed by a new header row
	// whenever the struct type changes, then continues with the new type's schema.
	HeterogeneousPartition
)

// ParseHeterogeneousMode converts a string to a HeterogeneousMode constant.
// Accepts "first", "reject", "union", or "partition" (case-insensitive).
// An empty string maps to HeterogeneousFirstWins. Returns (HeterogeneousFirstWins, false)
// for unrecognised values.
func ParseHeterogeneousMode(s string) (HeterogeneousMode, bool) {
	switch strings.ToLower(s) {
	case "", "first":
		return HeterogeneousFirstWins, true
	case "reject":
		return HeterogeneousReject, true
	case "union":
		return HeterogeneousUnion, true
	case "partition":
		return HeterogeneousPartition, true
	default:
		return HeterogeneousFirstWins, false
	}
}

// Format selects the dialect a [Printer] writes.
type Format int

const (
	// CSV is comma-separated values in the RFC 4180 style of encoding/csv: a
	// cell containing the delimiter, a double quote, CR or LF (or starting
	// with a space) is wrapped in double quotes, and embedded quotes are
	// doubled. [WithDelimiter] changes the delimiter.
	CSV Format = iota

	// TSV is tab-separated values with no quoting at all. Inside a cell, a
	// tab, newline, carriage return or backslash is written as the
	// two-character escape \t, \n, \r or \\ respectively (the PostgreSQL text
	// format convention, compatible with the IANA text/tab-separated-values
	// registration, which forbids tabs and newlines in fields). Every record
	// is therefore exactly one line, and every tab is a column separator.
	// [WithDelimiter] does not apply.
	TSV
)

// tsvEscaper applies the TSV cell escapes in a single pass, so the backslash
// an escape introduces is never itself escaped again.
var tsvEscaper = strings.NewReplacer(`\`, `\\`, "\t", `\t`, "\n", `\n`, "\r", `\r`)

// Option is a functional option for [NewPrinter].
type Option func(*Printer)

// WithFormat selects the output dialect: [CSV] (the default) or [TSV].
func WithFormat(f Format) Option {
	return func(p *Printer) { p.format = f }
}

// WithDelimiter sets the [CSV] column delimiter (default ','). It has no
// effect on [TSV] output, which always separates columns with a tab and
// never quotes. To write CSV-quoted, tab-delimited output instead, combine
// the CSV format with WithDelimiter('\t').
func WithDelimiter(r rune) Option {
	return func(p *Printer) { p.delimiter = r }
}

// WithFormulaGuard, when b is true, neutralizes cells that a spreadsheet
// would evaluate as a formula ("CSV injection"): a cell starting with '=',
// '+', '-', '@', a tab or a carriage return gets a leading single quote, so
// =HYPERLINK(...) is written as '=HYPERLINK(...). Header cells are guarded
// too, since field names come from the untrusted stream. Cells that are
// plain decimal numbers, such as -5 or +1.5e3, are left alone: spreadsheets
// read them as numbers, not formulas.
//
// The guard is off by default because it alters data: enable it when the
// output may be opened in a spreadsheet, and leave it off when the output
// feeds a program that needs the exact cell text.
func WithFormulaGuard(b bool) Option {
	return func(p *Printer) { p.formulaGuard = b }
}

// WithNoHeaders suppresses the header row when b is true.
func WithNoHeaders(b bool) Option {
	return func(p *Printer) { p.noHeaders = b }
}

// WithHeterogeneousMode sets the heterogeneous-type handling mode.
func WithHeterogeneousMode(m HeterogeneousMode) Option {
	return func(p *Printer) { p.heteroMode = m }
}

// WithBytesFormat sets the rendering format for BytesValue cells.
func WithBytesFormat(f gobspect.BytesFormat) Option {
	return func(p *Printer) { p.bytesFormat = f }
}

// WithMaxBytes sets the byte-slice truncation limit (0 = no limit).
func WithMaxBytes(n int) Option {
	return func(p *Printer) { p.maxBytes = n }
}

// WithStream sets the [gobspect.Stream] used for canonical type-definition
// lookups. When nil, column order falls back to the struct's own Fields slice.
func WithStream(s *gobspect.Stream) Option {
	return func(p *Printer) { p.stream = s }
}

// Printer writes gobspect.Value nodes as CSV or TSV rows; see [Format] for
// the quoting and escaping rules of each dialect.
//
// Column order is determined by the canonical type definition for the first
// struct received, looked up via stream.TypeByID. For projection structs
// (TypeName == query.ProjectionTypeName), the struct's own fields define the
// column order, and heterogeneous source types are accepted without error.
//
// When structs of a locked type arrive with fewer fields than the header (gob
// sparse encoding omits zero-value fields), the missing columns are emitted as
// empty strings so every row has the same column count as the header.
//
// The behavior when structs of a different type arrive is controlled by
// [HeterogeneousMode]. Note that [HeterogeneousUnion] buffers all rows and
// writes them on [Printer.Flush], because the full column set is not known
// until the last row; the other modes stream row-by-row.
type Printer struct {
	w            rowWriter
	format       Format
	delimiter    rune
	formulaGuard bool
	stream       *gobspect.Stream
	noHeaders    bool
	headerDone   bool
	headers      []string

	heteroMode   HeterogeneousMode
	lockedTypeID int
	hasLock      bool
	lockedName   string
	lockedScalar bool // table locked to single-column scalar rows

	projMode    bool
	rowCount    int
	bytesFormat gobspect.BytesFormat
	maxBytes    int

	// HeterogeneousUnion state: rows buffered until Flush, keyed by column.
	headerSet map[string]bool
	unionRows []map[string]string
}

// NewPrinter creates a Printer that writes to out.
// Defaults: CSV with a comma delimiter, headers on, HeterogeneousFirstWins,
// BytesHex, no truncation.
func NewPrinter(out io.Writer, opts ...Option) *Printer {
	p := &Printer{
		delimiter:   ',',
		bytesFormat: gobspect.BytesHex,
	}
	for _, o := range opts {
		o(p)
	}
	if p.format == TSV {
		p.w = &tsvWriter{w: bufio.NewWriter(out)}
	} else {
		cw := csv.NewWriter(out)
		cw.Comma = p.delimiter
		p.w = cw
	}
	return p
}

// writeRow writes one record, applying the formula guard when enabled. The
// guard rewrites a copy, never the caller's slice: p.headers is reused.
func (p *Printer) writeRow(cells []string) error {
	if p.formulaGuard {
		guarded := make([]string, len(cells))
		for i, c := range cells {
			guarded[i] = guardFormula(c)
		}
		cells = guarded
	}
	return p.w.Write(cells)
}

// guardFormula prefixes a single quote to a cell a spreadsheet would
// evaluate as a formula; see [WithFormulaGuard].
func guardFormula(cell string) string {
	if cell == "" || !strings.ContainsRune("=+-@\t\r", rune(cell[0])) || isPlainNumber(cell) {
		return cell
	}
	return "'" + cell
}

// isPlainNumber reports whether s is a signed decimal number such as -5,
// +0.25 or -1.5e+06: digits, at most one point and an optional exponent,
// nothing else. Spreadsheets read these as numbers rather than formulas.
func isPlainNumber(s string) bool {
	if strings.Trim(s, "0123456789+-.eE") != "" {
		return false // letters (Inf, NaN, hex), spaces, operators
	}
	_, err := strconv.ParseFloat(s, 64)
	return err == nil
}

// rowWriter is the record-level writer behind a Printer; *csv.Writer
// satisfies it, and tsvWriter implements the TSV dialect.
type rowWriter interface {
	Write(record []string) error
	Flush()
	Error() error
}

// tsvWriter writes unquoted, backslash-escaped TSV records. Like csv.Writer
// it buffers output until Flush, and reports the first write error from
// Write, Flush or Error.
type tsvWriter struct {
	w   *bufio.Writer
	err error
}

func (t *tsvWriter) Write(record []string) error {
	if t.err != nil {
		return t.err
	}
	for i, cell := range record {
		if i > 0 {
			t.w.WriteByte('\t') // bufio errors are sticky; checked below
		}
		tsvEscaper.WriteString(t.w, cell)
	}
	t.err = t.w.WriteByte('\n')
	return t.err
}

func (t *tsvWriter) Flush() {
	if err := t.w.Flush(); err != nil && t.err == nil {
		t.err = err
	}
}

func (t *tsvWriter) Error() error { return t.err }

// HeterogeneousMode reports the printer's configured heterogeneous-type
// handling mode.
func (p *Printer) HeterogeneousMode() HeterogeneousMode {
	return p.heteroMode
}

// cellString converts a single Value to a flat string for a CSV cell,
// respecting the printer's configured bytes format and truncation limit.
// Interface wrappers are unwrapped through every nested layer, so a []byte
// behind an `any` field still honors the configured format.
func (p *Printer) cellString(v gobspect.Value) string {
	v = gobspect.Unwrap(v)
	if bv, ok := v.(gobspect.BytesValue); ok {
		return gobspect.FormatBytes(bv.V, p.bytesFormat, p.maxBytes)
	}
	return CellString(v)
}

// WriteValue writes a single Value as a tabular row. On the first call it also
// emits a header row (unless WithNoHeaders was set). Interface wrappers are
// unwrapped through every nested layer first.
func (p *Printer) WriteValue(v gobspect.Value) error {
	v = gobspect.Unwrap(v)

	sv, isStruct := v.(gobspect.StructValue)
	if isStruct {
		return p.writeStructRow(sv)
	}
	return p.writeScalarRow(v)
}

// writeStructRow writes header (on first call) and a field-per-column row.
func (p *Printer) writeStructRow(sv gobspect.StructValue) error {
	p.rowCount++

	if sv.TypeName == query.ProjectionTypeName {
		if !p.headerDone {
			p.headerDone = true
			p.projMode = true
			p.headers = fieldNames(sv.Fields)
			if !p.noHeaders {
				if err := p.writeRow(p.headers); err != nil {
					return err
				}
			}
		}
		return p.writeRow(p.cellStrings(sv.Fields))
	}

	if p.heteroMode == HeterogeneousUnion {
		p.addColumns(p.canonicalHeaders(sv))
		cells := make(map[string]string, len(sv.Fields))
		for _, f := range sv.Fields {
			cells[f.Name] = p.cellString(f.Value)
		}
		p.unionRows = append(p.unionRows, cells)
		return nil
	}

	if !p.headerDone {
		p.headerDone = true
		p.hasLock = true
		p.lockedTypeID = sv.GobTypeID
		p.lockedName = p.typeName(sv.GobTypeID, sv.TypeName)

		p.headers = p.canonicalHeaders(sv)
		if !p.noHeaders {
			if err := p.writeRow(p.headers); err != nil {
				return err
			}
		}
		return p.writeRow(p.sparseRow(sv))
	}

	if p.hasLock && (p.lockedScalar || (sv.GobTypeID != 0 && sv.GobTypeID != p.lockedTypeID)) {
		incomingName := p.typeName(sv.GobTypeID, sv.TypeName)
		switch p.heteroMode {
		case HeterogeneousFirstWins:
			return nil

		case HeterogeneousReject:
			return fmt.Errorf("row %d has type %q but table is locked to %q; use a field projection like '.Items.*.Field1,Field2' to unify columns",
				p.rowCount, incomingName, p.lockedName)

		case HeterogeneousPartition:
			// An empty record is a bare newline in both dialects.
			if err := p.writeRow(nil); err != nil {
				return err
			}
			p.lockedTypeID = sv.GobTypeID
			p.lockedName = incomingName
			p.lockedScalar = false
			p.headers = p.canonicalHeaders(sv)
			if !p.noHeaders {
				if err := p.writeRow(p.headers); err != nil {
					return err
				}
			}
			return p.writeRow(p.sparseRow(sv))
		}
	}

	return p.writeRow(p.sparseRow(sv))
}

// addColumns extends p.headers with any names not already present, in first-
// appearance order. Used by HeterogeneousUnion.
func (p *Printer) addColumns(cols []string) {
	if p.headerSet == nil {
		p.headerSet = make(map[string]bool, len(p.headers)+len(cols))
		for _, h := range p.headers {
			p.headerSet[h] = true
		}
	}
	for _, name := range cols {
		if !p.headerSet[name] {
			p.headerSet[name] = true
			p.headers = append(p.headers, name)
		}
	}
}

// canonicalHeaders returns the header slice for sv. It tries TypeByID first
// for definition-order fields; falls back to the struct's own Fields.
func (p *Printer) canonicalHeaders(sv gobspect.StructValue) []string {
	if p.stream != nil && sv.GobTypeID != 0 {
		if ti, ok := p.stream.TypeByID(sv.GobTypeID); ok && len(ti.Fields) > 0 {
			names := make([]string, len(ti.Fields))
			for i, f := range ti.Fields {
				names[i] = f.Name
			}
			return names
		}
	}
	return fieldNames(sv.Fields)
}

// typeName returns the human-readable type name for a type ID, using TypeByID
// when available, falling back to fallback.
func (p *Printer) typeName(id int, fallback string) string {
	if p.stream != nil {
		if ti, ok := p.stream.TypeByID(id); ok && ti.Name != "" {
			return ti.Name
		}
	}
	return fallback
}

// sparseRow builds a row in header order, filling empty strings for absent fields.
func (p *Printer) sparseRow(sv gobspect.StructValue) []string {
	byName := make(map[string]gobspect.Value, len(sv.Fields))
	for _, f := range sv.Fields {
		byName[f.Name] = f.Value
	}
	row := make([]string, len(p.headers))
	for i, name := range p.headers {
		if v, ok := byName[name]; ok {
			row[i] = p.cellString(v)
		}
	}
	return row
}

// writeScalarRow writes a single-column "value" row for non-struct values.
// Scalar rows participate in heterogeneous-mode handling like any other row
// type: mixing them into a struct-locked table would otherwise produce
// ragged output that encoding/csv consumers reject.
func (p *Printer) writeScalarRow(v gobspect.Value) error {
	p.rowCount++

	if p.heteroMode == HeterogeneousUnion {
		p.addColumns([]string{"value"})
		p.unionRows = append(p.unionRows, map[string]string{"value": p.cellString(v)})
		return nil
	}

	if !p.headerDone {
		p.headerDone = true
		p.hasLock = true
		p.lockedScalar = true
		p.lockedName = "(scalar)"
		p.headers = []string{"value"}
		if !p.noHeaders {
			if err := p.writeRow(p.headers); err != nil {
				return err
			}
		}
		return p.writeRow([]string{p.cellString(v)})
	}

	if p.hasLock && !p.lockedScalar {
		switch p.heteroMode {
		case HeterogeneousFirstWins:
			return nil

		case HeterogeneousReject:
			return fmt.Errorf("row %d is a scalar but table is locked to %q; use a field projection to unify columns",
				p.rowCount, p.lockedName)

		case HeterogeneousPartition:
			if err := p.writeRow(nil); err != nil {
				return err
			}
			p.lockedScalar = true
			p.lockedTypeID = 0
			p.lockedName = "(scalar)"
			p.headers = []string{"value"}
			if !p.noHeaders {
				if err := p.writeRow(p.headers); err != nil {
					return err
				}
			}
		}
	}

	return p.writeRow([]string{p.cellString(v)})
}

// Flush writes any rows buffered by [HeterogeneousUnion] as one rectangular
// table, then flushes the underlying writer and returns any write error.
func (p *Printer) Flush() error {
	if len(p.unionRows) > 0 {
		if !p.noHeaders && !p.headerDone {
			p.headerDone = true
			if err := p.writeRow(p.headers); err != nil {
				return err
			}
		}
		for _, cells := range p.unionRows {
			row := make([]string, len(p.headers))
			for i, h := range p.headers {
				row[i] = cells[h]
			}
			if err := p.writeRow(row); err != nil {
				return err
			}
		}
		p.unionRows = nil
	}
	p.w.Flush()
	return p.w.Error()
}

// fieldNames extracts field names from a Fields slice.
func fieldNames(fields []gobspect.Field) []string {
	names := make([]string, len(fields))
	for i, f := range fields {
		names[i] = f.Name
	}
	return names
}

// cellStrings converts a Fields slice to a row of cell strings using the
// printer's configured bytes format.
func (p *Printer) cellStrings(fields []gobspect.Field) []string {
	row := make([]string, len(fields))
	for i, f := range fields {
		row[i] = p.cellString(f.Value)
	}
	return row
}

// CellString converts a single Value to a flat string suitable for a CSV cell.
// BytesValue is rendered as lowercase hex. Complex nested types are squashed to
// descriptive placeholders. Use [Printer.WriteValue] for format-aware rendering
// of bytes (respecting the configured [BytesFormat] and max-bytes limit).
func CellString(v gobspect.Value) string {
	switch v := v.(type) {
	case gobspect.StringValue:
		return v.V
	case gobspect.IntValue:
		return fmt.Sprintf("%d", v.V)
	case gobspect.UintValue:
		return fmt.Sprintf("%d", v.V)
	case gobspect.FloatValue:
		return fmt.Sprintf("%g", v.V)
	case gobspect.ComplexValue:
		// %g already carries a sign for -x and ±Inf; only prefix '+' when
		// the rendered imaginary part has none (matches gobspect.Format).
		im := fmt.Sprintf("%g", v.Imag)
		if im[0] != '+' && im[0] != '-' {
			im = "+" + im
		}
		return fmt.Sprintf("(%g%si)", v.Real, im)
	case gobspect.BoolValue:
		if v.V {
			return "true"
		}
		return "false"
	case gobspect.NilValue:
		return ""
	case gobspect.BytesValue:
		return hex.EncodeToString(v.V)
	case gobspect.OpaqueValue:
		if v.Decoded != nil {
			if s, ok := v.Decoded.(string); ok {
				return s
			}
			return fmt.Sprint(v.Decoded)
		}
		return "(opaque)"
	case gobspect.InterfaceValue:
		return CellString(gobspect.Unwrap(v))
	case gobspect.StructValue:
		return "(struct)"
	case gobspect.SliceValue:
		return "(slice)"
	case gobspect.ArrayValue:
		return "(array)"
	case gobspect.MapValue:
		return "(map)"
	default:
		return fmt.Sprintf("%v", v)
	}
}
