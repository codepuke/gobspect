package gobspect_test

import (
	"bytes"
	"encoding/gob"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/codepuke/gobspect"
	"github.com/codepuke/gobspect/diff"
)

// presentNode, presentSecret and presentList are real Go types whose
// encodings exercised exponential or superlinear rendering: map keys that
// render on several lines, a redacted field that nests itself, and a deep
// linked list. They seed FuzzPresent.
type presentNode struct {
	M map[*presentNode]int
	N int
}

type presentSecret struct {
	Secret *presentSecret
	Kids   map[string]*presentSecret
	N      int
}

type presentList struct {
	Next *presentList
	V    int
}

// presentSeeds encodes the shapes above.
func presentSeeds(tb testing.TB) [][]byte {
	tb.Helper()
	node := &presentNode{N: 1}
	secret := &presentSecret{N: 1}
	for range 18 {
		node = &presentNode{M: map[*presentNode]int{node: 1}, N: 1}
		secret = &presentSecret{Secret: secret, Kids: map[string]*presentSecret{"secret": {N: 2}}, N: 1}
	}
	list := &presentList{V: 1}
	for range 300 {
		list = &presentList{Next: list, V: 1}
	}

	var seeds [][]byte
	for _, v := range []any{node, secret, list} {
		var buf bytes.Buffer
		if err := gob.NewEncoder(&buf).Encode(v); err != nil {
			tb.Fatalf("encoding seed: %v", err)
		}
		seeds = append(seeds, buf.Bytes())
	}
	return seeds
}

// presentRenderBudget is the most time rendering may take for one input
// that produced outputBytes of output in total. Rendering is linear in its
// output; the budget is far above that even under the race detector, and
// far below the hours an exponential blowup takes.
func presentRenderBudget(outputBytes int) time.Duration {
	return 3*time.Second + time.Duration(outputBytes)*time.Microsecond
}

// countWriter counts the bytes written to it and keeps the first maxKeep of
// them for inspection.
type countWriter struct {
	n    int
	keep []byte
}

const maxKeep = 1 << 16

func (w *countWriter) Write(p []byte) (int, error) {
	w.n += len(p)
	if room := maxKeep - len(w.keep); room > 0 {
		w.keep = append(w.keep, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

// checkPlainText fails the test if s, plain (uncolored) rendered output,
// holds invalid UTF-8 or any control character other than newline and tab:
// everything a stream supplies must have been escaped.
func checkPlainText(t *testing.T, label string, s []byte) {
	t.Helper()
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRune(s[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			if len(s)-i >= utf8.UTFMax || utf8.FullRune(s[i:]) {
				t.Fatalf("%s: invalid UTF-8 at byte %d: %q", label, i, s)
			}
			return // a rune cut off at the keep limit
		case r == '\n' || r == '\t':
		case r < 0x20 || r == 0x7f || r >= 0x80 && r <= 0x9f:
			t.Fatalf("%s: control character %U at byte %d: %q", label, r, i, s)
		}
		i += size
	}
}

// FuzzPresent drives decoded values and type tables through the
// presentation layer: every Format option bundle, FormatScalar, the schema
// in both renderings, and a diff that prints the value. Decoding a hostile
// stream is linear, but rendering the result used to be exponential for
// some shapes (#15, #16, #19), so each input carries a time budget
// proportional to the output it produced. Plain output is also checked for
// raw control characters, which only an unescaped name or string from the
// stream could have put there.
func FuzzPresent(f *testing.F) {
	for _, seed := range fuzzSeedCorpus(f, "testdata") {
		f.Add(seed)
	}
	f.Add(multiValueSeed(f))
	for _, seed := range gobspect.HostileStreams() {
		f.Add(seed)
	}
	for _, seed := range gobspect.PresentHostileStreams() {
		f.Add(seed)
	}
	for _, seed := range presentSeeds(f) {
		f.Add(seed)
	}

	inspectors := []*gobspect.Inspector{
		gobspect.New(),
		gobspect.New(gobspect.WithSkipCorruptValues(true), gobspect.WithReadLimit(1<<20)),
	}
	// Redacting fields that nest themselves, and map keys, used to render
	// every redacted subtree in full; the seeds above use these names.
	cases := append(renderCases(), renderCase{"redact nesting keys", []gobspect.FormatOption{
		gobspect.WithRedactKeys(gobspect.RedactConfig{Keys: []string{"Secret", "secret", "M"}}),
	}})

	f.Fuzz(func(t *testing.T, data []byte) {
		type decoded struct {
			vals  []gobspect.Value
			types []gobspect.TypeInfo
		}
		var inputs []decoded
		for _, ins := range inspectors {
			s := ins.Stream(bytes.NewReader(data))
			vals, _ := s.Collect() // partial results are rendered too
			inputs = append(inputs, decoded{vals, s.Types()})
		}

		start := time.Now()
		var out int
		for _, in := range inputs {
			schema := gobspect.FormatSchema(in.types)
			plain := schema.String()
			checkPlainText(t, "schema", []byte(plain))
			out += len(plain)
			var w countWriter
			if err := schema.FormatTo(&w, gobspect.SchemaWithColor(gobspect.ANSIColorScheme)); err != nil {
				t.Fatalf("schema FormatTo: %v", err)
			}
			out += w.n

			for _, v := range in.vals {
				for _, rc := range cases {
					var w countWriter
					if err := gobspect.FormatTo(&w, v, rc.opts...); err != nil {
						t.Fatalf("FormatTo under %q: %v", rc.name, err)
					}
					out += w.n
					if rc.name != "color" {
						checkPlainText(t, "Format under "+rc.name, w.keep)
					}
				}
				if s, ok := gobspect.FormatScalar(v); ok {
					checkPlainText(t, "FormatScalar", []byte(s))
					out += len(s)
				}
				text := diff.Format(diff.Diff(gobspect.NilValue{}, v))
				checkPlainText(t, "diff.Format", []byte(text))
				out += len(text)
				_ = gobspect.CanonicalKey(v)
			}
		}
		if elapsed, budget := time.Since(start), presentRenderBudget(out); elapsed > budget {
			t.Fatalf("rendering %d input bytes into %d output bytes took %v, budget %v", len(data), out, elapsed, budget)
		}
	})
}
