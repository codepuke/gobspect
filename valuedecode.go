package gobspect

import (
	"bytes"
	"fmt"
	"io"
	"math"
	"math/bits"
)

// messageReader reads the body of the message being decoded. It is shared
// by the whole recursive descent through a value: when an interface's type
// sequence runs off the end of the body, decodeTypeSequence swaps the next
// message in, and decoding carries on from there.
type messageReader struct {
	body       []byte
	rd         bytes.Reader // reads body
	index      int          // stream index of the message
	frameStart int64        // stream offset of the message's length prefix
	start      int64        // stream offset of the first body byte
}

// newMessageReader returns a reader over body, which starts at stream offset
// start; frameStart is where its length prefix starts.
func newMessageReader(body []byte, index int, frameStart, start int64) *messageReader {
	mr := new(messageReader)
	mr.reset(body, index, frameStart, start)
	return mr
}

// reset points mr at a new message body.
func (mr *messageReader) reset(body []byte, index int, frameStart, start int64) {
	mr.body, mr.index, mr.frameStart, mr.start = body, index, frameStart, start
	mr.rd.Reset(body)
}

// ReadByte reads the next body byte. Every item lies wholly inside a message,
// so running off the end is a truncation: io.EOF becomes io.ErrUnexpectedEOF.
func (mr *messageReader) ReadByte() (byte, error) {
	b, err := mr.rd.ReadByte()
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return b, err
}

// Len reports the number of unread body bytes.
func (mr *messageReader) Len() int { return mr.rd.Len() }

// offset reports the stream offset of the next unread body byte.
func (mr *messageReader) offset() int64 { return mr.start + int64(len(mr.body)-mr.rd.Len()) }

// srcRemaining reports the number of unread bytes in r's current message, or
// -1 when r cannot say. It is used to validate wire-supplied lengths before
// allocating.
func srcRemaining(r io.ByteReader) int {
	if l, ok := r.(interface{ Len() int }); ok {
		return l.Len()
	}
	return -1
}

// maxDecodeDepth bounds value nesting. A hostile stream can define a
// self-referential type graph whose value encoding recurses once per input
// byte; without a bound that exhausts the goroutine stack, which is a fatal,
// unrecoverable runtime error rather than a panic.
const maxDecodeDepth = 10000

// valueDecoder decodes gob value messages into the Value AST.
// It shares the registry with the streamDecoder so type definitions
// registered during stream processing are visible here.
type valueDecoder struct {
	ins      *Inspector
	sd       *streamDecoder
	registry map[int]wireTypeDef
	depth    int
	// allocBudget is how many more container elements the value being
	// decoded may pre-allocate; see capFor.
	allocBudget int
}

// maxPrealloc caps how many elements one container pre-allocates from its
// wire-supplied count. Past it, append grows the container as elements
// actually arrive.
const maxPrealloc = 64

// capFor returns the capacity to pre-allocate for a container announcing
// count elements. The count comes off the wire, so it is capped at
// maxPrealloc and also drawn from a budget shared by the whole value: every
// element occupies at least one byte of the message, so a value never needs
// more pre-allocated elements than its message has bytes, and nesting cannot
// multiply a lying count's allocation.
func (vd *valueDecoder) capFor(count uint64) int {
	c := int(min(count, maxPrealloc, uint64(max(vd.allocBudget, 0))))
	vd.allocBudget -= c
	return c
}

// decodeValueMessage decodes the top-level value of a value message whose
// type ID has already been read from mr, and rejects bytes left after it.
func (vd *valueDecoder) decodeValueMessage(typeID int64, mr *messageReader) (Value, error) {
	vd.allocBudget = mr.Len()
	v, err := vd.decodeTopLevelValue(int(typeID), mr)
	if err == nil && mr.Len() > 0 {
		err = fmt.Errorf("%d trailing bytes after value", mr.Len())
	}
	return v, err
}

func newValueDecoder(ins *Inspector, sd *streamDecoder) *valueDecoder {
	return &valueDecoder{ins: ins, sd: sd, registry: sd.registry}
}

// decodeTopLevelValue decodes a top-level gob value from the message body.
//
// For struct types the field-delta sequence begins immediately.
// For all other types gob wraps the value in a synthetic single-field struct:
// uint(0) is the singleton "delta" (field 0 from position 0), followed by
// the encoded value. See encoding/gob encode.go, encodeSingle.
func (vd *valueDecoder) decodeTopLevelValue(typeID int, r *messageReader) (Value, error) {
	// Struct types start directly with field deltas — no singleton wrapper.
	if def, ok := vd.registry[typeID]; ok && def.StructT != nil {
		return vd.decodeStructValue(typeID, def.StructT, r)
	}

	// Non-struct: consume the singleton uint(0) prefix.
	delta, err := decodeUint(r)
	if err != nil {
		return nil, fmt.Errorf("reading singleton prefix: %w", err)
	}
	if delta != 0 {
		return nil, fmt.Errorf("expected singleton delta 0, got %d", delta)
	}
	return vd.decodeFieldValue(typeID, r)
}

// decodeFieldValue decodes a value of the given type from r.
// This is used for struct fields, slice/map/array elements, and the
// body of a singleton value (after the uint(0) prefix is stripped).
// It does NOT handle the singleton uint(0) prefix itself.
func (vd *valueDecoder) decodeFieldValue(typeID int, r *messageReader) (Value, error) {
	if vd.depth >= maxDecodeDepth {
		return nil, fmt.Errorf("value nesting exceeds %d levels", maxDecodeDepth)
	}
	vd.depth++
	defer func() { vd.depth-- }()

	switch typeID {
	case 1:
		return vd.decodeBool(r)
	case 2:
		return vd.decodeSignedInt(r)
	case 3:
		return vd.decodeUnsignedInt(r)
	case 4:
		return vd.decodeFloat(r)
	case 5:
		return vd.decodeBytes(r)
	case 6:
		return vd.decodeString(r)
	case 7:
		return vd.decodeComplex(r)
	case 8:
		return vd.decodeInterface(r)
	}

	def, ok := vd.registry[typeID]
	if !ok {
		return nil, fmt.Errorf("unknown type ID %d", typeID)
	}
	switch {
	case def.StructT != nil:
		return vd.decodeStructValue(typeID, def.StructT, r)
	case def.SliceT != nil:
		return vd.decodeSliceValue(typeID, def.SliceT, r)
	case def.MapT != nil:
		return vd.decodeMapValue(typeID, def.MapT, r)
	case def.ArrayT != nil:
		return vd.decodeArrayValue(typeID, def.ArrayT, r)
	case def.GobEncoderT != nil:
		return vd.decodeOpaqueValue(typeID, def.GobEncoderT.Common.Name, "gob", r)
	case def.BinaryMarshalerT != nil:
		return vd.decodeOpaqueValue(typeID, def.BinaryMarshalerT.Common.Name, "binary", r)
	case def.TextMarshalerT != nil:
		return vd.decodeOpaqueValue(typeID, def.TextMarshalerT.Common.Name, "text", r)
	default:
		return nil, fmt.Errorf("wireTypeDef for ID %d has no recognised variant", typeID)
	}
}

// — Primitive type decoders ——————————————————————————————————————————————

// decodeBool reads a gob bool field value (uint, 0=false, nonzero=true).
func (vd *valueDecoder) decodeBool(r io.ByteReader) (Value, error) {
	u, err := decodeUint(r)
	return BoolValue{u != 0}, err
}

// decodeSignedInt reads a gob signed integer (zig-zag encoded).
func (vd *valueDecoder) decodeSignedInt(r io.ByteReader) (Value, error) {
	v, err := decodeInt(r)
	return IntValue{v}, err
}

// decodeUnsignedInt reads a gob unsigned integer.
func (vd *valueDecoder) decodeUnsignedInt(r io.ByteReader) (Value, error) {
	v, err := decodeUint(r)
	return UintValue{v}, err
}

// gobFloatBits decodes a gob-encoded float64.
// Gob transmits floats as byte-reversed IEEE 754 uint64 so that the
// exponent byte arrives first, giving better varint compression for
// integer-valued floats.
func gobFloatBits(r io.ByteReader) (float64, error) {
	u, err := decodeUint(r)
	if err != nil {
		return 0, err
	}
	return math.Float64frombits(bits.ReverseBytes64(u)), nil
}

func (vd *valueDecoder) decodeFloat(r io.ByteReader) (Value, error) {
	f, err := gobFloatBits(r)
	return FloatValue{f}, err
}

// decodeComplex reads a gob complex value: real part then imaginary part,
// each a byte-reversed IEEE 754 float64.
func (vd *valueDecoder) decodeComplex(r io.ByteReader) (Value, error) {
	re, err := gobFloatBits(r)
	if err != nil {
		return nil, err
	}
	im, err := gobFloatBits(r)
	return ComplexValue{re, im}, err
}

// decodeString reads a gob-encoded string (uint length + bytes).
func (vd *valueDecoder) decodeString(r io.ByteReader) (Value, error) {
	s, err := decodeString(r)
	return StringValue{s}, err
}

// decodeBytes reads a gob-encoded []byte (uint length + raw bytes).
func (vd *valueDecoder) decodeBytes(r io.ByteReader) (Value, error) {
	n, err := decodeUint(r)
	if err != nil {
		return nil, err
	}
	b, err := readBytes(r, n)
	return BytesValue{b}, err
}

// — Composite type decoders ——————————————————————————————————————————————

// decodeStructValue decodes a gob struct value.
//
// Struct fields are encoded sparsely: each present field is preceded by a
// uint delta (gap from the previous 0-based field index, starting from -1).
// Zero-valued fields are omitted. A delta of 0 terminates the sequence.
func (vd *valueDecoder) decodeStructValue(typeID int, def *wireStructType, r *messageReader) (Value, error) {
	sv := StructValue{
		TypeName:  def.Common.Name,
		GobTypeID: typeID,
	}
	fieldIdx := -1 // mirrors encoder's state.fieldnum, starts at -1
	for {
		delta, err := decodeUint(r)
		if err != nil {
			return nil, fmt.Errorf("reading field delta in struct %s: %w", quoteName(def.Common.Name), err)
		}
		if delta == 0 {
			break
		}
		// Guard against integer overflow: a delta larger than the total
		// field count can never be valid, and converting it to int would
		// wrap to a negative value and bypass the bounds check below.
		if delta > uint64(len(def.Fields)) {
			return nil, fmt.Errorf("field delta %d out of range for struct %s (%d fields defined)", delta, quoteName(def.Common.Name), len(def.Fields))
		}
		fieldIdx += int(delta)
		if fieldIdx >= len(def.Fields) {
			return nil, fmt.Errorf("field index %d out of range for struct %s (%d fields defined)", fieldIdx, quoteName(def.Common.Name), len(def.Fields))
		}
		fd := def.Fields[fieldIdx]
		fv, err := vd.decodeFieldValue(fd.ID, r)
		if err != nil {
			return nil, atSeg(err, pathSeg{kind: segField, name: fd.Name})
		}
		sv.Fields = append(sv.Fields, Field{Name: fd.Name, Value: fv})
	}
	return sv, nil
}

// decodeSliceValue decodes a gob slice: uint(count) then each element.
// Elements are encoded without field deltas — just their raw value encodings.
func (vd *valueDecoder) decodeSliceValue(typeID int, def *wireSliceType, r *messageReader) (Value, error) {
	count, err := decodeUint(r)
	if err != nil {
		return nil, err
	}
	if count > 1<<30 {
		return nil, fmt.Errorf("slice element count %d exceeds limit", count)
	}
	sv := SliceValue{
		TypeName:  def.Common.Name,
		GobTypeID: typeID,
		ElemType:  vd.typeLabel(def.Elem),
		Elems:     make([]Value, 0, vd.capFor(count)),
	}
	for i := range count {
		el, err := vd.decodeFieldValue(def.Elem, r)
		if err != nil {
			return nil, atSeg(err, pathSeg{kind: segIndex, idx: i})
		}
		sv.Elems = append(sv.Elems, el)
	}
	return sv, nil
}

// decodeMapValue decodes a gob map: uint(count) then alternating key/value pairs.
func (vd *valueDecoder) decodeMapValue(typeID int, def *wireMapType, r *messageReader) (Value, error) {
	count, err := decodeUint(r)
	if err != nil {
		return nil, err
	}
	if count > 1<<30 {
		return nil, fmt.Errorf("map entry count %d exceeds limit", count)
	}
	mv := MapValue{
		TypeName:  def.Common.Name,
		GobTypeID: typeID,
		KeyType:   vd.typeLabel(def.Key),
		ElemType:  vd.typeLabel(def.Elem),
		Entries:   make([]MapEntry, 0, vd.capFor(count)),
	}
	for i := range count {
		key, err := vd.decodeFieldValue(def.Key, r)
		if err != nil {
			return nil, atSeg(err, pathSeg{kind: segMapKey, idx: i})
		}
		val, err := vd.decodeFieldValue(def.Elem, r)
		if err != nil {
			return nil, atSeg(err, pathSeg{kind: segMapValue, idx: i, name: mapKeyLabel(key)})
		}
		mv.Entries = append(mv.Entries, MapEntry{Key: key, Value: val})
	}
	return mv, nil
}

// decodeArrayValue decodes a gob array: uint(count) then each element.
// The count should equal def.Len but we decode whatever count is in the stream.
func (vd *valueDecoder) decodeArrayValue(typeID int, def *wireArrayType, r *messageReader) (Value, error) {
	count, err := decodeUint(r)
	if err != nil {
		return nil, err
	}
	if count > 1<<30 {
		return nil, fmt.Errorf("array element count %d exceeds limit", count)
	}
	av := ArrayValue{
		TypeName:  def.Common.Name,
		GobTypeID: typeID,
		ElemType:  vd.typeLabel(def.Elem),
		Len:       def.Len,
		Elems:     make([]Value, 0, vd.capFor(count)),
	}
	for i := range count {
		el, err := vd.decodeFieldValue(def.Elem, r)
		if err != nil {
			return nil, atSeg(err, pathSeg{kind: segIndex, idx: i})
		}
		av.Elems = append(av.Elems, el)
	}
	return av, nil
}

// decodeOpaqueValue reads an opaque blob (GobEncoder, BinaryMarshaler, or
// TextMarshaler). The wire encoding is uint(length) + raw bytes.
func (vd *valueDecoder) decodeOpaqueValue(typeID int, typeName, encoding string, r io.ByteReader) (Value, error) {
	n, err := decodeUint(r)
	if err != nil {
		return nil, err
	}
	raw, err := readBytes(r, n)
	if err != nil {
		return nil, err
	}
	ov := OpaqueValue{
		TypeName:  typeName,
		GobTypeID: typeID,
		Encoding:  encoding,
		Raw:       raw,
	}
	if encoding == "text" {
		// TextMarshaler blobs are always valid UTF-8 strings by contract.
		ov.Decoded = string(raw)
	} else if typeName == "" {
		// Empty type name: try anonymous decoders in registration order,
		// stopping at the first one that returns a usable result.
		for _, dec := range vd.ins.anonymousDecoders {
			if decoded, decErr := safeDecode(dec, raw); decErr == nil && decoded != nil {
				ov.Decoded = decoded
				break
			}
		}
	} else if dec, ok := vd.ins.decoders[typeName]; ok {
		if decoded, decErr := safeDecode(dec, raw); decErr == nil {
			ov.Decoded = decoded
		}
	}
	return ov, nil
}

// safeDecode invokes an opaque DecoderFunc, converting a panic into an error.
// The dispatch key is the wire-supplied type name, so a hostile stream can
// route arbitrary blobs to any registered decoder; a decoder tripping over
// such input must degrade to raw-bytes display, not take the process down.
func safeDecode(dec DecoderFunc, raw []byte) (decoded any, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("opaque decoder panicked: %v", p)
		}
	}()
	return dec(raw)
}

// decodeInterface decodes a gob interface-typed field.
//
// Wire format for a non-nil interface:
//
//	uint(nameLen) name TypeSequence int(concreteTypeId) uint(valueLen) value
//
// The value is decoded in place from the shared reader, as the stdlib does:
// valueLen is advisory. When the concrete value itself holds an interface
// whose type is new to the stream, the encoder writes that type's definition
// inside the outer value, splitting the value into several delimited chunks;
// valueLen then covers only the first of them.
//
// After this function returns, r is positioned at whatever bytes follow the
// value (e.g. the next field delta of the enclosing struct), which may be in
// a later message than the one decoding started in.
func (vd *valueDecoder) decodeInterface(r *messageReader) (Value, error) {
	nameLen, err := decodeUint(r)
	if err != nil {
		return nil, fmt.Errorf("reading interface type name length: %w", err)
	}
	if nameLen == 0 {
		return InterfaceValue{Value: NilValue{}}, nil
	}
	// The stdlib decoder caps registered type names at 1024 bytes; anything
	// longer cannot name a real registered type.
	if nameLen > 1024 {
		return nil, fmt.Errorf("interface type name length %d exceeds limit", nameLen)
	}
	nameBytes, err := readBytes(r, nameLen)
	if err != nil {
		return nil, fmt.Errorf("reading interface type name: %w", err)
	}
	typeName := string(nameBytes)
	seg := pathSeg{kind: segConcrete, name: typeName}

	concreteID, err := vd.decodeTypeSequence(r)
	if err != nil {
		return nil, atSeg(err, seg)
	}
	valueLen, err := decodeUint(r)
	if err != nil {
		return nil, atSeg(fmt.Errorf("reading interface value length: %w", err), seg)
	}
	if valueLen == 0 {
		return nil, fmt.Errorf("interface %s has zero-length value body", quoteName(typeName))
	}
	if valueLen > uint64(r.Len()) {
		return nil, fmt.Errorf("interface %s value length %d exceeds %d remaining message bytes", quoteName(typeName), valueLen, r.Len())
	}
	concrete, err := vd.decodeTopLevelValue(concreteID, r)
	if err != nil {
		return nil, atSeg(err, seg)
	}
	return InterfaceValue{TypeName: typeName, Value: concrete}, nil
}

// decodeTypeSequence reads the type definitions an interface value carries
// for types the stream has not sent yet, and returns the concrete type ID
// that follows them. It mirrors the stdlib's decodeTypeSequence:
//
//   - When the current message runs out, the sequence continues in the next
//     one. The encoder ends a message after each definition it sends at the
//     top level, so the definitions arrive as separate type-definition
//     messages, and the concrete type ID and value in a continuation message.
//   - A definition written inside an enclosing interface's value is followed
//     by the length prefix of the next delimited chunk, which is skipped.
//
// Failures reading a continuation message, or in a type-definition message
// it reads, mark the stream fatal, just as they would at the top level.
func (vd *valueDecoder) decodeTypeSequence(r *messageReader) (int, error) {
	defMsg := false // reading a type-definition message pulled in as a continuation
	for {
		fresh := r.Len() == 0
		if fresh {
			if err := vd.sd.continueValue(r); err != nil {
				return 0, err
			}
		}
		id, err := decodeInt(r)
		if err != nil {
			return 0, fmt.Errorf("reading interface type ID: %w", err)
		}
		if id >= 0 {
			return int(id), nil
		}
		defMsg = defMsg || fresh
		if err := vd.sd.processTypeDef(id, r); err != nil {
			if defMsg {
				vd.sd.fatal = true
			}
			return 0, err
		}
		if r.Len() > 0 {
			if _, err := decodeUint(r); err != nil {
				return 0, fmt.Errorf("reading delimiter after type definition: %w", err)
			}
		}
	}
}

// — Helper ———————————————————————————————————————————————————————————————

// typeLabel returns a descriptive string for the given type ID.
// Used to populate ElemType/KeyType labels in composite value nodes.
func (vd *valueDecoder) typeLabel(id int) string {
	if name, ok := builtinTypeName(id); ok {
		return name
	}
	if def, ok := vd.registry[id]; ok {
		if name := wireTypeDefName(def); name != "" {
			return name
		}
	}
	return fmt.Sprintf("type%d", id)
}
