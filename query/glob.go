package query

import (
	"errors"
	"slices"
	"unicode/utf8"
)

// glob is a filter pattern compiled at parse time.
//
// The syntax is deliberately small:
//
//   - "*" matches any run of characters, including none and including "/".
//   - "?" matches exactly one character (one rune).
//   - "[abc]", "[a-z]" and "[^a-z]" match one character from (or, with "^",
//     not from) a character class. Inside a class, "\" escapes the next rune, and
//     a literal "-" or "]" must be escaped.
//   - "\x" matches the rune x literally, so "\*" matches a star.
//   - Every other rune matches itself.
//
// Matching is byte-exact. A character is a valid UTF-8 rune or a single
// byte of invalid UTF-8, in the pattern and in the string alike, and an
// invalid byte matches only the same byte: never U+FFFD, which is a valid
// rune of its own, and never a different invalid byte. A literal pattern
// therefore matches exactly the strings with its bytes, and "?" matches one
// invalid byte.
//
// Unlike path.Match, "*" and "?" are not stopped by "/", because the strings
// being matched are field values, not file paths. A malformed pattern (an
// unclosed class, an empty class, a reversed range or a trailing "\") is
// rejected by compileGlob, so it is a parse error rather than a pattern that
// silently never matches.
type glob struct {
	src  string    // the pattern as written (after quoted-string unescaping)
	lit  string    // the literal to compare against when isLit
	toks []globTok // compiled tokens; match uses them when !isLit

	isLit bool // the pattern has no metacharacters: plain string equality
}

// invalidByte is the character value of the first invalid UTF-8 byte; byte
// b is invalidByte+b. Every such value is above utf8.MaxRune, so an invalid
// byte equals only itself, and in a class range it sorts after every rune.
const invalidByte = utf8.MaxRune + 1

// decodeChar decodes the character at the start of s, which must not be
// empty: a valid rune, or a single invalid byte as invalidByte+b.
func decodeChar(s string) (rune, int) {
	r, w := utf8.DecodeRuneInString(s)
	if r == utf8.RuneError && w == 1 {
		return invalidByte + rune(s[0]), 1
	}
	return r, w
}

// appendChar appends the bytes of the character c, as decodeChar returns it.
func appendChar(b []byte, c rune) []byte {
	if c >= invalidByte {
		return append(b, byte(c-invalidByte))
	}
	return utf8.AppendRune(b, c)
}

type globTokKind uint8

const (
	globLit   globTokKind = iota // one literal rune
	globAny                      // ?
	globClass                    // [...]
	globStar                     // *
)

type globTok struct {
	kind   globTokKind
	r      rune        // globLit: a character, as decodeChar returns it
	negate bool        // globClass: [^...]
	ranges []runeRange // globClass
}

type runeRange struct{ lo, hi rune }

// compileGlob compiles pattern, returning an error describing the problem if
// it is malformed.
func compileGlob(pattern string) (glob, error) {
	g := glob{src: pattern}
	var toks []globTok
	for i := 0; i < len(pattern); {
		r, w := decodeChar(pattern[i:])
		switch r {
		case '*':
			i += w
			// Adjacent stars are equivalent to one.
			if len(toks) == 0 || toks[len(toks)-1].kind != globStar {
				toks = append(toks, globTok{kind: globStar})
			}
		case '?':
			i += w
			toks = append(toks, globTok{kind: globAny})
		case '[':
			tok, n, err := compileClass(pattern[i:])
			if err != nil {
				return glob{}, err
			}
			toks = append(toks, tok)
			i += n
		case '\\':
			if i+w >= len(pattern) {
				return glob{}, errors.New(`trailing "\" escapes nothing`)
			}
			lit, lw := decodeChar(pattern[i+w:])
			toks = append(toks, globTok{kind: globLit, r: lit})
			i += w + lw
		default:
			toks = append(toks, globTok{kind: globLit, r: r})
			i += w
		}
	}

	g.toks = toks
	// A pattern of literals only, escaped or not, is plain string equality.
	// Its literal is the bytes the tokens match, so it matches exactly
	// what the tokens would.
	if !slices.ContainsFunc(toks, func(t globTok) bool { return t.kind != globLit }) {
		b := make([]byte, 0, len(pattern))
		for _, t := range toks {
			b = appendChar(b, t.r)
		}
		g.lit, g.isLit = string(b), true
	}
	return g, nil
}

// compileClass compiles the character class at the start of s (s[0] == '[')
// and returns it with the number of bytes consumed.
func compileClass(s string) (globTok, int, error) {
	tok := globTok{kind: globClass}
	i := 1
	if i < len(s) && s[i] == '^' {
		tok.negate = true
		i++
	}
	for {
		if i >= len(s) {
			return globTok{}, 0, errors.New(`unclosed "[" character class`)
		}
		if s[i] == ']' {
			if len(tok.ranges) == 0 {
				return globTok{}, 0, errors.New("empty character class")
			}
			return tok, i + 1, nil
		}
		lo, n, err := classRune(s[i:])
		if err != nil {
			return globTok{}, 0, err
		}
		i += n
		hi := lo
		if i < len(s) && s[i] == '-' {
			i++
			hi, n, err = classRune(s[i:])
			if err != nil {
				return globTok{}, 0, err
			}
			i += n
			if hi < lo {
				return globTok{}, 0, errors.New("character range is out of order")
			}
		}
		tok.ranges = append(tok.ranges, runeRange{lo, hi})
	}
}

// classRune reads one possibly escaped rune inside a character class.
func classRune(s string) (rune, int, error) {
	if s == "" {
		return 0, 0, errors.New(`unclosed "[" character class`)
	}
	switch s[0] {
	case '-', ']':
		return 0, 0, errors.New(`"-" and "]" must be escaped inside a character class`)
	case '\\':
		if len(s) < 2 {
			return 0, 0, errors.New(`unclosed "[" character class`)
		}
		r, w := decodeChar(s[1:])
		return r, 1 + w, nil
	}
	r, w := decodeChar(s)
	return r, w, nil
}

// match reports whether s matches the whole pattern.
func (g glob) match(s string) bool {
	if g.isLit {
		return s == g.lit
	}
	// Classic wildcard matching: every non-star token consumes exactly one
	// character, so remembering only the most recent star is enough to backtrack
	// correctly, and the worst case is O(len(s) * len(toks)).
	ti, si := 0, 0
	starTi, starSi := -1, 0
	for {
		if ti < len(g.toks) && g.toks[ti].kind == globStar {
			starTi, starSi = ti, si
			ti++
			continue
		}
		if ti < len(g.toks) && si < len(s) {
			r, w := decodeChar(s[si:])
			if g.toks[ti].matchRune(r) {
				ti++
				si += w
				continue
			}
		} else if ti == len(g.toks) && si == len(s) {
			return true
		}
		// Mismatch, or one side ran out: let the last star absorb one more
		// character and retry from just after it.
		if starTi < 0 || starSi >= len(s) {
			return false
		}
		_, w := decodeChar(s[starSi:])
		starSi += w
		ti, si = starTi+1, starSi
	}
}

func (t globTok) matchRune(r rune) bool {
	switch t.kind {
	case globLit:
		return r == t.r
	case globAny:
		return true
	case globClass:
		in := false
		for _, rg := range t.ranges {
			if rg.lo <= r && r <= rg.hi {
				in = true
				break
			}
		}
		return in != t.negate
	}
	return false
}
