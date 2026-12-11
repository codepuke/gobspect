package gobspect

import (
	"bufio"
	"fmt"
	"io"
	"math"
	"slices"
)

// countingReader wraps a byteReadReader and tracks the total number of bytes
// read. When limit > 0, ReadByte and Read also return an error once the total
// crosses limit.
type countingReader struct {
	r     byteReadReader
	n     int64
	limit int64 // zero = no limit
}

func (cr *countingReader) ReadByte() (byte, error) {
	b, err := cr.r.ReadByte()
	if err == nil {
		cr.n++
		if cr.limit > 0 && cr.n > cr.limit {
			// Return the byte alongside the error, consistent with Read which
			// returns n > 0 alongside the limit error.  All callers in the
			// decode path (decodeUint and friends) check err before using b,
			// so neither behavior causes correctness problems — but returning
			// b makes the contract uniform.
			return b, fmt.Errorf("stream exceeds MaxBytes limit of %d", cr.limit)
		}
	}
	return b, err
}

func (cr *countingReader) Read(p []byte) (int, error) {
	n, err := cr.r.Read(p)
	cr.n += int64(n)
	if err == nil && cr.limit > 0 && cr.n > cr.limit {
		return n, fmt.Errorf("stream exceeds MaxBytes limit of %d", cr.limit)
	}
	return n, err
}

// bytesRead returns the total byte count consumed so far.
func (cr *countingReader) bytesRead() int64 { return cr.n }

// wrapWithLimit wraps r in a countingReader so that its byte counter is
// available to the stream decoder. If limit > 0, the counter also enforces
// the maximum.
func wrapWithLimit(r io.Reader, limit int64) *countingReader {
	var br byteReadReader
	if b, ok := r.(byteReadReader); ok {
		br = b
	} else {
		br = bufio.NewReader(r)
	}
	return &countingReader{r: br, limit: limit}
}

// DecoderFunc decodes the raw bytes of a GobEncoder, BinaryMarshaler, or
// TextMarshaler blob into a human-meaningful value.
//
// The returned value should be a simple Go type (string, int, float, map, etc.)
// suitable for display. It does not need to reconstruct the original Go type.
type DecoderFunc func([]byte) (any, error)

// Option is a functional option for [New].
type Option func(*Inspector)

// WithReadLimit sets the maximum total bytes read from a stream. Zero means no limit.
func WithReadLimit(n int64) Option {
	return func(ins *Inspector) { ins.maxBytes = n }
}

// WithTimeFormat sets the layout used to render time.Time opaque values.
// The layout must be a valid Go time format string (see the time package).
// Default: time.RFC3339Nano.
func WithTimeFormat(layout string) Option {
	return func(ins *Inspector) {
		ins.decoders["Time"] = makeTimeDecoder(layout)
	}
}

// WithSkipCorruptValues configures the inspector to continue past individual
// value-message decode failures instead of aborting the stream. Each skipped
// message is counted and available via [Stream.SkipCount]. Framing errors and
// errors in type-definition messages remain fatal, even when an interface
// value pulls the definition in from a later message: they would leave the
// decoder out of step with the stream, or the type registry inconsistent and
// subsequent values undecodable.
//
// Enable this when inspecting archived logs that may contain occasional bad
// records; leave it off for strict validation.
func WithSkipCorruptValues(b bool) Option {
	return func(ins *Inspector) { ins.skipCorruptValues = b }
}

// Inspector is the top-level entry point. It holds the opaque decoder registry
// and decoding options. Create one with [New].
type Inspector struct {
	decoders          map[string]DecoderFunc
	anonymousDecoders []DecoderFunc
	maxBytes          int64
	skipCorruptValues bool
}

// New returns an Inspector with all built-in opaque decoders pre-registered.
func New(opts ...Option) *Inspector {
	ins := &Inspector{
		decoders: make(map[string]DecoderFunc),
	}
	registerBuiltins(ins)
	for _, o := range opts {
		o(ins)
	}
	return ins
}

// RegisterDecoder adds or overrides the opaque decoder for the given type name.
func (ins *Inspector) RegisterDecoder(typeName string, dec DecoderFunc) {
	ins.decoders[typeName] = dec
}

// RegisterUnnamedDecoder appends dec to the list of decoders tried for opaque
// values whose gob wire type name is empty. Decoders are tried in registration
// order; the first one that returns a non-error result wins.
func (ins *Inspector) RegisterUnnamedDecoder(dec DecoderFunc) {
	ins.anonymousDecoders = append(ins.anonymousDecoders, dec)
}

// — Stream state ————————————————————————————————————————————————————————————

// byteReadReader satisfies both io.Reader and io.ByteReader.
type byteReadReader interface {
	io.Reader
	io.ByteReader
}

// streamDecoder holds per-stream state: the type registry and the source reader.
type streamDecoder struct {
	r           *countingReader
	registry    map[int]wireTypeDef // type ID → wireTypeDef
	types       []TypeInfo          // accumulated in definition order
	byID        map[int]int         // type ID → index in types
	pendingRefs map[int][]*TypeRef  // type ID → refs awaiting that ID's name
	msgIdx      int                 // index of the next message to read
	// fatal is set once a failure has left the stream impossible to resume:
	// a framing or I/O error, or a bad type-definition message. Skip mode
	// never skips past it.
	fatal bool
}

func newStreamDecoder(r *countingReader) *streamDecoder {
	return &streamDecoder{
		r:           r,
		registry:    make(map[int]wireTypeDef),
		byID:        make(map[int]int),
		pendingRefs: make(map[int][]*TypeRef),
	}
}

// firstUserTypeID is the lowest type ID the gob encoder assigns to
// user-defined types. Definitions below it would shadow builtin or
// bootstrap types and are rejected, matching the stdlib decoder.
const firstUserTypeID = 64

// maxMessageLen is the largest message body the decoder accepts.
const maxMessageLen = 1 << 26

// msgChunk bounds the up-front allocation for a message body. The length
// prefix comes off the wire, so a longer body is read a chunk at a time and
// its buffer grows only as bytes actually arrive.
const msgChunk = 1 << 20

// typeDefID converts the negated raw wire ID of a type definition to an int
// type ID, guarding against the negation overflowing on math.MinInt64.
func typeDefID(rawID int64) (int, error) {
	if rawID == math.MinInt64 {
		return 0, fmt.Errorf("type definition ID %d out of range", rawID)
	}
	return int(-rawID), nil
}

// readMessage reads the next length-prefixed message and points mr at its
// body. It returns a bare io.EOF only when the stream ends cleanly at a
// message boundary. Every other failure is a *DecodeError positioned where
// reading stopped, and marks the stream fatal: once framing is lost, nothing
// after it can be trusted. On failure mr is left unchanged.
func (sd *streamDecoder) readMessage(mr *messageReader) error {
	start := sd.r.bytesRead()
	n, err := decodeUint(sd.r)
	if err == io.EOF && sd.r.bytesRead() == start {
		return io.EOF
	}
	if err == nil && n > maxMessageLen {
		err = fmt.Errorf("message length %d exceeds sanity limit", n)
	}
	if err == nil && sd.r.limit > 0 && int64(n) > sd.r.limit-sd.r.n {
		err = fmt.Errorf("message length %d exceeds MaxBytes limit of %d", n, sd.r.limit)
	}
	if err != nil {
		return sd.framingError(fmt.Errorf("reading message length: %w", err))
	}
	body, err := readBody(sd.r, int(n))
	if err != nil {
		if err == io.EOF { // nothing of the body arrived
			err = io.ErrUnexpectedEOF
		}
		return sd.framingError(fmt.Errorf("reading message body: %w", err))
	}
	mr.reset(body, sd.msgIdx, start, sd.r.bytesRead()-int64(n))
	sd.msgIdx++
	return nil
}

// framingError marks the stream fatal and positions err at the message being
// read.
func (sd *streamDecoder) framingError(err error) *DecodeError {
	sd.fatal = true
	return &DecodeError{Message: sd.msgIdx, Offset: sd.r.bytesRead(), Err: err}
}

// readBody reads an n-byte message body. Bodies up to msgChunk are read into
// one exact allocation; longer ones grow chunk by chunk, so a fabricated
// length on a short stream costs at most msgChunk bytes. Like the stdlib's
// saferio.ReadData.
func readBody(r io.Reader, n int) ([]byte, error) {
	if n <= msgChunk {
		buf := make([]byte, n)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		return buf, nil
	}
	buf := make([]byte, 0, msgChunk)
	for len(buf) < n {
		next := min(n-len(buf), msgChunk)
		buf = slices.Grow(buf, next)
		m, err := io.ReadFull(r, buf[len(buf):len(buf)+next])
		buf = buf[:len(buf)+m]
		if err != nil {
			return nil, err
		}
	}
	return buf, nil
}

// nextMessage reads the next stream message and its signed type ID: negative
// for a type definition, positive for a value. The returned reader is
// positioned after the type ID. It returns a bare io.EOF at a clean end of
// stream.
func (sd *streamDecoder) nextMessage() (rawID int64, mr *messageReader, info MessageInfo, err error) {
	mr = new(messageReader)
	if err := sd.readMessage(mr); err != nil {
		return 0, nil, MessageInfo{}, err
	}
	info = MessageInfo{
		Index:   mr.index,
		Offset:  mr.frameStart,
		BodyLen: len(mr.body),
		Body:    mr.body,
	}
	rawID, err = decodeInt(mr)
	if err != nil {
		return 0, mr, info, fmt.Errorf("reading type ID: %w", err)
	}
	info.TypeID = int(rawID)
	return rawID, mr, info, nil
}

// continueValue swaps the next message into r, for a value whose interface
// type sequence ran off the end of the current one. The stream ending here
// is a truncation, and any failure is fatal.
func (sd *streamDecoder) continueValue(r *messageReader) error {
	err := sd.readMessage(r)
	if err == io.EOF {
		err = sd.framingError(fmt.Errorf("reading continuation message: %w", io.ErrUnexpectedEOF))
	}
	return err
}

// decodeError converts err into the *DecodeError a Stream returns. Unless
// err is already positioned (a framing failure), it is placed where mr
// stopped reading. mr may be nil only for a framing failure: readMessage
// returns nothing else without a message.
func (sd *streamDecoder) decodeError(err error, mr *messageReader) error {
	var path string
	if pe, ok := err.(*pathError); ok {
		path, err = pe.path(), pe.err
	}
	if de, ok := err.(*DecodeError); ok {
		de.Path = path
		return de
	}
	return &DecodeError{Message: mr.index, Offset: mr.offset(), Path: path, Err: err}
}

// processTypeDef decodes the wireType for rawID from r and registers it.
func (sd *streamDecoder) processTypeDef(rawID int64, r io.ByteReader) error {
	id, err := typeDefID(rawID)
	if err != nil {
		return err
	}
	def, err := decodeWireType(r)
	if err != nil {
		return fmt.Errorf("decoding wireType for type ID %d: %w", id, err)
	}
	return sd.registerAndResolve(id, def)
}

// typeDefMessage registers the definition that makes up the body of a
// type-definition message. Like the stdlib decoder, it rejects bytes after
// the definition: only a definition inside an interface value may be
// followed by more data.
func (sd *streamDecoder) typeDefMessage(rawID int64, mr *messageReader) error {
	if err := sd.processTypeDef(rawID, mr); err != nil {
		return err
	}
	if n := mr.Len(); n > 0 {
		return fmt.Errorf("%d bytes of extra data after type definition", n)
	}
	return nil
}

// registerAndResolve registers a new type definition, converts it to TypeInfo,
// back-fills TypeRef.Name for any existing types that reference this ID, and
// records the index in byID for O(1) lookup. Nothing is registered unless the
// whole definition is accepted, so the registry and Types never disagree.
//
// Definitions for reserved IDs (builtin and bootstrap types) and duplicate
// definitions are rejected, matching the stdlib decoder: accepting either
// would let a stream make TypeByID and Schema disagree with how values are
// actually decoded.
func (sd *streamDecoder) registerAndResolve(id int, def wireTypeDef) error {
	if id < firstUserTypeID {
		return fmt.Errorf("type definition for reserved ID %d", id)
	}
	if _, dup := sd.registry[id]; dup {
		return fmt.Errorf("duplicate definition for type ID %d", id)
	}
	ti, err := sd.wireTypeToTypeInfo(id, def)
	if err != nil {
		return fmt.Errorf("converting wireType to TypeInfo for ID %d: %w", id, err)
	}
	sd.registry[id] = def
	// Back-fill the TypeRefs that were waiting for this ID, including any the
	// conversion above just made for a self-reference. Duplicate IDs are
	// rejected above, so this is the only definition the waiters can get.
	if name := wireTypeDefName(def); name != "" {
		for _, ref := range sd.pendingRefs[id] {
			ref.Name = name
		}
	}
	delete(sd.pendingRefs, id)
	sd.byID[id] = len(sd.types)
	sd.types = append(sd.types, ti)
	return nil
}

// wireTypeToTypeInfo converts an internal wireTypeDef to the public TypeInfo.
// It resolves TypeRef names from the registry where possible.
func (sd *streamDecoder) wireTypeToTypeInfo(id int, def wireTypeDef) (TypeInfo, error) {
	switch {
	case def.ArrayT != nil:
		t := def.ArrayT
		return TypeInfo{
			ID:   id,
			Name: t.Common.Name,
			Kind: KindArray,
			Elem: sd.resolveRef(t.Elem),
			Len:  t.Len,
		}, nil

	case def.SliceT != nil:
		t := def.SliceT
		return TypeInfo{
			ID:   id,
			Name: t.Common.Name,
			Kind: KindSlice,
			Elem: sd.resolveRef(t.Elem),
		}, nil

	case def.MapT != nil:
		t := def.MapT
		return TypeInfo{
			ID:   id,
			Name: t.Common.Name,
			Kind: KindMap,
			Key:  sd.resolveRef(t.Key),
			Elem: sd.resolveRef(t.Elem),
		}, nil

	case def.StructT != nil:
		t := def.StructT
		fi := make([]FieldInfo, len(t.Fields))
		for i, f := range t.Fields {
			fi[i] = FieldInfo{Name: f.Name, TypeID: f.ID}
		}
		return TypeInfo{
			ID:     id,
			Name:   t.Common.Name,
			Kind:   KindStruct,
			Fields: fi,
		}, nil

	case def.GobEncoderT != nil:
		return TypeInfo{
			ID:   id,
			Name: def.GobEncoderT.Common.Name,
			Kind: KindGobEncoder,
		}, nil

	case def.BinaryMarshalerT != nil:
		return TypeInfo{
			ID:   id,
			Name: def.BinaryMarshalerT.Common.Name,
			Kind: KindBinaryMarshaler,
		}, nil

	case def.TextMarshalerT != nil:
		return TypeInfo{
			ID:   id,
			Name: def.TextMarshalerT.Common.Name,
			Kind: KindTextMarshaler,
		}, nil

	default:
		return TypeInfo{}, fmt.Errorf("wireTypeDef has no recognised variant set for ID %d", id)
	}
}

// resolveRef creates a TypeRef for the given type ID, filling in the name
// if the type is already known (builtin or previously defined). Refs to
// not-yet-defined IDs are indexed in pendingRefs so registerAndResolve can
// fill the name in O(1) when the definition arrives.
func (sd *streamDecoder) resolveRef(id int) *TypeRef {
	ref := &TypeRef{ID: id}
	if name, ok := builtinTypeName(id); ok {
		ref.Name = name
		return ref
	}
	if def, ok := sd.registry[id]; ok {
		ref.Name = wireTypeDefName(def)
		return ref
	}
	sd.pendingRefs[id] = append(sd.pendingRefs[id], ref)
	return ref
}

// builtinTypeName returns the canonical name for a predefined gob type ID.
func builtinTypeName(id int) (string, bool) {
	switch id {
	case 1:
		return "bool", true
	case 2:
		return "int", true
	case 3:
		return "uint", true
	case 4:
		return "float", true
	case 5:
		return "[]byte", true
	case 6:
		return "string", true
	case 7:
		return "complex", true
	case 8:
		return "interface{}", true
	}
	return "", false
}

// wireTypeDefName extracts the Name from whichever variant is set.
func wireTypeDefName(def wireTypeDef) string {
	switch {
	case def.ArrayT != nil:
		return def.ArrayT.Common.Name
	case def.SliceT != nil:
		return def.SliceT.Common.Name
	case def.MapT != nil:
		return def.MapT.Common.Name
	case def.StructT != nil:
		return def.StructT.Common.Name
	case def.GobEncoderT != nil:
		return def.GobEncoderT.Common.Name
	case def.BinaryMarshalerT != nil:
		return def.BinaryMarshalerT.Common.Name
	case def.TextMarshalerT != nil:
		return def.TextMarshalerT.Common.Name
	}
	return ""
}
