package gobspect

import (
	"encoding/base64"
	"fmt"
	"io"
	"math"
	"strconv"
	"unicode/utf8"
)

// JSONOption configures [ToJSON], [ToJSONIndent] and [ToJSONTo].
type JSONOption func(*jsonConfig)

type jsonConfig struct {
	nonFiniteAsNull   bool
	largeIntsAsString bool
	prefix, indent    string
	indented          bool
}

// WithNonFiniteAsNull controls how non-finite floats (NaN, +Inf, -Inf) are
// serialized: float values, the real and imaginary parts of complex values,
// and float opaque decoded values. JSON has no representation for them as
// numbers, so by default they are emitted as the strings "NaN", "+Inf", and
// "-Inf". Pass true to emit JSON null instead, for consumers that expect
// numbers to never be strings. A node's "kind", or for a decoded value its
// "decodedType", says the string or null stands for a float.
func WithNonFiniteAsNull(b bool) JSONOption {
	return func(c *jsonConfig) { c.nonFiniteAsNull = b }
}

// WithLargeIntsAsStrings controls how integers beyond the range JavaScript
// numbers hold exactly, ±(2^53-1), are serialized: the "v" of int and uint
// values, and integer opaque decoded values. By default every integer is a
// JSON number, which Go, jq and other consumers with 64-bit integers read
// exactly, but which JavaScript's JSON.parse silently rounds. Pass true to
// emit such integers as decimal strings instead, such as
// "18446744073709551615"; integers within the safe range stay numbers.
func WithLargeIntsAsStrings(b bool) JSONOption {
	return func(c *jsonConfig) { c.largeIntsAsString = b }
}

// WithJSONIndent indents the output: each element of an object or array
// begins on a new line starting with prefix followed by one copy of indent
// per level of nesting, as with [encoding/json.MarshalIndent]. [ToJSONIndent]
// is [ToJSON] with this option.
func WithJSONIndent(prefix, indent string) JSONOption {
	return func(c *jsonConfig) { c.prefix, c.indent, c.indented = prefix, indent, true }
}

// ToJSON serializes a Value as a discriminated-union JSON object. Every node
// carries a "kind" field with its [Kind] name, and an object's keys are in
// sorted order. docs/01-api.md in the repository has the full field mapping
// per kind.
//
// The output is lossless: every name, string and blob in the Value can be
// recovered from it exactly. Text that is not valid UTF-8, which JSON
// strings cannot carry, is written as base64 with a marker key, as
// documented there. A Go nil Value, at the top or anywhere inside v, is
// written as a nil node, as [Unwrap] treats it.
//
// ToJSON walks v without recursion, so it handles values of any depth. The
// error result is always nil: every Value has a JSON form.
func ToJSON(v Value, opts ...JSONOption) ([]byte, error) {
	e := newJSONEncoder(nil, opts)
	e.value(v)
	return e.buf, nil
}

// ToJSONIndent is like [ToJSON] but applies indentation. prefix and indent
// follow the same semantics as [encoding/json.MarshalIndent].
func ToJSONIndent(v Value, prefix, indent string, opts ...JSONOption) ([]byte, error) {
	return ToJSON(v, append(opts[:len(opts):len(opts)], WithJSONIndent(prefix, indent))...)
}

// ToJSONTo writes the JSON form of v, as produced by [ToJSON], to w. It
// writes in chunks of about 32 KiB as the document is produced rather than
// building it in memory first, so it holds no more than a chunk and the
// text of one member at a time, however large or deep v is. It returns the
// first write error.
func ToJSONTo(w io.Writer, v Value, opts ...JSONOption) error {
	e := newJSONEncoder(w, opts)
	e.value(v)
	e.flush()
	return e.err
}

// jsonFlushSize is how much output a writer-backed jsonEncoder buffers
// before writing it out.
const jsonFlushSize = 32 << 10

// jsonEncoder writes the JSON form of a Value tree into buf, flushing it to
// w (when set) as it grows. It is driven by Walk, so it never recurses.
type jsonEncoder struct {
	cfg jsonConfig
	buf []byte
	w   io.Writer
	err error

	// levels holds, for each open JSON object or array, whether it has a
	// member yet: the next member needs a comma, and the closing bracket a
	// new line when indenting.
	levels []bool
	// pad caches indentation: the indent string repeated a power-of-two
	// times.
	pad string
}

func newJSONEncoder(w io.Writer, opts []JSONOption) *jsonEncoder {
	e := &jsonEncoder{w: w}
	for _, o := range opts {
		o(&e.cfg)
	}
	return e
}

// jsonFrame is a node whose JSON object is still open, and the kind of edge
// that reached it (0 for the root).
type jsonFrame struct {
	v   Value
	via StepKind
}

// value writes the JSON form of v. Walk yields each node after its parent,
// so the encoder opens a node's object on the way down, and closes it once
// the walk has moved past its subtree: when the path gets no longer than the
// node's depth.
func (e *jsonEncoder) value(v Value) {
	var open []jsonFrame
	for path, n := range Walk(v) {
		for len(open) > len(path) {
			e.close(open[len(open)-1])
			open = open[:len(open)-1]
		}
		var via StepKind
		if len(path) > 0 {
			st := path[len(path)-1]
			via = st.Kind
			e.attach(st)
		}
		e.open(n)
		open = append(open, jsonFrame{v: n, via: via})
		if e.err != nil {
			return
		}
	}
	for len(open) > 0 {
		e.close(open[len(open)-1])
		open = open[:len(open)-1]
	}
}

// attach writes what goes between a parent's open part and a child reached
// by st.
func (e *jsonEncoder) attach(st Step) {
	switch st.Kind {
	case StepField:
		// A field is {"name": ..., "value": ...} in the "fields" array.
		e.element()
		e.beginObject()
		e.nameKey("name", "nameEncoding", st.Name)
		e.key("value")
	case StepIndex:
		e.element()
	case StepMapKey:
		// An entry is {"key": ..., "value": ...} in the "entries" array.
		e.element()
		e.beginObject()
		e.key("key")
	case StepMapValue:
		e.key("value")
	case StepInterface:
		// The interface's own object ends in "value":.
	}
}

// open writes a node: all of a scalar or opaque one, and for a composite
// or interface the part before its children.
func (e *jsonEncoder) open(v Value) {
	switch v := v.(type) {
	case BoolValue:
		e.beginObject()
		e.kind(KindBool)
		e.key("v")
		e.buf = strconv.AppendBool(e.buf, v.V)
		e.endObject()
	case IntValue:
		e.beginObject()
		e.kind(KindInt)
		e.key("v")
		e.int(v.V)
		e.endObject()
	case UintValue:
		e.beginObject()
		e.kind(KindUint)
		e.key("v")
		e.uint(v.V)
		e.endObject()
	case FloatValue:
		e.beginObject()
		e.kind(KindFloat)
		e.key("v")
		e.float(v.V, 64)
		e.endObject()
	case ComplexValue:
		e.beginObject()
		e.key("imag")
		e.float(v.Imag, 64)
		e.kind(KindComplex)
		e.key("real")
		e.float(v.Real, 64)
		e.endObject()
	case StringValue:
		// Gob strings are arbitrary bytes; JSON strings must be UTF-8.
		e.beginObject()
		valid := utf8.ValidString(v.V)
		if !valid {
			e.key("encoding")
			e.string("base64")
		}
		e.kind(KindString)
		e.key("v")
		if valid {
			e.string(v.V)
		} else {
			e.base64(v.V)
		}
		e.endObject()
	case BytesValue:
		e.beginObject()
		e.key("encoding")
		e.string("base64")
		e.kind(KindBytes)
		e.key("v")
		e.base64(string(v.V))
		e.endObject()
	case NilValue:
		e.beginObject()
		e.kind(KindNil)
		e.endObject()
	case OpaqueValue:
		e.opaque(v)
	case InterfaceValue:
		e.beginObject()
		e.kind(KindInterface)
		e.nameKey("typeName", "typeNameEncoding", v.TypeName)
		e.key("value")
	case StructValue:
		e.beginObject()
		e.key("fields")
		e.beginArray()
	case MapValue:
		e.beginObject()
		e.elemType(v.ElemType, v.ElemTypeID)
		e.key("entries")
		e.beginArray()
	case SliceValue:
		e.beginObject()
		e.elemType(v.ElemType, v.ElemTypeID)
		e.key("elems")
		e.beginArray()
	case ArrayValue:
		e.beginObject()
		e.elemType(v.ElemType, v.ElemTypeID)
		e.key("elems")
		e.beginArray()
	}
}

// close writes the rest of the node in f once its children are written,
// and then what follows a child reached the way f was.
func (e *jsonEncoder) close(f jsonFrame) {
	switch v := f.v.(type) {
	case InterfaceValue:
		e.endObject()
	case StructValue:
		e.endArray()
		e.kind(KindStruct)
		e.typeIDAndName(v.GobTypeID, v.TypeName)
		e.endObject()
	case MapValue:
		e.endArray()
		e.nameKey("keyType", "keyTypeEncoding", v.KeyType)
		e.key("keyTypeId")
		e.buf = strconv.AppendInt(e.buf, int64(v.KeyTypeID), 10)
		e.kind(KindMap)
		e.typeIDAndName(v.GobTypeID, v.TypeName)
		e.endObject()
	case SliceValue:
		e.endArray()
		e.kind(KindSlice)
		e.typeIDAndName(v.GobTypeID, v.TypeName)
		e.endObject()
	case ArrayValue:
		e.endArray()
		e.kind(KindArray)
		e.key("len")
		e.buf = strconv.AppendInt(e.buf, int64(v.Len), 10)
		e.typeIDAndName(v.GobTypeID, v.TypeName)
		e.endObject()
	}
	switch f.via {
	case StepField, StepMapValue:
		e.endObject() // the field or entry object
	}
}

// opaque writes an OpaqueValue. The provenance keys appear only when set.
func (e *jsonEncoder) opaque(v OpaqueValue) {
	e.beginObject()
	if v.DecodeErr != "" {
		e.nameKey("decodeErr", "decodeErrEncoding", v.DecodeErr)
	}
	// "decodedBy" sorts between "decoded" and "decodedEncoding", so the
	// decoded value's markers are written after it.
	e.key("decoded")
	decodedBase64, decodedType := e.decoded(v.Decoded)
	if v.DecodedBy != "" {
		e.nameKey("decodedBy", "decodedByEncoding", v.DecodedBy)
	}
	if decodedBase64 {
		e.key("decodedEncoding")
		e.string("base64")
	}
	if decodedType != "" {
		e.key("decodedType")
		e.text(decodedType)
	}
	e.nameKey("encoding", "encodingEncoding", string(v.Encoding))
	if v.Guessed {
		e.key("guessed")
		e.buf = append(e.buf, "true"...)
	}
	e.kind(KindOpaque)
	e.key("raw")
	e.base64(string(v.Raw))
	e.typeIDAndName(v.GobTypeID, v.TypeName)
	e.endObject()
}

// decoded writes an opaque value's Decoded, normalized as decoding
// normalizes it. It reports whether it wrote a string as base64 because it
// was not valid UTF-8, and, for a number, the name of its Go type, which the
// caller writes as the "decodedType" marker: a number may be written as a
// string ("NaN", or a large integer under WithLargeIntsAsStrings) or as
// null, and the marker tells it from a decoded string or a failed decode.
func (e *jsonEncoder) decoded(d any) (base64ed bool, goType string) {
	d, err := normalizeDecoded(d)
	if err != nil {
		// Only a hand-built value can hold a Decoded that does not format.
		d = nil
	}
	switch d := d.(type) {
	case nil:
		e.buf = append(e.buf, "null"...)
	case string:
		if !utf8.ValidString(d) {
			e.base64(d)
			return true, ""
		}
		e.string(d)
	case bool:
		e.buf = strconv.AppendBool(e.buf, d)
	case int:
		e.int(int64(d))
		return false, "int"
	case int8:
		e.int(int64(d))
		return false, "int8"
	case int16:
		e.int(int64(d))
		return false, "int16"
	case int32:
		e.int(int64(d))
		return false, "int32"
	case int64:
		e.int(d)
		return false, "int64"
	case uint:
		e.uint(uint64(d))
		return false, "uint"
	case uint8:
		e.uint(uint64(d))
		return false, "uint8"
	case uint16:
		e.uint(uint64(d))
		return false, "uint16"
	case uint32:
		e.uint(uint64(d))
		return false, "uint32"
	case uint64:
		e.uint(d)
		return false, "uint64"
	case uintptr:
		e.uint(uint64(d))
		return false, "uintptr"
	case float32:
		e.float(float64(d), 32)
		return false, "float32"
	case float64:
		e.float(d, 64)
		return false, "float64"
	default:
		// normalizeDecoded leaves no other type.
		e.buf = append(e.buf, "null"...)
	}
	return false, ""
}

// elemType writes the "elemType" label and "elemTypeId" of a composite.
func (e *jsonEncoder) elemType(label string, id int) {
	e.nameKey("elemType", "elemTypeEncoding", label)
	e.key("elemTypeId")
	e.buf = strconv.AppendInt(e.buf, int64(id), 10)
}

// typeIDAndName writes the "typeId" and "typeName" keys, which end every
// object that has them.
func (e *jsonEncoder) typeIDAndName(id int, name string) {
	e.key("typeId")
	e.buf = strconv.AppendInt(e.buf, int64(id), 10)
	e.nameKey("typeName", "typeNameEncoding", name)
}

// kind writes the "kind" key.
func (e *jsonEncoder) kind(k Kind) {
	e.key("kind")
	e.text(k.String())
}

// nameKey writes key with the name s from the stream. A name that is not
// valid UTF-8 is written as base64, followed by the key marker with the
// value "base64"; marker must sort right after key among the object's keys.
func (e *jsonEncoder) nameKey(key, marker, s string) {
	e.key(key)
	if utf8.ValidString(s) {
		e.string(s)
		return
	}
	e.base64(s)
	e.key(marker)
	e.string("base64")
}

// int writes n as a JSON number, or as a string under
// WithLargeIntsAsStrings when JavaScript could not hold it exactly.
func (e *jsonEncoder) int(n int64) {
	if e.cfg.largeIntsAsString && (n > maxSafeInt || n < -maxSafeInt) {
		e.buf = append(e.buf, '"')
		e.buf = strconv.AppendInt(e.buf, n, 10)
		e.buf = append(e.buf, '"')
		return
	}
	e.buf = strconv.AppendInt(e.buf, n, 10)
}

// uint is int for unsigned values.
func (e *jsonEncoder) uint(n uint64) {
	if e.cfg.largeIntsAsString && n > maxSafeInt {
		e.buf = append(e.buf, '"')
		e.buf = strconv.AppendUint(e.buf, n, 10)
		e.buf = append(e.buf, '"')
		return
	}
	e.buf = strconv.AppendUint(e.buf, n, 10)
}

// maxSafeInt is the largest integer a float64, and so a JavaScript number,
// holds exactly along with all smaller ones: 2^53-1.
const maxSafeInt = 1<<53 - 1

// float writes f in the format encoding/json uses for a float of the given
// bit size. JSON numbers cannot be NaN or infinite, so those become the
// strings "NaN", "+Inf" and "-Inf", or null under WithNonFiniteAsNull.
func (e *jsonEncoder) float(f float64, bits int) {
	switch {
	case math.IsNaN(f) || math.IsInf(f, 0):
		if e.cfg.nonFiniteAsNull {
			e.buf = append(e.buf, "null"...)
			return
		}
		switch {
		case math.IsInf(f, 1):
			e.text("+Inf")
		case math.IsInf(f, -1):
			e.text("-Inf")
		default:
			e.text("NaN")
		}
		return
	}
	// Like encoding/json: exponent form only for very small or large
	// magnitudes, with a two-digit negative exponent trimmed ("1e-07" is
	// written "1e-7").
	format := byte('f')
	if abs := math.Abs(f); abs != 0 {
		if bits == 64 && (abs < 1e-6 || abs >= 1e21) ||
			bits == 32 && (float32(abs) < 1e-6 || float32(abs) >= 1e21) {
			format = 'e'
		}
	}
	start := len(e.buf)
	e.buf = strconv.AppendFloat(e.buf, f, format, -1, bits)
	if format == 'e' {
		if n := len(e.buf) - start; n >= 4 && e.buf[len(e.buf)-4] == 'e' &&
			e.buf[len(e.buf)-3] == '-' && e.buf[len(e.buf)-2] == '0' {
			e.buf[len(e.buf)-2] = e.buf[len(e.buf)-1]
			e.buf = e.buf[:len(e.buf)-1]
		}
	}
}

// textForJSON returns the name or text s as the JSON of Schema, Stats and
// TypeInfo carries it, the way ToJSON writes names: s itself when it is
// valid UTF-8, and otherwise its standard base64 encoding, with "base64" as
// the encoding the key's marker must state. encoding/json would replace each
// invalid byte with U+FFFD instead, so distinct names would collide.
func textForJSON(s string) (text, encoding string) {
	if utf8.ValidString(s) {
		return s, ""
	}
	return base64.StdEncoding.EncodeToString([]byte(s)), "base64"
}

// textFromJSON reverses textForJSON, given the text and the encoding its
// marker states.
func textFromJSON(text, encoding string) (string, error) {
	switch encoding {
	case "":
		return text, nil
	case "base64":
		b, err := base64.StdEncoding.DecodeString(text)
		if err != nil {
			return "", fmt.Errorf("decoding base64 text %q: %w", text, err)
		}
		return string(b), nil
	}
	return "", fmt.Errorf("unknown text encoding %q", encoding)
}

// base64 writes s as a standard base64 JSON string.
func (e *jsonEncoder) base64(s string) {
	e.buf = append(e.buf, '"')
	e.buf = base64.StdEncoding.AppendEncode(e.buf, []byte(s))
	e.buf = append(e.buf, '"')
}

// text writes s, which needs no escaping, as a JSON string.
func (e *jsonEncoder) text(s string) {
	e.buf = append(e.buf, '"')
	e.buf = append(e.buf, s...)
	e.buf = append(e.buf, '"')
}

// string writes the valid UTF-8 string s as a JSON string, escaped exactly
// as encoding/json escapes it: quotes, backslashes and control characters,
// '<', '>' and '&' (as encoding/json's default HTML-safe escaping does), and
// U+2028 and U+2029.
func (e *jsonEncoder) string(s string) {
	const hex = "0123456789abcdef"
	e.buf = append(e.buf, '"')
	start := 0
	for i := 0; i < len(s); {
		b := s[i]
		if b < utf8.RuneSelf {
			if b >= 0x20 && b != '"' && b != '\\' && b != '<' && b != '>' && b != '&' {
				i++
				continue
			}
			e.buf = append(e.buf, s[start:i]...)
			switch b {
			case '"', '\\':
				e.buf = append(e.buf, '\\', b)
			case '\b':
				e.buf = append(e.buf, '\\', 'b')
			case '\f':
				e.buf = append(e.buf, '\\', 'f')
			case '\n':
				e.buf = append(e.buf, '\\', 'n')
			case '\r':
				e.buf = append(e.buf, '\\', 'r')
			case '\t':
				e.buf = append(e.buf, '\\', 't')
			default:
				e.buf = append(e.buf, '\\', 'u', '0', '0', hex[b>>4], hex[b&0xF])
			}
			i++
			start = i
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == ' ' || r == ' ' {
			e.buf = append(e.buf, s[start:i]...)
			e.buf = append(e.buf, '\\', 'u', '2', '0', '2', hex[r&0xF])
			start = i + size
		}
		i += size
	}
	e.buf = append(e.buf, s[start:]...)
	e.buf = append(e.buf, '"')
}

// beginObject opens a JSON object.
func (e *jsonEncoder) beginObject() {
	e.buf = append(e.buf, '{')
	e.levels = append(e.levels, false)
}

// endObject closes the innermost JSON object.
func (e *jsonEncoder) endObject() { e.end('}') }

// beginArray opens a JSON array.
func (e *jsonEncoder) beginArray() {
	e.buf = append(e.buf, '[')
	e.levels = append(e.levels, false)
}

// endArray closes the innermost JSON array.
func (e *jsonEncoder) endArray() { e.end(']') }

// end closes the innermost object or array with bracket. An empty one stays
// on one line, as with encoding/json.
func (e *jsonEncoder) end(bracket byte) {
	n := len(e.levels) - 1
	hadMembers := e.levels[n]
	e.levels = e.levels[:n]
	if hadMembers && e.cfg.indented {
		e.newline()
	}
	e.buf = append(e.buf, bracket)
	e.maybeFlush()
}

// element starts the next member of the innermost object or array: a comma
// after an earlier member, then, when indenting, a new line.
func (e *jsonEncoder) element() {
	e.maybeFlush()
	n := len(e.levels) - 1
	if e.levels[n] {
		e.buf = append(e.buf, ',')
	} else {
		e.levels[n] = true
	}
	if e.cfg.indented {
		e.newline()
	}
}

// key starts the next member of the innermost object with key, which needs
// no escaping.
func (e *jsonEncoder) key(key string) {
	e.element()
	e.text(key)
	e.buf = append(e.buf, ':')
	if e.cfg.indented {
		e.buf = append(e.buf, ' ')
	}
}

// newline starts a new line indented to the current nesting level.
func (e *jsonEncoder) newline() {
	e.buf = append(e.buf, '\n')
	e.buf = append(e.buf, e.cfg.prefix...)
	n := len(e.levels) * len(e.cfg.indent)
	if n == 0 {
		return
	}
	if e.pad == "" {
		e.pad = e.cfg.indent
	}
	for len(e.pad) < n {
		e.pad += e.pad
	}
	e.buf = append(e.buf, e.pad[:n]...)
}

// maybeFlush flushes the buffer once it holds jsonFlushSize bytes. Every
// member and every closing bracket passes through it, so the buffer holds at
// most jsonFlushSize bytes plus one member's text, however deep the value:
// checking only when a node closes held the whole of a deep descent's
// opening text in memory.
func (e *jsonEncoder) maybeFlush() {
	if e.w != nil && len(e.buf) >= jsonFlushSize {
		e.flush()
	}
}

// flush writes the buffered output to w, if the encoder has one, keeping
// the first error.
func (e *jsonEncoder) flush() {
	if e.w == nil || len(e.buf) == 0 {
		return
	}
	if e.err == nil {
		_, e.err = e.w.Write(e.buf)
	}
	e.buf = e.buf[:0]
}
