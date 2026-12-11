package gobspect

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"
)

// OpaqueInfo describes the opaque blob a [DecoderFunc] is asked to decode.
//
// Gob names opaque types unreliably. A struct field of a value type such as
// time.Time arrives with its bare type name ("Time"), but a pointer field, a
// map key or value and an array element arrive with an empty name, and once
// a process has encoded a type through a pointer at the top level, or in a
// map or an array, gob sends that type's name as empty for the rest of the
// process's life. Only a value sent through an interface carries a reliable
// name: the one it was registered under with gob.Register.
type OpaqueInfo struct {
	// WireName is the type's CommonType.Name from the stream: the bare type
	// name, such as "Time", or empty. It is also OpaqueValue.TypeName.
	WireName string
	// InterfaceName is the gob.Register name of the enclosing interface
	// value, such as "time.Time" or "*big.Int", when the blob is that
	// interface's concrete value; otherwise it is empty.
	InterfaceName string
	// TypeID is the stream-scoped type ID of the blob's type.
	TypeID int
	// Encoding is EncodingGob for a GobEncoder and EncodingBinary for a
	// BinaryMarshaler.
	Encoding OpaqueEncoding
}

// DecoderFunc decodes the raw bytes of a GobEncoder or BinaryMarshaler blob
// into a human-meaningful value.
//
// It should validate raw and return an error for bytes it does not
// recognize, so that decoding falls through to the next candidate. Returning
// (nil, nil) declines the blob the same way, without an error. A decoder must
// not retain raw, must not panic and must be safe for concurrent use. A
// panic, in the decoder or in the Error or String method of what it
// returns, is recovered and treated as an error.
//
// The result is stored in [OpaqueValue.Decoded], which holds only strings,
// bools and values of the predeclared integer and float types. A pointer is
// followed to the value it points to. A value of a defined type with one of
// those underlying types is converted to it, and any other value is stored
// as its fmt.Sprint text.
type DecoderFunc func(info OpaqueInfo, raw []byte) (any, error)

// WithDecoder registers fn for opaque blobs whose type is named name: either
// the gob.Register name of the interface value the blob arrives in
// ([OpaqueInfo.InterfaceName], such as "myapp/internal.Token") or the bare
// wire name ([OpaqueInfo.WireName], such as "Token"). An empty name matches
// nothing; use [WithUnnamedDecoder] for blobs gob sends without a name.
// A later WithDecoder for the same name replaces an earlier one, and a nil fn
// is ignored.
//
// Decoders are tried in this order, and the first to succeed wins:
//
//  1. the caller's decoders registered for the interface name, then for the
//     wire name;
//  2. for a blob with an empty wire name, the caller's unnamed decoders, in
//     the order given;
//  3. unless [WithoutBuiltins] is given, the built-in decoders: when the
//     interface name is a built-in type's, that built-in alone; otherwise
//     the one for the wire name; otherwise, for a blob with no wire name,
//     every built-in whose format the blob's content matches, as a guess.
//
// The caller's decoders therefore take precedence over the built-ins, and a
// caller's decoder that fails leaves the blob to the built-ins.
func WithDecoder(name string, fn DecoderFunc) Option {
	return func(s *settings) {
		if fn != nil {
			s.decoders[name] = fn
		}
	}
}

// WithUnnamedDecoder adds fn to the decoders tried, in the order given, for
// opaque blobs whose wire type name is empty, before any built-in. Gob sends
// an empty name for every pointer, map key and value and array element and,
// once a process has first encoded a type in one of those shapes, for every
// later value of the type, so fn sees blobs of many types: it must validate
// its input and return an error for blobs it does not recognize.
// [OpaqueInfo.InterfaceName] may still name the type. A nil fn is ignored.
func WithUnnamedDecoder(fn DecoderFunc) Option {
	return func(s *settings) {
		if fn != nil {
			s.unnamedDecoders = append(s.unnamedDecoders, fn)
		}
	}
}

// WithoutBuiltins disables every built-in opaque decoder, by name and by
// content, leaving only the caller's decoders and the universal
// TextMarshaler handling.
func WithoutBuiltins() Option {
	return func(s *settings) { s.noBuiltins = true }
}

// WithTimeFormat sets the layout the built-in decoder renders time.Time
// values with. The layout must be a valid Go time format string (see the
// time package). Default: time.RFC3339Nano. It does not affect a decoder
// registered with [WithDecoder].
func WithTimeFormat(layout string) Option {
	return func(s *settings) { s.timeLayout = layout }
}

// byText is the DecodedBy of a TextMarshaler blob, which needs no decoder.
const byText = "encoding.TextMarshaler"

// decodeOpaque sets ov's Decoded, DecodedBy, Guessed and DecodeErr. iface is
// the name of the interface value ov is the concrete value of, if any.
func (ins *Inspector) decodeOpaque(ov *OpaqueValue, iface string) {
	if ov.Encoding == EncodingText {
		// TextMarshaler blobs are valid UTF-8 text by contract.
		ov.Decoded, ov.DecodedBy = string(ov.Raw), byText
		return
	}
	info := OpaqueInfo{
		WireName:      ov.TypeName,
		InterfaceName: iface,
		TypeID:        ov.GobTypeID,
		Encoding:      ov.Encoding,
	}
	var lastErr string
	// try runs one decoder and reports whether it succeeded. Errors from
	// built-ins tried only by sniffing are not kept: a blob of a type
	// nothing knows fails every sniffer, and those errors say nothing.
	try := func(by string, guessed bool, decode func() (any, error)) bool {
		v, errText := runDecoder(decode)
		if errText != "" {
			if !guessed {
				lastErr = by + ": " + errText
			}
			return false
		}
		if v == nil {
			return false
		}
		ov.Decoded, ov.DecodedBy, ov.Guessed, ov.DecodeErr = v, by, guessed, ""
		return true
	}
	user := func(fn DecoderFunc) func() (any, error) {
		return func() (any, error) { return fn(info, ov.Raw) }
	}

	for _, name := range opaqueNames(info) {
		if fn, ok := ins.decoders[name]; ok && try(name, false, user(fn)) {
			return
		}
	}
	if info.WireName == "" {
		for i, fn := range ins.unnamedDecoders {
			if try("unnamed["+strconv.Itoa(i)+"]", false, user(fn)) {
				return
			}
		}
	}
	if !ins.noBuiltins {
		for _, c := range builtinCandidates(info) {
			decode := func() (any, error) { return c.b.decode(ov.Raw, ins, c.guessed) }
			if try(c.b.name, c.guessed, decode) {
				return
			}
		}
	}
	ov.DecodeErr = lastErr
}

// opaqueNames returns the names a blob's type is known by, most specific
// first and without duplicates.
func opaqueNames(info OpaqueInfo) []string {
	names := make([]string, 0, 2)
	if info.InterfaceName != "" {
		names = append(names, info.InterfaceName)
	}
	if info.WireName != "" && info.WireName != info.InterfaceName {
		names = append(names, info.WireName)
	}
	return names
}

// candidate is a built-in decoder to try, and whether trying it is a guess.
type candidate struct {
	b       *builtin
	guessed bool
}

// builtinCandidates returns the built-ins to try for a blob, in order, each
// only for the encoding its type uses:
//
//  1. When the interface name is one of a built-in's gob.Register names,
//     that built-in alone. The name is reliable, so if the built-in rejects
//     the blob, no other built-in gets it.
//  2. Otherwise, the built-in for the bare wire name, unless the interface
//     name is a qualified form of the wire name for some other type, such
//     as "myapp.Addr" for "Addr", which shows the bare name is a collision.
//  3. Otherwise, when the wire name is empty, every sniffable built-in, as a
//     guess. An interface name no built-in has does not prevent this: the
//     blob is guessed as it would be in a pointer field.
func builtinCandidates(info OpaqueInfo) []candidate {
	if b := builtinsByIface[info.InterfaceName]; info.InterfaceName != "" && b != nil {
		if b.encoding != info.Encoding {
			return nil
		}
		return []candidate{{b, false}}
	}
	if info.WireName != "" {
		b := builtinsByWire[info.WireName]
		if b == nil || b.encoding != info.Encoding || strings.HasSuffix(info.InterfaceName, "."+info.WireName) {
			return nil
		}
		return []candidate{{b, false}}
	}
	return sniffers[info.Encoding]
}

// sniffers holds, for each encoding, the built-ins that may be guessed from
// a blob's content, in the order builtins lists them. It never changes.
var sniffers = func() map[OpaqueEncoding][]candidate {
	m := make(map[OpaqueEncoding][]candidate)
	for _, b := range builtins {
		if b.sniff {
			m[b.encoding] = append(m[b.encoding], candidate{b, true})
		}
	}
	return m
}()

// runDecoder runs an opaque decoder and normalizes what it returns. It
// returns the normalized value, or the text of the error the decoder
// returned or of the panic it raised. A decoder sees bytes a hostile stream
// chose, and a caller's decoder is code gobspect does not control, so
// nothing it does may escape: neither a panic in the decoder, nor one in the
// Error method of the error it returns or in the formatting of its result,
// nor one in formatting the panic value itself.
func runDecoder(decode func() (any, error)) (v any, errText string) {
	defer func() {
		if p := recover(); p != nil {
			v, errText = nil, "decoder panicked: "+panicText(p)
		}
	}()
	v, err := decode()
	if err != nil {
		return nil, err.Error()
	}
	if v, err = normalizeDecoded(v); err != nil {
		return nil, err.Error()
	}
	return v, ""
}

// panicText describes a recovered panic value. fmt recovers a panic in the
// value's Error or String method, but not a second panic while it formats
// the first one's value, so that is recovered here.
func panicText(p any) (s string) {
	defer func() {
		if recover() != nil {
			s = fmt.Sprintf("a %T value whose formatting panics", p)
		}
	}()
	return fmt.Sprint(p)
}

// maxPointerHops bounds how many pointers normalizeDecoded follows, so that
// a pointer cycle (type P *P) ends.
const maxPointerHops = 64

// normalizeDecoded enforces the rule that Decoded holds only strings, bools
// and predeclared integer and float values, so the AST never carries a type
// its reader would have to import, nor a pointer whose address would make
// the output differ from run to run. Pointers are followed to what they
// point to. A value with a string, bool, integer or float underlying type
// is converted to the predeclared type (int64, uint64 or float64 for the
// numbers, unless it already has a predeclared type); any other value
// becomes its fmt.Sprint text, taken through the last pointer, if any, so
// that a *big.Int formats with its String method. A nil value, including a
// nil pointer, map or slice, comes back nil.
//
// It never panics: a panic while formatting v becomes the error.
func normalizeDecoded(v any) (any, error) {
	if x, ok := predeclared(v); ok {
		return x, nil
	}
	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Pointer {
		for hops := 0; rv.Kind() == reflect.Pointer || rv.Kind() == reflect.Interface; hops++ {
			if rv.IsNil() {
				return nil, nil
			}
			if hops == maxPointerHops {
				return nil, fmt.Errorf("more than %d pointers to follow in a %T", maxPointerHops, v)
			}
			// The text of a value is taken through the pointer to it, where
			// its pointer-receiver methods are, and the text of an
			// interface's value from the value itself.
			ptr := rv.Kind() == reflect.Pointer
			if ptr {
				v = rv.Interface()
			}
			rv = rv.Elem()
			if !ptr {
				v = rv.Interface()
			}
		}
		if x, ok := predeclared(rv.Interface()); ok {
			return x, nil
		}
	}
	switch rv.Kind() {
	case reflect.String:
		return rv.String(), nil
	case reflect.Bool:
		return rv.Bool(), nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return rv.Int(), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return rv.Uint(), nil
	case reflect.Float32, reflect.Float64:
		return rv.Float(), nil
	case reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		if rv.IsNil() {
			return nil, nil
		}
	}
	return sprint(v)
}

// predeclared returns v and true if v is nil or of a type Decoded may hold.
func predeclared(v any) (any, bool) {
	switch v.(type) {
	case nil, string, bool,
		int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64, uintptr,
		float32, float64:
		return v, true
	}
	return nil, false
}

// sprint returns fmt.Sprint(v), or an error if formatting v panics. fmt
// turns a panic in a method of a value it formats into text, so v's own
// Error or String method is called here, where its panic is an error
// instead, as fmt.Sprint would call it.
func sprint(v any) (s string, err error) {
	defer func() {
		if p := recover(); p != nil {
			s, err = "", fmt.Errorf("formatting a %T panicked: %s", v, panicText(p))
		}
	}()
	switch x := v.(type) {
	case fmt.Formatter:
	case error:
		return x.Error(), nil
	case fmt.Stringer:
		return x.String(), nil
	}
	return fmt.Sprint(v), nil
}
