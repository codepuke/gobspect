package gobspect_test

import (
	"bytes"
	"encoding/gob"
	"fmt"
	"sync"
	"testing"

	"github.com/codepuke/gobspect"
)

// Types for the decode benchmarks: a record shaped like a typical log or
// export row, with strings, a map, slices of scalars and of structs, bytes and
// an interface field.
type (
	benchLine struct {
		SKU   string
		Qty   int
		Price float64
	}
	benchRecord struct {
		ID      uint64
		Name    string
		Email   string
		Active  bool
		Score   float64
		Tags    []string
		Attrs   map[string]string
		Lines   []benchLine
		Payload []byte
		Extra   any
	}
)

func init() { gob.Register(benchLine{}) }

// benchRecords is how many values the benchmark stream holds.
const benchRecords = 100_000

// benchStream returns a gob stream of benchRecords varied records, built once.
var benchStream = sync.OnceValue(func() []byte {
	var buf bytes.Buffer
	enc := gob.NewEncoder(&buf)
	for i := range benchRecords {
		r := benchRecord{
			ID:      uint64(i),
			Name:    fmt.Sprintf("customer-%d", i),
			Email:   fmt.Sprintf("user%d@example.com", i),
			Active:  i%3 != 0,
			Score:   float64(i) * 0.25,
			Tags:    []string{"alpha", "beta", fmt.Sprintf("t%d", i%17)},
			Attrs:   map[string]string{"region": "eu-west", "tier": fmt.Sprintf("t%d", i%4)},
			Lines:   []benchLine{{"SKU-1", i % 5, 9.99}, {"SKU-2", 1, 120.5}},
			Payload: bytes.Repeat([]byte{byte(i)}, 32),
		}
		if i%4 == 0 {
			r.Extra = benchLine{SKU: "extra", Qty: i}
		}
		if err := enc.Encode(r); err != nil {
			panic(err)
		}
	}
	return buf.Bytes()
})

// BenchmarkStreamValues measures decode throughput over a large stream of
// realistic records.
func BenchmarkStreamValues(b *testing.B) {
	data := benchStream()
	ins := gobspect.New()
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		n := 0
		for _, err := range ins.Stream(bytes.NewReader(data)).Values() {
			if err != nil {
				b.Fatal(err)
			}
			n++
		}
		if n != benchRecords {
			b.Fatalf("decoded %d values, want %d", n, benchRecords)
		}
	}
}

// BenchmarkStreamStats measures Stats over the same stream.
func BenchmarkStreamStats(b *testing.B) {
	data := benchStream()
	ins := gobspect.New()
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := ins.Stream(bytes.NewReader(data)).Stats(); err != nil {
			b.Fatal(err)
		}
	}
}
