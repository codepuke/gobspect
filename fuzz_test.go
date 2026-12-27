// Fuzzing baseline: 2026-12-26, after the discard mode Schema and Stats
// decode with. Ran 2m30s with the drain equivalence check, no failures, 1812
// corpus entries. (Previously: 2026-12-10, 4m, 1046; 2026-12-10, 5m, 869;
// 2026-08-17, 3h, 888.)
package gobspect_test

import (
	"bytes"
	"reflect"
	"runtime"
	"testing"

	"github.com/codepuke/gobspect"
)

// allocated reports the bytes allocated while f runs.
func allocated(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// decodeAllocBudget is the most one decoding pass may allocate for an input
// of n bytes. Decoding must stay linear in its input whatever the input
// claims about counts, lengths or nesting. Valid streams stay under ~64
// bytes per input byte; the constant covers fixed overhead plus the up-front
// chunk for a message body (1 MiB).
func decodeAllocBudget(n int) uint64 { return 256*uint64(n) + 2<<20 }

// FuzzDecode drives the stream decoder over arbitrary bytes. The properties
// under test are that no input, however malformed, can make the decoder
// panic or hang, and that a decoding pass allocates no more than
// decodeAllocBudget: superlinear allocation is how hostile inputs exhaust
// memory.
//
// Every accessor that walks the stream is exercised, including the ones with
// their own traversal logic (Messages, Stats), and the whole set is repeated
// against an inspector configured with the corrupt-value recovery path
// enabled — resync after a bad message is the decoder's most delicate branch.
// Schema and Stats, which decode without keeping values, are also held to
// the results of a pass that keeps them (see drainsMatch).
func FuzzDecode(f *testing.F) {
	for _, seed := range fuzzSeedCorpus(f, "testdata") {
		f.Add(seed)
	}
	f.Add(multiValueSeed(f))
	for _, seed := range gobspect.HostileStreams() {
		f.Add(seed)
	}

	strict := gobspect.New()
	lenient := gobspect.New(
		gobspect.WithSkipCorruptValues(true),
		gobspect.WithReadLimit(1<<20),
		gobspect.WithTimeFormat("2006-01-02T15:04:05.999999999Z07:00"),
	)

	drain := func(ins *gobspect.Inspector, data []byte) {
		// Each accessor consumes the stream, so every pass needs a fresh one.
		ins.Stream(bytes.NewReader(data)).Collect() //nolint:errcheck
		ins.Stream(bytes.NewReader(data)).Schema()  //nolint:errcheck
		ins.Stream(bytes.NewReader(data)).Stats()   //nolint:errcheck

		for _, err := range ins.Stream(bytes.NewReader(data)).Values() { //nolint:errcheck
			_ = err
		}
		for msg, err := range ins.Stream(bytes.NewReader(data)).Messages() { //nolint:errcheck
			_, _ = msg, err
		}

		// Type-table accessors, including lookups for IDs the stream never
		// defined and for the reserved bootstrap range.
		s := ins.Stream(bytes.NewReader(data))
		s.Collect() //nolint:errcheck
		for _, ti := range s.Types() {
			s.TypeByID(ti.ID) //nolint:errcheck
		}
		for _, id := range []int{-1, 0, 1, 16, 23, 1 << 20} {
			s.TypeByID(id) //nolint:errcheck
		}
		_ = s.SkipCount()
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		for _, ins := range []*gobspect.Inspector{strict, lenient} {
			alloc := allocated(func() { ins.Stream(bytes.NewReader(data)).Collect() }) //nolint:errcheck
			if budget := decodeAllocBudget(len(data)); alloc > budget {
				t.Fatalf("decoding %d bytes allocated %d bytes, budget %d", len(data), alloc, budget)
			}
			drainsMatch(t, ins, data)
		}
		drain(strict, data)
		drain(lenient, data)
	})
}

// drainsMatch checks that Schema and Stats, which decode values without
// keeping them, see the stream exactly as a pass that keeps every value
// does: the same error, at the same message, offset and path, the same
// types, the same skip count, and the same statistics.
func drainsMatch(t *testing.T, ins *gobspect.Inspector, data []byte) {
	t.Helper()
	ref := ins.Stream(bytes.NewReader(data))
	_, refErr := ref.Collect()
	s := ins.Stream(bytes.NewReader(data))
	_, err := s.Schema()
	sameError(t, "Schema", refErr, err)
	if !reflect.DeepEqual(ref.Types(), s.Types()) {
		t.Fatalf("Schema registered types %v, Collect %v", s.Types(), ref.Types())
	}
	if ref.SkipCount() != s.SkipCount() {
		t.Fatalf("Schema skipped %d values, Collect %d", s.SkipCount(), ref.SkipCount())
	}

	ref = ins.Stream(bytes.NewReader(data))
	refStats, refErr := ref.StatsRetaining()
	s = ins.Stream(bytes.NewReader(data))
	stats, err := s.Stats()
	sameError(t, "Stats", refErr, err)
	if !reflect.DeepEqual(refStats, stats) {
		t.Fatalf("Stats gave %+v, keeping every value %+v", stats, refStats)
	}
	if !reflect.DeepEqual(ref.Types(), s.Types()) {
		t.Fatalf("Stats registered types %v, keeping every value %v", s.Types(), ref.Types())
	}
}

// sameError fails t unless err, from the pass named pass, is the error want
// is: both nil, or the same text, which gives the message, offset, path and
// cause.
func sameError(t *testing.T, pass string, want, err error) {
	t.Helper()
	switch {
	case want == nil && err == nil:
	case want == nil || err == nil:
		t.Fatalf("%s returned error %v, keeping every value %v", pass, err, want)
	case want.Error() != err.Error():
		t.Fatalf("%s returned error %q, keeping every value %q", pass, err, want)
	}
}
