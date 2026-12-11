package gobspect_test

import (
	"bytes"
	"encoding/gob"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/codepuke/gobspect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type errLine struct {
	SKU string
	Qty int
}

type errOrder struct {
	Lines []errLine
	Meta  map[string]errLine
	Any   any
}

func init() { gob.RegisterName("errLine", errLine{}) }

// corruptAfter returns a copy of the stream with the byte just after the
// first occurrence of marker in message msgIdx's body set to b, and the
// stream offset of that byte.
func corruptAfter(t *testing.T, stream []byte, msgIdx int, marker string, b byte) ([]byte, int64) {
	t.Helper()
	var info gobspect.MessageInfo
	for m, err := range gobspect.New().Stream(bytes.NewReader(stream)).Messages() {
		require.NoError(t, err)
		if m.Index == msgIdx {
			info = m
			break
		}
	}
	require.NotNil(t, info.Body, "message %d not found", msgIdx)
	i := bytes.Index(info.Body, []byte(marker))
	require.GreaterOrEqual(t, i, 0, "marker %q not in message %d", marker, msgIdx)
	pos := info.Offset + int64(len(gobUintEncode(uint64(info.BodyLen)))) + int64(i+len(marker))
	out := bytes.Clone(stream)
	out[pos] = b
	return out, pos
}

// TestDecodeError_PathAndPosition corrupts the struct terminator after a
// marker string so that decoding fails inside a known child, and checks
// that the error is a single *DecodeError naming that child and the byte.
func TestDecodeError_PathAndPosition(t *testing.T) {
	t.Parallel()
	v := errOrder{
		Lines: []errLine{{SKU: "aa", Qty: 1}, {SKU: "zz"}},
		Meta:  map[string]errLine{"k": {SKU: "yy"}},
		Any:   errLine{SKU: "xx"},
	}
	stream := encodeStream(t, v).Bytes()
	var last int
	for m, err := range gobspect.New().Stream(bytes.NewReader(stream)).Messages() {
		require.NoError(t, err)
		last = m.Index
	}

	tests := []struct {
		name   string
		marker string
		path   string
	}{
		{"slice element", "zz", ".Lines[1]"},
		{"map value", "yy", `.Meta["k"]`},
		{"interface concrete value", "xx", ".Any.(errLine)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			// The terminator after the marker becomes field delta 0x7F,
			// out of range for the two-field errLine.
			bad, pos := corruptAfter(t, stream, last, tt.marker, 0x7F)
			_, err := gobspect.New().Stream(bytes.NewReader(bad)).Collect()
			require.Error(t, err)

			de, ok := errors.AsType[*gobspect.DecodeError](err)
			require.True(t, ok, "want *DecodeError, got %T", err)
			assert.Equal(t, last, de.Message)
			assert.Equal(t, pos+1, de.Offset, "offset should be just past the bad delta")
			assert.Equal(t, tt.path, de.Path)
			assert.Contains(t, de.Err.Error(), "field delta 127 out of range")
			assert.Equal(t, 1, strings.Count(err.Error(), "gob:"), "exactly one gob: prefix in %q", err)
			assert.Contains(t, err.Error(), "path "+tt.path)
		})
	}
}

// TestDecodeError_TruncationIsUnexpectedEOF cuts a stream at every byte. A
// cut inside a message must report io.ErrUnexpectedEOF, never a bare io.EOF
// that idiomatic loops would mistake for a clean end; only a cut at a
// message boundary may end the stream without error.
func TestDecodeError_TruncationIsUnexpectedEOF(t *testing.T) {
	t.Parallel()
	stream := encodeStream(t,
		errOrder{Lines: []errLine{{SKU: "a", Qty: 300}}, Meta: map[string]errLine{"k": {Qty: -1}}, Any: errLine{SKU: "b"}},
		CreatureHolder{Pet: Labelled{Tags: []Label{{Key: "k", Value: "v"}}, Score: 1}},
		map[string]any{"a": map[string]any{"b": []any{1, "s"}}},
	).Bytes()

	boundaries := map[int]bool{len(stream): true}
	for m, err := range gobspect.New().Stream(bytes.NewReader(stream)).Messages() {
		require.NoError(t, err)
		boundaries[int(m.Offset)] = true
	}

	for _, skip := range []bool{false, true} {
		ins := gobspect.New(gobspect.WithSkipCorruptValues(skip))
		for cut := range len(stream) {
			_, err := ins.Stream(bytes.NewReader(stream[:cut])).Collect()
			if err == nil {
				assert.True(t, boundaries[cut], "skip=%v cut=%d: a cut inside a message must fail", skip, cut)
				continue
			}
			assert.NotErrorIs(t, err, io.EOF, "skip=%v cut=%d: %v", skip, cut, err)
			assert.ErrorIs(t, err, io.ErrUnexpectedEOF, "skip=%v cut=%d", skip, cut)
			_, ok := errors.AsType[*gobspect.DecodeError](err)
			assert.True(t, ok, "skip=%v cut=%d: want *DecodeError, got %T", skip, cut, err)
		}
	}
}

// TestDecodeError_MissingContinuation drops the message that carries an
// interface's concrete value. The stream then ends at a message boundary,
// but in the middle of a value: that is a truncation in strict and skip mode
// alike, not a clean end with nothing decoded.
func TestDecodeError_MissingContinuation(t *testing.T) {
	t.Parallel()
	msgs := splitGobMessages(t, encodeStream(t, CreatureHolder{Pet: Hound{Name: "Rex"}}).Bytes())
	stream := reassembleStream(msgs[:len(msgs)-1])

	for _, skip := range []bool{false, true} {
		s := gobspect.New(gobspect.WithSkipCorruptValues(skip)).Stream(bytes.NewReader(stream))
		vals, err := s.Collect()
		require.ErrorIs(t, err, io.ErrUnexpectedEOF, "skip=%v", skip)
		assert.Empty(t, vals)
		assert.Zero(t, s.SkipCount())
	}
}

// TestSkipCorrupt_ContinuationTypeDefIsFatal corrupts a type-definition
// message that an interface value pulls in as a continuation. Type
// definition errors are fatal at the top level, and must stay fatal when the
// message is reached through an interface.
func TestSkipCorrupt_ContinuationTypeDefIsFatal(t *testing.T) {
	t.Parallel()
	v := CreatureHolder{Pet: Labelled{Tags: []Label{{Key: "k"}}, Score: 2}}
	msgs := splitGobMessages(t, encodeStream(t, v, Point{X: 1}).Bytes())

	// Find a type-definition message that follows the first value message:
	// it is read as a continuation of that value.
	idx := -1
	for i, m := range msgs[1:] {
		if i > 0 && isTypeDefMsg(m) {
			idx = i + 1
			break
		}
	}
	require.Positive(t, idx, "expected a continuation type definition")
	// The body is the type ID, then the wireType's first field delta; field 9
	// does not exist in a wireType. Type IDs are process-global in
	// encoding/gob, so the ID's encoded width depends on how many types other
	// tests have registered: read it rather than assuming two bytes.
	msgs[idx] = bytes.Clone(msgs[idx])
	idWidth := 1
	if b := msgs[idx][0]; b > 0x7F {
		idWidth += -int(int8(b))
	}
	msgs[idx][idWidth] = 9
	stream := reassembleStream(msgs)

	for _, skip := range []bool{false, true} {
		s := gobspect.New(gobspect.WithSkipCorruptValues(skip)).Stream(bytes.NewReader(stream))
		vals, err := s.Collect()
		require.Error(t, err, "skip=%v", skip)
		assert.Contains(t, err.Error(), "unexpected field 9")
		assert.Empty(t, vals)
		assert.Zero(t, s.SkipCount())
	}
}

// TestPackedMessageRejected packs a type definition and the value that uses
// it into one message. The stdlib decoder rejects that ("extra data in
// buffer"): outside an interface value, a type definition must be alone in
// its message. gobspect matches it.
func TestPackedMessageRejected(t *testing.T) {
	t.Parallel()
	msgs := splitGobMessages(t, encodeStream(t, Point{X: 1, Y: 2}).Bytes())
	require.Len(t, msgs, 2)
	packed := reassembleStream([][]byte{append(bytes.Clone(msgs[0]), msgs[1]...)})

	var p Point
	require.Error(t, gob.NewDecoder(bytes.NewReader(packed)).Decode(&p), "stdlib should reject a packed message")

	_, err := gobspect.New().Stream(bytes.NewReader(packed)).Collect()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "extra data after type definition")

	// Packing is a framing problem, not a bad value: skip mode stops too.
	vals, err := gobspect.New(gobspect.WithSkipCorruptValues(true)).Stream(bytes.NewReader(packed)).Collect()
	require.Error(t, err)
	assert.Empty(t, vals)
}
