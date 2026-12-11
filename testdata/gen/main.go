// Command gen regenerates the gob fixtures in the parent testdata directory
// and holds the differential tests of gobspect's opaque decoders against the
// real types they decode. It is a separate module so that gobspect itself
// never depends on github.com/google/uuid or github.com/shopspring/decimal.
//
// From the repository root:
//
//	go generate          # or: go -C testdata/gen run .
//	go -C testdata/gen test ./...
//
// The output is deterministic: running it twice writes identical files.
package main

import (
	"bytes"
	"cmp"
	"encoding/gob"
	"flag"
	"fmt"
	"log"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/codepuke/gobspect"
	"github.com/shopspring/decimal"
)

// Types used in fixtures. Their names, qualified by package main, are part
// of the fixtures, so do not rename them.

type SimpleStruct struct {
	A int
	B string
}

type NestedStruct struct {
	X SimpleStruct
	Y float64
}

type SparseStruct struct {
	A int
	B int
	C int
}

type IntSlice []int

type StringIntMap map[string]int

type IntArray [3]int

type Animal any

type Dog struct {
	Name  string
	Breed string
}

type Cat struct {
	Name   string
	Indoor bool
}

type AnimalHolder struct {
	Pet Animal
}

func main() {
	out := flag.String("out", "..", "directory to write the fixtures to")
	flag.Parse()
	if err := generate(*out); err != nil {
		log.Fatal(err)
	}
}

// generate writes every fixture to dir. gob numbers types and caches their
// names for the whole process, in the order it first encodes them, so the
// order of the fixtures below is part of their bytes: append new ones at the
// end. (Encoding a type through a top-level pointer also blanks its name for
// every later encoding; the time.Time values come before anything could.)
func generate(dir string) error {
	// gob.Register would name these by their package path, which is "main"
	// under go run but the module path under go test.
	gob.RegisterName("main.Dog", Dog{})
	gob.RegisterName("main.Cat", Cat{})
	gob.Register(decimal.Decimal{})

	fixtures := []struct {
		file   string
		values []any
	}{
		// Primitives
		{"int_positive.gob", []any{42}},
		{"int_negative.gob", []any{-42}},
		{"int_zero.gob", []any{0}},
		{"string_ascii.gob", []any{"hello world"}},
		{"string_unicode.gob", []any{"日本語テスト"}},
		{"bool_true.gob", []any{true}},
		{"bool_false.gob", []any{false}},
		{"float64.gob", []any{3.14159}},
		{"bytes_data.gob", []any{[]byte{0xDE, 0xAD, 0xBE, 0xEF}}},

		// Structs
		{"struct_simple.gob", []any{SimpleStruct{A: 1, B: "two"}}},
		{"struct_nested.gob", []any{NestedStruct{X: SimpleStruct{A: 1, B: "inner"}, Y: 2.5}}},
		{"struct_sparse.gob", []any{SparseStruct{A: 1, B: 0, C: 3}}}, // B omitted (zero)

		// Collections
		{"slice_int.gob", []any{IntSlice{1, 2, 3, 4, 5}}},
		{"map_string_int.gob", []any{StringIntMap{"foo": 1, "bar": 2}}},
		{"array_int.gob", []any{IntArray{10, 20, 30}}},

		// Interfaces
		{"interface_dog.gob", []any{AnimalHolder{Pet: Dog{Name: "Rex", Breed: "Shepherd"}}}},
		{"interface_nil.gob", []any{AnimalHolder{Pet: nil}}},

		// Opaque types (GobEncoder / BinaryMarshaler)
		{"time_utc.gob", []any{time.Date(2024, 6, 1, 12, 0, 0, 123456789, time.UTC)}},
		{"time_tz.gob", []any{time.Date(2024, 1, 15, 9, 30, 0, 0, time.FixedZone("CST", -6*3600))}},
		{"bigint_positive.gob", []any{big.NewInt(123456789)}},
		{"bigint_negative.gob", []any{big.NewInt(-99999)}},
		{"bigint_zero.gob", []any{big.NewInt(0)}},
		{"bigfloat.gob", []any{big.NewFloat(3.14159265358979323846)}},
		{"bigrat.gob", []any{big.NewRat(355, 113)}},

		// Multi-value stream
		{"multi_value.gob", []any{
			SimpleStruct{A: 1, B: "first"},
			SimpleStruct{A: 2, B: "second"},
			SimpleStruct{A: 3, B: "third"},
		}},

		// A top-level interface value: a pointer to an interface variable.
		{"decimal_interface.gob", []any{new(any(decimal.RequireFromString("123.45")))}},
	}
	for _, f := range fixtures {
		data, err := encode(f.values...)
		if err != nil {
			return fmt.Errorf("encoding %s: %w", f.file, err)
		}
		if err := os.WriteFile(filepath.Join(dir, f.file), data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// encode gob-encodes values into one stream. A map value is encoded with its
// entries in key order.
func encode(values ...any) ([]byte, error) {
	if len(values) == 1 {
		if m, ok := values[0].(StringIntMap); ok {
			return encodeSortedMap(m)
		}
	}
	return encodeAll(values...)
}

// encodeAll gob-encodes values into one stream.
func encodeAll(values ...any) ([]byte, error) {
	var buf bytes.Buffer
	enc := gob.NewEncoder(&buf)
	for _, v := range values {
		if err := enc.Encode(v); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

// encodeSortedMap encodes m with its entries in key order. gob writes map
// entries in Go's randomized iteration order and offers no way to sort
// them, so encode until an attempt comes out sorted.
func encodeSortedMap(m StringIntMap) ([]byte, error) {
	for range 1000 {
		data, err := encodeAll(m)
		if err != nil {
			return nil, err
		}
		vals, err := gobspect.New().Stream(bytes.NewReader(data)).Collect()
		if err != nil {
			return nil, err
		}
		mv := vals[0].(gobspect.MapValue)
		if slices.IsSortedFunc(mv.Entries, func(a, b gobspect.MapEntry) int {
			return cmp.Compare(a.Key.(gobspect.StringValue).V, b.Key.(gobspect.StringValue).V)
		}) {
			return data, nil
		}
	}
	return nil, fmt.Errorf("no sorted encoding of a %d-entry map in 1000 attempts", len(m))
}
