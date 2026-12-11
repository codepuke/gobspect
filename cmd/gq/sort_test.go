package main

import (
	"bytes"
	"encoding/gob"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type anyHolder struct{ K any }

type zipAddr struct{ Zip string }

type addressed struct {
	Name string
	Addr zipAddr
}

type amount struct {
	N  *big.Int
	At time.Time
}

func init() {
	gob.Register(float64(0))
}

// runLines runs gq over the values and returns stdout split into lines.
func runLines(t *testing.T, args []string, vals ...any) []string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(args, gobEncodeValues(t, vals...), &stdout, &stderr)
	require.Equal(t, 0, code, "stderr: %s", stderr.String())
	return strings.Split(strings.TrimSuffix(stdout.String(), "\n"), "\n")
}

// TestRun_SortKeys covers what the sweep found -sort could not do or did
// wrong: values in an any field grouped by type name (1, 100.0, 50 and 2.5
// came out as 2.5, 100, 1, 50), opaque numbers and times ordered by their
// text (10 before 9), scalar query results left unsorted, and no way to
// name a nested field.
func TestRun_SortKeys(t *testing.T) {
	tests := []struct {
		name string
		args []string
		vals []any
		want []string
	}{
		{
			name: "any field by magnitude",
			args: []string{"-sort", ".", "-format", "csv", "-no-headers", ".K"},
			vals: []any{anyHolder{K: 1}, anyHolder{K: 100.0}, anyHolder{K: 50}, anyHolder{K: 2.5}},
			want: []string{"1", "2.5", "50", "100.0"},
		},
		{
			name: "scalar results by the whole value",
			args: []string{"-sort", ".", "-format", "csv", "-no-headers", ".Items.*"},
			vals: []any{struct{ Items []int }{Items: []int{30, 1, 200, -4}}},
			want: []string{"-4", "1", "30", "200"},
		},
		{
			name: "nested path",
			args: []string{"-sort", "Addr.Zip:desc", "-format", "csv", "-no-headers"},
			vals: []any{
				addressed{Name: "a", Addr: zipAddr{Zip: "10001"}},
				addressed{Name: "b", Addr: zipAddr{Zip: "90210"}},
				addressed{Name: "c", Addr: zipAddr{Zip: "02134"}},
			},
			want: []string{"b,(struct)", "a,(struct)", "c,(struct)"},
		},
		{
			name: "big.Int by value",
			args: []string{"-sort", ".", "-format", "csv", "-no-headers", ".N"},
			vals: []any{amount{N: big.NewInt(10)}, amount{N: big.NewInt(9)}, amount{N: big.NewInt(-100)}},
			want: []string{"-100", "9", "10"},
		},
		{
			name: "time by instant",
			args: []string{"-sort", ".", "-format", "csv", "-no-headers", ".At"},
			vals: []any{
				amount{N: big.NewInt(1), At: time.Unix(5, 5e8).UTC()},
				amount{N: big.NewInt(1), At: time.Unix(5, 0).UTC()},
			},
			want: []string{"1970-01-01T00:00:05Z", "1970-01-01T00:00:05.5Z"},
		},
		{
			name: "fold is Unicode simple case folding",
			args: []string{"-sort", "Name", "-sort-fold", "-format", "csv", "-no-headers"},
			vals: []any{testPerson{Name: "K2"}, testPerson{Name: "k1"}, testPerson{Name: "K3"}},
			want: []string{"k1", "K2", "K3"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, runLines(t, tc.args, tc.vals...))
		})
	}
}

func TestRun_SortBadKey(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"-sort", "Name["}, gobEncodeValues(t, testPerson{Name: "a"}), &stdout, &stderr)
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr.String(), `sort key "Name["`)
}
