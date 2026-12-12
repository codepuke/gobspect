package gobspect

import (
	"errors"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ErrStreamConsumed is returned, or yielded as the first error, by a
// [Stream] accessor that cannot read the stream because an earlier pass
// already has: a second call to Values, Messages or Stats, or Collect or
// Schema after Messages. Create a new Stream to read the data again.
var ErrStreamConsumed = errors.New("gobspect: stream already consumed")

// ErrReadLimit is matched, with [errors.Is], by the error a [Stream] returns
// when reading the stream would pass the limit [WithReadLimit] sets. The
// error reads "stream passes the read limit of N bytes", and the
// [DecodeError] around it gives the message and offset where reading stopped.
// It is fatal, like every framing error.
var ErrReadLimit = errors.New("stream passes the read limit")

// readLimitError is the cause of the DecodeError for a stream that passes
// the read limit. It matches ErrReadLimit, and says what the limit is.
type readLimitError struct{ limit int64 }

func (e readLimitError) Error() string {
	return "stream passes the read limit of " + strconv.FormatInt(e.limit, 10) + " bytes"
}

// Is reports whether target is ErrReadLimit.
func (e readLimitError) Is(target error) bool { return target == ErrReadLimit }

// DecodeError reports a failure to decode a gob stream. Every error a
// [Stream] returns, apart from [ErrStreamConsumed], is a *DecodeError. Use [errors.As] to read its position,
// and [errors.Is] to match its cause: a stream that ends partway through a
// message, for example, matches [io.ErrUnexpectedEOF].
type DecodeError struct {
	// Message is the 0-based index of the message being read when decoding
	// stopped. A value whose interface fields continue into later messages
	// can fail in one of those, so Message may be past the value's first
	// message.
	Message int
	// Offset is the byte offset from the start of the stream at which
	// decoding stopped: just past the last byte consumed before the failure
	// was detected. A truncated stream fails at its end.
	Offset int64
	// Path locates the failing item inside the top-level value, in Go-like
	// syntax: ".Field" for a struct field, "[3]" for a slice or array
	// element, `["key"]` for the value under a scalar map key, "{key 3}" and
	// "{value 3}" for the key or value of the fourth map entry when the key
	// cannot be shown, and ".(T)" for the concrete value of an interface. A
	// path deeper than 32 segments keeps its outermost and innermost 16. Path
	// is empty when the failure lies outside a value: in the message framing,
	// in a type definition, or in reading the value's type ID.
	Path string
	// Err is the underlying cause.
	Err error
}

// Error formats the error as "gob: message N at offset O[, path P]: cause".
func (e *DecodeError) Error() string {
	var b strings.Builder
	b.WriteString("gob: message ")
	b.WriteString(strconv.Itoa(e.Message))
	b.WriteString(" at offset ")
	b.WriteString(strconv.FormatInt(e.Offset, 10))
	if e.Path != "" {
		b.WriteString(", path ")
		b.WriteString(e.Path)
	}
	b.WriteString(": ")
	b.WriteString(e.Err.Error())
	return b.String()
}

// Unwrap returns the underlying cause.
func (e *DecodeError) Unwrap() error { return e.Err }

// — value paths ———————————————————————————————————————————————————————————

// pathKeep is how many segments a pathError keeps at each end of the path.
const pathKeep = 16

// maxPathName caps the bytes of a wire-supplied name shown in a path or an
// error message, so a hostile name cannot bloat the error.
const maxPathName = 64

type segKind uint8

const (
	segField    segKind = iota // .Name
	segIndex                   // [i]
	segMapKey                  // {key i}
	segMapValue                // [key] or {value i}
	segConcrete                // .(Type)
)

// pathSeg is one step from a composite value into the child that failed.
type pathSeg struct {
	kind segKind
	idx  uint64
	name string // field name, concrete type name, or rendered scalar map key
}

// pathError carries a value decoding failure up the recursive decoder,
// collecting its location on the way. Each level adds a segment in O(1)
// without formatting anything, and only the pathKeep innermost and outermost
// segments are kept, so a failure at the nesting limit costs constant memory
// however deep it is. The path is rendered once, by DecodeError.
type pathError struct {
	inner []pathSeg // the first pathKeep segments added, innermost first
	outer []pathSeg // ring buffer of the latest pathKeep segments added
	n     int       // segments added in total
	err   error
}

// atSeg records that err happened inside the child of a composite value
// that seg identifies, starting a pathError on the first call.
func atSeg(err error, seg pathSeg) error {
	pe, ok := err.(*pathError)
	if !ok {
		pe = &pathError{err: err}
	}
	pe.n++
	switch {
	case len(pe.inner) < pathKeep:
		pe.inner = append(pe.inner, seg)
	case len(pe.outer) < pathKeep:
		pe.outer = append(pe.outer, seg)
	default:
		pe.outer[(pe.n-pathKeep-1)%pathKeep] = seg
	}
	return pe
}

// Error renders the path and cause. A Stream never returns a pathError
// directly; this exists so one is still readable if it escapes.
func (e *pathError) Error() string { return e.path() + ": " + e.err.Error() }

func (e *pathError) Unwrap() error { return e.err }

// path renders the collected segments from the outermost to the innermost.
func (e *pathError) path() string {
	var b strings.Builder
	if k := len(e.outer); k > 0 {
		newest := (e.n - pathKeep - 1) % pathKeep
		for i := range k {
			writeSeg(&b, e.outer[(newest-i+k)%k])
		}
		if elided := e.n - len(e.inner) - k; elided > 0 {
			b.WriteString("…(")
			b.WriteString(strconv.Itoa(elided))
			b.WriteString(" more)…")
		}
	}
	for i := len(e.inner) - 1; i >= 0; i-- {
		writeSeg(&b, e.inner[i])
	}
	return b.String()
}

func writeSeg(b *strings.Builder, s pathSeg) {
	switch s.kind {
	case segField:
		b.WriteByte('.')
		b.WriteString(pathName(s.name))
	case segIndex:
		b.WriteByte('[')
		b.WriteString(strconv.FormatUint(s.idx, 10))
		b.WriteByte(']')
	case segMapKey:
		b.WriteString("{key ")
		b.WriteString(strconv.FormatUint(s.idx, 10))
		b.WriteByte('}')
	case segMapValue:
		if s.name != "" {
			b.WriteByte('[')
			b.WriteString(s.name)
			b.WriteByte(']')
			return
		}
		b.WriteString("{value ")
		b.WriteString(strconv.FormatUint(s.idx, 10))
		b.WriteByte('}')
	case segConcrete:
		b.WriteString(".(")
		b.WriteString(pathName(s.name))
		b.WriteByte(')')
	}
}

// pathName returns a wire-supplied name for display in a path: as is when it
// is short and printable, otherwise quoted and truncated.
func pathName(s string) string {
	if s != "" && len(s) <= maxPathName && utf8.ValidString(s) &&
		strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) < 0 {
		return s
	}
	return quoteName(s)
}

// quoteName quotes a wire-supplied name for an error message, truncating it
// to maxPathName bytes.
func quoteName(s string) string {
	if len(s) <= maxPathName {
		return strconv.Quote(s)
	}
	return strconv.Quote(s[:maxPathName]) + "…"
}

// mapKeyLabel renders a decoded map key for a path segment, or returns ""
// when the key is not a scalar that can be shown compactly.
func mapKeyLabel(key Value) string {
	switch k := key.(type) {
	case StringValue:
		return quoteName(k.V)
	case IntValue:
		return strconv.FormatInt(k.V, 10)
	case UintValue:
		return strconv.FormatUint(k.V, 10)
	case BoolValue:
		return strconv.FormatBool(k.V)
	}
	return ""
}
