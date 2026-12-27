package gobspect

import (
	"errors"
	"fmt"
	"io"
	"math"
)

// readUint reads a gob-encoded unsigned integer from r, a byte at a time. It
// reads the length prefix of each message off the stream; everything inside a
// message is read with a cursor instead.
//
// Gob varint encoding: if the first byte b < 128, the value is b.
// Otherwise b is the negated byte count (e.g. 0xFF → 1 byte, 0xFE → 2 bytes),
// and the value follows as a big-endian unsigned integer.
//
// It returns io.EOF only if r is exhausted before the first byte.
func readUint(r io.ByteReader) (uint64, error) {
	b, err := r.ReadByte()
	if err != nil {
		return 0, err
	}
	if b <= 0x7F {
		return uint64(b), nil
	}
	n := -int(int8(b))
	if n > 8 {
		return 0, errUintRange
	}
	var x uint64
	for range n {
		b, err = r.ReadByte()
		if err != nil {
			// The first byte promised more; the input ending here is a
			// truncation, not a clean end.
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return 0, err
		}
		x = x<<8 | uint64(b)
	}
	return x, nil
}

var errUintRange = errors.New("encoded unsigned integer out of range")

// cursor reads the body of one message. Bodies are read off the stream whole
// before decoding starts, so every item is decoded straight from the slice,
// with no per-byte reader calls. Every item lies wholly inside a message:
// running off the end of the body is a truncation, reported as
// io.ErrUnexpectedEOF.
type cursor struct {
	buf   []byte
	pos   int
	index int   // stream index of the message
	start int64 // stream offset of buf[0]
}

// len reports the number of unread bytes.
func (c *cursor) len() int { return len(c.buf) - c.pos }

// offset reports the stream offset of the next unread byte.
func (c *cursor) offset() int64 { return c.start + int64(c.pos) }

// uint reads a gob-encoded unsigned integer; see readUint for the scheme. A
// truncated integer consumes the rest of the body.
func (c *cursor) uint() (uint64, error) {
	if c.pos >= len(c.buf) {
		return 0, io.ErrUnexpectedEOF
	}
	b := c.buf[c.pos]
	c.pos++
	if b <= 0x7F {
		return uint64(b), nil
	}
	n := -int(int8(b))
	if n > 8 {
		return 0, errUintRange
	}
	if n > len(c.buf)-c.pos {
		c.pos = len(c.buf)
		return 0, io.ErrUnexpectedEOF
	}
	var x uint64
	for _, b := range c.buf[c.pos : c.pos+n] {
		x = x<<8 | uint64(b)
	}
	c.pos += n
	return x, nil
}

// int reads a gob-encoded signed integer.
//
// Signed integers are zig-zag encoded over unsigned: non-negative x → 2*x,
// negative x → ~(2*x). Decoded by reversing the transformation.
func (c *cursor) int() (int64, error) {
	u, err := c.uint()
	if err != nil {
		return 0, err
	}
	x := int64(u >> 1)
	if u&1 != 0 {
		x = ^x
	}
	return x, nil
}

// typeID reads a type ID. gob type IDs are int32s, so a wider value can
// only come from a corrupt stream, and is rejected as the standard library
// rejects it.
func (c *cursor) typeID() (int64, error) {
	id, err := c.int()
	if err == nil && (id < math.MinInt32 || id > math.MaxInt32) {
		err = fmt.Errorf("type ID %d out of range", id)
	}
	return id, err
}

// span returns the next n bytes without copying them. The length comes off
// the wire, so it is checked against the bytes left in the body.
func (c *cursor) span(n uint64) ([]byte, error) {
	if n > uint64(c.len()) {
		return nil, fmt.Errorf("size %d exceeds %d remaining message bytes", n, c.len())
	}
	b := c.buf[c.pos : c.pos+int(n)]
	c.pos += int(n)
	return b, nil
}

// bytes reads n bytes into a new slice. Decoded values never alias the
// message body, so a small value cannot keep a large message alive.
func (c *cursor) bytes(n uint64) ([]byte, error) {
	b, err := c.span(n)
	if err != nil {
		return nil, err
	}
	out := make([]byte, len(b))
	copy(out, b)
	return out, nil
}

// string reads a gob-encoded string (uint length + bytes).
func (c *cursor) string() (string, error) {
	n, err := c.uint()
	if err != nil {
		return "", err
	}
	b, err := c.span(n)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// — bootstrap wireType structs —————————————————————————————————————————————
//
// These mirror the Go standard library's internal gob bootstrap types.
// They are used only during type-definition decoding.
//
// Important: gob does NOT flatten embedded structs. CommonType is encoded
// as a nested struct at field 1 of each containing type, not as inlined
// fields. See docs/03-wire-format.md and the reference implementation.

type wireCommonType struct {
	Name string
	ID   int
}

type wireArrayType struct {
	Common wireCommonType
	Elem   int
	Len    int
}

type wireSliceType struct {
	Common wireCommonType
	Elem   int
}

type wireMapType struct {
	Common wireCommonType
	Key    int
	Elem   int
}

type wireFieldType struct {
	Name string
	ID   int
}

type wireStructType struct {
	Common wireCommonType
	Fields []wireFieldType
}

type wireGobEncoderType struct {
	Common wireCommonType
}

// wireTypeDef holds one type definition as decoded from the stream.
// Exactly one of the pointer fields is non-nil.
type wireTypeDef struct {
	ArrayT           *wireArrayType
	SliceT           *wireSliceType
	StructT          *wireStructType
	MapT             *wireMapType
	GobEncoderT      *wireGobEncoderType
	BinaryMarshalerT *wireGobEncoderType
	TextMarshalerT   *wireGobEncoderType
}

// — struct reader ——————————————————————————————————————————————————————————

// structReader assists in reading a gob-encoded sparse struct.
// Gob encodes only non-zero fields, each preceded by a delta from the
// previous field number (1-based). A delta of 0 signals end of struct.
type structReader struct {
	c     *cursor
	field int // last absolute field number read
	err   error
}

func newStructReader(c *cursor) *structReader {
	return &structReader{c: c}
}

// nextField reads the next field delta and returns the absolute 1-based field
// number. Returns 0 at end of struct, -1 on error.
func (sr *structReader) nextField() int {
	if sr.err != nil {
		return -1
	}
	delta, err := sr.c.uint()
	if err != nil {
		sr.err = err
		return -1
	}
	if delta == 0 {
		return 0
	}
	// Bootstrap structs have at most a handful of fields; a huge delta can
	// only come from a corrupt stream, and converting it to int unchecked
	// would wrap negative and masquerade as end-of-struct with no error.
	if delta > 1<<16 {
		sr.err = fmt.Errorf("field delta %d out of range in bootstrap struct", delta)
		return -1
	}
	sr.field += int(delta)
	return sr.field
}

func (sr *structReader) uint() uint64 {
	if sr.err != nil {
		return 0
	}
	v, err := sr.c.uint()
	if err != nil {
		sr.err = err
	}
	return v
}

func (sr *structReader) int() int64 {
	if sr.err != nil {
		return 0
	}
	v, err := sr.c.int()
	if err != nil {
		sr.err = err
	}
	return v
}

// typeID reads a type ID field; see cursor.typeID.
func (sr *structReader) typeID() int {
	if sr.err != nil {
		return 0
	}
	v, err := sr.c.typeID()
	if err != nil {
		sr.err = err
	}
	return int(v)
}

// maxNameLen caps the type and field names a type definition may carry.
// Every rendered value repeats its type's name and its fields' names, so the
// cap bounds how far rendering can amplify a stream. It is far above any
// name a real program writes: the longest are reflect's names for anonymous
// struct types, which gob uses as is, struct tags included, and which
// passes a kilobyte for an ordinary tagged struct of ten fields.
const maxNameLen = 1 << 16

// name reads a type or field name, what saying which for the error. The
// length is checked before the name is copied.
func (sr *structReader) name(what string) string {
	if sr.err != nil {
		return ""
	}
	n, err := sr.c.uint()
	if err == nil && n > maxNameLen {
		err = fmt.Errorf("%s of %d bytes exceeds the limit of %d", what, n, maxNameLen)
	}
	var b []byte
	if err == nil {
		b, err = sr.c.span(n)
	}
	if err != nil {
		sr.err = err
		return ""
	}
	return string(b)
}

func (sr *structReader) skipUnknownField() {
	// We can't safely skip a gob value without its type descriptor.
	// Mark the error so callers surface the problem immediately.
	if sr.err == nil {
		sr.err = fmt.Errorf("unexpected field %d in bootstrap struct", sr.field)
	}
}

// — per-struct decoders ————————————————————————————————————————————————————
//
// Gob field layout for bootstrap types (CommonType is always field 1,
// encoded as a nested struct — NOT flattened into the outer struct):
//
//   CommonType:     {1:Name string, 2:Id typeId}
//   arrayType:      {1:CommonType, 2:Elem typeId, 3:Len int}
//   sliceType:      {1:CommonType, 2:Elem typeId}
//   mapType:        {1:CommonType, 2:Key typeId, 3:Elem typeId}
//   structType:     {1:CommonType, 2:Field []fieldType}
//   gobEncoderType: {1:CommonType}
//   fieldType:      {1:Name string, 2:Id typeId}

func decodeCommonType(c *cursor) (wireCommonType, error) {
	sr := newStructReader(c)
	var ct wireCommonType
	for field := sr.nextField(); field > 0; field = sr.nextField() {
		switch field {
		case 1:
			ct.Name = sr.name("type name")
		case 2:
			ct.ID = sr.typeID()
		default:
			sr.skipUnknownField()
		}
	}
	return ct, sr.err
}

func decodeWireArrayType(c *cursor) (*wireArrayType, error) {
	sr := newStructReader(c)
	t := new(wireArrayType)
	for field := sr.nextField(); field > 0; field = sr.nextField() {
		var err error
		switch field {
		case 1:
			t.Common, err = decodeCommonType(c)
			if err != nil {
				return nil, err
			}
		case 2:
			t.Elem = sr.typeID()
		case 3:
			t.Len = int(sr.int())
		default:
			sr.skipUnknownField()
		}
	}
	return t, sr.err
}

func decodeWireSliceType(c *cursor) (*wireSliceType, error) {
	sr := newStructReader(c)
	t := new(wireSliceType)
	for field := sr.nextField(); field > 0; field = sr.nextField() {
		var err error
		switch field {
		case 1:
			t.Common, err = decodeCommonType(c)
			if err != nil {
				return nil, err
			}
		case 2:
			t.Elem = sr.typeID()
		default:
			sr.skipUnknownField()
		}
	}
	return t, sr.err
}

func decodeWireMapType(c *cursor) (*wireMapType, error) {
	sr := newStructReader(c)
	t := new(wireMapType)
	for field := sr.nextField(); field > 0; field = sr.nextField() {
		var err error
		switch field {
		case 1:
			t.Common, err = decodeCommonType(c)
			if err != nil {
				return nil, err
			}
		case 2:
			t.Key = sr.typeID()
		case 3:
			t.Elem = sr.typeID()
		default:
			sr.skipUnknownField()
		}
	}
	return t, sr.err
}

func decodeWireFieldType(c *cursor) (wireFieldType, error) {
	sr := newStructReader(c)
	var ft wireFieldType
	for field := sr.nextField(); field > 0; field = sr.nextField() {
		switch field {
		case 1:
			ft.Name = sr.name("field name")
		case 2:
			ft.ID = sr.typeID()
		default:
			sr.skipUnknownField()
		}
	}
	return ft, sr.err
}

func decodeWireStructType(c *cursor) (*wireStructType, error) {
	sr := newStructReader(c)
	t := new(wireStructType)
	for field := sr.nextField(); field > 0; field = sr.nextField() {
		var err error
		switch field {
		case 1:
			t.Common, err = decodeCommonType(c)
			if err != nil {
				return nil, err
			}
		case 2:
			count := sr.uint()
			if sr.err != nil {
				break
			}
			if count > 1<<16 {
				sr.err = fmt.Errorf("struct field count %d exceeds limit", count)
				break
			}
			// Every field entry takes at least one byte, so a count beyond
			// the bytes left is a lie; don't allocate for it.
			t.Fields = make([]wireFieldType, 0, min(count, uint64(c.len())))
			for range count {
				f, err := decodeWireFieldType(c)
				if err != nil {
					sr.err = err
					break
				}
				t.Fields = append(t.Fields, f)
			}
		default:
			sr.skipUnknownField()
		}
	}
	return t, sr.err
}

func decodeWireGobEncoderType(c *cursor) (*wireGobEncoderType, error) {
	sr := newStructReader(c)
	t := new(wireGobEncoderType)
	for field := sr.nextField(); field > 0; field = sr.nextField() {
		var err error
		switch field {
		case 1:
			t.Common, err = decodeCommonType(c)
			if err != nil {
				return nil, err
			}
		default:
			sr.skipUnknownField()
		}
	}
	return t, sr.err
}

// decodeWireType decodes a gob-encoded wireType struct from c.
// The wireType struct has 7 optional pointer fields, exactly one of which
// must be set; a definition with none or several is rejected, because the
// schema and the value decoder would otherwise disagree about its kind.
// Field deltas: 1=ArrayT, 2=SliceT, 3=StructT, 4=MapT,
//
//	5=GobEncoderT, 6=BinaryMarshalerT, 7=TextMarshalerT.
func decodeWireType(c *cursor) (wireTypeDef, error) {
	sr := newStructReader(c)
	var def wireTypeDef
	variants := 0
	for field := sr.nextField(); field > 0; field = sr.nextField() {
		var err error
		switch field {
		case 1:
			def.ArrayT, err = decodeWireArrayType(c)
		case 2:
			def.SliceT, err = decodeWireSliceType(c)
		case 3:
			def.StructT, err = decodeWireStructType(c)
		case 4:
			def.MapT, err = decodeWireMapType(c)
		case 5:
			def.GobEncoderT, err = decodeWireGobEncoderType(c)
		case 6:
			def.BinaryMarshalerT, err = decodeWireGobEncoderType(c)
		case 7:
			def.TextMarshalerT, err = decodeWireGobEncoderType(c)
		default:
			sr.skipUnknownField()
		}
		if err != nil {
			return wireTypeDef{}, fmt.Errorf("decoding wireType field %d: %w", field, err)
		}
		variants++
	}
	if sr.err != nil {
		return wireTypeDef{}, sr.err
	}
	if variants != 1 {
		return wireTypeDef{}, fmt.Errorf("wireType sets %d variants, want exactly one", variants)
	}
	return def, nil
}
