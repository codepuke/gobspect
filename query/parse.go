package query

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Parse compiles a dot-separated path expression into a [Path].
// Returns a [*ParseError] if the expression is syntactically invalid.
//
// An empty expression is valid and produces an identity path.
func Parse(expr string) (Path, error) {
	if expr == "" {
		return Path{}, nil
	}
	p := parser{lex: lexer{src: expr}}
	segs, err := p.parsePath()
	if err != nil {
		err.Expr = expr
		return Path{}, err
	}
	return Path{segs: segs}, nil
}

// SplitPaths splits a comma-separated list of path expressions, such as
// the keys of gq's -sort flag, at the commas outside filters: the commas a
// path would read as projection separators. The lexer and the filter
// grammar of [Parse] decide what a filter spans, so a comma inside one,
// in a quoted pattern or not, stays in its piece: "Tags[Name=a,b],Score"
// and `[Note="x,y"],Score` are two pieces each, and so is `[A=x"y],B`,
// whose quote is plain pattern text.
//
// The pieces are returned as written, whitespace included, and are not
// validated: parse each with [Parse]. A filter that does not parse ends
// the splitting, so the rest of expr is one piece and parsing it reports
// the problem. Since a list item cannot be a projection, a map key that
// contains a comma cannot be named in a list.
func SplitPaths(expr string) []string {
	p := parser{lex: lexer{src: expr}}
	var parts []string
	start := 0
	for {
		switch t := p.lex.peek(); t.kind {
		case tokEOF:
			return append(parts, expr[start:])
		case tokLBrack:
			if _, err := p.parseAtom(); err != nil {
				return append(parts, expr[start:])
			}
		case tokComma:
			p.lex.next()
			parts = append(parts, expr[start:t.pos])
			start = t.pos + len(t.text)
		default:
			p.lex.next()
		}
	}
}

// — lexer ———————————————————————————————————————————————————————————————————

type tokKind uint8

const (
	tokEOF     tokKind = iota
	tokWord            // a run of name characters: a field, key, index or column path
	tokDot             // .
	tokDescend         // ..
	tokLBrack          // [
	tokRBrack          // ]
	tokPipe            // |
	tokStar            // *
	tokComma           // ,
	tokOp              // ! !! = != ~ !~ == < <= > >=
	tokQuote           // a '"' outside a filter, where quoted text is not allowed
	tokSpace           // a run of whitespace
)

// token is one lexeme with its byte offset in the expression.
type token struct {
	kind tokKind
	text string
	pos  int
}

// describe renders a token for an error message.
func (t token) describe() string {
	switch t.kind {
	case tokEOF:
		return "end of expression"
	case tokSpace:
		return "whitespace"
	case tokWord:
		return fmt.Sprintf("%q", t.text)
	}
	return "'" + t.text + "'"
}

// lexer splits a path expression into tokens. Filter patterns are not
// tokens: their text runs to the next ']' (or is a quoted string) whatever
// characters it holds, so the parser reads them with pattern.
type lexer struct {
	src string
	pos int
	tok token // the current token, valid after the first peek
	ok  bool  // tok is valid
}

// isNameRune reports whether r may appear in a bare name. Everything is
// allowed except whitespace and the characters with a meaning in the syntax.
func isNameRune(r rune) bool {
	return !unicode.IsSpace(r) && !strings.ContainsRune(`.[]|*,"!=~<>`, r)
}

// peek returns the next token without consuming it.
func (l *lexer) peek() token {
	if !l.ok {
		l.tok = l.scan()
		l.ok = true
	}
	return l.tok
}

// next consumes and returns the next token.
func (l *lexer) next() token {
	t := l.peek()
	l.ok = false
	l.pos = t.pos + len(t.text)
	return t
}

func (l *lexer) scan() token {
	start := l.pos
	if start >= len(l.src) {
		return token{kind: tokEOF, pos: start}
	}
	tok := func(kind tokKind, n int) token {
		return token{kind: kind, text: l.src[start : start+n], pos: start}
	}
	rest := l.src[start:]
	switch rest[0] {
	case '.':
		if strings.HasPrefix(rest, "..") {
			return tok(tokDescend, 2)
		}
		return tok(tokDot, 1)
	case '[':
		return tok(tokLBrack, 1)
	case ']':
		return tok(tokRBrack, 1)
	case '|':
		return tok(tokPipe, 1)
	case '*':
		return tok(tokStar, 1)
	case ',':
		return tok(tokComma, 1)
	case '"':
		return tok(tokQuote, 1)
	case '!', '=', '~', '<', '>':
		for _, op := range []string{"!!", "!=", "!~", "==", "<=", ">=", "!", "=", "~", "<", ">"} {
			if strings.HasPrefix(rest, op) {
				return tok(tokOp, len(op))
			}
		}
	}
	n := 0
	for n < len(rest) {
		r, w := utf8.DecodeRuneInString(rest[n:])
		if !unicode.IsSpace(r) {
			break
		}
		n += w
	}
	if n > 0 {
		return tok(tokSpace, n)
	}
	for n < len(rest) {
		r, w := utf8.DecodeRuneInString(rest[n:])
		if !isNameRune(r) {
			break
		}
		n += w
	}
	return tok(tokWord, n)
}

// pattern reads a filter pattern starting at the current position (just
// after the operator): either a quoted string, which may hold any character,
// or the raw text up to the next ']'. It returns the decoded pattern and its
// offset. The closing ']' is left for the caller.
func (l *lexer) pattern(open int) (string, int, *ParseError) {
	l.ok = false
	start := l.pos
	rest := l.src[start:]
	if strings.HasPrefix(rest, `"`) {
		s, n, ok := unquote(rest)
		if !ok {
			return "", 0, parseErr(start, "unclosed quoted pattern")
		}
		l.pos += n
		if l.pos >= len(l.src) || l.src[l.pos] != ']' {
			return "", 0, parseErr(l.pos, "expected ']' after quoted pattern")
		}
		return s, start, nil
	}
	end := strings.IndexByte(rest, ']')
	if end < 0 {
		return "", 0, parseErr(open, "unclosed '['")
	}
	l.pos += end
	return rest[:end], start, nil
}

// unquote decodes the quoted string at the start of s (s[0] == '"'). It
// returns the decoded text and the number of bytes consumed, including both
// quotes. \" \\ \n \t \r are escapes; any other backslash is kept as is, so
// it reaches the glob compiler (where "\*" means a literal star).
func unquote(s string) (string, int, bool) {
	var b strings.Builder
	for i := 1; i < len(s); i++ {
		switch c := s[i]; c {
		case '"':
			return b.String(), i + 1, true
		case '\\':
			if i+1 >= len(s) {
				return "", 0, false
			}
			i++
			switch s[i] {
			case '"':
				b.WriteByte('"')
			case '\\':
				b.WriteByte('\\')
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			default:
				b.WriteByte('\\')
				b.WriteByte(s[i])
			}
		default:
			b.WriteByte(c)
		}
	}
	return "", 0, false
}

// — parser ——————————————————————————————————————————————————————————————————
//
// Grammar (whitespace is allowed only around projection commas):
//
//	path       = first { rest }
//	first      = step | filters | descent
//	rest       = "." step | filters | descent
//	step       = "*" [ filters ] | WORD | projection
//	projection = column "," column { "," column }
//	column     = WORD                     ; '/' separates a nested path
//	descent    = ".." ( WORD | filters )
//	filters    = group { group }          ; adjacent groups AND together
//	group      = atom { "|" atom }        ; '|' binds tighter than adjacency
//	atom       = "[" WORD op pattern "]" | "[" WORD ( "!" | "!!" ) "]"
//	pattern    = QUOTED | text up to "]"

type parser struct {
	lex lexer
}

func (p *parser) parsePath() ([]segment, *ParseError) {
	var segs []segment
	for {
		t := p.lex.peek()
		first := len(segs) == 0
		var (
			seg segment
			err *ParseError
		)
		switch {
		case t.kind == tokEOF:
			return segs, nil
		case t.kind == tokDescend:
			seg, err = p.parseDescent()
		case t.kind == tokLBrack:
			var pred predicate
			pred, err = p.parseFilters()
			seg = filterSeg{pred: pred}
		case t.kind == tokDot && first:
			return nil, parseErr(t.pos, "path may not start with '.'")
		case t.kind == tokDot:
			p.lex.next()
			switch n := p.lex.peek(); n.kind {
			case tokEOF:
				return nil, parseErr(t.pos, "trailing '.'")
			case tokLBrack:
				return nil, parseErr(n.pos, "a filter attaches directly to the segment before it; remove the '.' before '['")
			}
			seg, err = p.parseStep()
		case first:
			seg, err = p.parseStep()
		case t.kind == tokWord || t.kind == tokStar:
			return nil, parseErr(t.pos, "expected '.' between segments")
		default:
			return nil, p.unexpected(t)
		}
		if err != nil {
			return nil, err
		}
		segs = append(segs, seg)
	}
}

// unexpected reports a token that cannot appear where it was found.
func (p *parser) unexpected(t token) *ParseError {
	switch t.kind {
	case tokPipe:
		return parseErr(t.pos, "unexpected '|' (OR is only allowed between filters)")
	case tokQuote:
		return parseErr(t.pos, "unexpected '\"' (quoted text is only allowed as a filter pattern)")
	case tokRBrack:
		return parseErr(t.pos, "unexpected ']' (no filter is open)")
	case tokComma:
		return parseErr(t.pos, "unexpected ',' (a projection lists field names, e.g. 'SKU,Price')")
	}
	return parseErrf(t.pos, "unexpected %s", t.describe())
}

// parseStep parses a wildcard, a field or index, or a projection.
func (p *parser) parseStep() (segment, *ParseError) {
	t := p.lex.peek()
	switch t.kind {
	case tokStar:
		p.lex.next()
		if p.lex.peek().kind != tokLBrack {
			return wildcardSeg{}, nil
		}
		pred, err := p.parseFilters()
		if err != nil {
			return nil, err
		}
		return wildcardSeg{pred: pred}, nil
	case tokWord, tokComma:
		if p.projectionAhead() {
			return p.parseProjection()
		}
		if t.kind == tokComma {
			return nil, parseErr(t.pos, "empty projection column")
		}
		p.lex.next()
		return wordSegment(t.text), nil
	case tokEOF:
		return nil, parseErr(t.pos, "empty segment")
	}
	return nil, p.unexpected(t)
}

// wordSegment classifies a bare word: an integer is an index (which also
// matches a string map key spelled the same way), anything else a field name.
// An integer too large for int can index nothing, so it is just a key.
func wordSegment(word string) segment {
	if word[0] != '+' && isIntegerSyntax(word) {
		if n, err := strconv.Atoi(word); err == nil {
			return indexSeg{index: n, raw: word}
		}
	}
	return fieldSeg{name: word}
}

// projectionAhead reports whether the step at the current position is a
// projection: a word or comma followed, after optional whitespace, by a comma.
func (p *parser) projectionAhead() bool {
	rest := p.lex.src[p.lex.pos:]
	i := 0
	for i < len(rest) {
		r, w := utf8.DecodeRuneInString(rest[i:])
		if !isNameRune(r) {
			break
		}
		i += w
	}
	rest = strings.TrimLeftFunc(rest[i:], unicode.IsSpace)
	return strings.HasPrefix(rest, ",")
}

// parseProjection parses "A,B/C,..." into a projection segment. Whitespace
// around the commas is ignored.
func (p *parser) parseProjection() (segment, *ParseError) {
	var cols []projCol
	seen := make(map[string]string) // column name -> the column path that took it
	for {
		p.skipSpace()
		t := p.lex.peek()
		if t.kind != tokWord {
			if t.kind == tokComma || t.kind == tokEOF || t.kind == tokDot || t.kind == tokLBrack {
				return nil, parseErr(t.pos, "empty projection column")
			}
			return nil, parseErrf(t.pos, "invalid projection column: unexpected %s", t.describe())
		}
		p.lex.next()
		path := strings.Split(t.text, "/")
		if slices.Contains(path, "") {
			return nil, parseErrf(t.pos, "invalid projection column %q: empty '/' component", t.text)
		}
		col := projCol{path: path}
		if prev, dup := seen[col.name()]; dup {
			return nil, parseErrf(t.pos, "duplicate projection column %q: %q and %q both end in it", col.name(), prev, t.text)
		}
		seen[col.name()] = t.text
		cols = append(cols, col)

		p.skipSpace()
		if p.lex.peek().kind != tokComma {
			return projectSeg{cols: cols}, nil
		}
		p.lex.next()
	}
}

func (p *parser) skipSpace() {
	if p.lex.peek().kind == tokSpace {
		p.lex.next()
	}
}

// parseDescent parses "..Name" or "..[filters]".
func (p *parser) parseDescent() (segment, *ParseError) {
	dots := p.lex.next()
	t := p.lex.peek()
	switch t.kind {
	case tokLBrack:
		pred, err := p.parseFilters()
		if err != nil {
			return nil, err
		}
		return descentSeg{pred: pred}, nil
	case tokStar:
		return nil, parseErr(t.pos, "recursive descent followed by '*' is reserved")
	case tokEOF, tokDot, tokDescend:
		return nil, parseErr(t.pos, "trailing '..': expected a field name or a filter after it")
	case tokWord:
		p.lex.next()
		if p.projectionAheadAfterWord() {
			return nil, parseErrf(dots.pos, "a projection cannot follow '..' directly; select the records first, e.g. '..[%s!].%s,...'", t.text, t.text)
		}
		return descentSeg{name: t.text}, nil
	}
	return nil, parseErrf(t.pos, "expected a field name or a filter after '..', found %s", t.describe())
}

// projectionAheadAfterWord reports whether a comma follows the word just
// consumed (allowing whitespace before it).
func (p *parser) projectionAheadAfterWord() bool {
	rest := strings.TrimLeftFunc(p.lex.src[p.lex.pos:], unicode.IsSpace)
	return strings.HasPrefix(rest, ",")
}

// parseFilters parses one or more adjacent bracket groups into a predicate.
func (p *parser) parseFilters() (predicate, *ParseError) {
	var and andPred
	for p.lex.peek().kind == tokLBrack {
		atom, err := p.parseAtom()
		if err != nil {
			return nil, err
		}
		alts := orPred{atom}
		for p.lex.peek().kind == tokPipe {
			pipe := p.lex.next()
			if p.lex.peek().kind != tokLBrack {
				return nil, parseErr(pipe.pos, "'|' must be followed by a filter '[...]'")
			}
			atom, err := p.parseAtom()
			if err != nil {
				return nil, err
			}
			alts = append(alts, atom)
		}
		if len(alts) == 1 {
			and = append(and, atom)
		} else {
			and = append(and, alts)
		}
	}
	if len(and) == 1 {
		return and[0], nil
	}
	return and, nil
}

// parseAtom parses one bracketed filter.
func (p *parser) parseAtom() (predicate, *ParseError) {
	open := p.lex.next() // '['
	t := p.lex.peek()
	var field string
	switch t.kind {
	case tokWord:
		field = t.text
		p.lex.next()
	case tokRBrack:
		return nil, parseErr(open.pos, "empty filter '[]'")
	case tokEOF:
		return nil, parseErr(open.pos, "unclosed '['")
	case tokOp:
		return nil, parseErr(t.pos, "filter field name is empty")
	default:
		return nil, parseErrf(t.pos, "invalid filter field name: unexpected %s", t.describe())
	}

	opTok := p.lex.peek()
	switch opTok.kind {
	case tokOp:
	case tokRBrack:
		return nil, parseErrf(opTok.pos, "filter [%s] has no operator: expected '!' suffix or '=' separator (e.g. [%s!] or [%s=value])", field, field, field)
	case tokEOF:
		return nil, parseErr(open.pos, "unclosed '['")
	default:
		return nil, parseErrf(opTok.pos, "invalid filter field name %q: unexpected %s", field, opTok.describe())
	}
	p.lex.next()

	if opTok.text == "!" || opTok.text == "!!" {
		if c := p.lex.peek(); c.kind != tokRBrack {
			if c.kind == tokEOF {
				return nil, parseErr(open.pos, "unclosed '['")
			}
			return nil, parseErrf(c.pos, "expected ']' after [%s%s, found %s", field, opTok.text, c.describe())
		}
		p.lex.next()
		return existsPred{field: field, negate: opTok.text == "!!"}, nil
	}

	pattern, patPos, err := p.lex.pattern(open.pos)
	if err != nil {
		return nil, err
	}
	p.lex.next() // ']'

	switch opTok.text {
	case "=", "!=", "~", "!~":
		g, gerr := compileGlob(pattern)
		if gerr != nil {
			return nil, parseErrf(patPos, "invalid glob pattern %q: %v", pattern, gerr)
		}
		if opTok.text == "=" || opTok.text == "!=" {
			return globPred{field: field, g: g, negate: opTok.text == "!="}, nil
		}
		return containsPred{field: field, g: g, negate: opTok.text == "!~"}, nil
	}
	op := map[string]cmpOp{"==": cmpEq, "<": cmpLT, ">": cmpGT, "<=": cmpLTE, ">=": cmpGTE}[opTok.text]
	lit, lerr := parseNumLit(pattern, op)
	if lerr != nil {
		return nil, parseErr(patPos, lerr.Error())
	}
	return cmpPred{field: field, op: op, lit: lit}, nil
}
