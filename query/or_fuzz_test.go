// Fuzzing baseline: 2026-08-17. Ran 3h, no failures, 629 corpus entries.
package query

import (
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"

	"github.com/codepuke/gobspect"
)

func FuzzORGroups(f *testing.F) {
	seeds := []string{
		"[a=1]|[b=2]",
		"[a=1]|[b=2]|[c=3]",
		"Foo[a=1]|[b=2]",
		"Foo[a=1]|[b=2].Bar",
		"Foo[a=1]|[b=2].Bar[c=3]|[d=4]",
		"[Name=a|b]",
		"[Name=\"a|b\"]|[Other=x]",
		"..[a=1]|[b=2]",
		"Items.*[Status=active]|[Status=pending]",
		"[a!]|[b!!]",
		"[a==1]|[a>=2]",
		"[a==NaN]|[b!]",
		"[a<0x1p4]|[a>NaN][c!]",
		"*[a=1]|[b=2][c!]",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, expr string) {
		p, err := Parse(expr)
		if err != nil {
			return
		}

		// Invariant 5: predicate trees are in the shape the grammar allows.
		assertPredicateShape(t, p)

		// Invariant 1: round-trip stability. The AST holds no NaN (a NaN
		// literal is its own kind), so DeepEqual is a sound comparison.
		s1 := p.String()
		p2, err := Parse(s1)
		if err != nil {
			t.Fatalf("round-trip re-parse failed: input=%q s1=%q err=%v", expr, s1, err)
		}
		if !reflect.DeepEqual(p, p2) {
			t.Fatalf("round-trip AST drift: input=%q s1=%q", expr, s1)
		}
		if s2 := p2.String(); s2 != s1 {
			t.Fatalf("round-trip String drift: s1=%q s2=%q", s1, s2)
		}

		// Invariants 2, 3, 4: exercise matching. The shuffle is seeded from the
		// expression so a commutativity failure reproduces from its saved
		// corpus entry rather than depending on the global rand state.
		exerciseMatching(t, p, rand.New(rand.NewPCG(seedFor(expr), 0x9E3779B97F4A7C15)))
	})
}

// seedFor derives a deterministic PCG seed from an expression (FNV-1a).
func seedFor(expr string) uint64 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	h := uint64(offset64)
	for i := range len(expr) {
		h ^= uint64(expr[i])
		h *= prime64
	}
	return h
}

// predicatesOf returns the predicate trees of every segment that has one.
func predicatesOf(p Path) []predicate {
	var out []predicate
	for _, s := range p.segs {
		switch s := s.(type) {
		case filterSeg:
			out = append(out, s.pred)
		case wildcardSeg:
			if s.pred != nil {
				out = append(out, s.pred)
			}
		case descentSeg:
			if s.pred != nil {
				out = append(out, s.pred)
			}
		}
	}
	return out
}

// orGroups returns every orPred within pred.
func orGroups(pred predicate) []orPred {
	switch p := pred.(type) {
	case orPred:
		return []orPred{p}
	case andPred:
		var out []orPred
		for _, q := range p {
			out = append(out, orGroups(q)...)
		}
		return out
	}
	return nil
}

func isAtom(pred predicate) bool {
	switch pred.(type) {
	case andPred, orPred:
		return false
	}
	return true
}

// assertPredicateShape checks the grammar's grouping: an AND has 2+ operands,
// each an atom or an OR group; an OR has 2+ alternatives, each an atom.
func assertPredicateShape(t *testing.T, p Path) {
	t.Helper()
	for _, pred := range predicatesOf(p) {
		if and, ok := pred.(andPred); ok {
			if len(and) < 2 {
				t.Errorf("AND with %d operands: %#v", len(and), and)
			}
			for _, q := range and {
				if _, nested := q.(andPred); nested {
					t.Errorf("nested AND: %#v", and)
				}
			}
		}
		for _, or := range orGroups(pred) {
			if len(or) < 2 {
				t.Errorf("OR with %d alternatives: %#v", len(or), or)
			}
			for _, alt := range or {
				if !isAtom(alt) {
					t.Errorf("OR alternative is not an atom: %#v", or)
				}
			}
		}
	}
}

func exerciseMatching(t *testing.T, p Path, rng *rand.Rand) {
	t.Helper()
	fixture := makeStruct("Fixture",
		makeField("a", makeInt(1)),
		makeField("b", makeInt(2)),
		makeField("c", makeInt(3)),
		makeField("Name", makeString("a|b")),
		makeField("Other", makeString("x")),
		makeField("Status", makeString("active")),
		makeField("Enabled", makeBool(true)),
		makeField("Tags", makeSlice(makeString("devops"), makeString("cloud"))),
	)
	values := []gobspect.Value{
		fixture,
		makeStruct("Empty"),
		makeMap(entry(makeString("a"), makeInt(1))),
		makeInt(42),
		makeString("hello"),
	}

	for _, v := range values {
		for _, pred := range predicatesOf(p) {
			for _, or := range orGroups(pred) {
				// Invariant 2: an OR holds iff some alternative holds.
				got := or.match(v)
				want := slices.ContainsFunc(or, func(alt predicate) bool { return alt.match(v) })
				if got != want {
					t.Errorf("OR non-equivalence: v=%+v or=%#v got=%v want=%v", v, or, got, want)
				}

				// Invariant 3: commutativity.
				shuffled := slices.Clone(or)
				rng.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
				if shuffled.match(v) != got {
					t.Errorf("commutativity failure: v=%+v or=%#v shuffled=%#v", v, or, shuffled)
				}

				// Invariant 4: associativity, (A|B)|C == A|B|C.
				if len(or) >= 3 {
					nested := append(orPred{orPred{or[0], or[1]}}, or[2:]...)
					if nested.match(v) != got {
						t.Errorf("associativity failure: v=%+v or=%#v", v, or)
					}
				}
			}

			// An AND holds iff every operand holds.
			if and, ok := pred.(andPred); ok {
				want := !slices.ContainsFunc(and, func(q predicate) bool { return !q.match(v) })
				if and.match(v) != want {
					t.Errorf("AND non-equivalence: v=%+v and=%#v", v, and)
				}
			}
		}
	}
}
