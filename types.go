package gobspect

import (
	"fmt"
	"slices"
	"strconv"
)

// Value is the sealed interface implemented by all AST node types.
// Use a type switch to dispatch on the concrete type.
type Value interface {
	gobValue()
	// TypeID returns the stream-scoped type ID for composite and opaque values
	// (StructValue, MapValue, SliceValue, ArrayValue, OpaqueValue).
	// Pure scalar values (IntValue, UintValue, FloatValue, ComplexValue,
	// BoolValue, StringValue, BytesValue, NilValue, InterfaceValue) return 0.
	TypeID() int
}

// StructValue represents a decoded gob struct.
type StructValue struct {
	TypeName  string
	GobTypeID int
	Fields    []Field
}

// Field is a single named field within a StructValue.
type Field struct {
	Name  string
	Value Value
}

// MapValue represents a decoded gob map.
type MapValue struct {
	TypeName  string
	GobTypeID int
	KeyType   string // descriptive label for the key type
	ElemType  string // descriptive label for the element type
	Entries   []MapEntry
}

// MapEntry is a single key-value pair within a MapValue.
type MapEntry struct {
	Key   Value
	Value Value
}

// SliceValue represents a decoded gob slice.
type SliceValue struct {
	TypeName  string
	GobTypeID int
	ElemType  string
	Elems     []Value
}

// ArrayValue represents a decoded gob array.
type ArrayValue struct {
	TypeName  string
	GobTypeID int
	ElemType  string
	Len       int
	Elems     []Value
}

// IntValue holds a decoded signed integer.
type IntValue struct{ V int64 }

// UintValue holds a decoded unsigned integer.
type UintValue struct{ V uint64 }

// FloatValue holds a decoded floating-point number.
type FloatValue struct{ V float64 }

// ComplexValue holds a decoded complex number.
type ComplexValue struct{ Real, Imag float64 }

// BoolValue holds a decoded boolean.
type BoolValue struct{ V bool }

// StringValue holds a decoded string.
type StringValue struct{ V string }

// BytesValue holds a decoded []byte.
type BytesValue struct{ V []byte }

// NilValue represents a nil pointer or nil interface.
type NilValue struct{}

// InterfaceValue represents a decoded interface value.
type InterfaceValue struct {
	TypeName string // concrete type name from the stream
	Value    Value  // the concrete value, or NilValue for nil
}

// Unwrap strips every layer of [InterfaceValue] from v and returns the
// concrete value inside. Non-interface values are returned unchanged.
//
// Interfaces nest: an interface value whose concrete type is itself an
// interface decodes to InterfaceValue{Value: InterfaceValue{...}}, and gob
// streams do produce those, so peeling a single layer is not enough. An
// InterfaceValue holding a nil inner value is a nil interface and normalises
// to [NilValue]. Unwrap therefore never returns an InterfaceValue.
func Unwrap(v Value) Value {
	for {
		iv, ok := v.(InterfaceValue)
		if !ok {
			return v
		}
		if iv.Value == nil {
			return NilValue{}
		}
		v = iv.Value
	}
}

// OpaqueValue holds the raw bytes for a GobEncoder, BinaryMarshaler, or
// TextMarshaler value, along with any best-effort decoded form and a record
// of how that form was obtained.
//
// Decoded is a string, a bool or a value of a predeclared integer or float
// type, never one of the inspected types themselves. Raw is always the
// complete blob, whether or not a decoder succeeded.
type OpaqueValue struct {
	TypeName  string // from CommonType.Name; gob often leaves it empty
	GobTypeID int    // stream-scoped type ID; use with Stream.TypeByID
	Encoding  string // "gob", "binary", or "text"
	Raw       []byte // the undecoded blob
	Decoded   any    // best-effort decoded form, nil if no decoder succeeded

	// DecodedBy names the decoder that produced Decoded: a built-in's type,
	// such as "time.Time" or "math/big.Int", the name a decoder was
	// registered under with WithDecoder, "unnamed[i]" for the i-th
	// WithUnnamedDecoder, or "encoding.TextMarshaler" for a text blob.
	// Empty when Decoded is nil.
	DecodedBy string
	// Guessed reports that a built-in decoder was chosen by the blob's
	// content alone, because no name identified its type. A guess is a
	// plausible reading, not a certainty: a 16-byte blob that decodes as a
	// UUID may just as well be an IPv6 address or a ULID.
	Guessed bool
	// DecodeErr holds the last error from a decoder that was selected for
	// this blob by name or registered by the caller, when none succeeded.
	// Built-ins tried only by content sniffing do not report errors.
	DecodeErr string
}

func (StructValue) gobValue()    {}
func (MapValue) gobValue()       {}
func (SliceValue) gobValue()     {}
func (ArrayValue) gobValue()     {}
func (IntValue) gobValue()       {}
func (UintValue) gobValue()      {}
func (FloatValue) gobValue()     {}
func (ComplexValue) gobValue()   {}
func (BoolValue) gobValue()      {}
func (StringValue) gobValue()    {}
func (BytesValue) gobValue()     {}
func (NilValue) gobValue()       {}
func (InterfaceValue) gobValue() {}
func (OpaqueValue) gobValue()    {}

// TypeID implementations — composites and OpaqueValue return their stream-scoped
// type ID; pure scalars return 0.
func (v StructValue) TypeID() int  { return v.GobTypeID }
func (v MapValue) TypeID() int     { return v.GobTypeID }
func (v SliceValue) TypeID() int   { return v.GobTypeID }
func (v ArrayValue) TypeID() int   { return v.GobTypeID }
func (IntValue) TypeID() int       { return 0 }
func (UintValue) TypeID() int      { return 0 }
func (FloatValue) TypeID() int     { return 0 }
func (ComplexValue) TypeID() int   { return 0 }
func (BoolValue) TypeID() int      { return 0 }
func (StringValue) TypeID() int    { return 0 }
func (BytesValue) TypeID() int     { return 0 }
func (NilValue) TypeID() int       { return 0 }
func (InterfaceValue) TypeID() int { return 0 }
func (v OpaqueValue) TypeID() int  { return v.GobTypeID }

// ValueKind returns a short lowercase string identifying the concrete type of v:
// "struct", "map", "slice", "array", "int", "uint", "float", "complex",
// "bool", "string", "bytes", "nil", "interface", "opaque", or "unknown".
func ValueKind(v Value) string {
	switch v.(type) {
	case StructValue:
		return "struct"
	case MapValue:
		return "map"
	case SliceValue:
		return "slice"
	case ArrayValue:
		return "array"
	case IntValue:
		return "int"
	case UintValue:
		return "uint"
	case FloatValue:
		return "float"
	case ComplexValue:
		return "complex"
	case BoolValue:
		return "bool"
	case StringValue:
		return "string"
	case BytesValue:
		return "bytes"
	case NilValue:
		return "nil"
	case InterfaceValue:
		return "interface"
	case OpaqueValue:
		return "opaque"
	default:
		return "unknown"
	}
}

// — Type metadata ——————————————————————————————————————————————————————————

// TypeKind classifies a type definition found in a gob stream. Its zero
// value, KindInvalid, is not a kind any type has: it marks a TypeKind that
// was never set.
//
// A TypeKind marshals to and from text as its String form, so JSON output
// shows "struct" rather than a number.
type TypeKind int

// The kinds of type a gob stream can define, plus KindBuiltin.
const (
	KindInvalid TypeKind = iota
	KindStruct
	KindMap
	KindSlice
	KindArray
	KindGobEncoder
	KindBinaryMarshaler
	KindTextMarshaler
	// KindBuiltin is a type gob predefines rather than sends: bool, int,
	// uint, float, []byte, string, complex or interface{}. No TypeInfo has
	// it, since a stream never defines those types; [TypeStats] uses it for
	// top-level values of them.
	KindBuiltin
)

// kindNames holds the String form of each TypeKind, indexed by kind.
var kindNames = [...]string{
	KindInvalid:         "invalid",
	KindStruct:          "struct",
	KindMap:             "map",
	KindSlice:           "slice",
	KindArray:           "array",
	KindGobEncoder:      "gob-encoder",
	KindBinaryMarshaler: "binary-marshaler",
	KindTextMarshaler:   "text-marshaler",
	KindBuiltin:         "builtin",
}

// String returns the kind's lowercase name, such as "struct" or
// "gob-encoder", or "TypeKind(n)" for a value outside the defined kinds.
func (k TypeKind) String() string {
	if k >= 0 && int(k) < len(kindNames) {
		return kindNames[k]
	}
	return "TypeKind(" + strconv.Itoa(int(k)) + ")"
}

// MarshalText implements [encoding.TextMarshaler]. It returns the String
// form, and an error for a value outside the defined kinds.
func (k TypeKind) MarshalText() ([]byte, error) {
	if k < 0 || int(k) >= len(kindNames) {
		return nil, fmt.Errorf("marshaling %v: not a defined kind", k)
	}
	return []byte(kindNames[k]), nil
}

// UnmarshalText implements [encoding.TextUnmarshaler]. It accepts the String
// form of every defined kind.
func (k *TypeKind) UnmarshalText(text []byte) error {
	i := slices.Index(kindNames[:], string(text))
	if i < 0 {
		return fmt.Errorf("unmarshaling type kind %q: unknown kind", text)
	}
	*k = TypeKind(i)
	return nil
}

// TypeInfo describes a single type definition encountered in a gob stream.
type TypeInfo struct {
	ID     int         `json:"id"`
	Name   string      `json:"name"`
	Kind   TypeKind    `json:"kind"`
	Fields []FieldInfo `json:"fields,omitempty"` // non-nil only for KindStruct
	Key    *TypeRef    `json:"key,omitempty"`    // non-nil only for KindMap
	Elem   *TypeRef    `json:"elem,omitempty"`   // non-nil for KindMap, KindSlice, KindArray
	Len    int         `json:"len,omitempty"`    // non-zero only for KindArray
}

// FieldInfo describes one field of a struct type.
type FieldInfo struct {
	Name   string `json:"name"`
	TypeID int    `json:"typeId"`
}

// TypeRef is a reference to another type by its stream-scoped ID.
type TypeRef struct {
	ID   int    `json:"id"`
	Name string `json:"name"` // resolved name if available in the registry
}

// MessageInfo describes a single length-prefixed message as it appears on the
// wire, without requiring the message body to be decoded into a Value. It is
// yielded by [Stream.Messages] and can be used for size profiling, stream
// indexing, or recovering framing information during error diagnostics.
type MessageInfo struct {
	Index   int    // 0-based counter of messages in the stream
	Offset  int64  // byte offset of the length prefix from the start of the stream
	BodyLen int    // length of the message body (the bytes after the length prefix)
	TypeID  int    // signed type ID from the start of the body: negative = type def, positive = value
	Body    []byte // raw body bytes (including the type-ID prefix at the start)
}

// IsTypeDef reports whether the message carries a type definition.
func (m MessageInfo) IsTypeDef() bool { return m.TypeID < 0 }
