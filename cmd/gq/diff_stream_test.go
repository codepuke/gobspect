package main

import (
	"bytes"
	"errors"
	"fmt"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// firstWriteProbe records how much of in had been read when stdout was
// first written.
type firstWriteProbe struct {
	in      *countingReader
	atFirst int
	wrote   bool
}

func (p *firstWriteProbe) Write(b []byte) (int, error) {
	if !p.wrote {
		p.wrote, p.atFirst = true, p.in.n
	}
	return len(b), nil
}

func people(prefix string, n int) []any {
	vals := make([]any, n)
	for i := range vals {
		vals[i] = testPerson{Name: fmt.Sprintf("%s%d", prefix, i)}
	}
	return vals
}

// TestRun_DiffStreams checks that -diff no longer collects both streams
// before comparing them: output starts while most of the input is still
// unread, and a decode error late in a stream comes after the differences
// already found rather than in place of them.
func TestRun_DiffStreams(t *testing.T) {
	const n = 50_000
	before := writeTempGob(t, people("before", n)...)
	input := encodeStream(t, people("after", n)...).Bytes()

	for _, format := range []string{"pretty", "json", "jsonl"} {
		t.Run(format, func(t *testing.T) {
			in := &countingReader{r: bytes.NewReader(input)}
			probe := &firstWriteProbe{in: in}
			var stderr bytes.Buffer
			code := run([]string{"-diff", before, "-format", format}, in, probe, &stderr)
			require.Equal(t, exitDiffers, code, "stderr: %s", stderr.String())
			require.True(t, probe.wrote)
			assert.Less(t, probe.atFirst, len(input)/2, "output began only after %d of %d input bytes", probe.atFirst, len(input))
		})
	}

	t.Run("decode error after differences", func(t *testing.T) {
		bad := append(encodeStream(t, people("after", 3)...).Bytes(), "\x07this is not gob"...)
		var stdout, stderr bytes.Buffer
		code := run([]string{"-diff", writeTempGob(t, people("before", 5)...)}, bytes.NewReader(bad), &stdout, &stderr)
		assert.Equal(t, exitDiffTrouble, code)
		assert.Contains(t, stderr.String(), "decoding input")
		assert.Contains(t, stdout.String(), `"before2"`, "the differences found before the error are written")
	})
}

// TestRun_DiffWriteErrorMidStream checks the exit code when stdout fails
// partway through a diff too long to buffer: a broken pipe leaves the
// verdict (1, the streams differ), any other write error is a failure.
func TestRun_DiffWriteErrorMidStream(t *testing.T) {
	const n = 20_000
	before := writeTempGob(t, people("before", n)...)
	input := encodeStream(t, people("after", n)...).Bytes()

	tests := []struct {
		name       string
		err        error
		wantExit   int
		wantStderr string
	}{
		{name: "broken pipe", err: syscall.EPIPE, wantExit: exitDiffers},
		{name: "disk full", err: errors.New("disk full"), wantExit: exitDiffTrouble, wantStderr: "disk full"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stdout := &errorWriter{limit: 100 << 10, err: tt.err}
			var stderr bytes.Buffer
			code := run([]string{"-diff", before}, bytes.NewReader(input), stdout, &stderr)
			assert.Equal(t, tt.wantExit, code, "stderr: %s", stderr.String())
			if tt.wantStderr == "" {
				assert.Empty(t, stderr.String())
			} else {
				assert.Contains(t, stderr.String(), tt.wantStderr)
			}
		})
	}
}
