package main

import (
	"bytes"
	"encoding/gob"
	"errors"
	"flag"
	"io"
	"math"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/codepuke/gobspect"
	"github.com/codepuke/gobspect/gq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFlagValidation(t *testing.T) {
	// Create a dummy gob file for tests that don't fail early.
	tmpFile, err := os.CreateTemp("", "test.gob")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(tmpFile.Name())
	tmpFile.Close()

	tests := []struct {
		name         string
		args         []string
		wantExit     int
		wantStderr   []string
		wantNoStderr []string
	}{
		{
			name:       "schema with query",
			args:       []string{"-schema", "-f", tmpFile.Name(), ".Foo"},
			wantExit:   2,
			wantStderr: []string{"gq: query expression has no effect with -schema"},
		},
		{
			name:       "types with query",
			args:       []string{"-types", "-f", tmpFile.Name(), ".Foo"},
			wantExit:   2,
			wantStderr: []string{"gq: query expression has no effect with -types"},
		},
		{
			name:       "schema with format json",
			args:       []string{"-schema", "-format", "json", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: -format has no effect with -schema"},
		},
		{
			name:       "schema with index",
			args:       []string{"-schema", "-index", "0", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: -index has no effect with -schema"},
		},
		{
			name:       "color and no-color",
			args:       []string{"-color", "-no-color", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: cannot use -color and -no-color together"},
		},
		{
			name:       "compact with csv",
			args:       []string{"-compact", "-format", "csv", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: -compact has no effect with -format csv"},
		},
		{
			name:       "raw with json",
			args:       []string{"-r", "-format", "json", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: -r has no effect with -format json"},
		},
		{
			name:       "types with sort",
			args:       []string{"-types", "-sort", "Name", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: -sort has no effect with -types"},
		},
		{
			name:       "schema with time-format",
			args:       []string{"-schema", "-time-format", "2006-01-02", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: -time-format has no effect with -schema"},
		},
		{
			// The layout changes only how a time renders; filters and
			// aggregation never read that text.
			name:       "count with time-format",
			args:       []string{"-count", "-time-format", "2006-01-02", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: -time-format has no effect with -count"},
		},
		{
			name:       "sum with time-format",
			args:       []string{"-sum", "X", "-time-format", "2006", "-f", tmpFile.Name(), ".Items.*"},
			wantExit:   2,
			wantStderr: []string{"gq: -time-format has no effect with -sum"},
		},
		{
			name:       "conflicting aggregation flags",
			args:       []string{"-count", "-sum", "Score", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: aggregation flags -count, -sum are mutually exclusive"},
		},
		{
			name:       "min and max together",
			args:       []string{"-min", "X", "-max", "Y", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: aggregation flags -min, -max are mutually exclusive"},
		},
		{
			name:       "diff with schema",
			args:       []string{"-diff", "other.gob", "-schema", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"select conflicting modes; use one"},
		},
		{
			name:       "stats with count",
			args:       []string{"-stats", "-count", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"select conflicting modes; use one"},
		},
		{
			name:       "stats with csv format",
			args:       []string{"-stats", "-format", "csv", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: -format csv is not supported with -stats; use pretty or json"},
		},
		{
			name:       "diff with tsv format",
			args:       []string{"-diff", "other.gob", "-format", "tsv", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: -format tsv is not supported with -diff; use pretty, json, or jsonl"},
		},
		{
			name:       "diff with limit",
			args:       []string{"-diff", "other.gob", "-limit", "3", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: -limit has no effect with -diff"},
		},
		{
			name:       "stats with sort",
			args:       []string{"-stats", "-sort", "Name", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: -sort has no effect with -stats"},
		},
		{
			name:       "aggregate with index",
			args:       []string{"-sum", "Score", "-index", "0", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: -index has no effect with -sum"},
		},
		{
			name:       "sort-desc without sort",
			args:       []string{"-sort-desc", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: -sort-desc has no effect without -sort"},
		},
		{
			name:       "schema-format without schema",
			args:       []string{"-schema-format", "json", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: -schema-format has no effect without -schema"},
		},
		{
			name:       "negative max-bytes",
			args:       []string{"-max-bytes", "-1", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: -max-bytes must be non-negative"},
		},
		{
			name:       "bad nonfinite value",
			args:       []string{"-nonfinite", "nan", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{`gq: unknown -nonfinite value "nan"; use strings or null`},
		},
		{
			name:       "nonfinite with pretty format",
			args:       []string{"-nonfinite", "null", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: -nonfinite has no effect with -format pretty"},
		},
		{
			name:       "bad large-ints value",
			args:       []string{"-large-ints", "bigint", "-format", "json", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{`gq: unknown -large-ints value "bigint"; use numbers or strings`},
		},
		{
			name:       "large-ints with csv format",
			args:       []string{"-large-ints", "strings", "-format", "csv", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: -large-ints has no effect with -format csv"},
		},
		{
			name:       "large-ints with diff",
			args:       []string{"-large-ints", "strings", "-diff", tmpFile.Name(), "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: -large-ints has no effect with -diff"},
		},
		{
			name:       "color with csv",
			args:       []string{"-color", "-format", "csv", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: -color has no effect with -format csv"},
		},
		{
			name:       "color with json",
			args:       []string{"-color", "-format", "json", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: -color has no effect with -format json"},
		},
		{
			name:       "color with types",
			args:       []string{"-types", "-color", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: -color has no effect with -types"},
		},
		{
			name:       "color with stats",
			args:       []string{"-stats", "-color", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: -color has no effect with -stats"},
		},
		{
			name:       "color with json schema",
			args:       []string{"-schema", "-schema-format", "json", "-color", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: -color has no effect with -schema-format json"},
		},
		{
			name:       "color with json diff",
			args:       []string{"-diff", "other.gob", "-format", "json", "-color", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: -color has no effect with -format json"},
		},
		{
			name:       "color with aggregation",
			args:       []string{"-count", "-color", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: -color has no effect with -count"},
		},
		{
			name:       "no-headers with pretty",
			args:       []string{"-no-headers", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: -no-headers has no effect with -format pretty"},
		},
		{
			name:       "hetero with pretty",
			args:       []string{"-hetero", "union", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: -hetero has no effect with -format pretty"},
		},
		{
			name:       "hetero with jsonl",
			args:       []string{"-hetero", "partition", "-format", "jsonl", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: -hetero has no effect with -format jsonl"},
		},
		{
			name:       "bytes with json",
			args:       []string{"-bytes", "literal", "-max-bytes", "1", "-format", "json", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: -bytes has no effect with -format json"},
		},
		{
			name:       "max-bytes with jsonl",
			args:       []string{"-max-bytes", "1", "-format", "jsonl", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: -max-bytes has no effect with -format jsonl"},
		},
		{
			name:       "null-on-miss without query",
			args:       []string{"-null-on-miss", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: -null-on-miss has no effect without a query expression"},
		},
		{
			name:       "compact with jsonl explains",
			args:       []string{"-compact", "-format", "jsonl", "-f", tmpFile.Name()},
			wantExit:   2,
			wantStderr: []string{"gq: -compact has no effect with -format jsonl (jsonl is always compact)"},
		},
		{
			name:       "bad schema-format rejected before reading input",
			args:       []string{"-schema", "-schema-format", "yaml", "-f", "does-not-exist.gob"},
			wantExit:   2,
			wantStderr: []string{`gq: unknown -schema-format value "yaml"; use go or json`},
		},
		{
			name:         "color with pretty is allowed",
			args:         []string{"-color", "-f", tmpFile.Name()},
			wantExit:     0,
			wantNoStderr: []string{"has no effect"},
		},
		{
			name:         "color with go schema is allowed",
			args:         []string{"-schema", "-color", "-f", tmpFile.Name()},
			wantExit:     0,
			wantNoStderr: []string{"has no effect"},
		},
		{
			name:         "no-color is accepted everywhere",
			args:         []string{"-types", "-no-color", "-f", tmpFile.Name()},
			wantExit:     0,
			wantNoStderr: []string{"has no effect"},
		},
		{
			name:         "tabular flags with tsv are allowed",
			args:         []string{"-format", "tsv", "-no-headers", "-hetero", "union", "-bytes", "base64", "-max-bytes", "8", "-f", tmpFile.Name()},
			wantExit:     0,
			wantNoStderr: []string{"has no effect"},
		},
		{
			name:         "stats with json format is allowed",
			args:         []string{"-stats", "-format", "json", "-f", tmpFile.Name()},
			wantExit:     0,
			wantNoStderr: []string{"has no effect", "not supported"},
		},
		{
			name:         "aggregate with query is allowed",
			args:         []string{"-count", "-f", tmpFile.Name(), ".Foo"},
			wantExit:     0,
			wantNoStderr: []string{"has no effect"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stderr bytes.Buffer
			exitCode := run(tt.args, os.Stdin, io.Discard, &stderr)

			if exitCode != tt.wantExit {
				t.Errorf("exit code = %d, want %d", exitCode, tt.wantExit)
			}

			stderrStr := stderr.String()
			for _, want := range tt.wantStderr {
				if !strings.Contains(stderrStr, want) {
					t.Errorf("stderr does not contain %q\nGot:\n%s", want, stderrStr)
				}
			}
			for _, unwant := range tt.wantNoStderr {
				if strings.Contains(stderrStr, unwant) {
					t.Errorf("stderr unexpectedly contains %q\nGot:\n%s", unwant, stderrStr)
				}
			}
		})
	}
}

// TestFlagTablesCoverEveryFlag guards the validation tables: every defined
// flag must be either universal or scoped, so a new flag cannot slip past
// the "never silently ignore a flag" check.
func TestFlagTablesCoverEveryFlag(t *testing.T) {
	var defined []string
	newFlagSet(&config{}).VisitAll(func(f *flag.Flag) {
		if f.Name != "f" { // shorthand, folded into "file"
			defined = append(defined, f.Name)
		}
	})
	slices.Sort(defined)
	assert.Equal(t, defined, slices.Sorted(slices.Values(allFlagNames)), "allFlagNames must list every flag")

	for _, name := range defined {
		_, scoped := flagScopes[name]
		universal := slices.Contains(universalFlags, name)
		assert.True(t, scoped != universal, "-%s must be exactly one of universal or scoped", name)
	}
	for name := range flagNeeds {
		assert.Contains(t, flagScopes, name, "-%s has needs but no scope", name)
	}
	for name, modes := range flagConflicts {
		for m := range modes {
			_, inScope := flagScopes[name][m]
			assert.False(t, inScope, "-%s cannot both conflict with and be scoped to %s", name, modeName(m))
		}
	}
}

// TestRun_EmptyStringFlags verifies what an empty value means for every
// string flag: a usage error wherever it would quietly stand for the flag's
// default or crash, and the result itself for an aggregation path, as
// gq.Aggregate documents.
func TestRun_EmptyStringFlags(t *testing.T) {
	t.Parallel()
	type rec struct{ N int }
	path := writeTempGob(t, rec{N: 2}, rec{N: 5})

	tests := []struct {
		flag       string
		args       []string // the rest of the command line
		wantExit   int
		wantStdout string
		wantStderr string
	}{
		{flag: "f", wantExit: exitUsage, wantStderr: "gq: -f needs a file name; leave it out to read stdin\n"},
		{flag: "file", wantExit: exitUsage, wantStderr: "gq: -file needs a file name; leave it out to read stdin\n"},
		{flag: "diff", args: []string{"-f", path}, wantExit: exitUsage, wantStderr: "gq: -diff needs a file name\n"},
		{flag: "time-format", args: []string{"-f", path}, wantExit: exitUsage, wantStderr: "gq: -time-format needs a layout, such as 2006-01-02\n"},
		{flag: "sort", args: []string{"-f", path}, wantExit: exitUsage, wantStderr: "gq: sort keys must not be empty\n"},
		{flag: "sort", args: []string{"-sort-desc", "-f", path}, wantExit: exitUsage, wantStderr: "gq: sort keys must not be empty\n"},
		{flag: "format", args: []string{"-f", path}, wantExit: exitUsage, wantStderr: `gq: unknown -format value ""; use pretty, json, jsonl, csv, or tsv` + "\n"},
		{flag: "schema-format", args: []string{"-schema", "-f", path}, wantExit: exitUsage, wantStderr: `gq: unknown -schema-format value ""; use go or json` + "\n"},
		{flag: "bytes", args: []string{"-f", path}, wantExit: exitUsage, wantStderr: `gq: unknown -bytes value ""; use hex, base64, or literal` + "\n"},
		{flag: "hetero", args: []string{"-format", "csv", "-f", path}, wantExit: exitUsage, wantStderr: `gq: unknown -hetero value ""; use first, reject, union, or partition` + "\n"},
		{flag: "nonfinite", args: []string{"-format", "json", "-f", path}, wantExit: exitUsage, wantStderr: `gq: unknown -nonfinite value ""; use strings or null` + "\n"},
		{flag: "large-ints", args: []string{"-format", "json", "-f", path}, wantExit: exitUsage, wantStderr: `gq: unknown -large-ints value ""; use numbers or strings` + "\n"},
		{flag: "sum", args: []string{"-f", path, ".N"}, wantStdout: "7\n"},
		{flag: "min", args: []string{"-f", path, ".N"}, wantStdout: "2\n"},
		{flag: "max", args: []string{"-f", path, ".N"}, wantStdout: "5\n"},
		{flag: "avg", args: []string{"-f", path, ".N"}, wantStdout: "3.5\n"},
	}

	t.Run("every string flag is covered", func(t *testing.T) {
		covered := map[string]bool{}
		for _, tt := range tests {
			covered[tt.flag] = true
		}
		newFlagSet(&config{}).VisitAll(func(f *flag.Flag) {
			if _, ok := f.Value.(flag.Getter).Get().(string); ok {
				assert.True(t, covered[f.Name], "-%s takes a string; add its empty value to the table", f.Name)
			}
		})
	})
	for _, tt := range tests {
		args := append([]string{"-" + tt.flag, ""}, tt.args...)
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			t.Parallel()
			var stdout, stderr bytes.Buffer
			exitCode := run(args, strings.NewReader(""), &stdout, &stderr)

			assert.Equal(t, tt.wantExit, exitCode, "stderr: %s", stderr.String())
			assert.Equal(t, tt.wantStdout, stdout.String())
			assert.Equal(t, tt.wantStderr, stderr.String())
		})
	}
}

// TestPrintValue_ColorProducesANSI verifies that when color is enabled, the
// render path produces output containing ANSI escape codes via
// gobspect.WithColor(gobspect.ANSIColorScheme). (The rendering itself lives
// in the gq package since the v0.3.1 extraction; this pins the wiring the gq
// command hands it.)
func TestPrintValue_ColorProducesANSI(t *testing.T) {
	type sample struct {
		Name  string
		Count int
	}

	// Encode a sample struct to a gob buffer.
	var buf bytes.Buffer
	enc := gob.NewEncoder(&buf)
	if err := enc.Encode(sample{Name: "hello", Count: 42}); err != nil {
		t.Fatalf("gob encode: %v", err)
	}

	// Decode it with gobspect.
	ins := gobspect.New()
	vals, err := ins.Stream(&buf).Collect()
	if err != nil {
		t.Fatalf("gobspect collect: %v", err)
	}
	if len(vals) == 0 {
		t.Fatal("no values decoded")
	}

	fmtOpts := []gobspect.FormatOption{
		gobspect.WithBytesFormat(gobspect.BytesHex),
		gobspect.WithMaxBytes(64),
	}

	var out bytes.Buffer
	err = gq.Render(&out, vals[0], gq.RenderOptions{
		Format:        gq.FormatPretty,
		Color:         true,
		FormatOptions: fmtOpts,
	})
	if err != nil {
		t.Fatalf("render: %v", err)
	}

	got := out.String()
	const ansiEsc = "\x1b["
	if !strings.Contains(got, ansiEsc) {
		t.Errorf("expected ANSI escape codes in output, got:\n%s", got)
	}
}

// — Pipe error tests —————————————————————————————————————————————————————————

// errorWriter is an io.Writer that accepts limit bytes, then fails with err,
// the way a pipe fails once its reader has gone.
type errorWriter struct {
	limit  int
	n      int
	err    error
	writes int
}

func (ew *errorWriter) Write(p []byte) (int, error) {
	ew.writes++
	remaining := ew.limit - ew.n
	if len(p) > remaining {
		ew.n += remaining
		return remaining, ew.err
	}
	ew.n += len(p)
	return len(p), nil
}

// gobStream encodes n copies of v and returns the bytes.
func gobStream(t *testing.T, v any, n int) io.Reader {
	t.Helper()
	var buf bytes.Buffer
	enc := gob.NewEncoder(&buf)
	for range n {
		if err := enc.Encode(v); err != nil {
			t.Fatalf("gob encode: %v", err)
		}
	}
	return &buf
}

// TestRun_BrokenPipe verifies that when stdout returns EPIPE, run() exits
// quickly with code 0 (silent, matching Unix tool convention for `head`).
func TestRun_BrokenPipe(t *testing.T) {
	type row struct{ Name string }

	// Encode many values to ensure the loop would run many iterations.
	stdin := gobStream(t, row{Name: "hello"}, 100)

	// Writer that fails immediately with EPIPE.
	brokenPipe := &errorWriter{limit: 0, err: syscall.EPIPE}

	var stderr bytes.Buffer
	exitCode := run([]string{}, stdin, brokenPipe, &stderr)

	assert.Equal(t, 0, exitCode, "EPIPE should produce exit code 0")
	assert.Empty(t, stderr.String(), "EPIPE should produce no stderr output")
}

// TestRun_OtherWriteError verifies that a non-EPIPE write error on stdout
// produces exit code 1 and a message on stderr.
func TestRun_OtherWriteError(t *testing.T) {
	type row struct{ Name string }

	stdin := gobStream(t, row{Name: "hello"}, 5)

	// Writer that fails after a few bytes with a non-EPIPE error.
	badWriter := &errorWriter{limit: 5, err: io.ErrClosedPipe}

	var stderr bytes.Buffer
	exitCode := run([]string{}, stdin, badWriter, &stderr)

	assert.Equal(t, 1, exitCode, "non-EPIPE write error should produce exit code 1")
	assert.NotEmpty(t, stderr.String(), "non-EPIPE error should produce stderr message")
}

// TestRun_WriteErrorsSetExitCode verifies that every output path reports a
// failed stdout write exactly once and exits 1, while a broken pipe exits 0
// silently. -count and csv/tsv used to exit 0 on a write error, and a full
// csv run printed the error twice.
func TestRun_WriteErrorsSetExitCode(t *testing.T) {
	type rec struct {
		Name  string
		Score int
	}
	diskFull := errors.New("disk full")

	tests := []struct {
		name string
		args []string
	}{
		{name: "pretty", args: nil},
		{name: "json", args: []string{"-format", "json"}},
		{name: "jsonl", args: []string{"-format", "jsonl"}},
		{name: "csv", args: []string{"-format", "csv"}},
		{name: "tsv", args: []string{"-format", "tsv"}},
		{name: "csv union", args: []string{"-format", "csv", "-hetero", "union"}},
		{name: "count", args: []string{"-count"}},
		{name: "sum", args: []string{"-sum", "Score"}},
		{name: "min", args: []string{"-min", "Score"}},
		{name: "max", args: []string{"-max", "Score"}},
		{name: "avg", args: []string{"-avg", "Score"}},
		{name: "schema", args: []string{"-schema"}},
		{name: "types", args: []string{"-types"}},
		{name: "stats", args: []string{"-stats"}},
		{name: "null on miss", args: []string{"-null-on-miss", ".Missing"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raw := gobEncodeValues(t, rec{Name: "a", Score: 1}, rec{Name: "b", Score: 2})
			var stderr bytes.Buffer
			exitCode := run(tt.args, raw, &errorWriter{err: diskFull}, &stderr)
			assert.Equal(t, 1, exitCode)
			assert.Equal(t, "gq: disk full\n", stderr.String(), "reported exactly once")
		})
		t.Run(tt.name+" broken pipe", func(t *testing.T) {
			raw := gobEncodeValues(t, rec{Name: "a", Score: 1}, rec{Name: "b", Score: 2})
			var stderr bytes.Buffer
			exitCode := run(tt.args, raw, &errorWriter{err: syscall.EPIPE}, &stderr)
			assert.Equal(t, 0, exitCode)
			assert.Empty(t, stderr.String())
		})
	}
}

// TestRun_DecodeErrorAndWriteErrorBothReported verifies a decode error is
// not swallowed when the final flush of a table also fails.
func TestRun_DecodeErrorAndWriteErrorBothReported(t *testing.T) {
	// Enough union rows that flushing the table overflows the stdout
	// buffer, so the table flush itself sees the write error.
	raw := gobStream(t, testPerson{Name: strings.Repeat("a", 100)}, 2000).(*bytes.Buffer).Bytes()
	truncated := raw[:len(raw)-2]

	for _, w := range []struct {
		name string
		err  error
		want string
	}{
		{name: "disk full", err: errors.New("disk full"), want: "gq: disk full\n"},
		{name: "broken pipe", err: syscall.EPIPE},
	} {
		t.Run(w.name, func(t *testing.T) {
			var stderr bytes.Buffer
			exitCode := run([]string{"-format", "csv", "-hetero", "union"}, bytes.NewReader(truncated),
				&errorWriter{err: w.err}, &stderr)
			assert.Equal(t, 1, exitCode)
			assert.Contains(t, stderr.String(), "gq: ", "the decode error is reported")
			assert.Equal(t, 1+strings.Count(w.want, "\n"), strings.Count(stderr.String(), "\n"), "stderr: %s", stderr.String())
			assert.Contains(t, stderr.String(), w.want)
		})
	}
}

// TestRun_OutputIsBuffered verifies pretty output reaches stdout in a few
// large writes rather than one or more writes per value.
func TestRun_OutputIsBuffered(t *testing.T) {
	type rec struct{ Name string }
	raw := gobStream(t, rec{Name: "hello"}, 5000)
	w := &errorWriter{limit: math.MaxInt}

	var stderr bytes.Buffer
	exitCode := run(nil, raw, w, &stderr)

	require.Equal(t, 0, exitCode, "stderr: %s", stderr.String())
	assert.Greater(t, w.n, 5000*10, "all values written")
	assert.LessOrEqual(t, w.writes, w.n/(32<<10)+1, "output must be written in large chunks")
}

// TestRun_EarlyTerminationOnBrokenPipe verifies that once stdout fails, gq
// stops decoding instead of draining the rest of the input.
func TestRun_EarlyTerminationOnBrokenPipe(t *testing.T) {
	type item struct{ Value string }

	// Many top-level values, so the input is read lazily as output is
	// produced, and far more output than one buffer flush.
	raw := gobStream(t, item{Value: strings.Repeat("x", 100)}, 20000).(*bytes.Buffer).Bytes()
	in := &countingReader{r: bytes.NewReader(raw)}
	brokenPipe := &errorWriter{limit: 10, err: syscall.EPIPE}

	var stderr bytes.Buffer
	exitCode := run(nil, in, brokenPipe, &stderr)

	// EPIPE: should exit 0 silently.
	assert.Equal(t, 0, exitCode)
	assert.Empty(t, stderr.String())
	assert.Equal(t, 1, brokenPipe.writes, "no write after the first failure")
	assert.Less(t, in.n, len(raw)/2, "decoding must stop soon after the pipe breaks")
}

// countingReader counts the bytes read through it.
type countingReader struct {
	r io.Reader
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

// gobEncodeToFile encodes v as gob into a temp file and returns the file path.
// The caller is responsible for removing the file.
func gobEncodeToFile(t *testing.T, v any) string {
	t.Helper()
	f, err := os.CreateTemp("", "*.gob")
	require.NoError(t, err, "creating temp file")
	enc := gob.NewEncoder(f)
	require.NoError(t, enc.Encode(v), "encoding gob")
	require.NoError(t, f.Close(), "closing temp file")
	return f.Name()
}

// TestRun_ExplicitFile verifies that -f reads from the given file rather than stdin.
func TestRun_ExplicitFile(t *testing.T) {
	type sample struct{ Field string }

	path := gobEncodeToFile(t, sample{Field: "from-file"})
	defer os.Remove(path)

	// Stdin contains a different value — if -f is honoured, it should not be read.
	stdinData := gobStream(t, sample{Field: "from-stdin"}, 1)

	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-f", path, ".Field"}, stdinData, &stdout, &stderr)

	assert.Equal(t, 0, exitCode, "unexpected exit code; stderr: %s", stderr.String())
	assert.Contains(t, stdout.String(), "from-file", "expected value from file")
	assert.NotContains(t, stdout.String(), "from-stdin", "should not have read stdin")
}

// TestRun_FileNotFound verifies that a missing -f argument produces exit 1 and
// an error message on stderr.
func TestRun_FileNotFound(t *testing.T) {
	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-f", "missing.gob"}, strings.NewReader(""), &stdout, &stderr)

	assert.Equal(t, 1, exitCode, "expected exit 1 for missing file")
	assert.Contains(t, stderr.String(), "missing.gob", "expected file name in error message")
}

// TestRun_QueryArgWithStdin verifies that a single positional argument is
// treated as the query expression and input is read from stdin.
func TestRun_QueryArgWithStdin(t *testing.T) {
	type sample struct{ Field string }

	stdinData := gobStream(t, sample{Field: "hello"}, 1)

	var stdout, stderr bytes.Buffer
	exitCode := run([]string{".Field"}, stdinData, &stdout, &stderr)

	assert.Equal(t, 0, exitCode, "unexpected exit code; stderr: %s", stderr.String())
	assert.Contains(t, stdout.String(), "hello", "expected field value in output")
}

// TestRun_NoOsStatAmbiguity creates a temp file whose name is also a valid
// query for the decoded struct and verifies that gq treats the positional
// argument as a query (reading from stdin), not as a file path.
func TestRun_NoOsStatAmbiguity(t *testing.T) {
	type Orders struct{ Orders string }

	// Create a temp file named "Orders" in a temp directory.
	dir := t.TempDir()
	filePath := dir + "/Orders"
	f, err := os.Create(filePath)
	require.NoError(t, err)
	f.Close()

	// Encode a struct that has an "Orders" field, put it on stdin.
	stdinData := gobStream(t, Orders{Orders: "pending"}, 1)

	var stdout, stderr bytes.Buffer
	// "Orders" names both a struct field and a file in the temp dir. gq must
	// not os.Stat positional args, so the bare name is a query, not a path.
	exitCode := run([]string{"Orders"}, stdinData, &stdout, &stderr)

	assert.Equal(t, 0, exitCode, "unexpected exit code; stderr: %s", stderr.String())
	assert.Contains(t, stdout.String(), "pending", "expected field value from stdin")
}

// TestRun_LimitOffset verifies -limit and -offset flag behavior.
func TestRun_LimitOffset(t *testing.T) {
	type row struct{ Name string }

	tests := []struct {
		name       string
		args       []string
		n          int // number of values to encode
		wantExit   int
		wantLines  int    // expected number of non-empty output lines (-1 = don't check)
		wantStderr string // substring expected in stderr (empty = none)
	}{
		{
			name:      "limit reduces output",
			args:      []string{"-limit", "3"},
			n:         5,
			wantExit:  0,
			wantLines: 3,
		},
		{
			name:      "offset skips results",
			args:      []string{"-offset", "2"},
			n:         5,
			wantExit:  0,
			wantLines: 3,
		},
		{
			name:      "limit and offset combined",
			args:      []string{"-limit", "2", "-offset", "2"},
			n:         5,
			wantExit:  0,
			wantLines: 2,
		},
		{
			name:      "limit zero means no limit",
			args:      []string{"-limit", "0"},
			n:         5,
			wantExit:  0,
			wantLines: 5,
		},
		{
			name:      "offset beyond total no error",
			args:      []string{"-offset", "10"},
			n:         3,
			wantExit:  0,
			wantLines: 0,
		},
		{
			name:       "negative limit is error",
			args:       []string{"-limit", "-1"},
			n:          1,
			wantExit:   2,
			wantStderr: "-limit must be non-negative",
		},
		{
			name:       "negative offset is error",
			args:       []string{"-offset", "-1"},
			n:          1,
			wantExit:   2,
			wantStderr: "-offset must be non-negative",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stdin := gobStream(t, row{Name: "hello"}, tt.n)
			var stdout, stderr bytes.Buffer
			exitCode := run(tt.args, stdin, &stdout, &stderr)

			assert.Equal(t, tt.wantExit, exitCode, "exit code mismatch; stderr: %s", stderr.String())

			if tt.wantStderr != "" {
				assert.Contains(t, stderr.String(), tt.wantStderr)
			} else {
				assert.Empty(t, stderr.String(), "unexpected stderr: %s", stderr.String())
			}

			if tt.wantLines >= 0 {
				// Count value occurrences (one "hello" per encoded row).
				got := strings.Count(stdout.String(), "hello")
				assert.Equal(t, tt.wantLines, got, "output value count mismatch")
			}
		})
	}
}

// TestRun_RawUnwrapsInterface verifies that -r unwraps an InterfaceValue and
// prints the inner string without quotes when the top-level value is encoded
// as an interface (any).
func TestRun_RawUnwrapsInterface(t *testing.T) {
	var buf bytes.Buffer
	enc := gob.NewEncoder(&buf)
	gob.Register("")
	var v any = "hello"
	require.NoError(t, enc.Encode(&v), "encoding interface string")

	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-r"}, &buf, &stdout, &stderr)

	assert.Equal(t, 0, exitCode, "unexpected exit code; stderr: %s", stderr.String())
	assert.Equal(t, "hello\n", stdout.String(), "expected raw string output without quotes")
}
