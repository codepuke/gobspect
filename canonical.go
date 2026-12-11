package gobspect

import (
	"encoding/binary"
	"math"
	"slices"
	"strings"
)

// CanonicalKey returns a binary string that identifies v up to structural
// identity. It is meant for sorting, hashing and matching Values, not for
// display.
//
// The encoding is injective: CanonicalKey(a) == CanonicalKey(b) if and only
// if a and b are structurally identical, which means all of the following.
//
//   - They are the same kind of node.
//   - Their names match byte for byte: StructValue.TypeName and every field
//     name, InterfaceValue.TypeName at every layer, OpaqueValue.TypeName and
//     Encoding, and the TypeName, KeyType and ElemType labels of maps, slices
//     and arrays.
//   - Their scalar payloads match exactly. Floats and complex parts compare
//     by bit pattern, so NaN equals a NaN with the same payload and -0 differs
//     from 0. Strings, []byte values and opaque Raw blobs compare byte for
//     byte, with no truncation.
//   - Struct fields, slice elements and array elements match in order, and an
//     array's Len matches.
//   - Maps hold the same entries regardless of order: entries are encoded
//     individually and sorted, so wire order does not participate.
//
// Two things do not participate: GobTypeID, which is scoped to one stream,
// and OpaqueValue.Decoded, which a decoder derives from Raw. A Go nil Value
// is treated as [NilValue], as [Unwrap] does, and so is an [InterfaceValue]
// whose Value is nil: InterfaceValue{TypeName: "T"} has the same key as
// InterfaceValue{TypeName: "T", Value: NilValue{}}.
func CanonicalKey(v Value) string {
	return string(appendCanonical(nil, v))
}

// Node tags of the canonical encoding. Every node starts with one, and every
// variable-length part carries a length or count prefix, so an encoding is
// self-delimiting and a concatenation of encodings is unambiguous.
const (
	canonNil       = 'N'
	canonBool      = 'b'
	canonInt       = 'i'
	canonUint      = 'u'
	canonFloat     = 'f'
	canonComplex   = 'c'
	canonString    = 's'
	canonBytes     = 'y'
	canonOpaque    = 'o'
	canonInterface = 'I'
	canonStruct    = 'S'
	canonMap       = 'M'
	canonSlice     = 'L'
	canonArray     = 'A'
)

// appendCanonical appends the canonical encoding of v to b.
func appendCanonical(b []byte, v Value) []byte {
	switch v := v.(type) {
	case nil, NilValue:
		return append(b, canonNil)
	case BoolValue:
		if v.V {
			return append(b, canonBool, 1)
		}
		return append(b, canonBool, 0)
	case IntValue:
		return binary.BigEndian.AppendUint64(append(b, canonInt), uint64(v.V))
	case UintValue:
		return binary.BigEndian.AppendUint64(append(b, canonUint), v.V)
	case FloatValue:
		return binary.BigEndian.AppendUint64(append(b, canonFloat), math.Float64bits(v.V))
	case ComplexValue:
		b = binary.BigEndian.AppendUint64(append(b, canonComplex), math.Float64bits(v.Real))
		return binary.BigEndian.AppendUint64(b, math.Float64bits(v.Imag))
	case StringValue:
		return appendCanonString(append(b, canonString), v.V)
	case BytesValue:
		return appendCanonString(append(b, canonBytes), string(v.V))
	case OpaqueValue:
		b = appendCanonString(append(b, canonOpaque), v.TypeName)
		b = appendCanonString(b, string(v.Encoding))
		return appendCanonString(b, string(v.Raw))
	case InterfaceValue:
		b = appendCanonString(append(b, canonInterface), v.TypeName)
		return appendCanonical(b, v.Value)
	case StructValue:
		b = appendCanonString(append(b, canonStruct), v.TypeName)
		b = binary.AppendUvarint(b, uint64(len(v.Fields)))
		for _, f := range v.Fields {
			b = appendCanonString(b, f.Name)
			b = appendCanonical(b, f.Value)
		}
		return b
	case MapValue:
		b = appendCanonString(append(b, canonMap), v.TypeName)
		b = appendCanonString(b, v.KeyType)
		b = appendCanonString(b, v.ElemType)
		b = binary.AppendUvarint(b, uint64(len(v.Entries)))
		entries := make([]string, len(v.Entries))
		for i, e := range v.Entries {
			entries[i] = string(appendCanonical(appendCanonical(nil, e.Key), e.Value))
		}
		slices.SortFunc(entries, strings.Compare)
		for _, e := range entries {
			b = append(b, e...)
		}
		return b
	case SliceValue:
		b = appendCanonString(append(b, canonSlice), v.TypeName)
		b = appendCanonString(b, v.ElemType)
		return appendCanonList(b, v.Elems)
	case ArrayValue:
		b = appendCanonString(append(b, canonArray), v.TypeName)
		b = appendCanonString(b, v.ElemType)
		b = binary.AppendVarint(b, int64(v.Len))
		return appendCanonList(b, v.Elems)
	}
	// Value is sealed: every implementation is handled above.
	return append(b, canonNil)
}

// appendCanonString appends s with a uvarint length prefix.
func appendCanonString(b []byte, s string) []byte {
	return append(binary.AppendUvarint(b, uint64(len(s))), s...)
}

// appendCanonList appends a count followed by each element's encoding.
func appendCanonList(b []byte, elems []Value) []byte {
	b = binary.AppendUvarint(b, uint64(len(elems)))
	for _, e := range elems {
		b = appendCanonical(b, e)
	}
	return b
}
