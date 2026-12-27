package gobspect_test

import (
	"bytes"
	"errors"
	"fmt"
	"testing"

	"github.com/codepuke/gobspect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// accessor runs one Stream accessor to completion and reports how many
// values (or messages) it produced and its first error.
type accessor struct {
	name string
	run  func(*gobspect.Stream) (int, error)
}

var accessors = []accessor{
	{"Values", func(s *gobspect.Stream) (int, error) {
		n := 0
		for _, err := range s.Values() {
			if err != nil {
				return n, err
			}
			n++
		}
		return n, nil
	}},
	{"Messages", func(s *gobspect.Stream) (int, error) {
		n := 0
		for _, err := range s.Messages() {
			if err != nil {
				return n, err
			}
			n++
		}
		return n, nil
	}},
	{"Stats", func(s *gobspect.Stream) (int, error) {
		st, err := s.Stats()
		if err != nil {
			return 0, err
		}
		return st.ValueMessages, nil
	}},
	{"Collect", func(s *gobspect.Stream) (int, error) {
		vals, err := s.Collect()
		return len(vals), err
	}},
	{"Schema", func(s *gobspect.Stream) (int, error) {
		schema, err := s.Schema()
		if schema == nil {
			return 0, err
		}
		return len(schema.Types), err
	}},
}

// TestStream_Reuse runs every accessor after every other one. Values,
// Messages and Stats read from the start of the stream, so they need an
// unused Stream; Collect and Schema finish a decoding pass. Reuse used to
// panic; it now reports ErrStreamConsumed.
func TestStream_Reuse(t *testing.T) {
	t.Parallel()
	data := encodeStream(t, streamPoint{1, 2}, streamPoint{3, 4}).Bytes()

	// drains reports whether second may follow first.
	drains := func(first, second string) bool {
		return first != "Messages" && (second == "Collect" || second == "Schema")
	}
	for _, first := range accessors {
		for _, second := range accessors {
			t.Run(first.name+"/"+second.name, func(t *testing.T) {
				t.Parallel()
				s := gobspect.New().Stream(bytes.NewReader(data))
				_, err := first.run(s)
				require.NoError(t, err)

				n, err := second.run(s)
				if !drains(first.name, second.name) {
					assert.ErrorIs(t, err, gobspect.ErrStreamConsumed)
					assert.Zero(t, n)
					return
				}
				require.NoError(t, err)
				if second.name == "Collect" {
					assert.Zero(t, n, "the first pass drained every value")
				} else {
					assert.Equal(t, 1, n, "the schema still covers every type")
				}
			})
		}
	}
}

// TestStream_ConsumedIsFirstError checks that a reused iterator yields
// ErrStreamConsumed as its first element and stops.
func TestStream_ConsumedIsFirstError(t *testing.T) {
	t.Parallel()
	s := gobspect.New().Stream(bytes.NewReader(encodeStream(t, streamPoint{1, 2}).Bytes()))
	for range s.Values() {
		break
	}
	var errs []error
	for v, err := range s.Values() {
		assert.Nil(t, v)
		errs = append(errs, err)
	}
	require.Len(t, errs, 1)
	assert.ErrorIs(t, errs[0], gobspect.ErrStreamConsumed)
}

// TestStream_RangeAgainContinues checks that ranging over the iterator
// Values returned a second time carries on where the first loop stopped.
func TestStream_RangeAgainContinues(t *testing.T) {
	t.Parallel()
	s := gobspect.New().Stream(bytes.NewReader(
		encodeStream(t, streamPoint{1, 2}, streamPoint{3, 4}, streamPoint{5, 6}).Bytes()))
	seq := s.Values()
	for _, err := range seq {
		require.NoError(t, err)
		break
	}
	n := 0
	for _, err := range seq {
		require.NoError(t, err)
		n++
	}
	assert.Equal(t, 2, n)
}

// stickyStreams returns streams whose second value message is preceded by
// a fatal failure, with the stream after the failure still holding a
// well-formed value message that resuming would have decoded.
func stickyStreams(t *testing.T) map[string][]byte {
	msgs := splitGobMessages(t, encodeStream(t, streamPoint{1, 2}, streamPoint{3, 4}).Bytes())
	require.Len(t, msgs, 3)
	typeDef, v1, v2 := msgs[0], msgs[1], msgs[2]
	frames := func(bodies ...[]byte) []byte { return reassembleStream(bodies) }

	// A second definition of the same type ID is rejected.
	dupDef := frames(typeDef, v1, typeDef, v2)
	// A message whose type ID is a truncated integer.
	badID := frames(typeDef, v1, []byte{0xFF}, v2)
	// A length prefix past the sanity limit, followed by a whole message
	// that a resumed read would take as the next one.
	badLen := append(frames(typeDef, v1), gobUintEncode(1<<27)...)
	badLen = append(badLen, frames(v2)...)
	return map[string][]byte{
		"type definition": dupDef,
		"type ID":         badID,
		"framing":         badLen,
	}
}

// TestStream_FatalErrorIsSticky checks that after a fatal error every
// accessor returns that same error, instead of reading on from where the
// failure left the reader.
func TestStream_FatalErrorIsSticky(t *testing.T) {
	t.Parallel()
	for name, data := range stickyStreams(t) {
		for _, skip := range []bool{false, true} {
			for _, then := range accessors {
				t.Run(fmt.Sprintf("%s/skip=%v/%s", name, skip, then.name), func(t *testing.T) {
					t.Parallel()
					s := gobspect.New(gobspect.WithSkipCorruptValues(skip)).Stream(bytes.NewReader(data))
					vals, err := s.Collect()
					require.Error(t, err)
					assert.Len(t, vals, 1, "the value before the failure decodes")
					_, isDecode := errors.AsType[*gobspect.DecodeError](err)
					require.True(t, isDecode, "want *DecodeError, got %T", err)

					n, again := then.run(s)
					assert.Same(t, err, again, "%s must return the fatal error", then.name)
					if then.name != "Schema" {
						assert.Zero(t, n)
					}
				})
			}
		}
	}
}

// TestStream_ReadLimitIsSticky checks the same for the read limit.
func TestStream_ReadLimitIsSticky(t *testing.T) {
	t.Parallel()
	data := encodeStream(t, streamPoint{1, 2}, streamPoint{3, 4}, streamPoint{5, 6}).Bytes()
	s := gobspect.New(gobspect.WithReadLimit(int64(len(data) - 3))).Stream(bytes.NewReader(data))
	_, err := s.Collect()
	require.ErrorIs(t, err, gobspect.ErrReadLimit)
	vals, again := s.Collect()
	assert.Same(t, err, again)
	assert.Empty(t, vals)
}

// TestStream_ValueErrorIsNotSticky checks that a value that fails to decode
// in strict mode ends the pass but leaves the stream at the next message:
// a later Collect carries on from there.
func TestStream_ValueErrorIsNotSticky(t *testing.T) {
	t.Parallel()
	msgs := splitGobMessages(t, encodeStream(t, streamPoint{1, 2}, streamPoint{3, 4}, streamPoint{5, 6}).Bytes())
	require.Len(t, msgs, 4)
	msgs[2] = bytes.Clone(msgs[2])
	msgs[2][len(msgs[2])-1] = 0x7F // out-of-range field delta instead of the terminator
	s := gobspect.New().Stream(bytes.NewReader(reassembleStream(msgs)))

	vals, err := s.Collect()
	require.ErrorContains(t, err, "field delta 127 out of range")
	assert.Len(t, vals, 1)

	vals, err = s.Collect()
	require.NoError(t, err)
	assert.Len(t, vals, 1)
}

// TestStream_CollectAfterDrainKeepsValues checks that Schema and Stats
// decode without keeping values only while they run: after either stops at
// a value that fails to decode, Collect carries on with whole values.
func TestStream_CollectAfterDrainKeepsValues(t *testing.T) {
	t.Parallel()
	msgs := splitGobMessages(t, encodeStream(t, streamPoint{1, 2}, streamPoint{3, 4}, streamPoint{5, 6}).Bytes())
	require.Len(t, msgs, 4)
	msgs[2] = bytes.Clone(msgs[2])
	msgs[2][len(msgs[2])-1] = 0x7F // out-of-range field delta instead of the terminator
	data := reassembleStream(msgs)
	drains := map[string]func(*gobspect.Stream) error{
		"Schema": func(s *gobspect.Stream) error { _, err := s.Schema(); return err },
		"Stats":  func(s *gobspect.Stream) error { _, err := s.Stats(); return err },
	}
	for name, drain := range drains {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := gobspect.New().Stream(bytes.NewReader(data))
			require.ErrorContains(t, drain(s), "field delta 127 out of range")
			vals, err := s.Collect()
			require.NoError(t, err)
			require.Len(t, vals, 1)
			assert.Equal(t, []gobspect.Field{
				{Name: "X", Value: gobspect.IntValue{V: 5}}, {Name: "Y", Value: gobspect.IntValue{V: 6}},
			}, vals[0].(gobspect.StructValue).Fields)
		})
	}
}
