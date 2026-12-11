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
// time.Time arrives with its bare type name ("Time"), but a pointer field
// arrives with an empty name, and once a process has encoded a type through
// a pointer at the top level, gob sends that type's name as empty for the
// rest of the process's life. Only a value sent through an interface carries
// a reliable name: the one it was registered under with gob.Register.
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
// not retain raw, must not panic (a panic is recovered and treated as an
// error) and must be safe for concurrent use.
//
// The result is stored in [OpaqueValue.Decoded], which holds only strings,
// bools and values of the predeclared integer and float types. A value of a
// defined type with one of those underlying types is converted to it, and
// any other value is stored as its fmt.Sprint text.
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
//  3. unless [WithoutBuiltins] is given, the built-in decoders: the one for
//     the interface name, then the one for the wire name, then, when no
//     name identifies the type, every built-in whose format the blob's
//     content matches.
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
// an empty name for every pointer field and, once its name cache has been
// cleared that way, for every later value of the type, so fn sees blobs of
// many types: it must validate its input and return an error for blobs it
// does not recognize. [OpaqueInfo.InterfaceName] may still name the type.
// A nil fn is ignored.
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
		v, err := safeDecode(decode)
		if err != nil {
			if !guessed {
				lastErr = by + ": " + err.Error()
			}
			return false
		}
		if v = normalizeDecoded(v); v == nil {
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
// at most once and each only for the encoding its type uses:
//
//  1. the built-in for the interface name;
//  2. the built-in for the bare wire name, unless the interface name is a
//     qualified form of the wire name for some other type, such as
//     "myapp.Addr" for "Addr", which shows the bare name is a collision;
//  3. when the wire name is empty and no interface name identifies a type
//     other than a built-in, every sniffable built-in, as a guess.
func builtinCandidates(info OpaqueInfo) []candidate {
	var out []candidate
	add := func(b *builtin, guessed bool) {
		if b == nil || b.encoding != info.Encoding {
			return
		}
		for _, c := range out {
			if c.b == b {
				return
			}
		}
		out = append(out, candidate{b, guessed})
	}
	ifaceBuiltin := builtinsByIface[info.InterfaceName]
	if info.InterfaceName != "" {
		add(ifaceBuiltin, false)
	}
	collision := info.InterfaceName != "" && ifaceBuiltin == nil &&
		strings.HasSuffix(info.InterfaceName, "."+info.WireName)
	if info.WireName != "" && !collision {
		add(builtinsByWire[info.WireName], false)
	}
	if info.WireName == "" && (info.InterfaceName == "" || ifaceBuiltin != nil) {
		for _, b := range builtins {
			if b.sniff {
				add(b, true)
			}
		}
	}
	return out
}

// safeDecode runs an opaque decoder, converting a panic into an error.
// Wire-supplied names route blobs to decoders, so a hostile stream can feed
// any decoder arbitrary bytes; a decoder tripping over such input must
// degrade to raw-bytes display, not take the process down.
func safeDecode(decode func() (any, error)) (decoded any, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("decoder panicked: %v", p)
		}
	}()
	return decode()
}

// normalizeDecoded enforces the rule that Decoded holds only strings, bools
// and predeclared integer and float values, so the AST never carries a type
// its reader would have to import. A value of a defined type with one of
// those underlying kinds is converted to the predeclared type; any other
// value becomes its fmt.Sprint text. A nil value, including a nil pointer,
// map or slice, comes back nil.
func normalizeDecoded(v any) any {
	switch v.(type) {
	case nil, string, bool,
		int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64, uintptr,
		float32, float64:
		return v
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.String:
		return rv.String()
	case reflect.Bool:
		return rv.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return rv.Int()
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return rv.Uint()
	case reflect.Float32, reflect.Float64:
		return rv.Float()
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		if rv.IsNil() {
			return nil
		}
	}
	return fmt.Sprint(v)
}
