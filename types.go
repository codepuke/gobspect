package gobspect

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
)

// Value is the sealed interface implemented by all AST node types.
// Dispatch on the concrete type with a type switch, or on [Value.Kind] when
// only the node kind matters; [Children] and [Walk] traverse a tree without
// either.
type Value interface {
	gobValue()
	// Kind reports which of the 14 node types the value is.
	Kind() Kind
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

// ProjectionTypeName is the TypeName of the synthetic StructValue that a
// query projection ("A,B") produces. A Go type name cannot contain a colon,
// so encoding/gob never writes it as a struct name. The tabular printer takes its columns
// from such a struct's own fields and accepts rows built from different
// source types, since a projection deliberately unifies them.
const ProjectionTypeName = "gobspect:projection"

// Field is a single named field within a StructValue.
type Field struct {
	Name  string
	Value Value
}

// MapValue represents a decoded gob map.
//
// KeyType and ElemType name the key and element types for display, as they
// stood when the map was decoded: a builtin name such as "string", the
// type's name, or "typeN" when it has none. KeyTypeID and ElemTypeID are the
// same types' wire IDs, which [Stream.TypeByID] resolves for types the
// stream defines; a builtin type, such as int (2) or string (6), has no
// definition to look up.
type MapValue struct {
	TypeName   string
	GobTypeID  int
	KeyType    string // display label for the key type
	ElemType   string // display label for the element type
	KeyTypeID  int    // wire type ID of the key type
	ElemTypeID int    // wire type ID of the element type
	Entries    []MapEntry
}

// MapEntry is a single key-value pair within a MapValue.
type MapEntry struct {
	Key   Value
	Value Value
}

// SliceValue represents a decoded gob slice. ElemType and ElemTypeID
// describe the element type as for [MapValue].
type SliceValue struct {
	TypeName   string
	GobTypeID  int
	ElemType   string // display label for the element type
	ElemTypeID int    // wire type ID of the element type
	Elems      []Value
}

// ArrayValue represents a decoded gob array. ElemType and ElemTypeID
// describe the element type as for [MapValue].
type ArrayValue struct {
	TypeName   string
	GobTypeID  int
	ElemType   string // display label for the element type
	ElemTypeID int    // wire type ID of the element type
	Len        int
	Elems      []Value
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
	TypeName  string         // from CommonType.Name; gob often leaves it empty
	GobTypeID int            // stream-scoped type ID; use with Stream.TypeByID
	Encoding  OpaqueEncoding // EncodingGob, EncodingBinary or EncodingText
	Raw       []byte         // the undecoded blob
	Decoded   any            // best-effort decoded form, nil if no decoder succeeded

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

// OpaqueEncoding names the interface an opaque type implements, and so how
// its blob was produced. It is a string type, so it marshals to JSON as its
// value, such as "gob".
type OpaqueEncoding string

// The encodings of an opaque blob.
const (
	EncodingGob    OpaqueEncoding = "gob"    // a GobEncoder's GobEncode output
	EncodingBinary OpaqueEncoding = "binary" // a BinaryMarshaler's MarshalBinary output
	EncodingText   OpaqueEncoding = "text"   // a TextMarshaler's MarshalText output
)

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

func (StructValue) Kind() Kind    { return KindStruct }
func (MapValue) Kind() Kind       { return KindMap }
func (SliceValue) Kind() Kind     { return KindSlice }
func (ArrayValue) Kind() Kind     { return KindArray }
func (IntValue) Kind() Kind       { return KindInt }
func (UintValue) Kind() Kind      { return KindUint }
func (FloatValue) Kind() Kind     { return KindFloat }
func (ComplexValue) Kind() Kind   { return KindComplex }
func (BoolValue) Kind() Kind      { return KindBool }
func (StringValue) Kind() Kind    { return KindString }
func (BytesValue) Kind() Kind     { return KindBytes }
func (NilValue) Kind() Kind       { return KindNil }
func (InterfaceValue) Kind() Kind { return KindInterface }
func (OpaqueValue) Kind() Kind    { return KindOpaque }

// Kind identifies the node type of a [Value], as returned by [Value.Kind].
// Its zero value, KindInvalid, is not the kind of any Value: it marks a Kind
// that was never set.
//
// A Kind marshals to and from text as its String form, so JSON output shows
// "struct" rather than a number. The names are the "kind" values of
// [ToJSON].
type Kind uint8

// The kinds of Value, one per node type.
const (
	KindInvalid   Kind = iota
	KindStruct         // StructValue
	KindMap            // MapValue
	KindSlice          // SliceValue
	KindArray          // ArrayValue
	KindInt            // IntValue
	KindUint           // UintValue
	KindFloat          // FloatValue
	KindComplex        // ComplexValue
	KindBool           // BoolValue
	KindString         // StringValue
	KindBytes          // BytesValue
	KindNil            // NilValue
	KindInterface      // InterfaceValue
	KindOpaque         // OpaqueValue
)

// valueKindNames holds the String form of each Kind, indexed by kind.
var valueKindNames = [...]string{
	KindInvalid:   "invalid",
	KindStruct:    "struct",
	KindMap:       "map",
	KindSlice:     "slice",
	KindArray:     "array",
	KindInt:       "int",
	KindUint:      "uint",
	KindFloat:     "float",
	KindComplex:   "complex",
	KindBool:      "bool",
	KindString:    "string",
	KindBytes:     "bytes",
	KindNil:       "nil",
	KindInterface: "interface",
	KindOpaque:    "opaque",
}

// String returns the kind's lowercase name, such as "struct" or "opaque", or
// "Kind(n)" for a value outside the defined kinds.
func (k Kind) String() string { return enumString(valueKindNames[:], k, "Kind") }

// MarshalText implements [encoding.TextMarshaler]. It returns the String
// form, and an error for a value outside the defined kinds.
func (k Kind) MarshalText() ([]byte, error) { return enumMarshal(valueKindNames[:], k) }

// UnmarshalText implements [encoding.TextUnmarshaler]. It accepts the String
// form of every defined kind.
func (k *Kind) UnmarshalText(text []byte) error {
	return enumUnmarshal(valueKindNames[:], k, text, "value kind")
}

// IsComposite reports whether k is the kind of a struct, map, slice or
// array: a node whose children are other values. An interface also has a
// child, its concrete value, but is not counted as composite.
func (k Kind) IsComposite() bool {
	return k == KindStruct || k == KindMap || k == KindSlice || k == KindArray
}

// enumString returns names[k], or "typ(k)" when k is out of range.
func enumString[K ~uint8 | ~int](names []string, k K, typ string) string {
	if k >= 0 && int(k) < len(names) {
		return names[k]
	}
	return typ + "(" + strconv.Itoa(int(k)) + ")"
}

// enumMarshal returns names[k] as text, or an error when k is out of range.
func enumMarshal[K interface {
	~uint8 | ~int
	fmt.Stringer
}](names []string, k K) ([]byte, error) {
	if k < 0 || int(k) >= len(names) {
		return nil, fmt.Errorf("marshaling %v: not a defined kind", k)
	}
	return []byte(names[k]), nil
}

// enumUnmarshal sets *k to the index of text in names.
func enumUnmarshal[K ~uint8 | ~int](names []string, k *K, text []byte, what string) error {
	i := slices.Index(names, string(text))
	if i < 0 {
		return fmt.Errorf("unmarshaling %s %q: unknown kind", what, text)
	}
	*k = K(i)
	return nil
}

// — Type metadata ——————————————————————————————————————————————————————————

// TypeKind classifies a type definition found in a gob stream. Its zero
// value, TypeInvalid, is not a kind any type has: it marks a TypeKind that
// was never set.
//
// A TypeKind marshals to and from text as its String form, so JSON output
// shows "struct" rather than a number.
//
// TypeKind describes types; [Kind] describes decoded values. A struct type
// (TypeStruct) decodes to a StructValue (KindStruct), but the opaque type
// kinds all decode to an OpaqueValue (KindOpaque), and the builtin types to
// scalar values.
type TypeKind int

// The kinds of type a gob stream can define, plus TypeBuiltin.
const (
	TypeInvalid TypeKind = iota
	TypeStruct
	TypeMap
	TypeSlice
	TypeArray
	TypeGobEncoder
	TypeBinaryMarshaler
	TypeTextMarshaler
	// TypeBuiltin is a type gob predefines rather than sends: bool, int,
	// uint, float, []byte, string, complex or interface{}. No TypeInfo has
	// it, since a stream never defines those types; [TypeStats] uses it for
	// top-level values of them.
	TypeBuiltin
)

// typeKindNames holds the String form of each TypeKind, indexed by kind.
var typeKindNames = [...]string{
	TypeInvalid:         "invalid",
	TypeStruct:          "struct",
	TypeMap:             "map",
	TypeSlice:           "slice",
	TypeArray:           "array",
	TypeGobEncoder:      "gob-encoder",
	TypeBinaryMarshaler: "binary-marshaler",
	TypeTextMarshaler:   "text-marshaler",
	TypeBuiltin:         "builtin",
}

// String returns the kind's lowercase name, such as "struct" or
// "gob-encoder", or "TypeKind(n)" for a value outside the defined kinds.
func (k TypeKind) String() string { return enumString(typeKindNames[:], k, "TypeKind") }

// MarshalText implements [encoding.TextMarshaler]. It returns the String
// form, and an error for a value outside the defined kinds.
func (k TypeKind) MarshalText() ([]byte, error) { return enumMarshal(typeKindNames[:], k) }

// UnmarshalText implements [encoding.TextUnmarshaler]. It accepts the String
// form of every defined kind.
func (k *TypeKind) UnmarshalText(text []byte) error {
	return enumUnmarshal(typeKindNames[:], k, text, "type kind")
}

// TypeInfo describes a single type definition encountered in a gob stream.
//
// TypeInfo, [FieldInfo] and [TypeRef] marshal to JSON under the keys their
// struct tags give, except that a name that is not valid UTF-8 is written as
// base64, followed by a "nameEncoding" key with the value "base64", as
// [ToJSON] writes names. They unmarshal the same form.
type TypeInfo struct {
	ID     int         `json:"id"`
	Name   string      `json:"name"`
	Kind   TypeKind    `json:"kind"`
	Fields []FieldInfo `json:"fields,omitempty"` // non-nil only for TypeStruct
	Key    *TypeRef    `json:"key,omitempty"`    // non-nil only for TypeMap
	Elem   *TypeRef    `json:"elem,omitempty"`   // non-nil for TypeMap, TypeSlice, TypeArray
	Len    int         `json:"len,omitempty"`    // non-zero only for TypeArray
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

// typeInfoJSON is the JSON form of a TypeInfo.
type typeInfoJSON struct {
	ID           int         `json:"id"`
	Name         string      `json:"name"`
	NameEncoding string      `json:"nameEncoding,omitempty"`
	Kind         TypeKind    `json:"kind"`
	Fields       []FieldInfo `json:"fields,omitempty"`
	Key          *TypeRef    `json:"key,omitempty"`
	Elem         *TypeRef    `json:"elem,omitempty"`
	Len          int         `json:"len,omitempty"`
}

// MarshalJSON implements [json.Marshaler]; see [TypeInfo].
func (ti TypeInfo) MarshalJSON() ([]byte, error) {
	name, enc := textForJSON(ti.Name)
	return json.Marshal(typeInfoJSON{ti.ID, name, enc, ti.Kind, ti.Fields, ti.Key, ti.Elem, ti.Len})
}

// UnmarshalJSON implements [json.Unmarshaler]; see [TypeInfo].
func (ti *TypeInfo) UnmarshalJSON(data []byte) error {
	var j typeInfoJSON
	if err := json.Unmarshal(data, &j); err != nil {
		return err
	}
	name, err := textFromJSON(j.Name, j.NameEncoding)
	if err != nil {
		return fmt.Errorf("unmarshaling type name: %w", err)
	}
	*ti = TypeInfo{ID: j.ID, Name: name, Kind: j.Kind, Fields: j.Fields, Key: j.Key, Elem: j.Elem, Len: j.Len}
	return nil
}

// fieldInfoJSON is the JSON form of a FieldInfo.
type fieldInfoJSON struct {
	Name         string `json:"name"`
	NameEncoding string `json:"nameEncoding,omitempty"`
	TypeID       int    `json:"typeId"`
}

// MarshalJSON implements [json.Marshaler]; see [TypeInfo].
func (f FieldInfo) MarshalJSON() ([]byte, error) {
	name, enc := textForJSON(f.Name)
	return json.Marshal(fieldInfoJSON{name, enc, f.TypeID})
}

// UnmarshalJSON implements [json.Unmarshaler]; see [TypeInfo].
func (f *FieldInfo) UnmarshalJSON(data []byte) error {
	var j fieldInfoJSON
	if err := json.Unmarshal(data, &j); err != nil {
		return err
	}
	name, err := textFromJSON(j.Name, j.NameEncoding)
	if err != nil {
		return fmt.Errorf("unmarshaling field name: %w", err)
	}
	*f = FieldInfo{Name: name, TypeID: j.TypeID}
	return nil
}

// typeRefJSON is the JSON form of a TypeRef.
type typeRefJSON struct {
	ID           int    `json:"id"`
	Name         string `json:"name"`
	NameEncoding string `json:"nameEncoding,omitempty"`
}

// MarshalJSON implements [json.Marshaler]; see [TypeInfo].
func (r TypeRef) MarshalJSON() ([]byte, error) {
	name, enc := textForJSON(r.Name)
	return json.Marshal(typeRefJSON{r.ID, name, enc})
}

// UnmarshalJSON implements [json.Unmarshaler]; see [TypeInfo].
func (r *TypeRef) UnmarshalJSON(data []byte) error {
	var j typeRefJSON
	if err := json.Unmarshal(data, &j); err != nil {
		return err
	}
	name, err := textFromJSON(j.Name, j.NameEncoding)
	if err != nil {
		return fmt.Errorf("unmarshaling type reference name: %w", err)
	}
	*r = TypeRef{ID: j.ID, Name: name}
	return nil
}

// clone returns a deep copy of ti, which shares no memory with it.
func (ti TypeInfo) clone() TypeInfo {
	ti.Fields = slices.Clone(ti.Fields)
	if ti.Key != nil {
		ti.Key = new(*ti.Key)
	}
	if ti.Elem != nil {
		ti.Elem = new(*ti.Elem)
	}
	return ti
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
