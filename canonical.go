package gobspect

// CanonicalKey returns a binary string that identifies v up to structural
// identity. It is meant for sorting, hashing and matching Values, not for
// display. Sorting by it gives a deterministic order that means nothing
// else; use a [Comparer] to order values by their contents.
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
//   - Maps hold the same entries regardless of order: entries are written in
//     a canonical order, so wire order does not participate.
//
// Nothing else participates. The type IDs GobTypeID, KeyTypeID and
// ElemTypeID are scoped to one stream. An opaque's Decoded, DecodedBy,
// Guessed and DecodeErr record what a decoder made of Raw, and depend on the
// decoders an [Inspector] was given; two blobs with the same TypeName,
// Encoding and Raw share a key whatever decoded them. A Go nil Value is
// treated as [NilValue], as [Unwrap] does, and so is an [InterfaceValue]
// whose Value is nil: InterfaceValue{TypeName: "T"} has the same key as
// InterfaceValue{TypeName: "T", Value: NilValue{}}.
//
// Structural identity differs from the zero [Comparer]'s equality, which
// treats every NaN alike and matches struct fields in any order, but tells
// opaques apart by DecodedBy; [Comparer.Key] is the key for that.
//
// The key is as long as v's contents, and computing it takes time close to
// linear in that, however deeply v nests.
func CanonicalKey(v Value) string {
	s := comparison{exact: true}
	return string(s.appendKey(nil, v))
}
