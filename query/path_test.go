package query

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// — expected-AST helpers ——————————————————————————————————————————————————————

func field(name string) segment { return fieldSeg{name: name} }
func idx(i int) segment         { return indexSeg{index: i, raw: strconv.Itoa(i)} }
func wildcard() segment         { return wildcardSeg{} }

// descent builds a named descent, or with "" a wildcard descent whose
// predicate build attaches from the filters that follow it.
func descent(name string) segment { return descentSeg{name: name} }

func projection(cols ...string) segment {
	s := projectSeg{}
	for _, c := range cols {
		s.cols = append(s.cols, projCol{path: strings.Split(c, "/")})
	}
	return s
}

func mustGlob(p string) glob {
	g, err := compileGlob(p)
	if err != nil {
		panic(err)
	}
	return g
}

func mustLit(src string, op cmpOp) numLit {
	l, err := parseNumLit(src, op)
	if err != nil {
		panic(err)
	}
	return l
}

func existFilter(f string) predicate       { return existsPred{field: f} }
func notExistFilter(f string) predicate    { return existsPred{field: f, negate: true} }
func globFilter(f, p string) predicate     { return globPred{field: f, g: mustGlob(p)} }
func negGlobFilter(f, p string) predicate  { return globPred{field: f, g: mustGlob(p), negate: true} }
func containsFilter(f, p string) predicate { return containsPred{field: f, g: mustGlob(p)} }
func negContainsFilter(f, p string) predicate {
	return containsPred{field: f, g: mustGlob(p), negate: true}
}
func cmpFilter(f string, op cmpOp, lit string) predicate {
	return cmpPred{field: f, op: op, lit: mustLit(lit, op)}
}
func orFilter(alts ...predicate) predicate { return orPred(alts) }

// build assembles an expected segment list the way the parser groups it: a
// run of adjacent predicates ANDs together, and attaches to a preceding bare
// '*' or '..' when there is one, or becomes a filterSeg otherwise.
func build(parts ...any) []segment {
	var out []segment
	var run []predicate
	flush := func() {
		if len(run) == 0 {
			return
		}
		var p predicate = run[0]
		if len(run) > 1 {
			p = andPred(run)
		}
		run = nil
		if n := len(out); n > 0 {
			switch s := out[n-1].(type) {
			case wildcardSeg:
				if s.pred == nil {
					out[n-1] = wildcardSeg{pred: p}
					return
				}
			case descentSeg:
				if s.name == "" && s.pred == nil {
					out[n-1] = descentSeg{pred: p}
					return
				}
			}
		}
		out = append(out, filterSeg{pred: p})
	}
	for _, part := range parts {
		switch x := part.(type) {
		case predicate:
			run = append(run, x)
		case segment:
			flush()
			out = append(out, x)
		default:
			panic("build: not a segment or predicate")
		}
	}
	flush()
	return out
}

// TestParseSuccess covers valid path expressions and their expected segments.
func TestParseSuccess(t *testing.T) {
	tests := []struct {
		name string
		expr string
		segs []segment
	}{
		{
			name: "empty path is identity",
			expr: "",
			segs: nil, // empty path has no segments
		},
		{
			name: "single field",
			expr: "Name",
			segs: build(field("Name")),
		},
		{
			name: "two dot-separated fields",
			expr: "Customer.Name",
			segs: build(field("Customer"), field("Name")),
		},
		{
			name: "three dot-separated fields",
			expr: "Orders.0.Customer.Name",
			segs: build(field("Orders"), idx(0), field("Customer"), field("Name")),
		},
		{
			name: "positive zero index",
			expr: "Items.0",
			segs: build(field("Items"), idx(0)),
		},
		{
			name: "positive non-zero index",
			expr: "Items.42",
			segs: build(field("Items"), idx(42)),
		},
		{
			name: "negative index -1 (last element)",
			expr: "Items.-1",
			segs: build(field("Items"), idx(-1)),
		},
		{
			name: "negative index -2 (second-to-last)",
			expr: "Items.-2",
			segs: build(field("Items"), idx(-2)),
		},
		{
			name: "large negative index",
			expr: "Items.-100",
			segs: build(field("Items"), idx(-100)),
		},
		{
			name: "wildcard segment",
			expr: "Orders.*",
			segs: build(field("Orders"), wildcard()),
		},
		{
			name: "wildcard between fields",
			expr: "Orders.*.Customer.Name",
			segs: build(field("Orders"), wildcard(), field("Customer"), field("Name")),
		},
		{
			name: "wildcard as sole segment",
			expr: "*",
			segs: build(wildcard()),
		},
		{
			name: "existence filter inline after field",
			expr: "Orders[Customer!]",
			segs: build(field("Orders"), existFilter("Customer")),
		},
		{
			name: "glob filter inline after field",
			expr: "Orders[Status=active]",
			segs: build(field("Orders"), globFilter("Status", "active")),
		},
		{
			name: "glob filter with * pattern",
			expr: "Orders[Status=*]",
			segs: build(field("Orders"), globFilter("Status", "*")),
		},
		{
			name: "glob filter with prefix pattern",
			expr: "Orders[Status=err*]",
			segs: build(field("Orders"), globFilter("Status", "err*")),
		},
		{
			name: "glob filter with suffix pattern",
			expr: "Orders[Status=*_v2]",
			segs: build(field("Orders"), globFilter("Status", "*_v2")),
		},
		{
			name: "glob filter with contains pattern",
			expr: "Orders[Status=*foo*]",
			segs: build(field("Orders"), globFilter("Status", "*foo*")),
		},
		{
			name: "glob filter with < in pattern",
			expr: "[Name=a<b]",
			segs: build(globFilter("Name", "a<b")),
		},
		{
			name: "glob filter with > in pattern",
			expr: "[Name=a>b]",
			segs: build(globFilter("Name", "a>b")),
		},
		{
			name: "glob filter with ~ in pattern",
			expr: "[Name=a~b]",
			segs: build(globFilter("Name", "a~b")),
		},
		{
			name: "contains filter with > in pattern",
			expr: "[Tags~prod>dev]",
			segs: build(containsFilter("Tags", "prod>dev")),
		},
		{
			name: "glob filter with ?* pattern (non-empty)",
			expr: "Orders[Name=?*]",
			segs: build(field("Orders"), globFilter("Name", "?*")),
		},
		{
			name: "glob filter with ? pattern",
			expr: "Orders[Code=ERR_?]",
			segs: build(field("Orders"), globFilter("Code", "ERR_?")),
		},
		{
			name: "glob filter with empty pattern",
			expr: "Orders[Status=]",
			segs: build(field("Orders"), globFilter("Status", "")),
		},
		{
			name: "standalone existence filter as first segment",
			expr: "[Status!]",
			segs: build(existFilter("Status")),
		},
		{
			name: "standalone glob filter as first segment",
			expr: "[Status=active]",
			segs: build(globFilter("Status", "active")),
		},
		{
			name: "filter followed by more segments",
			expr: "Orders[Status=active].*.Item",
			segs: build(field("Orders"), globFilter("Status", "active"), wildcard(), field("Item")),
		},
		{
			name: "existence filter followed by wildcard and field",
			expr: "Orders[Customer!].*.Price",
			segs: build(field("Orders"), existFilter("Customer"), wildcard(), field("Price")),
		},
		{
			name: "negative index then field",
			expr: "Orders.-1.Customer.Name",
			segs: build(field("Orders"), idx(-1), field("Customer"), field("Name")),
		},
		{
			name: "map key navigation",
			expr: "Meta.env",
			segs: build(field("Meta"), field("env")),
		},
		{
			name: "field named with digits mixed (not pure integer)",
			expr: "Field42abc",
			segs: build(field("Field42abc")),
		},
		{
			name: "field starting with underscore",
			expr: "_internal.Name",
			segs: build(field("_internal"), field("Name")),
		},
		{
			name: "deeply nested path",
			expr: "A.B.C.D.E",
			segs: build(field("A"), field("B"), field("C"), field("D"), field("E")),
		},
		{
			name: "index only path",
			expr: "0",
			segs: build(idx(0)),
		},
		{
			name: "multiple wildcards",
			expr: "A.*.B.*",
			segs: build(field("A"), wildcard(), field("B"), wildcard()),
		},
		{
			name: "filter on standalone wildcard",
			expr: "*[Status=active]",
			segs: build(wildcard(), globFilter("Status", "active")),
		},
		{
			name: "glob filter with = in pattern (value after second =)",
			expr: "Orders[Status=a=b]",
			// strings.Cut splits on first '=': field="Status", pattern="a=b"
			segs: build(field("Orders"), globFilter("Status", "a=b")),
		},
		{
			name: "descent at start with single name",
			expr: "..Name",
			segs: build(descent("Name")),
		},
		{
			name: "descent at start with different name",
			expr: "..Orders",
			segs: build(descent("Orders")),
		},
		{
			name: "descent followed by field",
			expr: "..Orders.Status",
			segs: build(descent("Orders"), field("Status")),
		},
		{
			name: "field then descent",
			expr: "A..Name",
			segs: build(field("A"), descent("Name")),
		},
		{
			name: "descent with integer token (treated as field name)",
			expr: "..0",
			segs: build(descent("0")),
		},
		// NOT filter operators
		{
			name: "not-exist filter",
			expr: "[Field!!]",
			segs: build(notExistFilter("Field")),
		},
		{
			name: "negated glob filter",
			expr: "[Status!=active]",
			segs: build(negGlobFilter("Status", "active")),
		},
		{
			name: "negated contains filter",
			expr: "[Tags!~go]",
			segs: build(negContainsFilter("Tags", "go")),
		},
		{
			name: "negated glob filter with wildcard pattern",
			expr: "[Status!=err*]",
			segs: build(negGlobFilter("Status", "err*")),
		},
		// Feature 2: quoted patterns in filter expressions
		{
			name: "quoted pattern with space",
			expr: `[Status="active user"]`,
			segs: build(globFilter("Status", "active user")),
		},
		{
			name: "quoted pattern with ] bracket",
			expr: `[Name="has]bracket"]`,
			segs: build(globFilter("Name", "has]bracket")),
		},
		{
			name: "quoted pattern with \\n escape",
			expr: `[Notes="line1\nline2"]`,
			segs: build(globFilter("Notes", "line1\nline2")),
		},
		{
			name: "quoted pattern with escaped quote",
			expr: `[Name="say \"hi\""]`,
			segs: build(globFilter("Name", `say "hi"`)),
		},
		{
			name: "quoted pattern with escaped backslash",
			expr: `[Path="C:\\Users"]`,
			segs: build(globFilter("Path", `C:\Users`)),
		},
		{
			name: "quoted pattern with \\* pass-through",
			expr: `[Tag="\*"]`,
			segs: build(globFilter("Tag", `\*`)),
		},
		{
			name: "negated glob with quoted pattern",
			expr: `[Status!="err*"]`,
			segs: build(negGlobFilter("Status", "err*")),
		},
		{
			name: "quoted empty pattern",
			expr: `[Status=""]`,
			segs: build(globFilter("Status", "")),
		},
		// Feature 4: wildcard descent (..[Filter])
		{
			name: "wildcard descent with glob filter",
			expr: "..[Status=active]",
			segs: build(descent(""), globFilter("Status", "active")),
		},
		{
			name: "wildcard descent with contains filter",
			expr: "..[Tags~devops]",
			segs: build(descent(""), containsFilter("Tags", "devops")),
		},
		{
			name: "wildcard descent with exist filter",
			expr: "..[Name!]",
			segs: build(descent(""), existFilter("Name")),
		},
		{
			name: "field then wildcard descent with glob filter",
			expr: "A..[Status=active]",
			segs: build(field("A"), descent(""), globFilter("Status", "active")),
		},
		{
			name: "wildcard descent with two chained filters",
			expr: "..[Status=active][Name!]",
			segs: build(descent(""), globFilter("Status", "active"), existFilter("Name")),
		},
		// Feature 3: numeric comparison operators
		{
			name: "numeric equality filter",
			expr: "[Count==5]",
			segs: build(cmpFilter("Count", cmpEq, "5")),
		},
		{
			name: "numeric less-than filter",
			expr: "[Price<100]",
			segs: build(cmpFilter("Price", cmpLT, "100")),
		},
		{
			name: "numeric greater-than filter",
			expr: "[Price>0]",
			segs: build(cmpFilter("Price", cmpGT, "0")),
		},
		{
			name: "numeric less-than-or-equal filter",
			expr: "[Price<=99.99]",
			segs: build(cmpFilter("Price", cmpLTE, "99.99")),
		},
		{
			name: "numeric greater-than-or-equal filter",
			expr: "[Count>=1]",
			segs: build(cmpFilter("Count", cmpGTE, "1")),
		},
		{
			name: "bool equality with 'true' literal",
			expr: "[Enabled==true]",
			segs: build(cmpFilter("Enabled", cmpEq, "true")),
		},
		{
			name: "bool equality with 'false' literal",
			expr: "[Enabled==false]",
			segs: build(cmpFilter("Enabled", cmpEq, "false")),
		},
		{
			name: "bool equality with 'TRUE' (case-insensitive)",
			expr: "[Enabled==TRUE]",
			segs: build(cmpFilter("Enabled", cmpEq, "TRUE")),
		},
		// Feature 4 (OR operator): two-way OR
		{
			name: "two-way OR filter",
			expr: "[Status=active]|[Status=pending]",
			segs: build(orFilter(globFilter("Status", "active"), globFilter("Status", "pending"))),
		},
		// Three-way OR
		{
			name: "three-way OR filter",
			expr: "[A=x]|[B=y]|[C=z]",
			segs: build(orFilter(globFilter("A", "x"), globFilter("B", "y"), globFilter("C", "z"))),
		},
		// OR after AND chain: [A!][B=x]|[C!]
		{
			name: "OR after AND chain",
			expr: "[A!][B=x]|[C!]",
			segs: build(existFilter("A"), orFilter(globFilter("B", "x"), existFilter("C"))),
		},
		// OR followed by field: [A=x]|[B!].Name
		{
			name: "OR followed by field",
			expr: "[A=x]|[B!].Name",
			segs: build(orFilter(globFilter("A", "x"), existFilter("B")), field("Name")),
		},
		// OR in wildcard descent: ..[A=x]|[B=y]
		{
			name: "OR in wildcard descent",
			expr: "..[A=x]|[B=y]",
			segs: build(descent(""), orFilter(globFilter("A", "x"), globFilter("B", "y"))),
		},
		// Feature: field projection (comma-separated)
		{
			name: "two-field projection",
			expr: "SKU,Price",
			segs: build(projection("SKU", "Price")),
		},
		{
			name: "three-field projection",
			expr: "A,B,C",
			segs: build(projection("A", "B", "C")),
		},
		{
			name: "projection after wildcard",
			expr: "Items.*.SKU,Price",
			segs: build(field("Items"), wildcard(), projection("SKU", "Price")),
		},
		{
			name: "projection after filter",
			expr: "Items[Status=active].Name,SKU",
			segs: build(field("Items"), globFilter("Status", "active"), projection("Name", "SKU")),
		},
		{
			name: "projection with spaces around commas",
			expr: "SKU, Price",
			segs: build(projection("SKU", "Price")),
		},
		// Nested projection fields using "/" sub-path separator
		{
			name: "nested projection single field",
			expr: "SKU,Address/Zip",
			segs: build(projection("SKU", "Address/Zip")),
		},
		{
			name: "nested projection three-level depth alongside flat field",
			expr: "X,A/B/C",
			segs: build(projection("X", "A/B/C")),
		},
		{
			name: "nested projection after wildcard",
			expr: "Items.*.SKU,Address/Zip",
			segs: build(field("Items"), wildcard(), projection("SKU", "Address/Zip")),
		},
		{
			name: "mixed flat and nested projection",
			expr: "Name,Billing/Zip,Price",
			segs: build(projection("Name", "Billing/Zip", "Price")),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := Parse(tt.expr)
			require.NoError(t, err)
			assert.Equal(t, tt.segs, p.segs)
		})
	}
}

// TestParseGrouping pins how filter runs group: adjacent groups AND, '|'
// binds tighter than adjacency, and a run right after '*' or '..' qualifies
// that fan-out instead of becoming its own segment.
func TestParseGrouping(t *testing.T) {
	tests := []struct {
		name string
		expr string
		segs []segment
	}{
		{
			name: "adjacent filters form one AND",
			expr: "Orders[Status=active][Region=us]",
			segs: []segment{field("Orders"), filterSeg{pred: andPred{globFilter("Status", "active"), globFilter("Region", "us")}}},
		},
		{
			name: "pipe binds tighter than adjacency on the right",
			expr: "[A!][B=x]|[C!]",
			segs: []segment{filterSeg{pred: andPred{existFilter("A"), orPred{globFilter("B", "x"), existFilter("C")}}}},
		},
		{
			name: "pipe binds tighter than adjacency on the left",
			expr: "[A=x]|[B=y][C!]",
			segs: []segment{filterSeg{pred: andPred{orPred{globFilter("A", "x"), globFilter("B", "y")}, existFilter("C")}}},
		},
		{
			name: "two OR groups",
			expr: "[A!]|[B!][C!]|[D!]",
			segs: []segment{filterSeg{pred: andPred{orPred{existFilter("A"), existFilter("B")}, orPred{existFilter("C"), existFilter("D")}}}},
		},
		{
			name: "filters after a wildcard qualify it",
			expr: "Orders.*[Status=shipped][Total>5]",
			segs: []segment{field("Orders"), wildcardSeg{pred: andPred{globFilter("Status", "shipped"), cmpFilter("Total", cmpGT, "5")}}},
		},
		{
			name: "filters after a wildcard descent qualify it",
			expr: "..[A=x]|[B=y]",
			segs: []segment{descentSeg{pred: orPred{globFilter("A", "x"), globFilter("B", "y")}}},
		},
		{
			name: "filters after a named descent stay a separate segment",
			expr: "..Orders[Status=x]",
			segs: []segment{descentSeg{name: "Orders"}, filterSeg{pred: globFilter("Status", "x")}},
		},
		{
			name: "a filter after a dotted step is a separate segment",
			expr: "*.Items[Qty>1]",
			segs: []segment{wildcardSeg{}, field("Items"), filterSeg{pred: cmpFilter("Qty", cmpGT, "1")}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := Parse(tt.expr)
			require.NoError(t, err)
			assert.Equal(t, tt.segs, p.segs)
			assert.Equal(t, tt.expr, p.String())
		})
	}
}

// TestParseErrors covers syntactically invalid path expressions.
func TestParseErrors(t *testing.T) {
	tests := []struct {
		name    string
		expr    string
		wantErr string // substring of the expected error message
	}{
		{"leading dot", ".Orders", "may not start with '.'"},
		{"double dot followed by star is reserved", "..*", "reserved"},
		{"double dot mid-path followed by star is reserved", "A..*", "reserved"},
		{"trailing dot", "Orders.", "trailing '.'"},
		{"dot before a filter", "Orders.[Status=x]", "remove the '.' before '['"},
		{"unclosed bracket", "Orders[Status", "unclosed '['"},
		{"unclosed bracket at start", "[Status", "unclosed '['"},
		{"empty filter brackets", "Orders[]", "empty filter"},
		{"filter with no operator", "Orders[Status]", "expected '!' suffix or '=' separator"},
		{"filter with empty field name before !", "Orders[!]", "filter field name is empty"},
		{"filter with empty field name before =", "Orders[=pattern]", "filter field name is empty"},
		{"filter field name contains dot", "Orders[Foo.Bar!]", "invalid filter field name"},
		{"filter field name contains space", "Orders[Foo Bar!]", "invalid filter field name"},
		{"text after existence suffix", "[Foo!x]", "expected ']' after [Foo!"},
		{"operator chosen first fails on value validation", "[Foo<bar>baz]", `invalid filter value "bar>baz": expected a number or bool literal`},
		{"not-exist filter with empty field name", "[!!]", "filter field name is empty"},
		{"not-exist filter with invalid field name", "[.Bad!!]", "invalid filter field name"},
		{"double dot standalone", "..", "trailing"},
		{"trailing double dot after field", "A..", "trailing"},
		{"triple dot", "A...B", "trailing '..'"},
		{"unclosed quoted pattern", `[Status="active]`, "unclosed quoted pattern"},
		{"text after quoted pattern", `[Status="active"x]`, "expected ']' after quoted pattern"},
		{"trailing pipe after filter", "[A!]|", "'|' must be followed by"},
		{"pipe followed by non-bracket", "[A!]|Field", "'|' must be followed by"},
		{"pipe between fields", "A|B", "OR is only allowed between filters"},
		{"stray quote", `A"b"`, "quoted text is only allowed as a filter pattern"},
		{"stray closing bracket", "A]", "no filter is open"},
		{"whitespace in a name", "A B", "unexpected whitespace"},
		{"operator outside a filter", "Orders!", "unexpected '!'"},
		{"wildcard glued to a name", "*A", "expected '.' between segments"},

		// Projections.
		{"projection with trailing comma", "SKU,", "empty projection column"},
		{"projection with leading comma", ",SKU", "empty projection column"},
		{"projection with double comma", "SKU,,Price", "empty projection column"},
		{"nested projection trailing slash", "A,B/,C", "empty '/' component"},
		{"nested projection leading slash", "A,/B,C", "empty '/' component"},
		{"nested projection double slash", "A,B//C", "empty '/' component"},
		{"nested projection duplicate leaf", "A/Zip,B/Zip", `duplicate projection column "Zip": "A/Zip" and "B/Zip" both end in it`},
		{"duplicate leaf collides with flat field", "Zip,A/Zip", `duplicate projection column "Zip"`},
		{"duplicate flat column", "A,B,A", `duplicate projection column "A"`},

		// Descent names are validated like every other name.
		{"space after descent name", "..a b", "unexpected whitespace"},
		{"operator after descent name", "..a=b", "unexpected '='"},
		{"bracket after descent name", "..a]", "unexpected ']'"},
		{"projection after descent", "..a,b", "a projection cannot follow '..' directly"},
		{"projection after descent, documented example", "..SKU,Price", "e.g. '..[SKU!].SKU,...'"},
		{"quote after descent", `..a"b"`, "quoted text is only allowed"},

		// Globs are compiled at parse time.
		{"unclosed character class", `[N="[a-"]`, "invalid glob pattern"},
		{"unclosed class, unquoted", "[N=[ab]", "unclosed \"[\" character class"},
		{"empty class", `[N="[]"]`, "empty character class"},
		{"reversed range", `[N="[z-a]"]`, "out of order"},
		{"unescaped dash in class", `[N="[-a]"]`, "must be escaped"},
		{"trailing backslash", `[N=\]`, `trailing "\" escapes nothing`},
		{"trailing backslash in contains", `[N~a\]`, "invalid glob pattern"},
		{"malformed glob in negated filter", `[N!="[a"]`, "invalid glob pattern"},

		// Comparison literals.
		{"non-numeric literal", "[Count==abc]", "abc"},
		{"word that is not a bool", "[Enabled==banana]", "banana"},
		{"ordering a bool", "[Enabled<true]", "bools support only =="},
		{"empty literal", "[N==]", `invalid filter value ""`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse(tt.expr)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

// TestParseErrorPos checks that ParseError.Pos points at the offending byte.
func TestParseErrorPos(t *testing.T) {
	tests := []struct {
		expr    string
		wantPos int
	}{
		{".Orders", 0},
		{"[", 0},
		{"Orders[", 6},
		{"Orders.", 6},
		{"Orders.[x!]", 7},
		{"A..*", 3},
		{"[A=x]|", 5},
		{"[A=x]|B", 5},
		{`[N=\]`, 3},
		{`[Status="active]`, 8},
		{`[Status="active"x]`, 16},
		{"..a b", 3},
		{"..SKU,Price", 0},
		{"A/Zip,B/Zip", 6},
		{"SKU,,Price", 4},
		{"*A", 1},
		{"Orders[Foo Bar!]", 10},
		{"[Count==abc]", 8},
		{"Items.0.Name]", 12},
	}
	for _, tt := range tests {
		t.Run(tt.expr, func(t *testing.T) {
			_, err := Parse(tt.expr)
			require.Error(t, err)
			pe, ok := errors.AsType[*ParseError](err)
			require.True(t, ok)
			assert.Equal(t, tt.expr, pe.Expr)
			assert.Equal(t, tt.wantPos, pe.Pos, "message: %s", pe.Msg)
		})
	}
}

// TestParseQuotedPatternsWithOperators covers patterns whose text holds the
// characters the bracket syntax uses: inside quotes they are just text.
func TestParseQuotedPatternsWithOperators(t *testing.T) {
	tests := []struct {
		expr    string
		pattern string
	}{
		{`[Note="x!]y"]`, "x!]y"},
		{`[Note="a!!]"]`, "a!!]"},
		{`[Note="!"]`, "!"},
		{`[Note="!!"]`, "!!"},
		{`[Note="\[urgent!\]"]`, `\[urgent!\]`},
		{`[Note="[urgent!]"]`, "[urgent!]"}, // a character class: one of u r g e n t !
		{`[Note="a|b"]`, "a|b"},
		{`[Note="a]|b"]`, "a]|b"},
		{`[Tag=alert!]`, "alert!"}, // unquoted: the pattern runs to the next ']'
	}
	for _, tt := range tests {
		t.Run(tt.expr, func(t *testing.T) {
			p, err := Parse(tt.expr)
			require.NoError(t, err)
			require.Len(t, p.segs, 1)
			assert.Equal(t, tt.pattern, p.segs[0].(filterSeg).pred.(globPred).g.src)

			p2, err := Parse(p.String())
			require.NoError(t, err, "String() = %q", p.String())
			assert.Equal(t, p.segs, p2.segs)
		})
	}

	t.Run("quoted pattern containing bracket matches literally", func(t *testing.T) {
		recs := makeSlice(
			makeStruct("R", makeField("Note", makeString("x!]y"))),
			makeStruct("R", makeField("Note", makeString("[urgent!]"))),
		)
		assert.Len(t, All(recs, `[Note="x!]y"]`), 1)
		assert.Len(t, All(recs, `[Note="\\[urgent!\\]"]`), 1)
		assert.Empty(t, All(recs, `[Note="[urgent!]"]`), "a class matches one rune")
	})
}

// TestParseIndexKeepsRawToken checks that an index segment keeps its token
// text, so "02134" and "-0" survive String() and reach string map keys.
func TestParseIndexKeepsRawToken(t *testing.T) {
	tests := []struct {
		expr  string
		index int
		raw   string
	}{
		{"02134", 2134, "02134"},
		{"-0", 0, "-0"},
		{"-1", -1, "-1"},
		{"007", 7, "007"},
	}
	for _, tt := range tests {
		t.Run(tt.expr, func(t *testing.T) {
			p, err := Parse(tt.expr)
			require.NoError(t, err)
			assert.Equal(t, []segment{indexSeg{index: tt.index, raw: tt.raw}}, p.segs)
			assert.Equal(t, tt.expr, p.String())
		})
	}
}

// TestParseNumLit covers literal classification: only sign+digits literals
// get exact integer handling, beyond the 64-bit ranges too; hex floats,
// NaN, Inf and out-of-range floats are floats.
func TestParseNumLit(t *testing.T) {
	tests := []struct {
		src  string
		kind litKind
		f    float64
	}{
		{"5", litInt, 0},
		{"+5", litInt, 0},
		{"-0", litInt, 0},
		{"18446744073709551615", litInt, 0},
		{"99999999999999999999", litBigInt, 0},
		{"-99999999999999999999", litBigInt, 0},
		{strings.Repeat("9", 400), litBigInt, 0},
		{"0x1p4", litFloat, 16},
		{"1.5", litFloat, 1.5},
		{"1e3", litFloat, 1000},
		{"1_000", litFloat, 1000},
		{"1e400", litFloat, math.Inf(1)},
		{"-1e400", litFloat, math.Inf(-1)},
		{"Inf", litFloat, math.Inf(1)},
		{"-infinity", litFloat, math.Inf(-1)},
		{"NaN", litNaN, 0},
		{"nan", litNaN, 0},
		{"true", litBool, 0},
		{"FALSE", litBool, 0},
	}
	for _, tt := range tests {
		t.Run(tt.src, func(t *testing.T) {
			lit, err := parseNumLit(tt.src, cmpEq)
			require.NoError(t, err)
			assert.Equal(t, tt.kind, lit.kind)
			assert.Equal(t, tt.f, lit.f, "integer literals keep no float")
			if tt.kind == litBigInt {
				assert.Equal(t, strings.TrimPrefix(tt.src, "+"), lit.big.String(), "big literals are exact")
			}
		})
	}
}

// TestPathString verifies Path.String() for all documented segment combinations.
func TestPathString(t *testing.T) {
	tests := []struct {
		name string
		path Path
		want string
	}{
		{"zero path returns empty string", Path{}, ""},
		{"single field", parsed("Name"), "Name"},
		{"two fields", parsed("Customer.Name"), "Customer.Name"},
		{"field + index", parsed("Items.0"), "Items.0"},
		{"negative index", parsed("Items.-1"), "Items.-1"},
		{"wildcard", parsed("Orders.*"), "Orders.*"},
		{"wildcard as sole segment", parsed("*"), "*"},
		{"existence filter", parsed("[Field!]"), "[Field!]"},
		{"glob filter", parsed("[Status=active]"), "[Status=active]"},
		{"contains filter", parsed("[Tags~devops]"), "[Tags~devops]"},
		{"filter inline after field", parsed("Orders[Status=active]"), "Orders[Status=active]"},
		{"filter after wildcard", parsed("Orders.*[Status=active]"), "Orders.*[Status=active]"},
		{"named descent", parsed("..Name"), "..Name"},
		{"named descent followed by field", parsed("..Orders.Status"), "..Orders.Status"},
		{"wildcard descent with filter", parsed("..[Status=active]"), "..[Status=active]"},
		{"complex composed expression", parsed("..Resources[Tags~prod][Status=active].Name"), "..Resources[Tags~prod][Status=active].Name"},
		{"A..Name", parsed("A..Name"), "A..Name"},
		{"projection two fields", parsed("SKU,Price"), "SKU,Price"},
		{"projection after dot-separated path", parsed("Items.*.SKU,Price"), "Items.*.SKU,Price"},
		{"projection spaces are dropped", parsed("SKU , Price"), "SKU,Price"},
		{"non-canonical index keeps its spelling", parsed("Zips.02134"), "Zips.02134"},
		{"pattern with operator characters is quoted", parsed("[Tag=alert!]"), `[Tag="alert!"]`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.path.String())
		})
	}
}

// TestPathStringRoundTrip verifies that Parse(expr).String() == expr for
// canonical path expressions.
func TestPathStringRoundTrip(t *testing.T) {
	exprs := []string{
		"Name",
		"Customer.Name",
		"Items.0",
		"Items.-1",
		"Items.-0",
		"Zips.02134",
		"Orders.*",
		"*",
		"[Field!]",
		"[Status=active]",
		"[Tags~devops]",
		"Orders[Status=active]",
		"..Name",
		"..Orders.Status",
		"..[Status=active]",
		"..Resources[Tags~prod][Status=active].Name",
		"..Orders.*",
		"A..Name",
		"..[Tags~devops][Status=active]",
		"A.B.C.D.E",
		"Orders[Status=active].*.Item",
		"*[Status=active]",
		"Orders.*[Status=active][Region=us]",
		"..[Status=active][Name!]",
		"[Field!!]",
		"[Status!=active]",
		"[Tags!~go]",
		"[Count==5]",
		"[Price<100]",
		"[Price>0]",
		"[Price<=99.99]",
		"[Count>=1]",
		"[N==NaN]",
		"[N<0x1p4]",
		"[N<1e400]",
		"[Status=active]|[Status=pending]",
		"[A=x]|[B=y]|[C=z]",
		"[A!][B=x]|[C!]",
		"[A=x]|[B=y][C!]",
		"SKU,Price",
		"A,B,C",
		"Items.*.SKU,Price",
		"Items.*.SKU,Address/Zip",
		`[Note="x!]y"]`,
		`[Path="C:\\Users"]`,
		`[N="[a-c]*"]`,
	}

	for _, expr := range exprs {
		t.Run(expr, func(t *testing.T) {
			p, err := Parse(expr)
			require.NoError(t, err)
			assert.Equal(t, expr, p.String())
		})
	}
}

// TestQuotedPatternRoundTrip verifies that patterns requiring quoting round-trip
// through Path.String() → Parse().
func TestQuotedPatternRoundTrip(t *testing.T) {
	tests := []struct {
		name        string
		pattern     string // the decoded pattern value
		wantContain string // substring expected in the String() output
	}{
		{"pattern with space (no quoting needed)", "active user", "active user"},
		{"pattern with ] bracket", `has\]bracket`, `"has\\]bracket"`},
		{"pattern with escaped backslash", `C:\\Users`, `"C:\\\\Users"`},
		{"pattern with double quote", `say "hi"`, `"say \"hi\""`},
		{"pattern starting with double quote", `"hello"`, `"\"hello\""`},
		{"pattern with literal newline", "line1\nline2", `"line1\nline2"`},
		{"pattern with literal tab", "col1\tcol2", `"col1\tcol2"`},
		{"pattern with carriage return", "a\rb", `"a\rb"`},
		{"pattern with pipe", "a|b", "a|b"},
		{"pattern with trailing !", "alert!", `"alert!"`},
		{"empty pattern", "", "[F=]"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := Path{segs: []segment{filterSeg{pred: globPred{field: "F", g: mustGlob(tt.pattern)}}}}
			str := p.String()
			assert.Contains(t, str, tt.wantContain)

			p2, err := Parse(str)
			require.NoError(t, err, "Parse(String()) should succeed for %q", str)
			assert.Equal(t, p.segs, p2.segs)
			assert.Equal(t, str, p2.String())
		})
	}
}

// TestParseZeroSegmentFromNonEmptyExpr ensures a non-empty expression never
// parses to an empty path.
func TestParseZeroSegmentFromNonEmptyExpr(t *testing.T) {
	_, err := Parse("")
	require.NoError(t, err)

	_, err = Parse(".")
	require.Error(t, err)
}

// — ParseError type tests ————————————————————————————————————————————————————

// TestParseReturnsParseError verifies that Parse returns a *ParseError for
// invalid expressions.
func TestParseReturnsParseError(t *testing.T) {
	_, err := Parse(".bad")
	require.Error(t, err)

	pe, ok := errors.AsType[*ParseError](err)
	require.True(t, ok, "Parse must return *ParseError for invalid expressions")
	assert.Equal(t, ".bad", pe.Expr, "Expr must be the full expression")
	assert.NotEmpty(t, pe.Msg, "Msg must be non-empty")
}

// TestParseErrorErrorMethod verifies that ParseError.Error() includes both the
// expression and the position in its output.
func TestParseErrorErrorMethod(t *testing.T) {
	_, err := Parse("[bad")
	require.Error(t, err)

	msg := err.Error()
	assert.Contains(t, msg, "[bad", "Error() should include the expression")
	assert.Contains(t, msg, "position 0", "Error() should include the position")
}

// TestParseErrorNegativePos verifies the Pos==-1 branch of ParseError.Error(),
// which omits "at position" from the message.
func TestParseErrorNegativePos(t *testing.T) {
	pe := &ParseError{Expr: "foo", Pos: -1, Msg: "something went wrong"}
	msg := pe.Error()
	assert.NotContains(t, msg, "at position")
	assert.Contains(t, msg, "foo")
	assert.Contains(t, msg, "something went wrong")
}

// TestParseTokenAtoiOverflow verifies that an integer token too large for int
// is a field (map key) name rather than an error.
func TestParseTokenAtoiOverflow(t *testing.T) {
	p, err := Parse("99999999999999999999")
	require.NoError(t, err)
	assert.Equal(t, []segment{field("99999999999999999999")}, p.segs)
}

// TestParseNonIntegerWords verifies words that merely look numeric are names.
func TestParseNonIntegerWords(t *testing.T) {
	for _, w := range []string{"-", "+5", "1e3", "0x10", "-a", "1-2"} {
		t.Run(w, func(t *testing.T) {
			p, err := Parse(w)
			require.NoError(t, err)
			assert.Equal(t, []segment{field(w)}, p.segs)
		})
	}
}

// TestUnquoteEscapeSequences verifies \n, \t, \r, and unknown escapes in
// quoted patterns.
func TestUnquoteEscapeSequences(t *testing.T) {
	tests := []struct {
		name    string
		expr    string
		wantPat string
	}{
		{"tab escape", `[Field="\t"]`, "\t"},
		{"cr escape", `[Field="\r"]`, "\r"},
		{"unknown escape passes through to the glob", `[Field="\z"]`, `\z`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := Parse(tt.expr)
			require.NoError(t, err)
			require.Len(t, p.segs, 1)
			assert.Equal(t, tt.wantPat, p.segs[0].(filterSeg).pred.(globPred).g.src)
		})
	}
}

// TestParseSegmentsOrAltError verifies that an error inside an OR alternative
// propagates.
func TestParseSegmentsOrAltError(t *testing.T) {
	_, err := Parse("[A!]|[unclosed")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unclosed '['")
}

// TestPath_IsEmpty verifies that IsEmpty is true only for the identity path.
func TestPath_IsEmpty(t *testing.T) {
	var zero Path
	assert.True(t, zero.IsEmpty())
	assert.True(t, parsed("").IsEmpty())
	assert.False(t, parsed("Name").IsEmpty())
	assert.False(t, parsed("Customer.Name").IsEmpty())
}

func TestSplitPaths(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		expr string
		want []string
	}{
		{"one path", "Name", []string{"Name"}},
		{"empty", "", []string{""}},
		{"two paths", "Name,Score", []string{"Name", "Score"}},
		{"whitespace kept", " Name , Score ", []string{" Name ", " Score "}},
		{"empty pieces", ",Name,", []string{"", "Name", ""}},
		{"comma in an unquoted pattern", "Tags[Name=a,b].N,Score", []string{"Tags[Name=a,b].N", "Score"}},
		{"comma in a quoted pattern", `[Note="x,y"],Score`, []string{`[Note="x,y"]`, "Score"}},
		{"bracket in a quoted pattern", `[Note="x],y"],Score`, []string{`[Note="x],y"]`, "Score"}},
		{"quote inside an unquoted pattern", `[A=x"y],B`, []string{`[A=x"y]`, "B"}},
		{"quote then comma inside an unquoted pattern", `[A=x"y,z],B`, []string{`[A=x"y,z]`, "B"}},
		{"existence filters", "[A!],[B!!],C", []string{"[A!]", "[B!!]", "C"}},
		{"OR groups", "[A=1]|[B=2],C", []string{"[A=1]|[B=2]", "C"}},
		{"colons are name characters", "M.a:b,Name:desc", []string{"M.a:b", "Name:desc"}},
		{"a quote outside a filter splits like any text", `"a,b"`, []string{`"a`, `b"`}},
		{"unclosed filter ends the splitting", "[A=x,B", []string{"[A=x,B"}},
		{"unclosed quoted pattern ends the splitting", `Name,[A="x,B`, []string{"Name", `[A="x,B`}},
		{"malformed filter ends the splitting", "[A,B],C", []string{"[A,B],C"}},
		{"invalid glob ends the splitting", `[A="[z-a]"],B`, []string{`[A="[z-a]"],B`}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, SplitPaths(tc.expr))
		})
	}
}

// TestSplitPathsMatchesParse checks that SplitPaths splits exactly where
// the parser sees a projection comma: a path that parses without one is a
// single piece, and the pieces of a projection are its columns.
func TestSplitPathsMatchesParse(t *testing.T) {
	t.Parallel()
	for _, expr := range []string{
		`Items[SKU="A,B"].Qty`, `Log[At=12:30].Msg`, `[A=x"y]`, `..[N="a]b,c"]`,
		`[A=1]|[B="2,3"]`, `Orders.*[Status!=a,b].ID`,
	} {
		_, err := Parse(expr)
		require.NoError(t, err, expr)
		assert.Equal(t, []string{expr}, SplitPaths(expr), expr)
	}
	assert.Equal(t, []string{"SKU", "Price", "Address/Zip"}, SplitPaths("SKU,Price,Address/Zip"))
}
