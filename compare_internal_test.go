package gobspect

import (
	"testing"
	"unicode"
	"unicode/utf8"
)

// withoutIfaceTypeName served the Format-text comparison of composites,
// which Comparer no longer does. format.go belongs to another change in
// flight; delete the option and formatConfig.hideIfaceTypeName there, then
// this reference.
var _ = withoutIfaceTypeName

// TestFoldRuneRepresentsOrbits checks foldRune over every code point: it
// maps each character to a member of its simple case-folding orbit, the
// same member for the whole orbit, so folded comparison is exactly
// strings.EqualFold; and foldedAt's ASCII shortcut agrees with it.
func TestFoldRuneRepresentsOrbits(t *testing.T) {
	t.Parallel()
	for r := rune(0); r <= unicode.MaxRune; r++ {
		rep := foldRune(r)
		inOrbit := rep == r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			if f == rep {
				inOrbit = true
			}
			if got := foldRune(f); got != rep {
				t.Fatalf("foldRune(%U) = %U, but foldRune(%U) = %U in the same orbit", r, rep, f, got)
			}
		}
		if !inOrbit {
			t.Fatalf("foldRune(%U) = %U, outside its orbit", r, rep)
		}
		if r < utf8.RuneSelf {
			if got, _ := foldedAt(string(r), 0); got != rep {
				t.Fatalf("foldedAt(%q) = %U, want %U", r, got, rep)
			}
		}
	}
}
