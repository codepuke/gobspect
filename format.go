package gobspect

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/codepuke/gobspect/internal/escape"
)

// FormatOption configures the behavior of [Format].
type FormatOption func(*formatConfig)

// MapOrder controls the ordering of map entries in [Format] output.
type MapOrder int

const (
	MapOrderSorted    MapOrder = iota // default: sort entries by their keys' rendering; see WithMapOrder
	MapOrderInsertion                 // skip sorting; use wire (insertion) order
)

// BytesFormat controls how raw byte slices are rendered by [Format].
type BytesFormat int

const (
	BytesHex     BytesFormat = iota // lowercase hex string (default)
	BytesBase64                     // standard base64 (RFC 4648, with padding)
	BytesLiteral                    // Go-style: []byte{0xde, 0xad, ...}
)

// ParseBytesFormat converts a string to a [BytesFormat] constant.
// Accepts "hex", "base64", or "literal" (case-insensitive). An empty string
// maps to [BytesHex]. Returns (BytesHex, false) for any unrecognised value.
func ParseBytesFormat(s string) (BytesFormat, bool) {
	switch strings.ToLower(s) {
	case "", "hex":
		return BytesHex, true
	case "base64":
		return BytesBase64, true
	case "literal":
		return BytesLiteral, true
	default:
		return BytesHex, false
	}
}

// RedactConfig controls value redaction by field or map key name; see
// [WithRedactKeys].
//
// When TextLength is 0 (the default), the number of fill characters emitted
// depends on the rendered form of the value being redacted:
//   - Single-line values: emit len([]rune(rendered)) fill chars, preserving
//     the visual width of the original text.
//   - Multi-line values (e.g. nested structs): emit exactly 3 fill chars ("***").
//     Counting runes across a multi-line rendering is not meaningful — the rune
//     total includes indentation, newlines, and braces rather than content length —
//     and inserting a flat string where a multi-line value was breaks visual
//     alignment regardless. A short placeholder is unambiguous and clean.
//
// Set TextLength > 0 to always emit exactly that many fill chars, regardless of
// the original rendered length or whether it is single- or multi-line.
//
// Note: Char is repeated by Unicode code point, not by terminal display width.
// Multibyte fill characters (e.g. '█') produce the requested number of code
// points; terminal column width may differ.
type RedactConfig struct {
	Keys       []string // exact field/key names that trigger redaction
	Char       rune     // fill character; defaults to '*'
	TextLength int      // number of Char runes to emit; 0 = see type-level doc
}

// RedactTypesConfig controls value redaction by type name; see
// [WithRedactTypes]. Char and TextLength mean the same as in [RedactConfig]:
// with TextLength 0 the placeholder is as wide as the value's single-line
// rendering, or "***" when the value spans several lines.
type RedactTypesConfig struct {
	Types      []string // type names that trigger redaction
	Char       rune     // fill character; defaults to '*'
	TextLength int      // number of Char runes to emit; 0 = see RedactConfig
}

// Style is a prefix/suffix pair used to wrap rendered tokens with markup or
// escape sequences. A zero-valued Style applies no wrapping.
type Style struct {
	Prefix, Suffix string
}

// Apply wraps s with the Style's Prefix and Suffix. A zero-valued Style
// returns s unchanged — it's the identity function, not an empty wrap — so
// consumers can thread a ColorScheme through a rendering pipeline without
// branching on whether color is on.
func (st Style) Apply(s string) string {
	if st.Prefix == "" && st.Suffix == "" {
		return s
	}
	return st.Prefix + s + st.Suffix
}

// ColorScheme controls how different token roles are wrapped during rendering.
// A zero-valued ColorScheme produces no change to the output (identity).
type ColorScheme struct {
	FieldName    Style // struct field names, map keys for string-keyed maps
	TypeHeader   Style // struct/map/slice/array type name ("Foo", "[]int", "map[string]int")
	CloseBrace   Style // "{" and "}" — opening and closing braces
	String       Style // quoted string values
	Number       Style // int, uint, float, complex
	Bool         Style // true, false
	Nil          Style // nil
	OpaquePrefix Style // "(TypeName)" marker
	OpaqueValue  Style // the rendered opaque value after the prefix
	Bytes        Style // hex / base64 / literal byte output
}

// ANSIColorScheme is a pre-built ColorScheme that uses ANSI escape codes to
// produce syntax-highlighted terminal output. The colors match the coloring
// used by cmd/gq.
var ANSIColorScheme = ColorScheme{
	FieldName:    Style{Prefix: "\x1b[32m", Suffix: "\x1b[0m"},   // green
	TypeHeader:   Style{Prefix: "\x1b[1;36m", Suffix: "\x1b[0m"}, // bold cyan
	CloseBrace:   Style{},                                        // no color (plain "{" and "}")
	String:       Style{Prefix: "\x1b[33m", Suffix: "\x1b[0m"},   // yellow
	Number:       Style{Prefix: "\x1b[35m", Suffix: "\x1b[0m"},   // magenta
	Bool:         Style{Prefix: "\x1b[36m", Suffix: "\x1b[0m"},   // cyan
	Nil:          Style{Prefix: "\x1b[36m", Suffix: "\x1b[0m"},   // cyan
	OpaquePrefix: Style{Prefix: "\x1b[2m", Suffix: "\x1b[0m"},    // dim
	OpaqueValue:  Style{},                                        // delegated to inner value rendering
	Bytes:        Style{Prefix: "\x1b[2m", Suffix: "\x1b[0m"},    // dim
}

// NoColorScheme is a zero-valued ColorScheme that produces no color output.
var NoColorScheme = ColorScheme{}

type formatConfig struct {
	indent              string
	maxBytes            int
	rawOpaques          bool
	redactKeys          *RedactConfig
	redactTypes         *RedactTypesConfig
	bytesFormat         BytesFormat
	bytesFormatExplicit bool
	color               ColorScheme
	inlineWidth         int
	mapOrder            MapOrder
	unquotedStrings     bool
}

// WithIndent sets the indentation string used for nested output. Default: "  ".
func WithIndent(indent string) FormatOption {
	return func(c *formatConfig) { c.indent = indent }
}

// WithMaxBytes sets the maximum number of raw bytes rendered for [OpaqueValue]
// and [BytesValue] output. Default: 64. Zero means no limit. Applies to all
// byte formats (hex, base64, literal): the byte slice is truncated before
// encoding when this limit is exceeded.
func WithMaxBytes(n int) FormatOption {
	return func(c *formatConfig) { c.maxBytes = n }
}

// WithRawOpaques controls whether decoded [OpaqueValue]s still show their raw
// bytes. When true, the raw bytes are always shown even when [OpaqueValue.Decoded] is set.
func WithRawOpaques(raw bool) FormatOption {
	return func(c *formatConfig) { c.rawOpaques = raw }
}

// WithRedactKeys redacts the rendered value of any struct field or map entry
// whose key matches one of cfg.Keys (case-sensitive exact match). The value is
// replaced at render time; the AST is never modified.
//
// Struct fields match by field name. Map entries with string keys match by
// the key's raw value, so Keys: []string{"password"} redacts the entry whose
// key renders as "password" in quotes. Bool and numeric keys match by their
// rendering ("42", "true"); other keys never match. Interface wrappers around
// a key are looked through. Glob and regex matching are intentionally out of
// scope.
func WithRedactKeys(cfg RedactConfig) FormatOption {
	return func(c *formatConfig) { c.redactKeys = &cfg }
}

// WithRedactTypes redacts all values whose type name matches one of the names in
// cfg.Types. Checked against the TypeName of a [StructValue], [MapValue],
// [SliceValue], [ArrayValue], [InterfaceValue] or [OpaqueValue], and
// [OpaqueValue.DecodedBy]. May be combined with [WithRedactKeys]; both rules
// apply. cfg.Char and cfg.TextLength control the fill character and output
// length, identical to their meaning in [RedactConfig].
//
// gob names one type two ways. A value encoded directly carries only its bare
// type name ("Time", "Secret"); a value stored in an interface also carries
// the package-qualified name it was registered under ("time.Time",
// "example.com/m/pkg.Secret"). A configured name matches when it equals
// either name. A bare configured name such as "Time" also matches a
// qualified name with that bare form, and a qualified one such as
// "time.Time" also matches a value whose only name is the bare "Time". So
// both "time.Time" and "Time" redact every time.Time, however it was
// encoded, while "time.Time" does not match a "mytime.Time" interface value.
// A direct value carries no package, so a qualified name does match a direct
// value of any type with the same bare name. Leading '*'s are ignored, and
// matching a whole InterfaceValue redacts its "(TypeName)" prefix too.
//
// An opaque value's DecodedBy, the name of the decoder that recognized it,
// is matched like the qualified name of an interface. gob often leaves an
// opaque value unnamed, such as a *time.Time field, which gobspect then
// recognizes by its content; "time.Time" and "Time" redact it all the same.
// A value recognized as a guess is redacted too: redaction errs on the side
// of hiding.
//
// gob also sends some types with no name at all: the key and element types
// of maps, the element types of arrays and of slices of pointers, when the
// type is first reached that way, and then everywhere. Such a value is
// matched by the name its container's reflect name gives it: an element of
// a "[]*main.Secret" or a value of a "map[string]main.Secret" is matched as
// a value named "Secret", as is anything gob names only by that bare name.
// Only an anonymous container's reflect name names its parts: the elements
// of a named container that gob sends unnamed, such as the values of a
// "type Vault map[string]Secret", carry no name, so redact the container's
// own type ("Vault") or use [WithRedactKeys] for them.
func WithRedactTypes(cfg RedactTypesConfig) FormatOption {
	return func(c *formatConfig) { c.redactTypes = &cfg }
}

// WithBytesFormat controls how [BytesValue] and [OpaqueValue.Raw] are rendered.
// When set explicitly, the printable UTF-8 shortcut (render as a quoted string)
// is suppressed and the requested format is always used.
func WithBytesFormat(f BytesFormat) FormatOption {
	return func(c *formatConfig) { c.bytesFormat = f; c.bytesFormatExplicit = true }
}

// WithColor applies the given [ColorScheme] to the rendered output. Each token
// role is wrapped with its corresponding [Style]'s Prefix and Suffix. A
// zero-valued scheme ([NoColorScheme]) is the identity: no escape sequences are
// emitted and the output is byte-identical to calling [Format] without this option.
func WithColor(scheme ColorScheme) FormatOption {
	return func(c *formatConfig) { c.color = scheme }
}

// WithInlineWidth sets the maximum width at which maps, slices, and arrays
// are rendered inline rather than indented. The plain-text (no-color) length
// of the full inline form, in runes, is compared against n. Default: 72. Pass
// 0 to use the default explicitly; a negative n keeps every non-empty
// collection indented.
func WithInlineWidth(n int) FormatOption {
	return func(c *formatConfig) { c.inlineWidth = n }
}

// WithMapOrder sets the ordering of map entries in [Format] output.
// The default ([MapOrderSorted]) sorts entries by the plain text of their
// keys' renderings, compared over the first 256 bytes, with the keys
// rendered as at the top level: a multi-line key's continuation lines are
// compared without their indentation, which changes no order but makes a
// map's order the same wherever it sits. Keys that render alike that far
// (NaN keys, keys that differ only past the WithMaxBytes truncation or past
// 256 bytes, opaque keys with equal decoded text) are ordered by their
// structure, and entries whose keys are identical by the structure of their
// values, in a fixed order that tells apart exactly what [CanonicalKey]
// does, so the output never depends on wire order. [MapOrderInsertion]
// skips sorting and iterates entries in the order they appear in
// [MapValue.Entries] (wire order).
func WithMapOrder(order MapOrder) FormatOption {
	return func(c *formatConfig) { c.mapOrder = order }
}

// WithUnquotedStrings, when b is true, renders [StringValue]s, and the decoded
// text of [OpaqueValue]s, bare: no quotes and no escaping, exactly as stored.
// It is meant for writers that apply their own quoting and escaping, such as
// the tabular package's CSV and TSV writers, which render cells through
// [FormatScalar] with this option.
//
// The text comes from the untrusted stream and can hold any byte, including
// terminal escape sequences and newlines, so never write it to a terminal
// without escaping it first. Names (type names in "(TypeName)" prefixes and
// so on) are still escaped as usual. In a [Format] tree a string with a
// newline in it makes its enclosing collection render indented.
func WithUnquotedStrings(b bool) FormatOption {
	return func(c *formatConfig) { c.unquotedStrings = b }
}

// newFormatConfig returns the configuration for opts over the defaults.
func newFormatConfig(opts []FormatOption) *formatConfig {
	cfg := &formatConfig{indent: "  ", maxBytes: 64}
	for _, o := range opts {
		o(cfg)
	}
	return cfg
}

// width returns the inline width in runes; see [WithInlineWidth].
func (c *formatConfig) width() int {
	if c.inlineWidth == 0 {
		return 72
	}
	return c.inlineWidth
}

// colored reports whether a color scheme is in effect.
func (c *formatConfig) colored() bool { return c.color != (ColorScheme{}) }

// FormatTo renders v as human-readable text and writes it to w. Structs are
// always rendered as indented field trees. Maps, slices, and arrays are
// rendered inline when their whole single-line form fits within the inline
// width (default 72 runes, overridden by [WithInlineWidth]), and indented
// otherwise. Map entries are sorted for deterministic output; see
// [WithMapOrder].
//
// Output is streamed to w as it is produced, through a buffer unless w is a
// *bufio.Writer, *bytes.Buffer or *strings.Builder. Rendering takes time
// proportional to the output, however deep the value: sorting a map adds a
// logarithmic factor, and finding each key's place renders at most its first
// 256 bytes once more. Memory grows with the size of the value, not with
// the output. The first write error aborts rendering and is returned.
//
// Every name taken from the stream (type and field names, map key and
// element type labels, interface and opaque type prefixes) and every opaque
// decoded string is written bare when it is printable and does not begin
// with a double quote, and Go-quoted otherwise, so a crafted stream cannot
// smuggle terminal escape sequences or forged lines into the output, nor a
// bare name pass for a quoted one. String values are always Go-quoted.
func FormatTo(w io.Writer, v Value, opts ...FormatOption) error {
	var (
		sw io.StringWriter
		bw *bufio.Writer
	)
	switch w := w.(type) {
	case *bufio.Writer:
		sw = w
	case *bytes.Buffer:
		sw = w
	case *strings.Builder:
		sw = w
	default:
		bw = bufio.NewWriter(w)
		sw = bw
	}
	out := &writerSink{w: sw}
	r := renderer{cfg: newFormatConfig(opts), out: out, st: newRenderState()}
	r.value(v, 0)
	if out.err != nil {
		return out.err
	}
	if bw != nil {
		return bw.Flush()
	}
	return nil
}

// Format renders v as a human-readable string; see [FormatTo] for the
// layout rules.
func Format(v Value, opts ...FormatOption) string {
	var sb strings.Builder
	_ = FormatTo(&sb, v, opts...) // a strings.Builder never fails
	return sb.String()
}

// FormatScalar renders a scalar Value on one line exactly as [Format]
// renders it, and reports whether v is a scalar: a bool, number, string,
// []byte, nil or opaque value, or an [InterfaceValue] holding one (rendered
// with its "(TypeName) " prefix). Composite values, and interfaces holding
// one, return "", false. A Go nil Value renders as "nil".
//
// FormatScalar is the one scalar renderer behind Format, the tabular and diff
// packages and gq. opts select the same options as for Format; the ones that
// affect scalars are [WithBytesFormat], [WithMaxBytes], [WithRawOpaques],
// [WithColor], [WithRedactTypes] and [WithUnquotedStrings].
func FormatScalar(v Value, opts ...FormatOption) (string, bool) {
	if u := Unwrap(v); u != nil && u.Kind().IsComposite() {
		return "", false
	}
	var sb strings.Builder
	r := renderer{cfg: newFormatConfig(opts), out: &writerSink{w: &sb}, st: newRenderState()}
	r.value(v, 0)
	return sb.String(), true
}

// — Sinks ————————————————————————————————————————————————————————————————————

// sink receives rendered text.
type sink interface {
	// text writes s wrapped in the style st.
	text(st Style, s string)
	// rendered writes text that a prefixSink captured earlier: plain is the
	// uncolored form and styled the colored one.
	rendered(plain, styled string)
	// indent writes pad, the indentation of a line levels deep.
	indent(pad string, levels int)
	// done reports that the sink wants no more output: a write failed, or a
	// measurement already has its answer.
	done() bool
}

// writerSink writes styled text to w and keeps the first write error.
type writerSink struct {
	w   io.StringWriter
	err error
}

func (s *writerSink) text(st Style, str string) {
	s.write(st.Prefix)
	s.write(str)
	s.write(st.Suffix)
}

func (s *writerSink) rendered(_, styled string) { s.write(styled) }

func (s *writerSink) indent(pad string, _ int) { s.write(pad) }

func (s *writerSink) done() bool { return s.err != nil }

func (s *writerSink) write(str string) {
	if s.err == nil && str != "" {
		_, s.err = s.w.WriteString(str)
	}
}

// prefixSink captures the first limit bytes of a rendering's plain form,
// the key a map entry sorts by, and while the plain form is whole the styled
// form too, and where each line's indentation went, so that a whole
// rendering can be written again at any depth. It reports done once the
// plain form is cut, so a renderer writing to it stops after limit bytes
// however large the value is.
//
// One prefixSink captures every key of a map in turn, appending to the same
// buffers; start begins the current key.
type prefixSink struct {
	plain, styled strings.Builder
	indents       []indentMark
	start         keySpan
	limit         int
	color         bool
	cut           bool // the current key ran past limit
}

// keySpan locates one key's capture in a prefixSink's buffers.
type keySpan struct{ plain, styled, indents int }

// indentMark records where a prefixSink wrote a line's indentation. Its
// offsets lie within one key's capture, which holds at most limit bytes of
// plain text, so 32 bits hold them.
type indentMark struct {
	plain, styled int32 // offsets of the indentation in the key's plain and styled forms
	width         int32 // its length in bytes
	levels        int32 // how deep it was
}

// next starts capturing another key.
func (s *prefixSink) next() {
	s.start = keySpan{s.plain.Len(), s.styled.Len(), len(s.indents)}
	s.cut = false
}

func (s *prefixSink) text(st Style, str string) {
	if s.cut {
		return
	}
	if room := s.limit - (s.plain.Len() - s.start.plain); len(str) > room {
		s.plain.WriteString(str[:room])
		s.cut = true
		return
	}
	s.plain.WriteString(str)
	if s.color {
		s.styled.WriteString(st.Prefix)
		s.styled.WriteString(str)
		s.styled.WriteString(st.Suffix)
	}
}

func (s *prefixSink) rendered(plain, styled string) {
	if s.cut {
		return
	}
	if room := s.limit - (s.plain.Len() - s.start.plain); len(plain) > room {
		s.plain.WriteString(plain[:room])
		s.cut = true
		return
	}
	s.plain.WriteString(plain)
	if s.color {
		s.styled.WriteString(styled)
	}
}

func (s *prefixSink) indent(pad string, levels int) {
	if s.cut {
		return
	}
	if len(pad) > s.limit {
		s.cut = true // a key this deep is never captured whole
		return
	}
	m := indentMark{plain: int32(s.plain.Len() - s.start.plain), width: int32(len(pad)), levels: int32(levels)}
	m.styled = m.plain
	if s.color {
		m.styled = int32(s.styled.Len() - s.start.styled)
	}
	s.indents = append(s.indents, m)
	s.text(Style{}, pad)
}

func (s *prefixSink) done() bool { return s.cut }

// measureSink counts the runes of plain output that fits on one line. It
// stops at the first newline, and, when bounded, as soon as the count passes
// limit. Bounding is what keeps the inline-fit probe cheap: it never looks
// at more than limit runes of a subtree, however large the subtree is.
type measureSink struct {
	runes    int
	limit    int
	bounded  bool
	newline  bool
	overflow bool
}

func (s *measureSink) text(_ Style, str string) { s.add(str) }

func (s *measureSink) rendered(plain, _ string) { s.add(plain) }

func (s *measureSink) indent(pad string, _ int) { s.add(pad) }

func (s *measureSink) done() bool { return s.newline || s.overflow }

func (s *measureSink) add(str string) {
	if s.done() {
		return
	}
	if strings.IndexByte(str, '\n') >= 0 {
		s.newline = true
		return
	}
	s.runes += utf8.RuneCountInString(str)
	if s.bounded && s.runes > s.limit {
		s.overflow = true
	}
}

// — Renderer —————————————————————————————————————————————————————————————————

// renderer walks a Value tree once, writing to out as it goes.
//
// Two decisions look ahead. The first is whether a map, slice or array fits
// on one line. fits answers it with a probe: the collection's single-line
// form is rendered into a bounded measureSink, which gives up after the
// inline width (or at the first newline), so a probe costs at most the
// inline width however deep the tree is. Once a collection is known to fit,
// everything inside it fits too, so its children render with inline set and
// never probe again.
//
// The second is the order of a map's entries, which sort by the first
// mapKeySortBytes bytes of each key's rendering; see sortedEntries. A sort
// prefix stops after that many bytes, and the maps inside it are sorted once
// and remembered, so a key is never rendered whole more than once, and each
// byte of the output lies in the sort prefixes of at most
// mapKeySortBytes/len("map[]{") enclosing keys.
type renderer struct {
	cfg *formatConfig
	out sink
	st  *renderState

	// inline forces collections onto one line: an enclosing collection has
	// already been shown to fit, or this renderer is a probe.
	inline bool
	// probe marks a fit probe. Map entries are then measured in wire order,
	// since the order does not change the width.
	probe bool
	// keep marks a renderer whose maps may be rendered again: one rendering
	// a key's sort prefix. It keeps the display order of every map it
	// sorts in st, for the renderer that meets the map next.
	keep bool
	// ifaceName is the TypeName of the interface whose concrete value is
	// about to be rendered: the package-qualified name WithRedactTypes
	// matches alongside the value's own wire name.
	ifaceName string
	// partName is the name the reflect name of the container of the value
	// about to be rendered gives the value's type, such as "*main.Secret"
	// in "[]*main.Secret". WithRedactTypes matches it when gob sent the
	// value unnamed.
	partName string
}

// value renders v at the given nesting depth.
func (r *renderer) value(v Value, depth int) {
	qualified, part := r.ifaceName, r.partName
	r.ifaceName, r.partName = "", ""
	if rt := r.cfg.redactTypes; rt != nil && typeRedacted(rt.Types, v, qualified, part) {
		r.fill(v, rt.Char, rt.TextLength, true, part)
		return
	}
	r.unredacted(v, depth, part)
}

// part renders v, a key or element of a container whose reflect name gives
// v's type the name part (see compositeParts), at the given nesting depth.
func (r *renderer) part(v Value, part string, depth int) {
	r.partName = part
	r.value(v, depth)
}

// unredacted renders v without checking v's own type against
// WithRedactTypes. part is the name v's container gives v's type, if any.
func (r *renderer) unredacted(v Value, depth int, part string) {
	c := &r.cfg.color
	switch v := v.(type) {
	case nil:
		r.out.text(c.Nil, "nil")
	case NilValue:
		r.out.text(c.Nil, "nil")
	case BoolValue:
		r.out.text(c.Bool, strconv.FormatBool(v.V))
	case IntValue:
		r.out.text(c.Number, strconv.FormatInt(v.V, 10))
	case UintValue:
		r.out.text(c.Number, strconv.FormatUint(v.V, 10))
	case FloatValue:
		r.out.text(c.Number, formatFloat(v.V))
	case ComplexValue:
		r.out.text(c.Number, formatComplex(v.Real, v.Imag))
	case StringValue:
		if r.cfg.unquotedStrings {
			r.out.text(c.String, v.V)
		} else {
			r.out.text(c.String, strconv.Quote(v.V))
		}
	case BytesValue:
		r.out.text(c.Bytes, fmtBytes(v.V, r.cfg))
	case OpaqueValue:
		r.opaque(v)
	case InterfaceValue:
		r.iface(v, depth)
	case StructValue:
		r.structValue(v, depth)
	case MapValue:
		key, elem := compositeParts(TypeMap, cmp.Or(v.TypeName, part))
		r.mapValue(v, key, elem, depth)
	case SliceValue:
		_, elem := compositeParts(TypeSlice, cmp.Or(v.TypeName, part))
		r.list("[]"+escape.Name(v.ElemType), v.Elems, elem, depth)
	case ArrayValue:
		_, elem := compositeParts(TypeArray, cmp.Or(v.TypeName, part))
		r.list("["+strconv.Itoa(v.Len)+"]"+escape.Name(v.ElemType), v.Elems, elem, depth)
	}
}

// formatFloat renders f in the shortest form that round-trips. An
// integer-valued float gets a ".0" suffix so it cannot be mistaken for an
// IntValue; NaN and the infinities are left as "NaN", "+Inf" and "-Inf".
func formatFloat(f float64) string {
	s := strconv.FormatFloat(f, 'g', -1, 64)
	if !math.IsNaN(f) && !math.IsInf(f, 0) && !strings.ContainsAny(s, ".e") {
		s += ".0"
	}
	return s
}

// formatComplex renders a complex number as "(re+imi)". The imaginary part
// already carries a sign when it is negative or ±Inf, so '+' is only added
// when it has none ("(1-2i)", "(1+Infi)", not "(1++Infi)").
func formatComplex(re, im float64) string {
	ims := strconv.FormatFloat(im, 'g', -1, 64)
	if ims[0] != '+' && ims[0] != '-' {
		ims = "+" + ims
	}
	return "(" + strconv.FormatFloat(re, 'g', -1, 64) + ims + "i)"
}

// decodedText returns the text of an OpaqueValue's Decoded field, and
// false when there is none. A decoder's result is already a string, bool or
// predeclared number; a hand-built OpaqueValue can hold anything, so it is
// normalized as a decoder's result would be (pointers followed, Stringers
// called under recover), and a value that does not normalize counts as no
// decoded form, so the raw bytes are shown instead.
func decodedText(d any) (string, bool) {
	if s, ok := d.(string); ok {
		return s, true
	}
	if d == nil {
		return "", false
	}
	n, err := normalizeDecoded(d)
	if err != nil || n == nil {
		return "", false
	}
	if s, ok := n.(string); ok {
		return s, true
	}
	return fmt.Sprint(n), true
}

// opaque renders an OpaqueValue: its decoded form when there is one and
// WithRawOpaques is off, otherwise its raw bytes prefixed with
// "(TypeName) ". A decoded form that came from content sniffing rather than
// a name match ([OpaqueValue.Guessed]) is prefixed with "(DecodedBy?) " so a
// reader can tell a guess from an identification; with WithUnquotedStrings
// (tabular cells) the marker is left out.
func (r *renderer) opaque(v OpaqueValue) {
	c := &r.cfg.color
	if s, ok := decodedText(v.Decoded); ok && !r.cfg.rawOpaques {
		if v.Guessed && v.DecodedBy != "" && !r.cfg.unquotedStrings {
			r.out.text(c.OpaquePrefix, "("+escape.Name(v.DecodedBy)+"?)")
			r.out.text(Style{}, " ")
		}
		switch {
		case r.cfg.unquotedStrings:
			// Written as stored; see WithUnquotedStrings.
		case s == "":
			// An empty decoded string (a TextMarshaler that emitted no
			// bytes) would otherwise render as nothing at all.
			s = `""`
		default:
			s = escape.Name(s)
		}
		r.out.text(c.OpaqueValue, s)
		return
	}
	if v.TypeName != "" {
		r.out.text(c.OpaquePrefix, "("+escape.Name(v.TypeName)+")")
		r.out.text(Style{}, " ")
	}
	r.out.text(c.Bytes, fmtBytesWithFormat(v.Raw, r.cfg))
}

// iface renders an InterfaceValue: "nil" for a nil interface, otherwise the
// concrete value prefixed with "(TypeName) ". A nil inner Value is a nil
// interface, as for [Unwrap].
func (r *renderer) iface(v InterfaceValue, depth int) {
	c := &r.cfg.color
	if v.Value == nil || v.Value.Kind() == KindNil {
		r.out.text(c.Nil, "nil")
		return
	}
	if v.TypeName != "" {
		r.out.text(c.OpaquePrefix, "("+escape.Name(v.TypeName)+")")
		r.out.text(Style{}, " ")
	}
	r.ifaceName = v.TypeName
	r.value(v.Value, depth)
}

// structValue renders a StructValue as an indented field tree; a struct
// with no fields renders as "TypeName{}".
func (r *renderer) structValue(v StructValue, depth int) {
	c := &r.cfg.color
	name := "struct"
	if v.TypeName != "" {
		name = escape.Name(v.TypeName)
	}
	r.out.text(c.TypeHeader, name)
	if len(v.Fields) == 0 {
		r.out.text(c.CloseBrace, "{}")
		return
	}
	r.out.text(c.CloseBrace, "{")
	r.out.text(Style{}, "\n")

	// A multi-line struct is never part of an inline form: in a probe, the
	// newline above has already ended the measurement.
	saved := r.inline
	r.inline = false
	for _, f := range v.Fields {
		if r.out.done() {
			break
		}
		r.indent(depth + 1)
		r.out.text(c.FieldName, escape.Name(f.Name))
		r.out.text(Style{}, ": ")
		if rk := r.cfg.redactKeys; rk != nil && slices.Contains(rk.Keys, f.Name) {
			r.fill(f.Value, rk.Char, rk.TextLength, false, "")
		} else {
			r.value(f.Value, depth+1)
		}
		r.out.text(Style{}, "\n")
	}
	r.inline = saved
	r.indent(depth)
	r.out.text(c.CloseBrace, "}")
}

// list renders slice or array elements on one line when the whole
// single-line form fits the inline width, and indented one per line
// otherwise. elemName is the name the container's reflect name gives the
// element type.
func (r *renderer) list(header string, elems []Value, elemName string, depth int) {
	c := &r.cfg.color
	if len(elems) == 0 {
		r.out.text(c.TypeHeader, header)
		r.out.text(c.CloseBrace, "{}")
		return
	}
	inline := r.inline || r.fits(func(p *renderer) { p.list(header, elems, elemName, depth) })
	r.out.text(c.TypeHeader, header)
	r.out.text(c.CloseBrace, "{")
	if !inline {
		r.out.text(Style{}, "\n")
	}
	saved := r.inline
	r.inline = inline
	for i, e := range elems {
		if r.out.done() {
			break
		}
		if !inline {
			r.indent(depth + 1)
		} else if i > 0 {
			r.out.text(Style{}, ", ")
		}
		r.part(e, elemName, depth+1)
		if !inline {
			r.out.text(Style{}, "\n")
		}
	}
	r.inline = saved
	if !inline {
		r.indent(depth)
	}
	r.out.text(c.CloseBrace, "}")
}

// mapValue renders a MapValue like list, with entries sorted (see
// WithMapOrder) and each value redacted when its key matches
// WithRedactKeys. keyName and elemName are the names the map's reflect
// name gives its key and element types.
func (r *renderer) mapValue(v MapValue, keyName, elemName string, depth int) {
	c := &r.cfg.color
	header := "map[" + escape.Name(v.KeyType) + "]" + escape.Name(v.ElemType)
	if len(v.Entries) == 0 {
		r.out.text(c.TypeHeader, header)
		r.out.text(c.CloseBrace, "{}")
		return
	}
	if r.probe {
		// The width of the inline form does not depend on entry order, so a
		// probe measures the entries as they come.
		r.out.text(c.TypeHeader, header)
		r.out.text(c.CloseBrace, "{")
		for i, e := range v.Entries {
			if r.out.done() {
				return
			}
			if i > 0 {
				r.out.text(Style{}, ", ")
			}
			r.part(e.Key, keyName, depth+1)
			r.out.text(Style{}, ": ")
			r.entryValue(e, elemName, depth+1)
		}
		r.out.text(c.CloseBrace, "}")
		return
	}

	inline := r.inline || r.fits(func(p *renderer) { p.mapValue(v, keyName, elemName, depth) })
	r.out.text(c.TypeHeader, header)
	r.out.text(c.CloseBrace, "{")
	if !inline {
		r.out.text(Style{}, "\n")
	}
	if r.out.done() {
		// A measurement ended at the newline: skip sorting the keys.
		return
	}
	saved := r.inline
	r.inline = inline
	var sorted []*sortedEntry
	if r.cfg.mapOrder != MapOrderInsertion {
		sorted = r.sortedEntries(v, keyName)
	}
	for i, e := range v.Entries {
		if r.out.done() {
			break
		}
		if !inline {
			r.indent(depth + 1)
		} else if i > 0 {
			r.out.text(Style{}, ", ")
		}
		if sorted != nil {
			e = sorted[i].MapEntry
			r.writeKey(sorted[i], keyName, depth+1)
		} else {
			r.part(e.Key, keyName, depth+1)
		}
		r.out.text(Style{}, ": ")
		r.entryValue(e, elemName, depth+1)
		if !inline {
			r.out.text(Style{}, "\n")
		}
	}
	r.inline = saved
	if !inline {
		r.indent(depth)
	}
	r.out.text(c.CloseBrace, "}")
}

// entryValue renders a map entry's value, or its redaction placeholder when
// the key matches WithRedactKeys. elemName is the name the map's reflect
// name gives the element type.
func (r *renderer) entryValue(e MapEntry, elemName string, depth int) {
	if rk := r.cfg.redactKeys; rk != nil {
		if name, ok := redactKeyName(e.Key); ok && slices.Contains(rk.Keys, name) {
			r.fill(e.Value, rk.Char, rk.TextLength, false, elemName)
			return
		}
	}
	r.part(e.Value, elemName, depth)
}

// redactKeyName returns the text WithRedactKeys matches a map key against:
// a string key's raw value, or the rendering of a bool or numeric key.
// Interface wrappers are looked through. Other keys never match.
func redactKeyName(k Value) (string, bool) {
	switch k := Unwrap(k).(type) {
	case StringValue:
		return k.V, true
	case BoolValue:
		return strconv.FormatBool(k.V), true
	case IntValue:
		return strconv.FormatInt(k.V, 10), true
	case UintValue:
		return strconv.FormatUint(k.V, 10), true
	case FloatValue:
		return formatFloat(k.V), true
	case ComplexValue:
		return formatComplex(k.Real, k.Imag), true
	}
	return "", false
}

// mapKeySortBytes is how much of each key's plain rendering sorts a map's
// entries; see WithMapOrder. It bounds the work of sorting: a key is
// rendered only this far to find its place.
const mapKeySortBytes = 256

// renderState is shared by the renderers of one Format call.
type renderState struct {
	// orders holds the display order of maps sorted by a renderer with keep
	// set, until a renderer without it takes the order to render the map.
	orders map[orderID][]*sortedEntry
	// cmp breaks ties between keys whose sort prefixes are equal, by
	// structural identity, and remembers the canonical order of every
	// entry list it sorts for the rest of the call.
	cmp comparison
	// pad caches indentation: cfg.indent repeated a power-of-two times.
	pad string
}

func newRenderState() *renderState {
	return &renderState{cmp: comparison{exact: true, sorting: 1}}
}

// orderID identifies a map's entries in one rendering mode: a map's keys
// render differently inline, so they may sort differently.
type orderID struct {
	first  *MapEntry
	n      int
	inline bool
}

// sortedEntry is a map entry with its sort prefix: the first
// mapKeySortBytes bytes of its key's plain rendering, unindented.
type sortedEntry struct {
	MapEntry
	plain string
	// whole reports that plain is the key's whole rendering; styled is then
	// its colored form, and indents says where its lines' indentation is,
	// so that writeKey can write it at any depth.
	whole   bool
	styled  string
	indents []indentMark
}

// writeKey writes e's key as it renders depth levels deep: from its sort
// prefix when that is whole, which renders it exactly, since depth changes
// a rendering only through its indentation. keyName is the name the map's
// reflect name gives the key type.
func (r *renderer) writeKey(e *sortedEntry, keyName string, depth int) {
	if !e.whole {
		r.part(e.Key, keyName, depth)
		return
	}
	var p, st int32
	for _, m := range e.indents {
		r.out.rendered(e.plain[p:m.plain], e.styled[st:m.styled])
		r.indent(depth + int(m.levels))
		p, st = m.plain+m.width, m.styled+m.width
	}
	r.out.rendered(e.plain[p:], e.styled[st:])
}

// sortedEntries returns v's entries in display order. r.inline must be set
// as v's entries render.
//
// Entries sort by the first mapKeySortBytes bytes of their key's plain
// rendering, made as if the map were at the top level, without the
// indentation of the lines a key continues on. Indentation is the same on
// both sides of the first difference between two keys, so leaving it out
// changes no order; it also makes a map's order independent of where it
// sits. Keys that render alike that far (NaN keys, keys that differ only
// past the WithMaxBytes cut or the sort prefix, opaque keys with equal
// decoded text) are ordered by their structure, and entries whose keys are
// identical by the structure of their values, so the order never depends
// on the order of the entries on the wire.
//
// Each key is rendered only as far as its sort prefix, and the maps inside
// it are sorted once: a renderer with keep set remembers their order, which
// the renderer that later renders the key takes. A key whose prefix is its
// whole rendering is written from the prefix and not rendered again.
func (r *renderer) sortedEntries(v MapValue, keyName string) []*sortedEntry {
	id := orderID{&v.Entries[0], len(v.Entries), r.inline}
	if es, ok := r.st.orders[id]; ok {
		if !r.keep {
			delete(r.st.orders, id)
		}
		return es
	}
	color := r.cfg.colored()
	ps := &prefixSink{limit: mapKeySortBytes, color: color}
	spans := make([]keySpan, len(v.Entries)+1)
	cut := make([]bool, len(v.Entries))
	for i, e := range v.Entries {
		ps.next()
		spans[i] = ps.start
		kr := renderer{cfg: r.cfg, out: ps, st: r.st, inline: r.inline, keep: true}
		kr.part(e.Key, keyName, 0)
		cut[i] = ps.cut
	}
	ps.next()
	spans[len(v.Entries)] = ps.start

	// One string holds every key's text, which the entries slice.
	plain, styled := ps.plain.String(), ps.styled.String()
	entries := make([]sortedEntry, len(v.Entries))
	es := make([]*sortedEntry, len(v.Entries))
	for i, e := range v.Entries {
		lo, hi := spans[i], spans[i+1]
		se := &entries[i]
		*se = sortedEntry{MapEntry: e, plain: plain[lo.plain:hi.plain]}
		if !cut[i] {
			se.whole, se.styled, se.indents = true, se.plain, ps.indents[lo.indents:hi.indents]
			if color {
				se.styled = styled[lo.styled:hi.styled]
			}
		}
		es[i] = se
	}
	slices.SortFunc(es, func(a, b *sortedEntry) int {
		if c := strings.Compare(a.plain, b.plain); c != 0 {
			return c
		}
		if c := r.st.cmp.compare(a.Key, b.Key); c != 0 {
			return c
		}
		return r.st.cmp.compare(a.Value, b.Value)
	})
	if r.keep {
		if r.st.orders == nil {
			r.st.orders = make(map[orderID][]*sortedEntry)
		}
		r.st.orders[id] = es
	}
	return es
}

// fits reports whether render, which renders one collection, produces a
// single line of at most the inline width. render runs against a bounded
// probe, so this costs at most the inline width.
func (r *renderer) fits(render func(p *renderer)) bool {
	m := &measureSink{limit: r.cfg.width(), bounded: true}
	render(&renderer{cfg: r.cfg, out: m, st: r.st, inline: true, probe: true})
	return !m.done()
}

// fill writes the redaction placeholder for v: textLength copies of char
// ('*' when zero). With textLength 0 the count is the rune width of v's
// rendering when that is a single line, and 3 when it spans several lines
// (see [RedactConfig]). typeMatched is set when v itself matched
// WithRedactTypes, so the width is taken from v's unredacted rendering.
// part is the name v's container gives v's type, if any.
func (r *renderer) fill(v Value, char rune, textLength int, typeMatched bool, part string) {
	if char == 0 {
		char = '*'
	}
	n := textLength
	if n <= 0 {
		n = r.lineWidth(v, typeMatched, part)
	}
	r.out.text(Style{}, strings.Repeat(string(char), n))
}

// lineWidth returns the rune width of v's rendering when it fits on one
// line, or 3 when it does not. Measuring stops at the first newline, so
// this costs at most the width of one line of v.
func (r *renderer) lineWidth(v Value, skipTypeCheck bool, part string) int {
	m := &measureSink{}
	mr := renderer{cfg: r.cfg, out: m, st: r.st, keep: r.keep}
	if skipTypeCheck {
		mr.unredacted(v, 0, part)
	} else {
		mr.part(v, part, 0)
	}
	if m.newline {
		return 3
	}
	return m.runes
}

// indent writes depth levels of indentation, unless the sink wants no more
// output: a probe that ended at a newline still closes the collections it
// was inside, and must not build their indentation.
func (r *renderer) indent(depth int) {
	if r.out.done() {
		return
	}
	n := depth * len(r.cfg.indent)
	st := r.st
	if st.pad == "" {
		st.pad = r.cfg.indent
	}
	for len(st.pad) < n {
		st.pad += st.pad
	}
	r.out.indent(st.pad[:n], depth)
}

// typeRedacted reports whether v's type name matches one of names; see
// [WithRedactTypes]. qualified is the TypeName of the interface v was
// stored in, or "" when v was not read through an interface. part is the
// name the reflect name of v's container gives v's type, or "": it stands
// in for the name of a struct, map, slice, array or opaque value gob sent
// unnamed, without its package, as a bare wire name.
func typeRedacted(names []string, v Value, qualified, part string) bool {
	var wire, decodedBy string
	named := true
	switch v := v.(type) {
	case StructValue:
		wire = v.TypeName
	case MapValue:
		wire = v.TypeName
	case SliceValue:
		wire = v.TypeName
	case ArrayValue:
		wire = v.TypeName
	case InterfaceValue:
		wire, named = v.TypeName, false
	case OpaqueValue:
		wire, decodedBy = v.TypeName, v.DecodedBy
	default:
		named = false
	}
	if wire == "" && named && part != "" {
		// The package in a reflect name is the package's name, not the
		// import path a registered name has, so it is left out.
		wire, _ = unqualifiedTypeName(strings.TrimLeft(part, "*"))
	}
	if wire == "" && qualified == "" && decodedBy == "" {
		return false
	}
	// The decoder's name is a registered, package-qualified name, matched
	// like an interface's.
	return slices.ContainsFunc(names, func(n string) bool {
		return typeNameMatches(n, wire, qualified) || decodedBy != "" && typeNameMatches(n, "", decodedBy)
	})
}

// typeNameMatches reports whether the configured type name selects a value
// whose type name in the stream is wire. qualified is the package-qualified
// name of the interface the value was stored in, if any.
//
// gob names a directly encoded value by its bare type name ("Time") and an
// interface value by the qualified name it was registered under
// ("time.Time"). An exact match on either name counts. Beyond that, a bare
// configured name matches the bare form of either name, and a qualified one
// matches a bare wire name with the same bare form, but only when the value
// has no qualified name to compare against. Leading '*'s are ignored.
func typeNameMatches(configured, wire, qualified string) bool {
	configured = strings.TrimLeft(configured, "*")
	wire = strings.TrimLeft(wire, "*")
	qualified = strings.TrimLeft(qualified, "*")
	if configured == "" {
		return false
	}
	if configured == wire || configured == qualified {
		return true
	}
	short, isQualified := unqualifiedTypeName(configured)
	wireShort, wireQualified := unqualifiedTypeName(wire)
	if isQualified {
		return qualified == "" && !wireQualified && short == wireShort
	}
	qualifiedShort, _ := unqualifiedTypeName(qualified)
	return short == wireShort || qualified != "" && short == qualifiedShort
}

// unqualifiedTypeName strips the package path from a type name:
// "example.com/m/pkg.Pair[pkg.X]" becomes "Pair[pkg.X]". It reports whether
// there was a package path to strip.
func unqualifiedTypeName(name string) (string, bool) {
	head := name
	if i := strings.IndexByte(head, '['); i >= 0 {
		head = head[:i]
	}
	if dot := strings.LastIndexByte(head, '.'); dot >= 0 {
		return name[dot+1:], true
	}
	return name, false
}

// — Bytes ————————————————————————————————————————————————————————————————————

// fmtBytes renders a []byte value. When no explicit BytesFormat is set,
// printable UTF-8 slices are rendered as a Go-quoted string. Otherwise, the
// requested format is used.
func fmtBytes(b []byte, cfg *formatConfig) string {
	if !cfg.bytesFormatExplicit && isPrintableUTF8(b) {
		truncated, ellipsis := truncateBytes(b, cfg.maxBytes)
		s := strconv.Quote(string(truncated))
		if ellipsis {
			s += "…"
		}
		return s
	}
	return fmtBytesWithFormat(b, cfg)
}

// FormatBytes encodes b using the given BytesFormat, truncating to maxBytes raw
// bytes before encoding when maxBytes > 0 and len(b) exceeds it. A '…' suffix
// is appended when truncation occurs. An empty slice always returns "[]".
//
// The printable-UTF-8 shortcut used by [Format] for [BytesValue] is intentionally
// absent here; the requested format is always applied.
func FormatBytes(b []byte, format BytesFormat, maxBytes int) string {
	cfg := &formatConfig{bytesFormat: format, maxBytes: maxBytes}
	return fmtBytesWithFormat(b, cfg)
}

// fmtBytesWithFormat encodes b using the BytesFormat in cfg, without the
// printable-UTF-8 shortcut. Used directly for OpaqueValue.Raw rendering.
func fmtBytesWithFormat(b []byte, cfg *formatConfig) string {
	if len(b) == 0 {
		return "[]"
	}
	switch cfg.bytesFormat {
	case BytesBase64:
		truncated, ellipsis := truncateBytes(b, cfg.maxBytes)
		s := base64.StdEncoding.EncodeToString(truncated)
		if ellipsis {
			s += "…"
		}
		return s
	case BytesLiteral:
		truncated, ellipsis := truncateBytes(b, cfg.maxBytes)
		var sb strings.Builder
		sb.Grow(len("[]byte{}…") + 6*len(truncated))
		sb.WriteString("[]byte{")
		for i, byt := range truncated {
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString("0x")
			sb.WriteByte(hexDigits[byt>>4])
			sb.WriteByte(hexDigits[byt&0xf])
		}
		sb.WriteString("}")
		if ellipsis {
			sb.WriteString("…")
		}
		return sb.String()
	default: // BytesHex
		return fmtHex(b, cfg.maxBytes)
	}
}

const hexDigits = "0123456789abcdef"

// truncateBytes returns b truncated to maxBytes (if maxBytes > 0 and len(b)
// exceeds it) and a boolean indicating whether truncation occurred.
func truncateBytes(b []byte, maxBytes int) ([]byte, bool) {
	if maxBytes > 0 && len(b) > maxBytes {
		return b[:maxBytes], true
	}
	return b, false
}

// isPrintableUTF8 reports whether b is valid UTF-8 where every rune is
// printable. Empty slices return false so they render unambiguously as "[]"
// rather than the ambiguous "".
func isPrintableUTF8(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	if !utf8.Valid(b) {
		return false
	}
	for _, r := range string(b) {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// fmtHex returns the lowercase hex encoding of b, truncated to maxBytes with a
// '…' suffix when maxBytes > 0 and len(b) exceeds it.
func fmtHex(b []byte, maxBytes int) string {
	if maxBytes > 0 && len(b) > maxBytes {
		return hex.EncodeToString(b[:maxBytes]) + "…"
	}
	return hex.EncodeToString(b)
}
