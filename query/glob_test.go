package query

import (
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/codepuke/gobspect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGlobInvalidUTF8 checks that matching is byte-exact: an invalid UTF-8
// byte matches only the same byte, never U+FFFD, whether the pattern is a
// plain literal, a literal spelled with escapes, or a wildcard pattern.
// The sweep found the escaped-literal fast path compared "\*\xff" as
// "*\uFFFD", so it disagreed with "*\xff".
func TestGlobInvalidUTF8(t *testing.T) {
	t.Parallel()
	const fffd = "\uFFFD"
	tests := []struct {
		name    string
		pattern string
		subject string
		want    bool
	}{
		{"plain literal, same byte", "\xff", "\xff", true},
		{"plain literal, U+FFFD", "\xff", fffd, false},
		{"plain literal U+FFFD, invalid byte", fffd, "\xff", false},
		{"plain literal U+FFFD, itself", fffd, fffd, true},
		{"escaped literal, same bytes", `\*` + "\xff", "*\xff", true},
		{"escaped literal, U+FFFD", `\*` + "\xff", "*" + fffd, false},
		{"escaped invalid byte", `\` + "\xff", "\xff", true},
		{"escaped invalid byte, U+FFFD", `\` + "\xff", fffd, false},
		{"star then invalid byte", "*\xff", "a\xff", true},
		{"star then invalid byte, U+FFFD", "*\xff", "a" + fffd, false},
		{"star then invalid byte, other byte", "*\xff", "a\xfe", false},
		{"star around U+FFFD, invalid byte", "*" + fffd + "*", "x\xffx", false},
		{"question mark, one invalid byte", "?", "\xff", true},
		{"question mark, two invalid bytes", "?", "\xff\xfe", false},
		{"two question marks, two invalid bytes", "??", "\xff\xfe", true},
		{"truncated sequence is one byte per character", "?\xbf", "\xef\xbf", true},
		{"negated class, invalid byte", "[^a]", "\xff", true},
		{"class of an invalid byte", "[\xff]", "\xff", true},
		{"class of an invalid byte, U+FFFD", "[\xff]", fffd, false},
		{"class range of invalid bytes", "[\xfe-\xff]", "\xfe", true},
		{"class range of invalid bytes, U+FFFD", "[\xfe-\xff]", fffd, false},
		{"class of U+FFFD, invalid byte", "[" + fffd + "]", "\xff", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g, err := compileGlob(tc.pattern)
			require.NoError(t, err)
			assert.Equal(t, tc.want, g.match(tc.subject), "match")
			assert.Equal(t, tc.want, (glob{toks: g.toks}).match(tc.subject), "general matcher")
		})
	}

	t.Run("through a filter", func(t *testing.T) {
		t.Parallel()
		rec := func(s string) gobspect.Value {
			return gobspect.StructValue{Fields: []gobspect.Field{{Name: "F", Value: gobspect.StringValue{V: s}}}}
		}
		root := gobspect.SliceValue{Elems: []gobspect.Value{rec("*\xff"), rec("*" + fffd)}}
		for _, expr := range []string{`[F=\*` + "\xff]", "[F=*\xff]", `[F="\*` + "\xff\"]"} {
			assert.Equal(t, []gobspect.Value{root.Elems[0]}, All(root, expr), "%q", expr)
		}
	})
}

// TestGlobLiteralFastPath is a property test: for every pattern that
// compiles to a literal, the literal fast path and the general matcher
// agree on every subject. Patterns and subjects mix ASCII, escapes,
// multibyte runes, U+FFFD, and invalid and truncated UTF-8.
func TestGlobLiteralFastPath(t *testing.T) {
	t.Parallel()
	pieces := []string{"a", "b", `\*`, `\?`, `\[`, `\\`, `\a`, "é", "\uFFFD", "\xff", "\xfe", "\xc3", "\xef\xbf", `\` + "\xff", `\é`}
	subjectPieces := []string{"a", "b", "*", "?", "[", `\`, "é", "\uFFFD", "\xff", "\xfe", "\xc3", "\xef\xbf", "\xbd"}
	rng := rand.New(rand.NewPCG(1, 2))
	build := func(from []string) string {
		var b strings.Builder
		for range rng.IntN(5) {
			b.WriteString(from[rng.IntN(len(from))])
		}
		return b.String()
	}

	literals := 0
	for range 5000 {
		pattern := build(pieces)
		g, err := compileGlob(pattern)
		require.NoError(t, err, "%q", pattern)
		require.True(t, g.isLit, "%q compiles to a literal", pattern)
		literals++
		general := glob{toks: g.toks}

		subjects := []string{g.lit, g.lit + "a", g.lit[:max(len(g.lit)-1, 0)]}
		for range 8 {
			subjects = append(subjects, build(subjectPieces))
		}
		for _, s := range subjects {
			if fast, slow := g.match(s), general.match(s); fast != slow {
				t.Fatalf("pattern %q, subject %q: fast path %v, general matcher %v", pattern, s, fast, slow)
			}
		}
		assert.True(t, general.match(g.lit), "pattern %q matches its own literal %q", pattern, g.lit)
	}
	assert.Equal(t, 5000, literals)
}
