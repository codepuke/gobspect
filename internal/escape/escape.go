// Package escape neutralizes text that comes from an untrusted gob stream
// before a renderer writes it to a terminal or a file.
//
// Type names, field names, map key and element type labels and opaque
// decoded strings all come straight off the wire, so a crafted stream can
// embed ESC sequences that repaint a terminal, or newlines that forge whole
// lines of output. Renderers pass every such string through this package at
// render time; the Value AST and the Schema data keep the raw text.
package escape

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// Name returns s unchanged when it is valid UTF-8, every rune in it is
// printable (per [strconv.IsPrint]) and it does not begin with a double
// quote. Otherwise it returns s quoted with [strconv.Quote], so control
// characters, newlines, invisible formatting runes and invalid bytes appear
// as Go escapes such as \x1b, \n and ‮.
//
// Printable names stay bare, which keeps ordinary output unchanged. Name is
// injective: a bare name never begins with a quote and a quoted one always
// does, so the printable text `"\x1b"` is quoted rather than printed bare
// as the quoted form of ESC is.
func Name(s string) string {
	if printable(s) && !strings.HasPrefix(s, `"`) {
		return s
	}
	return strconv.Quote(s)
}

// printable reports whether s is valid UTF-8 made only of printable runes.
func printable(s string) bool {
	for i := 0; i < len(s); {
		b := s[i]
		if b < utf8.RuneSelf {
			if b < 0x20 || b == 0x7f {
				return false
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 || !strconv.IsPrint(r) {
			return false
		}
		i += size
	}
	return true
}

// Cell escapes s for an unquoted table cell. Tab, newline and carriage
// return pass through untouched, because the CSV and TSV writers each have
// their own rule for them. Every other C0 control character, DEL, every C1
// control character and every byte of invalid UTF-8 is written as a Go-style
// escape (\x1b, \x7f, \u009b, \xff), so the cell can never carry a terminal
// escape sequence. A literal backslash is not escaped, so the transformation
// is not reversible; cells with control characters in them are rare, and
// unreadable either way.
func Cell(s string) string {
	i := 0
	for i < len(s) {
		r, size := rune(s[i]), 1
		if r >= utf8.RuneSelf {
			r, size = utf8.DecodeRuneInString(s[i:])
		}
		if cellUnsafe(r, size) {
			break
		}
		i += size
	}
	if i == len(s) {
		return s
	}

	var b strings.Builder
	b.Grow(len(s) + 8)
	b.WriteString(s[:i])
	for i < len(s) {
		r, size := rune(s[i]), 1
		if r >= utf8.RuneSelf {
			r, size = utf8.DecodeRuneInString(s[i:])
		}
		switch {
		case r == utf8.RuneError && size == 1:
			writeHexByte(&b, s[i])
		case cellUnsafe(r, size) && r < utf8.RuneSelf:
			writeHexByte(&b, byte(r))
		case cellUnsafe(r, size):
			b.WriteString(`\u`)
			b.WriteString(strconv.FormatInt(int64(r)|0x10000, 16)[1:])
		default:
			b.WriteString(s[i : i+size])
		}
		i += size
	}
	return b.String()
}

// cellUnsafe reports whether the rune r, decoded from size bytes, must be
// escaped in a table cell.
func cellUnsafe(r rune, size int) bool {
	switch {
	case r == utf8.RuneError && size == 1:
		return true // an invalid byte; 0x9b alone is CSI on 8-bit terminals
	case r == '\t' || r == '\n' || r == '\r':
		return false
	case r < 0x20 || r == 0x7f:
		return true
	case r >= 0x80 && r <= 0x9f:
		return true // C1 controls
	}
	return false
}

// writeHexByte writes c as a \xNN escape.
func writeHexByte(b *strings.Builder, c byte) {
	const digits = "0123456789abcdef"
	b.WriteString(`\x`)
	b.WriteByte(digits[c>>4])
	b.WriteByte(digits[c&0xf])
}
