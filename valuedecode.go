package gobspect

import (
	"fmt"
	"math"
	"math/bits"
)

// defaultMaxDepth bounds value nesting unless WithMaxDepth says otherwise.
// A hostile stream can define a self-referential type graph whose value
// encoding recurses once per input byte; without a bound that exhausts the
// goroutine stack, which is a fatal, unrecoverable runtime error rather than
// a panic.
const defaultMaxDepth = 10000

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
func (d *decoder) capFor(count uint64) int {
	n := int(min(count, maxPrealloc, uint64(max(d.allocBudget, 0))))
	d.allocBudget -= n
	return n
}

// decodeValueMessage decodes the top-level value of a value message whose
// type ID has already been read from c, and rejects bytes left after it.
func (d *decoder) decodeValueMessage(typeID int64, c *cursor) (Value, error) {
	d.allocBudget = c.len()
	d.top = true
	v, err := d.decodeTopLevelValue(int(typeID), "", c)
	if err == nil && c.len() > 0 {
		err = fmt.Errorf("%d trailing bytes after value", c.len())
	}
	return v, err
}

// decodeTopLevelValue decodes a top-level gob value from the message body:
// the value of a value message, or the concrete value of an interface named
// iface ("" at the top level of a message).
//
// For struct types the field-delta sequence begins immediately.
// For all other types gob wraps the value in a synthetic single-field struct:
// uint(0) is the singleton "delta" (field 0 from position 0), followed by
// the encoded value. See encoding/gob encode.go, encodeSingle.
func (d *decoder) decodeTopLevelValue(typeID int, iface string, c *cursor) (Value, error) {
	// Struct types start directly with field deltas — no singleton wrapper.
	if def, ok := d.registry[typeID]; ok && def.StructT != nil {
		return d.decodeStructValue(typeID, def.StructT, c)
	}

	// Non-struct: consume the singleton uint(0) prefix.
	delta, err := c.uint()
	if err != nil {
		return nil, fmt.Errorf("reading singleton prefix: %w", err)
	}
	if delta != 0 {
		return nil, fmt.Errorf("expected singleton delta 0, got %d", delta)
	}
	return d.decodeNamedValue(typeID, iface, c)
}

// decodeFieldValue decodes a value of the given type from c.
// This is used for struct fields, slice/map/array elements, and the
// body of a singleton value (after the uint(0) prefix is stripped).
// It does NOT handle the singleton uint(0) prefix itself.
func (d *decoder) decodeFieldValue(typeID int, c *cursor) (Value, error) {
	return d.decodeNamedValue(typeID, "", c)
}

// decodeNamedValue is decodeFieldValue for a value that may be the concrete
// value of an interface named iface. Only an opaque blob uses the name, to
// pick its decoder; it does not pass to values nested inside this one.
func (d *decoder) decodeNamedValue(typeID int, iface string, c *cursor) (Value, error) {
	if d.depth >= d.ins.maxDepth {
		return nil, fmt.Errorf("value nesting exceeds %d levels", d.ins.maxDepth)
	}
	// Nothing below panics (opaque decoders run under runDecoder), so the
	// depth is restored without a defer.
	d.depth++
	v, err := d.decodeTyped(typeID, iface, c)
	d.depth--
	return v, err
}

// decodeTyped dispatches on typeID for decodeNamedValue.
func (d *decoder) decodeTyped(typeID int, iface string, c *cursor) (Value, error) {
	switch typeID {
	case 1:
		u, err := c.uint()
		return BoolValue{u != 0}, err
	case 2:
		v, err := c.int()
		return IntValue{v}, err
	case 3:
		v, err := c.uint()
		return UintValue{v}, err
	case 4:
		f, err := gobFloat(c)
		return FloatValue{f}, err
	case 5:
		n, err := c.uint()
		if err != nil {
			return nil, err
		}
		if d.discard {
			_, err := c.span(n)
			return BytesValue{}, err
		}
		b, err := c.bytes(n)
		return BytesValue{b}, err
	case 6:
		s, err := c.string()
		return StringValue{s}, err
	case 7:
		re, err := gobFloat(c)
		if err != nil {
			return nil, err
		}
		im, err := gobFloat(c)
		return ComplexValue{re, im}, err
	case 8:
		return d.decodeInterface(c)
	}

	def, ok := d.registry[typeID]
	if !ok {
		return nil, fmt.Errorf("unknown type ID %d", typeID)
	}
	switch {
	case def.StructT != nil:
		return d.decodeStructValue(typeID, def.StructT, c)
	case def.SliceT != nil:
		return d.decodeSliceValue(typeID, def.SliceT, c)
	case def.MapT != nil:
		return d.decodeMapValue(typeID, def.MapT, c)
	case def.ArrayT != nil:
		return d.decodeArrayValue(typeID, def.ArrayT, c)
	case def.GobEncoderT != nil:
		return d.decodeOpaqueValue(typeID, def.GobEncoderT.Common.Name, EncodingGob, iface, c)
	case def.BinaryMarshalerT != nil:
		return d.decodeOpaqueValue(typeID, def.BinaryMarshalerT.Common.Name, EncodingBinary, iface, c)
	case def.TextMarshalerT != nil:
		return d.decodeOpaqueValue(typeID, def.TextMarshalerT.Common.Name, EncodingText, iface, c)
	default:
		return nil, fmt.Errorf("wireTypeDef for ID %d has no recognised variant", typeID)
	}
}

// gobFloat decodes a gob-encoded float64.
// Gob transmits floats as byte-reversed IEEE 754 uint64 so that the
// exponent byte arrives first, giving better varint compression for
// integer-valued floats.
func gobFloat(c *cursor) (float64, error) {
	u, err := c.uint()
	if err != nil {
		return 0, err
	}
	return math.Float64frombits(bits.ReverseBytes64(u)), nil
}

// — Composite type decoders ——————————————————————————————————————————————

// decodeStructValue decodes a gob struct value.
//
// Struct fields are encoded sparsely: each present field is preceded by a
// uint delta (gap from the previous 0-based field index, starting from -1).
// Zero-valued fields are omitted. A delta of 0 terminates the sequence.
func (d *decoder) decodeStructValue(typeID int, def *wireStructType, c *cursor) (Value, error) {
	sv := StructValue{
		TypeName:  def.Common.Name,
		GobTypeID: typeID,
	}
	keep := !d.discard || d.top
	d.top = false
	if keep {
		// Each present field takes at least two bytes, a delta and a
		// value, so the bytes left bound how many fields can follow; the
		// bound is exact for a struct whose fields are all set.
		if n := d.capFor(uint64(min(len(def.Fields), c.len()/2))); n > 0 {
			sv.Fields = make([]Field, 0, n)
		}
	}
	fieldIdx := -1 // mirrors encoder's state.fieldnum, starts at -1
	for {
		delta, err := c.uint()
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
		fv, err := d.decodeFieldValue(fd.ID, c)
		if err != nil {
			return nil, atSeg(err, pathSeg{kind: segField, name: fd.Name})
		}
		if keep {
			sv.Fields = append(sv.Fields, Field{Name: fd.Name, Value: fv})
		}
	}
	if !keep {
		return NilValue{}, nil
	}
	// Gob omits zero-valued fields, so a sparse value can leave most of the
	// pre-allocation unused. Decoded values may be retained, so keep only
	// what this one needs (and nil when no field is set).
	if cap(sv.Fields) > 2*len(sv.Fields) {
		sv.Fields = append([]Field(nil), sv.Fields...)
	}
	return sv, nil
}

// decodeSliceValue decodes a gob slice: uint(count) then each element.
// Elements are encoded without field deltas — just their raw value encodings.
func (d *decoder) decodeSliceValue(typeID int, def *wireSliceType, c *cursor) (Value, error) {
	count, err := c.uint()
	if err != nil {
		return nil, err
	}
	if count > 1<<30 {
		return nil, fmt.Errorf("slice element count %d exceeds limit", count)
	}
	d.top = false
	if d.discard {
		return d.discardElems(def.Elem, count, c)
	}
	sv := SliceValue{
		TypeName:   def.Common.Name,
		GobTypeID:  typeID,
		ElemType:   d.typeLabel(def.Elem),
		ElemTypeID: def.Elem,
		Elems:      make([]Value, 0, d.capFor(count)),
	}
	for i := range count {
		el, err := d.decodeFieldValue(def.Elem, c)
		if err != nil {
			return nil, atSeg(err, pathSeg{kind: segIndex, idx: i})
		}
		sv.Elems = append(sv.Elems, el)
	}
	return sv, nil
}

// decodeMapValue decodes a gob map: uint(count) then alternating key/value pairs.
func (d *decoder) decodeMapValue(typeID int, def *wireMapType, c *cursor) (Value, error) {
	count, err := c.uint()
	if err != nil {
		return nil, err
	}
	if count > 1<<30 {
		return nil, fmt.Errorf("map entry count %d exceeds limit", count)
	}
	d.top = false
	if d.discard {
		return d.discardEntries(def, count, c)
	}
	mv := MapValue{
		TypeName:   def.Common.Name,
		GobTypeID:  typeID,
		KeyType:    d.typeLabel(def.Key),
		ElemType:   d.typeLabel(def.Elem),
		KeyTypeID:  def.Key,
		ElemTypeID: def.Elem,
		Entries:    make([]MapEntry, 0, d.capFor(count)),
	}
	for i := range count {
		key, err := d.decodeFieldValue(def.Key, c)
		if err != nil {
			return nil, atSeg(err, pathSeg{kind: segMapKey, idx: i})
		}
		val, err := d.decodeFieldValue(def.Elem, c)
		if err != nil {
			return nil, atSeg(err, pathSeg{kind: segMapValue, idx: i, name: mapKeyLabel(key)})
		}
		mv.Entries = append(mv.Entries, MapEntry{Key: key, Value: val})
	}
	return mv, nil
}

// decodeArrayValue decodes a gob array: uint(count) then each element.
// The count should equal def.Len but we decode whatever count is in the stream.
func (d *decoder) decodeArrayValue(typeID int, def *wireArrayType, c *cursor) (Value, error) {
	count, err := c.uint()
	if err != nil {
		return nil, err
	}
	if count > 1<<30 {
		return nil, fmt.Errorf("array element count %d exceeds limit", count)
	}
	d.top = false
	if d.discard {
		return d.discardElems(def.Elem, count, c)
	}
	av := ArrayValue{
		TypeName:   def.Common.Name,
		GobTypeID:  typeID,
		ElemType:   d.typeLabel(def.Elem),
		ElemTypeID: def.Elem,
		Len:        def.Len,
		Elems:      make([]Value, 0, d.capFor(count)),
	}
	for i := range count {
		el, err := d.decodeFieldValue(def.Elem, c)
		if err != nil {
			return nil, atSeg(err, pathSeg{kind: segIndex, idx: i})
		}
		av.Elems = append(av.Elems, el)
	}
	return av, nil
}

// discardElems checks count slice or array elements of type elem, as
// decodeSliceValue and decodeArrayValue decode them, without keeping them.
func (d *decoder) discardElems(elem int, count uint64, c *cursor) (Value, error) {
	for i := range count {
		if _, err := d.decodeFieldValue(elem, c); err != nil {
			return nil, atSeg(err, pathSeg{kind: segIndex, idx: i})
		}
	}
	return NilValue{}, nil
}

// discardEntries checks count entries of the map type def, as
// decodeMapValue decodes them, without keeping them.
func (d *decoder) discardEntries(def *wireMapType, count uint64, c *cursor) (Value, error) {
	for i := range count {
		key, err := d.decodeFieldValue(def.Key, c)
		if err != nil {
			return nil, atSeg(err, pathSeg{kind: segMapKey, idx: i})
		}
		if _, err := d.decodeFieldValue(def.Elem, c); err != nil {
			return nil, atSeg(err, pathSeg{kind: segMapValue, idx: i, name: mapKeyLabel(key)})
		}
	}
	return NilValue{}, nil
}

// decodeOpaqueValue reads an opaque blob (GobEncoder, BinaryMarshaler, or
// TextMarshaler), the concrete value of the interface named iface if that is
// not empty, and runs the Inspector's decoders on it. The wire encoding is
// uint(length) + raw bytes.
func (d *decoder) decodeOpaqueValue(typeID int, typeName string, encoding OpaqueEncoding, iface string, c *cursor) (Value, error) {
	n, err := c.uint()
	if err != nil {
		return nil, err
	}
	if d.skipOpaque {
		_, err := c.span(n)
		return NilValue{}, err
	}
	raw, err := c.bytes(n)
	if err != nil {
		return nil, err
	}
	ov := OpaqueValue{
		TypeName:  typeName,
		GobTypeID: typeID,
		Encoding:  encoding,
		Raw:       raw,
	}
	d.ins.decodeOpaque(&ov, iface)
	if d.onOpaque != nil {
		d.onOpaque(&ov)
	}
	if d.discard {
		return NilValue{}, nil
	}
	return ov, nil
}

// decodeInterface decodes a gob interface-typed field.
//
// Wire format for a non-nil interface:
//
//	uint(nameLen) name TypeSequence int(concreteTypeId) uint(valueLen) value
//
// The value is decoded in place from the shared cursor, as the stdlib does:
// valueLen is advisory. When the concrete value itself holds an interface
// whose type is new to the stream, the encoder writes that type's definition
// inside the outer value, splitting the value into several delimited chunks;
// valueLen then covers only the first of them.
//
// After this function returns, c is positioned at whatever bytes follow the
// value (e.g. the next field delta of the enclosing struct), which may be in
// a later message than the one decoding started in.
func (d *decoder) decodeInterface(c *cursor) (Value, error) {
	keep := !d.discard || d.top
	nameLen, err := c.uint()
	if err != nil {
		return nil, fmt.Errorf("reading interface type name length: %w", err)
	}
	if nameLen == 0 {
		if !keep {
			return NilValue{}, nil
		}
		return InterfaceValue{Value: NilValue{}}, nil
	}
	// The stdlib decoder caps registered type names at 1024 bytes; anything
	// longer cannot name a real registered type.
	if nameLen > 1024 {
		return nil, fmt.Errorf("interface type name length %d exceeds limit", nameLen)
	}
	nameBytes, err := c.span(nameLen)
	if err != nil {
		return nil, fmt.Errorf("reading interface type name: %w", err)
	}
	typeName := string(nameBytes)
	seg := pathSeg{kind: segConcrete, name: typeName}

	concreteID, err := d.decodeTypeSequence(c)
	if err != nil {
		return nil, atSeg(err, seg)
	}
	valueLen, err := c.uint()
	if err != nil {
		return nil, atSeg(fmt.Errorf("reading interface value length: %w", err), seg)
	}
	if valueLen == 0 {
		return nil, fmt.Errorf("interface %s has zero-length value body", quoteName(typeName))
	}
	if valueLen > uint64(c.len()) {
		return nil, fmt.Errorf("interface %s value length %d exceeds %d remaining message bytes", quoteName(typeName), valueLen, c.len())
	}
	concrete, err := d.decodeTopLevelValue(concreteID, typeName, c)
	if err != nil {
		return nil, atSeg(err, seg)
	}
	if !keep {
		return NilValue{}, nil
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
// Every bad type definition marks the stream fatal, whether it arrives in a
// message of its own or spliced into the value's: the encoder counts the
// type as sent, so later values would use a type the registry lacks, and the
// rest of this value would be read as records of its own. A continuation
// message is held to the rules of a message at the top level: failing to
// read it, failing to read its type ID, or finding the ID of a type the
// stream never defined is fatal too.
func (d *decoder) decodeTypeSequence(c *cursor) (int, error) {
	for {
		fresh := c.len() == 0
		if fresh {
			if err := d.continueValue(c); err != nil {
				return 0, err
			}
		}
		id, err := c.typeID()
		if err != nil {
			d.fatal = d.fatal || fresh
			return 0, fmt.Errorf("reading interface type ID: %w", err)
		}
		if id >= 0 {
			if fresh && !d.defined(int(id)) {
				d.fatal = true
				return 0, undefinedTypeError(id)
			}
			return int(id), nil
		}
		if err := d.processTypeDef(id, c); err != nil {
			d.fatal = true
			return 0, err
		}
		if c.len() > 0 {
			if _, err := c.uint(); err != nil {
				return 0, fmt.Errorf("reading delimiter after type definition: %w", err)
			}
		}
	}
}

// — Helper ———————————————————————————————————————————————————————————————

// typeLabel returns a descriptive string for the given type ID.
// Used to populate ElemType/KeyType labels in composite value nodes.
func (d *decoder) typeLabel(id int) string {
	if name, ok := builtinTypeName(id); ok {
		return name
	}
	if def, ok := d.registry[id]; ok {
		if name := wireTypeDefName(def); name != "" {
			return name
		}
	}
	return fmt.Sprintf("type%d", id)
}
