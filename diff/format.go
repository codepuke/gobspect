package diff

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"iter"
	"strings"
	"unicode/utf8"

	"github.com/codepuke/gobspect"
	"github.com/codepuke/gobspect/internal/escape"
)

// FormatOption configures how Format, FormatTo, and FormatStream render a
// Delta. The zero-value configuration is plain text with no color.
type FormatOption func(*formatConfig)

type formatConfig struct {
	color ColorScheme
}

// WithColor wraps added, removed, header, and stream-index lines with the
// given ColorScheme. Pass [ANSIColorScheme] for terminal-ready colors.
func WithColor(cs ColorScheme) FormatOption {
	return func(cfg *formatConfig) { cfg.color = cs }
}

func buildConfig(opts []FormatOption) *formatConfig {
	cfg := &formatConfig{}
	for _, o := range opts {
		o(cfg)
	}
	return cfg
}

// Format renders a Delta as a multi-line text diff. Each added element is
// prefixed with "+", each removed with "-", and each changed leaf shows the
// before line then the after line. Composite deltas descend into children
// with indentation. Pass [WithColor] to enable terminal coloring.
//
// When the two lines of a change would read the same, each ends in a
// "//" note that names what differs: the kinds (5 as an int and as a
// uint), an opaque value's type name, encoding, decoder or raw bytes (a
// decimal 1.5 and 1.50 both decode to "1.5"), or, for text cut short, the
// two renderings from the first byte where they differ.
//
// Type and field names come from the stream; like [gobspect.Format], Format
// writes them bare when they are printable and Go-quoted otherwise, so they
// cannot carry terminal escape sequences or forge lines.
func Format(d Delta, opts ...FormatOption) string {
	var b strings.Builder
	writeDelta(&b, d, "", buildConfig(opts))
	return b.String()
}

// FormatTo renders a Delta to w using the same form as [Format].
func FormatTo(w io.Writer, d Delta, opts ...FormatOption) error {
	_, err := io.WriteString(w, Format(d, opts...))
	return err
}

// FormatStream renders a StreamDelta as indexed entries. The per-entry "[N]"
// marker is styled with ColorScheme.Index when color is configured.
func FormatStream(sd StreamDelta, opts ...FormatOption) string {
	var b strings.Builder
	_, _ = WriteStream(&b, entriesSeq(sd.Entries), opts...) // a strings.Builder does not fail
	return b.String()
}

// WriteStream writes the deltas seq yields to w as [FormatStream] renders
// them, each as soon as seq yields it, so that a [DiffSeq] can be rendered
// without collecting it. It returns the number of deltas written and the
// first error from seq or w.
func WriteStream(w io.Writer, seq iter.Seq2[ElemDelta, error], opts ...FormatOption) (int, error) {
	cfg := buildConfig(opts)
	n := 0
	var b strings.Builder
	for e, err := range seq {
		if err != nil {
			return n, err
		}
		b.Reset()
		b.WriteString(cfg.color.Index.Apply(fmt.Sprintf("[%d]", e.Index)))
		b.WriteByte('\n')
		writeDelta(&b, e.Delta, "  ", cfg)
		if _, err := io.WriteString(w, b.String()); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// entriesSeq yields the entries of a StreamDelta.
func entriesSeq(entries []ElemDelta) iter.Seq2[ElemDelta, error] {
	return func(yield func(ElemDelta, error) bool) {
		for _, e := range entries {
			if !yield(e, nil) {
				return
			}
		}
	}
}

func writeDelta(b *strings.Builder, d Delta, indent string, cfg *formatConfig) {
	switch dd := d.(type) {
	case nil:
		return
	case Added:
		b.WriteString(indent)
		b.WriteString(cfg.color.Added.Apply("+ " + oneLine(dd.Value)))
		b.WriteByte('\n')
	case Removed:
		b.WriteString(indent)
		b.WriteString(cfg.color.Removed.Apply("- " + oneLine(dd.Value)))
		b.WriteByte('\n')
	case Changed:
		before, after := oneLine(dd.Before), oneLine(dd.After)
		if before == after {
			if nb, na := distinguish(dd.Before, dd.After); nb != na {
				before += "  // " + nb
				after += "  // " + na
			}
		}
		b.WriteString(indent)
		b.WriteString(cfg.color.Removed.Apply("- " + before))
		b.WriteByte('\n')
		b.WriteString(indent)
		b.WriteString(cfg.color.Added.Apply("+ " + after))
		b.WriteByte('\n')
	case StructDelta:
		header := "~ struct {"
		if dd.TypeName != "" {
			header = "~ " + escape.Name(dd.TypeName) + " {"
		}
		b.WriteString(indent)
		b.WriteString(cfg.color.Header.Apply(header))
		b.WriteByte('\n')
		for _, f := range dd.Fields {
			fmt.Fprintf(b, "%s  %s:\n", indent, escape.Name(f.Name))
			writeDelta(b, f.Delta, indent+"    ", cfg)
		}
		b.WriteString(indent)
		b.WriteString(cfg.color.Header.Apply("}"))
		b.WriteByte('\n')
	case MapDelta:
		b.WriteString(indent)
		b.WriteString(cfg.color.Header.Apply("~ map {"))
		b.WriteByte('\n')
		for _, e := range dd.Entries {
			fmt.Fprintf(b, "%s  [%s]:\n", indent, oneLine(e.Key))
			writeDelta(b, e.Delta, indent+"    ", cfg)
		}
		b.WriteString(indent)
		b.WriteString(cfg.color.Header.Apply("}"))
		b.WriteByte('\n')
	case SliceDelta:
		b.WriteString(indent)
		b.WriteString(cfg.color.Header.Apply("~ slice {"))
		b.WriteByte('\n')
		for _, e := range dd.Elems {
			fmt.Fprintf(b, "%s  [%d]:\n", indent, e.Index)
			writeDelta(b, e.Delta, indent+"    ", cfg)
		}
		b.WriteString(indent)
		b.WriteString(cfg.color.Header.Apply("}"))
		b.WriteByte('\n')
	case ArrayDelta:
		b.WriteString(indent)
		b.WriteString(cfg.color.Header.Apply("~ array {"))
		b.WriteByte('\n')
		for _, e := range dd.Elems {
			fmt.Fprintf(b, "%s  [%d]:\n", indent, e.Index)
			writeDelta(b, e.Delta, indent+"    ", cfg)
		}
		b.WriteString(indent)
		b.WriteString(cfg.color.Header.Apply("}"))
		b.WriteByte('\n')
	default:
		fmt.Fprintf(b, "%s? %T\n", indent, dd)
	}
}

// oneLine is a compact single-line rendering of v, used when a delta wants to
// show the value inline rather than nested. A scalar renders exactly as in
// [gobspect.Format]. A composite is formatted without indentation and its
// line breaks turned into spaces: every newline in Format output is
// structural, since strings are quoted and names escaped, so the text of
// string values survives intact.
func oneLine(v gobspect.Value) string {
	if v == nil {
		return "<nil>"
	}
	s, ok := gobspect.FormatScalar(v)
	if !ok {
		s = strings.ReplaceAll(gobspect.Format(v, gobspect.WithIndent("")), "\n", " ")
	}
	if len(s) > 160 {
		// Back the cut up to a rune boundary: slicing mid-rune would emit
		// invalid UTF-8.
		cut := 157
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut] + "..."
	}
	return s
}

// noteWidth is the most bytes of rendered text a note quotes.
const noteWidth = 40

// distinguish returns a note for each side of a change whose two sides
// render alike. The first note that tells them apart wins: the kind, an
// opaque value's type name, encoding, decoder and raw bytes, then the full
// renderings, untruncated, and finally the JSON forms, which are lossless,
// each quoted from the first byte where the two differ.
func distinguish(a, b gobspect.Value) (string, string) {
	ua, ub := orNil(gobspect.Unwrap(a)), orNil(gobspect.Unwrap(b))
	if ka, kb := ua.Kind().String(), ub.Kind().String(); ka != kb {
		return ka, kb
	}
	if oa, ok := ua.(gobspect.OpaqueValue); ok {
		ob := ub.(gobspect.OpaqueValue) // the kinds match
		switch {
		case oa.TypeName != ob.TypeName:
			return "type " + escape.Name(oa.TypeName), "type " + escape.Name(ob.TypeName)
		case oa.Encoding != ob.Encoding:
			return "encoding " + escape.Name(string(oa.Encoding)), "encoding " + escape.Name(string(ob.Encoding))
		case oa.DecodedBy != ob.DecodedBy:
			return "decoded by " + escape.Name(oa.DecodedBy), "decoded by " + escape.Name(ob.DecodedBy)
		}
		if !bytes.Equal(oa.Raw, ob.Raw) {
			return rawDifference(oa.Raw, ob.Raw)
		}
	}
	if na, nb := quoteDifference("", fullLine(a), fullLine(b)); na != nb {
		return na, nb
	}
	ja, _ := gobspect.ToJSON(a) // never fails
	jb, _ := gobspect.ToJSON(b)
	return quoteDifference("JSON ", string(ja), string(jb))
}

// rawDifference notes two different blobs in hex: whole when both are
// short, and otherwise each from the first byte where they differ.
func rawDifference(x, y []byte) (string, string) {
	const width = noteWidth / 2 // bytes, two hex digits each
	if len(x) <= width && len(y) <= width {
		return "raw " + hex.EncodeToString(x), "raw " + hex.EncodeToString(y)
	}
	i := 0
	for i < len(x) && i < len(y) && x[i] == y[i] {
		i++
	}
	clip := func(b []byte) string {
		b = b[i:]
		s := hex.EncodeToString(b[:min(len(b), width)])
		if s == "" {
			s = "(end)"
		}
		if len(b) > width {
			s += "…"
		}
		return s
	}
	at := fmt.Sprintf("raw at byte %d: ", i)
	return at + clip(x), at + clip(y)
}

// fullLine renders v on one line as oneLine does, but without cutting it or
// its byte slices short.
func fullLine(v gobspect.Value) string {
	if s, ok := gobspect.FormatScalar(v, gobspect.WithMaxBytes(0)); ok {
		return s
	}
	return strings.ReplaceAll(gobspect.Format(v, gobspect.WithIndent(""), gobspect.WithMaxBytes(0)), "\n", " ")
}

// quoteDifference quotes x and y, after prefix, whole when both fit in
// noteWidth bytes, and otherwise each from the first byte where they
// differ, cut to noteWidth bytes. Text that is not printable is Go-quoted.
func quoteDifference(prefix, x, y string) (string, string) {
	if x == y {
		return "", ""
	}
	if len(x) <= noteWidth && len(y) <= noteWidth {
		return prefix + escape.Name(x), prefix + escape.Name(y)
	}
	i := 0
	for i < len(x) && i < len(y) && x[i] == y[i] {
		i++
	}
	// Back up to a rune boundary of both: the bytes before i are shared.
	for i > 0 && (i < len(x) && !utf8.RuneStart(x[i]) || i < len(y) && !utf8.RuneStart(y[i])) {
		i--
	}
	clip := func(s string) string {
		s = s[i:]
		if s == "" {
			return "(end)"
		}
		if len(s) > noteWidth {
			cut := noteWidth
			for cut > 0 && !utf8.RuneStart(s[cut]) {
				cut--
			}
			s = s[:cut] + "…"
		}
		if i > 0 {
			s = "…" + s
		}
		return escape.Name(s)
	}
	at := fmt.Sprintf("%sat byte %d: ", prefix, i)
	return at + clip(x), at + clip(y)
}

// ToJSON serializes a Delta as a discriminated-union JSON document. Each
// node carries a "kind" field identifying which Delta variant it is, and
// each value is embedded as [gobspect.ToJSON] renders it, unchanged, so no
// number loses precision. Names are lossless too, as in gobspect.ToJSON: a
// struct delta's "typeName" or a field delta's "name" that is not valid
// UTF-8 is written as base64, followed by the marker "typeNameEncoding" or
// "nameEncoding" with the value "base64". JSON output is always plain;
// color options do not apply.
func ToJSON(d Delta) ([]byte, error) { return json.Marshal(deltaToMap(d)) }

// ToJSONIndent is like ToJSON with indentation.
func ToJSONIndent(d Delta, prefix, indent string) ([]byte, error) {
	return json.MarshalIndent(deltaToMap(d), prefix, indent)
}

// StreamToJSON serializes a StreamDelta as {"entries": [{"index": N,
// "delta": ...}, ...]}, on one line.
func StreamToJSON(sd StreamDelta) ([]byte, error) { return json.Marshal(streamToMap(sd.Entries)) }

// StreamToJSONIndent is like StreamToJSON with indentation.
func StreamToJSONIndent(sd StreamDelta, prefix, indent string) ([]byte, error) {
	return json.MarshalIndent(streamToMap(sd.Entries), prefix, indent)
}

// WriteStreamJSON writes the deltas seq yields to w as the document
// [StreamToJSON] produces, each entry as soon as seq yields it, so that a
// [DiffSeq] can be serialized without collecting it. With an empty indent
// the document is compact, as StreamToJSON writes it; otherwise it is
// indented as StreamToJSONIndent indents it with an empty prefix. No
// newline follows the document. It returns the number of deltas written and
// the first error from seq, w or the encoding; after an error the document
// is incomplete.
func WriteStreamJSON(w io.Writer, seq iter.Seq2[ElemDelta, error], indent string) (int, error) {
	open, sep, closeEmpty, closeFull := `{"entries":[`, ",", "]}", "]}"
	entryPrefix := ""
	if indent != "" {
		entryPrefix = indent + indent
		open = "{\n" + indent + `"entries": [`
		sep = ","
		closeEmpty = "]\n}"
		closeFull = "\n" + indent + "]\n}"
	}
	if _, err := io.WriteString(w, open); err != nil {
		return 0, err
	}
	n := 0
	var buf bytes.Buffer
	for e, err := range seq {
		if err != nil {
			return n, err
		}
		var doc []byte
		if indent == "" {
			doc, err = json.Marshal(entryToMap(e))
		} else {
			doc, err = json.MarshalIndent(entryToMap(e), entryPrefix, indent)
		}
		if err != nil {
			return n, fmt.Errorf("encoding delta %d: %w", e.Index, err)
		}
		buf.Reset()
		if n > 0 {
			buf.WriteString(sep)
		}
		if indent != "" {
			buf.WriteString("\n" + entryPrefix)
		}
		buf.Write(doc)
		if _, err := w.Write(buf.Bytes()); err != nil {
			return n, err
		}
		n++
	}
	end := closeFull
	if n == 0 {
		end = closeEmpty
	}
	_, err := io.WriteString(w, end)
	return n, err
}

func streamToMap(entries []ElemDelta) map[string]any {
	out := make([]map[string]any, 0, len(entries))
	for _, e := range entries {
		out = append(out, entryToMap(e))
	}
	return map[string]any{"entries": out}
}

func entryToMap(e ElemDelta) map[string]any {
	return map[string]any{"index": e.Index, "delta": deltaToMap(e.Delta)}
}

func deltaToMap(d Delta) map[string]any {
	if d == nil {
		return nil
	}
	switch dd := d.(type) {
	case Added:
		return map[string]any{"kind": "added", "value": valueToJSON(dd.Value)}
	case Removed:
		return map[string]any{"kind": "removed", "value": valueToJSON(dd.Value)}
	case Changed:
		return map[string]any{
			"kind":   "changed",
			"before": valueToJSON(dd.Before),
			"after":  valueToJSON(dd.After),
		}
	case StructDelta:
		fields := make([]map[string]any, 0, len(dd.Fields))
		for _, f := range dd.Fields {
			field := map[string]any{"delta": deltaToMap(f.Delta)}
			putName(field, "name", f.Name)
			fields = append(fields, field)
		}
		m := map[string]any{"kind": "struct", "fields": fields}
		putName(m, "typeName", dd.TypeName)
		return m
	case MapDelta:
		entries := make([]map[string]any, 0, len(dd.Entries))
		for _, e := range dd.Entries {
			entries = append(entries, map[string]any{"key": valueToJSON(e.Key), "delta": deltaToMap(e.Delta)})
		}
		return map[string]any{"kind": "map", "entries": entries}
	case SliceDelta:
		return map[string]any{"kind": "slice", "elems": elemDeltasToJSON(dd.Elems)}
	case ArrayDelta:
		return map[string]any{"kind": "array", "elems": elemDeltasToJSON(dd.Elems)}
	default:
		return map[string]any{"kind": "unknown"}
	}
}

func elemDeltasToJSON(elems []ElemDelta) []map[string]any {
	out := make([]map[string]any, 0, len(elems))
	for _, e := range elems {
		out = append(out, map[string]any{"index": e.Index, "delta": deltaToMap(e.Delta)})
	}
	return out
}

// putName sets m[key] to the name s from the stream, losslessly, as
// gobspect.ToJSON writes names: one that is not valid UTF-8, which a JSON
// string cannot carry, is written as base64 with m[key+"Encoding"] set to
// "base64".
func putName(m map[string]any, key, s string) {
	if utf8.ValidString(s) {
		m[key] = s
		return
	}
	m[key] = base64.StdEncoding.EncodeToString([]byte(s))
	m[key+"Encoding"] = "base64"
}

// valueToJSON embeds gobspect.ToJSON's rendering of v as it is. Decoding it
// into an any first would turn every number into a float64, losing integers
// past 2^53.
func valueToJSON(v gobspect.Value) any {
	if v == nil {
		return nil
	}
	b, err := gobspect.ToJSON(v)
	if err != nil {
		return map[string]any{"error": err.Error()}
	}
	return json.RawMessage(b)
}
