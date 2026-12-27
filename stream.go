package gobspect

import (
	"io"
	"iter"
)

// Stream represents an in-progress decoding of a gob stream. Obtain one with
// [Inspector.Stream], then read it with exactly one of [Stream.Values],
// [Stream.Messages] or [Stream.Stats], each of which reads the stream from
// its start; or drain it with [Stream.Collect] or [Stream.Schema], which
// also finish a decoding pass that Values or Stats began. Type definitions
// encountered during decoding are accumulated and accessible via
// [Stream.Types] at any point.
//
// A Stream is single-use. Values, Messages or Stats on a Stream that has
// already been read, and Collect or Schema after Messages, return
// [ErrStreamConsumed] instead of reading. Once a Stream has returned a fatal
// error, every later call returns that same error. The fatal errors are
// framing, I/O and read-limit failures; a message, including a continuation
// message an interface value reads, whose type ID cannot be read, is out of
// gob's int32 range or names a type the stream never defined; and a bad
// type definition, whether in a message of its own or spliced into a
// value's. After any of them the decoder can no longer tell where the next
// message starts, which types later values use, or whether the next message
// begins a value or continues one. A value that merely fails to decode is
// not fatal; see [Stream.Values].
//
// A Stream is not safe for concurrent use. It does not own its reader: the
// caller is responsible for closing the underlying io.Reader if needed.
type Stream struct {
	d    *decoder
	mode streamMode
}

// streamMode records how a Stream has been read so far.
type streamMode uint8

const (
	modeUnused streamMode = iota
	modeDecode            // Values, Stats, Collect or Schema
	modeFrames            // Messages
)

// Stream begins decoding the gob stream from r. Decoding is lazy: nothing is
// read from r until the iterator returned by Values is advanced, or a helper
// like Collect or Schema drains the stream. Calling Types before advancing
// returns an empty slice.
func (ins *Inspector) Stream(r io.Reader) *Stream {
	return &Stream{d: newDecoder(ins, r)}
}

// begin claims the stream for a pass in mode m. A pass that reads the stream
// from its start (Values, Messages, Stats) needs an unused stream; one that
// drains the rest of a decoding pass (Collect, Schema) may also follow
// another decoding pass. A fatal error from an earlier pass takes precedence
// over ErrStreamConsumed.
func (s *Stream) begin(m streamMode, fromStart bool) error {
	if s.d.err != nil {
		return s.d.err
	}
	if s.mode == modeUnused || (!fromStart && s.mode == m) {
		s.mode = m
		return nil
	}
	return ErrStreamConsumed
}

// failed returns an iterator that yields err once.
func failed[T any](err error) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		var zero T
		yield(zero, err)
	}
}

// records returns an iterator over the stream's records from wherever it
// currently stands, ending without error at a clean end of stream.
func (s *Stream) records() iter.Seq2[record, error] {
	return func(yield func(record, error) bool) {
		for {
			rec, err := s.d.next()
			if err == io.EOF {
				return
			}
			if !yield(rec, err) || err != nil {
				return
			}
		}
	}
}

// values projects records onto the decoded values.
func (s *Stream) values() iter.Seq2[Value, error] {
	return func(yield func(Value, error) bool) {
		for rec, err := range s.records() {
			if err != nil {
				yield(nil, err)
				return
			}
			if rec.kind == recordValue && !yield(rec.value, nil) {
				return
			}
		}
	}
}

// drain decodes the rest of the stream, discarding the values.
func (s *Stream) drain() error {
	for _, err := range s.records() {
		if err != nil {
			return err
		}
	}
	return nil
}

// Messages returns an iterator that yields one [MessageInfo] per length-
// prefixed gob message in the stream, *without* decoding values. This is a
// cheap way to profile a stream (per-message byte count, type-ID distribution)
// or to locate message boundaries for tooling that processes the raw frames.
//
// Messages reads the stream from its start, so it needs an unused Stream; on
// any other it yields [ErrStreamConsumed]. Since it does not decode
// anything, it does not register type definitions either: Types stays empty,
// and a decoding pass cannot follow it. If you need both decoded values and
// per-message framing, run Messages and Values over two Streams of the same
// data.
//
// A message whose type ID cannot be read ends the iteration with an error.
// Messages reports frames, not records: an interface value that continues
// into later messages appears as several messages, the later ones starting
// with a type definition or with the interface's concrete type ID.
func (s *Stream) Messages() iter.Seq2[MessageInfo, error] {
	if err := s.begin(modeFrames, true); err != nil {
		return failed[MessageInfo](err)
	}
	s.d.framesOnly = true
	return func(yield func(MessageInfo, error) bool) {
		for rec, err := range s.records() {
			if err != nil {
				yield(MessageInfo{}, err)
				return
			}
			if !yield(rec.info, nil) {
				return
			}
		}
	}
}

// Values returns an iterator yielding one decoded Value per top-level gob
// value in the stream. On error it yields (nil, err) and stops; err is a
// [*DecodeError]. A stream that ends partway through a message yields an
// error matching [io.ErrUnexpectedEOF]; only a stream that ends cleanly
// between messages ends the iteration without one.
//
// A value that fails to decode, in a message whose framing is intact, is not
// fatal: the stream stands at the next message, and [Stream.Collect] can
// carry on from there. [WithSkipCorruptValues] skips such values without
// stopping. Any other error is fatal and returned again by every later call.
//
// Breaking out of the loop early is safe: no further messages are decoded.
// The underlying reader may still have been read past the last yielded
// value, though. A reader that does not implement [io.ByteReader] is wrapped
// in a [bufio.Reader], which reads ahead in blocks; to stop reading exactly at
// the end of the last message consumed, pass a reader that implements
// io.ByteReader, such as a [bytes.Reader] or a bufio.Reader you own.
//
// By the time a value v is yielded, every TypeInfo that v's type graph
// references has been appended to the slice returned by Types, and all
// TypeRef.Name fields within those types have been resolved against
// definitions seen so far. Callers may call Types() from inside the loop
// body to look up the type definition for the value just received.
//
// Values reads the stream from its start, so it needs an unused Stream; on
// any other it yields [ErrStreamConsumed] as its first and only element. To
// finish a pass after breaking out of the loop, use Collect or Schema, or
// range over the same iterator again: it continues where it stopped.
func (s *Stream) Values() iter.Seq2[Value, error] {
	if err := s.begin(modeDecode, true); err != nil {
		return failed[Value](err)
	}
	return s.values()
}

// Types returns a snapshot of the type definitions encountered so far, in
// the order they appeared on the wire. Callers iterating Values may call
// Types at each step to see the types defined up to and including the value
// just yielded; to look up one type, TypeByID is cheaper.
//
// TypeRef.Name fields are resolved incrementally as new type definitions
// arrive. When a type references another type that hasn't been seen yet, the
// referring TypeRef.Name is initially empty, and is filled in as soon as the
// referenced type's definition is processed. A snapshot does not see that:
// it is a deep copy, which later decoding does not change, and which the
// caller may modify freely. Call Types again for an up-to-date one.
func (s *Stream) Types() []TypeInfo {
	out := make([]TypeInfo, len(s.d.types))
	for i, ti := range s.d.types {
		out[i] = ti.clone()
	}
	return out
}

// SkipCount reports the number of values silently skipped so far because
// [WithSkipCorruptValues] is enabled and they failed to decode. A skipped
// value counts once, however many continuation messages it spanned: if it
// failed before reading them all, the next one begins with a type the
// stream never defined, which is fatal rather than another skip. When
// WithSkipCorruptValues is disabled this is always zero.
func (s *Stream) SkipCount() int { return s.d.skipCount }

// TypeByID returns the TypeInfo for the given stream-scoped type ID, if the
// stream has defined it. Like Types, it returns a deep copy. Builtin types,
// such as int (2) or string (6), are never defined, so it reports false for
// them.
func (s *Stream) TypeByID(id int) (TypeInfo, bool) {
	idx, ok := s.d.byID[id]
	if !ok {
		return TypeInfo{}, false
	}
	return s.d.types[idx].clone(), true
}

// Collect drains the remainder of the stream and returns all decoded values.
// If Values has been partially consumed, Collect returns only the values that
// had not yet been yielded, and after a pass that reached the end of the
// stream it returns none. On error, returns the values collected before the
// error alongside it. After Messages it returns [ErrStreamConsumed], and
// after a fatal error that same error.
func (s *Stream) Collect() ([]Value, error) {
	if err := s.begin(modeDecode, false); err != nil {
		return nil, err
	}
	var values []Value
	for v, err := range s.values() {
		if err != nil {
			return values, err
		}
		values = append(values, v)
	}
	return values, nil
}

// Schema drains the remainder of the stream and returns a formatted Schema
// over every type definition encountered. Returns the partial schema
// alongside any error.
//
// Like Collect, Schema may follow a partial Values iteration or Stats; it
// still covers every type definition since the start of the stream. After
// Messages it returns [ErrStreamConsumed], and after a fatal error that same
// error, each alongside the schema of the types seen so far.
//
// Every value is still decoded and checked, because the definitions an
// interface value needs can arrive in the middle of it, but no part of it
// is kept, and no opaque decoder runs: memory does not grow with the number
// of values or with their size, beyond the message being read. Schema stops
// at the same error, registers the same types and skips the same values as
// Collect.
func (s *Stream) Schema() (*Schema, error) {
	err := s.begin(modeDecode, false)
	if err == nil {
		s.d.discard, s.d.skipOpaque = true, true
		err = s.drain()
		s.d.discard, s.d.skipOpaque = false, false
	}
	return FormatSchema(s.d.types), err
}
