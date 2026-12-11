package escape

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestName(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", ""},
		{"plain identifier", "Point", "Point"},
		{"qualified with generics", "main.Pair[int,string]", "main.Pair[int,string]"},
		{"anonymous struct literal", "struct { X int }", "struct { X int }"},
		{"printable unicode", "Größe", "Größe"},
		{"backslash and quote stay bare", `a\b"c`, `a\b"c`},
		{"escape sequence", "T\x1b[2J", `"T\x1b[2J"`},
		{"newline", "A\nB", `"A\nB"`},
		{"bell in OSC", "\x1b]0;pwn\x07", `"\x1b]0;pwn\a"`},
		{"DEL", "a\x7f", `"a\x7f"`},
		{"C1 CSI", "a\u009bb", `"a\u009bb"`},
		{"bidi override", "abc\u202edef", `"abc\u202edef"`},
		{"invalid UTF-8", "a\xffb", `"a\xffb"`},
		{"quote inside escaped name", "\"\n", `"\"\n"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, Name(tt.in))
		})
	}
}

func TestCell(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", ""},
		{"plain", "hello, world", "hello, world"},
		{"tab newline CR pass through", "a\tb\nc\rd", "a\tb\nc\rd"},
		{"quotes and backslash pass through", `say "hi" C:\x`, `say "hi" C:\x`},
		{"unicode passes through", "Größe ✓", "Größe ✓"},
		{"escape sequence", "\x1b[2Jx", `\x1b[2Jx`},
		{"OSC with BEL", "\x1b]0;pwn\x07", `\x1b]0;pwn\x07`},
		{"NUL", "a\x00b", `a\x00b`},
		{"DEL", "a\x7f", `a\x7f`},
		{"C1 CSI rune", "a\u009b2J", `a\u009b2J`},
		{"invalid byte", "a\x9b2J", `a\x9b2J`},
		{"mixed", "ok\x1b\tok\xff", `ok\x1b` + "\tok" + `\xff`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, Cell(tt.in))
		})
	}
}

// TestCell_NoControlBytesSurvive checks every single-byte input: after
// escaping, the only control bytes left are tab, newline and CR, and no byte
// of invalid UTF-8 (every lone byte >= 0x80) survives.
func TestCell_NoControlBytesSurvive(t *testing.T) {
	t.Parallel()
	for c := range 256 {
		out := Cell("x" + string([]byte{byte(c)}) + "y")
		for i := range len(out) {
			b := out[i]
			if b == '\t' || b == '\n' || b == '\r' {
				continue
			}
			assert.False(t, b < 0x20 || b >= 0x7f, "byte %#x survived as %q", c, out)
		}
	}
}
