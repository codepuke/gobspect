package query

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRoundTripCorpus is a property-style test that verifies every path
// produced by Parse round-trips through String() → Parse to an identical Path.
//
// For each input we check:
//  1. Parse(input) succeeds.
//  2. p1.String() → Parse → p2: p1 and p2 are deeply equal (segment-level).
//  3. p2.String() == p1.String() (the canonical form is stable).
func TestRoundTripCorpus(t *testing.T) {
	corpus := []struct {
		name  string
		input string
	}{
		// --- Basic segment kinds ---
		{"single field", "Name"},
		{"dotted fields", "Customer.Name"},
		{"integer index", "Items.0"},
		{"negative index", "Items.-1"},
		{"wildcard", "Orders.*"},
		{"sole wildcard", "*"},

		// --- Filter operators ---
		{"existence filter", "[Field!]"},
		{"not-exist filter", "[Field!!]"},
		{"glob filter", "[Status=active]"},
		{"contains filter", "[Tags~devops]"},
		{"neg glob filter", "[Status!=active]"},
		{"neg contains filter", "[Tags!~go]"},
		{"numeric eq", "[Count==5]"},
		{"numeric lt", "[Price<100]"},
		{"numeric gt", "[Price>0]"},
		{"numeric lte", "[Price<=99.99]"},
		{"numeric gte", "[Count>=1]"},
		{"bool eq true", "[Enabled==true]"},
		{"bool eq false", "[Enabled==false]"},
		{"signed numeric eq", "[Count==+5]"},
		{"negative zero numeric", "[Count==-0]"},

		// --- Filter after field ---
		{"filter inline", "Orders[Status=active]"},
		{"exist filter inline", "Orders[Customer!]"},
		{"two chained filters", "Orders[Status=active][Name!]"},
		{"filter then wildcard then field", "Orders[Status=active].*.Item"},

		// --- Filter as first segment ---
		{"filter at start", "[Status=active]"},
		{"exist filter at start", "[Name!]"},

		// --- Named descent ---
		{"named descent at start", "..Name"},
		{"named descent after field", "A..Name"},
		{"named descent + field", "..Orders.Status"},
		{"descent + wildcard", "..Orders.*"},

		// --- Wildcard descent + filter ---
		{"wildcard descent glob", "..[Status=active]"},
		{"wildcard descent contains", "..[Tags~devops]"},
		{"wildcard descent exist", "..[Name!]"},
		{"field then wildcard descent", "A..[Status=active]"},
		{"wildcard descent chained", "..[Status=active][Name!]"},

		// --- OR groups ---
		{"two-way OR", "[Status=active]|[Status=pending]"},
		{"three-way OR", "[A=x]|[B=y]|[C=z]"},
		{"OR after AND", "[A!][B=x]|[C!]"},
		{"OR followed by field", "[A=x]|[B!].Name"},
		{"OR in wildcard descent", "..[A=x]|[B=y]"},
		{"OR at start", "[X=1]|[Y=2]"},

		// --- Projection ---
		{"two-field projection", "SKU,Price"},
		{"three-field projection", "A,B,C"},
		{"projection after wildcard", "Items.*.SKU,Price"},
		{"projection after filter", "Items[Status=active].Name,SKU"},

		// --- Quoted patterns: special characters ---
		{"pattern with ] bracket", `[Name="has]bracket"]`},
		{"pattern with backslash", `[Path="C:\\Users"]`},
		{"pattern with double quote", `[Name="say \"hi\""]`},
		{"pattern with newline", `[Notes="line1\nline2"]`},
		{"pattern with tab", `[Notes="col1\tcol2"]`},
		{"pattern with trailing !", `[Tag="alert!"]`},
		{"pattern starting with quote", `[Tag="\"hello\""]`},
		{"neg glob quoted", `[Status!="err*"]`},
		{"neg contains quoted bracket", `[Tags!~"has]it"]`},

		// --- Edge cases: pipe in pattern (requires quoting) ---
		{"pattern with pipe", `[Tag="a|b"]`},

		// --- Edge cases: unicode ---
		{"unicode field name", "Ünïcödé"},
		{"unicode pattern", "[Name=日本語]"},

		// --- Literals that are not plain integers ---
		{"NaN literal", "[N==NaN]"},
		{"hex float literal", "[N<0x1p4]"},
		{"overflowing float literal", "[N<1e400]"},
		{"long integer literal", "[N<123456789012345678901234567890]"},

		// --- Parser edge cases from the sweep ---
		{"quoted pattern with !]", `[Note="x!]y"]`},
		{"quoted pattern with !!]", `[Note="a!!]"]`},
		{"index with leading zero", "Zips.02134"},
		{"negative zero index", "Items.-0"},
		{"filters after wildcard", "Orders.*[Status=shipped][Region=us]"},

		// --- Complex composed ---
		{"complex descent", "..Resources[Tags~prod][Status=active].Name"},
		{"wildcard + filter + field", "*[Status=active].Name"},
		{"deep path", "A.B.C.D.E"},
		{"index + filter", "Items.0[Name!]"},
	}

	for _, tc := range corpus {
		t.Run(tc.name, func(t *testing.T) {
			p1, err := Parse(tc.input)
			if err != nil {
				t.Fatalf("Parse(%q) failed: %v", tc.input, err)
			}

			s1 := p1.String()
			p2, err := Parse(s1)
			if err != nil {
				t.Fatalf("Parse(String(%q)) = Parse(%q) failed: %v", tc.input, s1, err)
			}

			if !reflect.DeepEqual(p1.segs, p2.segs) {
				t.Errorf("segments not equal after round-trip of %q\n  String()=%q\n  p1.segs=%+v\n  p2.segs=%+v",
					tc.input, s1, p1.segs, p2.segs)
			}

			// A second String() must match the first.
			s2 := p2.String()
			if s1 != s2 {
				t.Errorf("String() not stable for %q\n  first =%q\n  second=%q",
					tc.input, s1, s2)
			}
		})
	}
}

// TestRoundTripDirectConstruction verifies that Paths built directly (not via
// Parse) round-trip through String() → Parse, which catches String() emitting
// forms the parser cannot read back.
func TestRoundTripDirectConstruction(t *testing.T) {
	glob := func(field, pattern string) predicate { return globPred{field: field, g: mustGlob(pattern)} }
	tests := []struct {
		name string
		segs []segment
	}{
		{"pattern with literal newline", []segment{filterSeg{pred: glob("Notes", "line1\nline2")}}},
		{"pattern with literal tab", []segment{filterSeg{pred: glob("Notes", "col1\tcol2")}}},
		{"pattern with literal carriage return", []segment{filterSeg{pred: glob("Notes", "a\rb")}}},
		{"pattern with pipe char", []segment{filterSeg{pred: glob("Tag", "a|b")}}},
		{"OR group with bracket in pattern", []segment{filterSeg{pred: orPred{glob("A", `x\]y`), existsPred{field: "B"}}}}},
		{"OR group with pipe in pattern", []segment{filterSeg{pred: orPred{glob("A", "x|y"), existsPred{field: "B"}}}}},
		{"pattern of an escaped backslash", []segment{filterSeg{pred: glob("F", `\\`)}}},
		{"pattern with only double quote", []segment{filterSeg{pred: glob("F", `"`)}}},
		{"pattern of an escaped bracket", []segment{filterSeg{pred: glob("F", `\]`)}}},
		{"empty pattern glob", []segment{filterSeg{pred: glob("F", "")}}},
		{"pattern with all special chars", []segment{filterSeg{pred: glob("F", "a\"b\\\\c\\]d\ne|f")}}},
		{"wildcard with AND of OR", []segment{wildcardSeg{pred: andPred{existsPred{field: "A"}, orPred{glob("B", "x"), existsPred{field: "C", negate: true}}}}}},
		{"descent predicate", []segment{descentSeg{pred: cmpPred{field: "N", op: cmpLTE, lit: mustLit("NaN", cmpLTE)}}}},
		{"index with leading zero", []segment{fieldSeg{name: "Zips"}, indexSeg{index: 2134, raw: "02134"}}},
		{"nested projection", []segment{projectSeg{cols: []projCol{{path: []string{"SKU"}}, {path: []string{"Address", "Zip"}}}}}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p1 := Path{segs: tc.segs}
			s1 := p1.String()

			p2, err := Parse(s1)
			require.NoError(t, err, "Parse(String()) = Parse(%q)", s1)
			assert.Equal(t, p1.segs, p2.segs, "String() = %q", s1)
			assert.Equal(t, s1, p2.String(), "String() not stable")
		})
	}
}
