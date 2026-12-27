package main

import (
	"bytes"
	"compress/gzip"
	"encoding/gob"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type testPerson struct{ Name string }

func gobEncodeValues(t *testing.T, vals ...any) io.Reader {
	t.Helper()
	var buf bytes.Buffer
	enc := gob.NewEncoder(&buf)
	for _, v := range vals {
		if err := enc.Encode(v); err != nil {
			t.Fatal(err)
		}
	}
	return &buf
}

// TestRun_SortAscending verifies -sort Name produces ascending output.
func TestRun_SortAscending(t *testing.T) {
	r := gobEncodeValues(t,
		testPerson{Name: "Charlie"},
		testPerson{Name: "Alice"},
		testPerson{Name: "Bob"},
	)

	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-sort", "Name"}, r, &stdout, &stderr)

	require.Equal(t, 0, exitCode, "stderr: %s", stderr.String())
	out := stdout.String()
	posAlice := strings.Index(out, "Alice")
	posBob := strings.Index(out, "Bob")
	posCharlie := strings.Index(out, "Charlie")
	assert.Less(t, posAlice, posBob, "Alice should appear before Bob")
	assert.Less(t, posBob, posCharlie, "Bob should appear before Charlie")
}

// TestRun_SortDescending verifies -sort Name -sort-desc produces descending output.
func TestRun_SortDescending(t *testing.T) {
	r := gobEncodeValues(t,
		testPerson{Name: "Charlie"},
		testPerson{Name: "Alice"},
		testPerson{Name: "Bob"},
	)

	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-sort", "Name", "-sort-desc"}, r, &stdout, &stderr)

	require.Equal(t, 0, exitCode, "stderr: %s", stderr.String())
	out := stdout.String()
	posAlice := strings.Index(out, "Alice")
	posBob := strings.Index(out, "Bob")
	posCharlie := strings.Index(out, "Charlie")
	assert.Less(t, posCharlie, posBob, "Charlie should appear before Bob")
	assert.Less(t, posBob, posAlice, "Bob should appear before Alice")
}

// TestRun_SortFold verifies -sort-fold produces case-insensitive ordering.
func TestRun_SortFold(t *testing.T) {
	r := gobEncodeValues(t,
		testPerson{Name: "CHARLIE"},
		testPerson{Name: "alice"},
		testPerson{Name: "Bob"},
	)

	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-sort", "Name", "-sort-fold"}, r, &stdout, &stderr)

	require.Equal(t, 0, exitCode, "stderr: %s", stderr.String())
	out := stdout.String()
	posAlice := strings.Index(out, "alice")
	posBob := strings.Index(out, "Bob")
	posCharlie := strings.Index(out, "CHARLIE")
	assert.Less(t, posAlice, posBob, "alice should appear before Bob (case-insensitive)")
	assert.Less(t, posBob, posCharlie, "Bob should appear before CHARLIE (case-insensitive)")
}

// TestRun_SortModifiersWithoutSort verifies that -sort-desc without -sort is
// rejected: it would otherwise be silently ignored.
func TestRun_SortModifiersWithoutSort(t *testing.T) {
	r := gobEncodeValues(t, testPerson{Name: "Alice"})

	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-sort-desc"}, r, &stdout, &stderr)

	assert.Equal(t, 2, exitCode)
	assert.Contains(t, stderr.String(), "-sort-desc has no effect without -sort")
}

// TestRun_SortWithLimitOffset verifies -sort combined with -limit and -offset
// applies offset/limit to the sorted result set.
func TestRun_SortWithLimitOffset(t *testing.T) {
	r := gobEncodeValues(t,
		testPerson{Name: "Eve"},
		testPerson{Name: "Bob"},
		testPerson{Name: "Dave"},
		testPerson{Name: "Alice"},
		testPerson{Name: "Charlie"},
	)

	// Sorted: Alice, Bob, Charlie, Dave, Eve
	// offset=1, limit=2 → Bob, Charlie
	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-sort", "Name", "-limit", "2", "-offset", "1"}, r, &stdout, &stderr)

	require.Equal(t, 0, exitCode, "stderr: %s", stderr.String())
	out := stdout.String()
	assert.Contains(t, out, "Bob")
	assert.Contains(t, out, "Charlie")
	assert.NotContains(t, out, "Alice")
	assert.NotContains(t, out, "Dave")
	assert.NotContains(t, out, "Eve")
}

// TestRun_SortPerKeyDirection verifies the -sort Name,Score:desc syntax.
func TestRun_SortPerKeyDirection(t *testing.T) {
	type rec struct {
		Name  string
		Score int
	}
	r := gobEncodeValues(t,
		rec{Name: "Alice", Score: 10},
		rec{Name: "Bob", Score: 50},
		rec{Name: "Alice", Score: 90},
		rec{Name: "Bob", Score: 20},
	)

	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-sort", "Name,Score:desc"}, r, &stdout, &stderr)
	require.Equal(t, 0, exitCode, "stderr: %s", stderr.String())
	out := stdout.String()

	// Expected order: Alice-90, Alice-10, Bob-50, Bob-20
	a90 := strings.Index(out, "Score: 90")
	a10 := strings.Index(out, "Score: 10")
	b50 := strings.Index(out, "Score: 50")
	b20 := strings.Index(out, "Score: 20")
	require.Positive(t, a90)
	require.Positive(t, a10)
	require.Positive(t, b50)
	require.Positive(t, b20)
	assert.Less(t, a90, a10, "Alice 90 should come before Alice 10 (Score desc within Name asc)")
	assert.Less(t, a10, b50, "All Alices should come before Bobs")
	assert.Less(t, b50, b20, "Bob 50 should come before Bob 20")
}

// TestRun_PerPartitionSort verifies that -hetero partition sorts within each
// bucket and keeps buckets in arrival order.
func TestRun_PerPartitionSort(t *testing.T) {
	type a struct{ Name string }
	type b struct{ Title string }

	var buf bytes.Buffer
	enc := gob.NewEncoder(&buf)
	require.NoError(t, enc.Encode(a{Name: "Zeta"}))
	require.NoError(t, enc.Encode(a{Name: "Alpha"}))
	require.NoError(t, enc.Encode(b{Title: "Yak"}))
	require.NoError(t, enc.Encode(b{Title: "Badger"}))
	require.NoError(t, enc.Encode(a{Name: "Mike"}))

	var stdout, stderr bytes.Buffer
	exitCode := run([]string{
		"-format", "csv",
		"-hetero", "partition",
		"-sort", "Name,Title",
	}, &buf, &stdout, &stderr)
	require.Equal(t, 0, exitCode, "stderr: %s", stderr.String())

	lines := strings.Split(strings.TrimRight(stdout.String(), "\n"), "\n")
	// First partition: Name header followed by Alpha, Mike, Zeta.
	// Blank line, then Title header + Badger, Yak.
	// Lines: [0] Name [1] Alpha [2] Mike [3] Zeta [4] "" [5] Title [6] Badger [7] Yak
	require.GreaterOrEqual(t, len(lines), 8, "unexpected output:\n%s", stdout.String())
	assert.Equal(t, "Name", lines[0])
	assert.Equal(t, "Alpha", lines[1])
	assert.Equal(t, "Mike", lines[2])
	assert.Equal(t, "Zeta", lines[3])
	assert.Equal(t, "", lines[4])
	assert.Equal(t, "Title", lines[5])
	assert.Equal(t, "Badger", lines[6])
	assert.Equal(t, "Yak", lines[7])
}

// TestRun_JSONLFormat verifies that -format jsonl emits one compact JSON
// object per line, without a wrapping array.
func TestRun_JSONLFormat(t *testing.T) {
	r := gobEncodeValues(t,
		testPerson{Name: "Alice"},
		testPerson{Name: "Bob"},
	)

	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-format", "jsonl"}, r, &stdout, &stderr)
	require.Equal(t, 0, exitCode, "stderr: %s", stderr.String())
	out := stdout.String()
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	require.Len(t, lines, 2, "expected two lines for two values, got:\n%s", out)
	for _, line := range lines {
		// Each line should be valid JSON and contain the struct discriminator.
		assert.True(t, strings.HasPrefix(line, "{"), "line must start with {: %q", line)
		assert.Contains(t, line, `"kind":"struct"`, "jsonl is compact; no spaces")
	}
}

// TestRun_SchemaFormatJSON verifies -schema -schema-format json emits
// machine-readable schema output rather than Go syntax.
func TestRun_SchemaFormatJSON(t *testing.T) {
	r := gobEncodeValues(t, testPerson{Name: "Alice"})

	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-schema", "-schema-format", "json"}, r, &stdout, &stderr)
	require.Equal(t, 0, exitCode, "stderr: %s", stderr.String())
	out := stdout.String()

	// JSON output is an array of type declarations.
	assert.True(t, strings.HasPrefix(strings.TrimSpace(out), "["), "expected JSON array, got:\n%s", out)
	assert.Contains(t, out, `"name"`)
	assert.Contains(t, out, `"kind"`)
	assert.Contains(t, out, `"fields"`)
}

// TestRun_SortDropMissing verifies that -sort-drop-missing excludes records that
// lack all sort key fields.
func TestRun_SortDropMissing(t *testing.T) {
	// testRecord has both Name and Zip; encode some with Zip, some without
	// by using structs that only have a Name field for the "missing" case.
	type recordWithZip struct {
		Name string
		Zip  string
	}
	type recordNoZip struct {
		Name string
	}

	var buf bytes.Buffer
	enc := gob.NewEncoder(&buf)
	require.NoError(t, enc.Encode(recordWithZip{Name: "Alice", Zip: "10001"}))
	require.NoError(t, enc.Encode(recordNoZip{Name: "Bob"}))
	require.NoError(t, enc.Encode(recordWithZip{Name: "Charlie", Zip: "94105"}))

	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-sort", "Zip", "-sort-drop-missing"}, &buf, &stdout, &stderr)

	require.Equal(t, 0, exitCode, "stderr: %s", stderr.String())
	out := stdout.String()
	assert.Contains(t, out, "Alice")
	assert.Contains(t, out, "Charlie")
	assert.NotContains(t, out, "Bob", "Bob has no Zip field and should be excluded")
}

// TestRun_Stats verifies that -stats reports message counts, per-type
// breakdown, and field presence rates.
func TestRun_Stats(t *testing.T) {
	r := gobEncodeValues(t,
		testPerson{Name: "Alice"},
		testPerson{Name: "Bob"},
		testPerson{Name: "Charlie"},
	)

	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-stats"}, r, &stdout, &stderr)
	require.Equal(t, 0, exitCode, "stderr: %s", stderr.String())
	out := stdout.String()

	assert.Contains(t, out, "messages:")
	assert.Contains(t, out, "value messages: 3")
	assert.Contains(t, out, "by type:")
	// testPerson has a single Name field; presence should report 3/3.
	assert.Contains(t, out, "Name")
}

// TestRun_StatsJSON verifies that -stats -format json emits machine-readable
// stats output with expected top-level keys.
func TestRun_StatsJSON(t *testing.T) {
	r := gobEncodeValues(t, testPerson{Name: "Alice"}, testPerson{Name: "Bob"})

	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-stats", "-format", "json"}, r, &stdout, &stderr)
	require.Equal(t, 0, exitCode, "stderr: %s", stderr.String())
	out := stdout.String()
	assert.Contains(t, out, `"totalMessages": 3`)
	assert.Contains(t, out, `"byType"`)
	assert.Contains(t, out, `"kind": "struct"`)
	assert.Contains(t, out, `"fieldPresence"`)
}

// TestRun_TypesJSON verifies -types prints each definition with lowercase
// keys and its kind as a string, like -schema -schema-format json.
func TestRun_TypesJSON(t *testing.T) {
	r := gobEncodeValues(t, testPerson{Name: "Alice"})

	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-types"}, r, &stdout, &stderr)
	require.Equal(t, 0, exitCode, "stderr: %s", stderr.String())

	var types []map[string]any
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &types), "output: %s", stdout.String())
	require.Len(t, types, 1)
	assert.Equal(t, "testPerson", types[0]["name"])
	assert.Equal(t, "struct", types[0]["kind"])
	assert.Equal(t, []any{map[string]any{"name": "Name", "typeId": float64(6)}}, types[0]["fields"])
}

// TestRun_Diff verifies that -diff reports changes between two gob files and
// exits with code 1 when differences exist.
func TestRun_Diff(t *testing.T) {
	// Left file.
	leftBuf := encodeStream(t, testPerson{Name: "Alice"}, testPerson{Name: "Bob"})
	// Right file (differs on position 1).
	rightPath := writeTempGob(t, testPerson{Name: "Alice"}, testPerson{Name: "Bobby"})

	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-diff", rightPath}, leftBuf, &stdout, &stderr)
	assert.Equal(t, 1, exitCode, "diff with changes should exit 1; stderr: %s", stderr.String())
	out := stdout.String()
	assert.Contains(t, out, "[1]")
	assert.Contains(t, out, "Bob")
	assert.Contains(t, out, "Bobby")
}

// TestRun_DiffNoChanges verifies that -diff returns code 0 when the two
// streams are identical, and prints the "no differences" marker.
func TestRun_DiffNoChanges(t *testing.T) {
	leftBuf := encodeStream(t, testPerson{Name: "Alice"})
	rightPath := writeTempGob(t, testPerson{Name: "Alice"})

	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-diff", rightPath}, leftBuf, &stdout, &stderr)
	assert.Equal(t, 0, exitCode)
	assert.Contains(t, stdout.String(), "no differences")
}

// TestRun_DiffDirection pins the documented reading of
// "gq -diff old.gob -f new.gob": the -diff file is the before side and the
// main input the after side, so a field dropped in new.gob is a removal.
func TestRun_DiffDirection(t *testing.T) {
	// Two versions of one type: v2 dropped Age and added Email.
	oldPath := func() string {
		type Person struct {
			Name string
			Age  int
		}
		return writeTempGob(t, Person{Name: "Ann", Age: 41})
	}()
	newPath := func() string {
		type Person struct {
			Name  string
			Email string
		}
		return writeTempGob(t, Person{Name: "Ann", Email: "ann@example.com"})
	}()

	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-diff", oldPath, "-f", newPath, "-no-color"}, strings.NewReader(""), &stdout, &stderr)
	require.Equal(t, 1, exitCode, "stderr: %s", stderr.String())

	out := stdout.String()
	assert.Regexp(t, `Age:\n\s+- 41\n`, out, "a field only in the old file is removed")
	assert.Regexp(t, `Email:\n\s+\+ "ann@example.com"\n`, out, "a field only in the new file is added")
}

// TestRun_DiffJSONL verifies -diff -format jsonl emits one compact line.
func TestRun_DiffJSONL(t *testing.T) {
	before := writeTempGob(t, testPerson{Name: "Alice"}, testPerson{Name: "Bob"})
	after := encodeStream(t, testPerson{Name: "Alicia"}, testPerson{Name: "Bobby"})

	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-diff", before, "-format", "jsonl"}, after, &stdout, &stderr)
	require.Equal(t, 1, exitCode, "stderr: %s", stderr.String())

	out := stdout.String()
	require.True(t, strings.HasSuffix(out, "\n"))
	assert.Equal(t, 1, strings.Count(out, "\n"), "jsonl must be a single line: %q", out)
	assert.True(t, json.Valid([]byte(out)))
	assert.Contains(t, out, `"before":`)
}

// TestRun_DiffEmptyPath verifies that an empty -diff path, as an unset
// shell variable gives, is a usage error rather than a crash, whether the
// input is a file or stdin.
func TestRun_DiffEmptyPath(t *testing.T) {
	t.Parallel()
	path := writeTempGob(t, testPerson{Name: "Alice"})

	tests := []struct {
		name  string
		args  []string
		stdin bool
	}{
		{name: "separate argument", args: []string{"-diff", "", "-f", path}},
		{name: "equals form", args: []string{"-diff=", "-f", path}},
		{name: "input on stdin", args: []string{"-diff", ""}, stdin: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var stdin io.Reader = strings.NewReader("")
			if tt.stdin {
				stdin = gobEncodeValues(t, testPerson{Name: "Alice"})
			}
			var stdout, stderr bytes.Buffer
			exitCode := run(tt.args, stdin, &stdout, &stderr)

			assert.Equal(t, exitUsage, exitCode)
			assert.Equal(t, "gq: -diff needs a file name\n", stderr.String())
			assert.Empty(t, stdout.String())
		})
	}
}

// TestRun_NilStdin verifies that a run without -f and without a stdin
// reports an error instead of crashing.
func TestRun_NilStdin(t *testing.T) {
	t.Parallel()
	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-count"}, nil, &stdout, &stderr)

	assert.Equal(t, exitFailure, exitCode)
	assert.Equal(t, "gq: no input: stdin is not available\n", stderr.String())
	assert.Empty(t, stdout.String())
}

// TestRun_DiffExitCodes pins the diff(1) convention: 0 identical, 1
// different, 2 on any error, so a failure is never mistaken for a
// difference.
func TestRun_DiffExitCodes(t *testing.T) {
	same := writeTempGob(t, testPerson{Name: "Alice"})
	corrupt := filepath.Join(t.TempDir(), "corrupt.gob")
	require.NoError(t, os.WriteFile(corrupt, []byte("\x07this is not gob"), 0o600))

	tests := []struct {
		name       string
		diffPath   string
		input      []byte
		stdout     io.Writer
		wantExit   int
		wantStderr string
	}{
		{name: "identical", diffPath: same, wantExit: 0},
		{name: "different", diffPath: writeTempGob(t, testPerson{Name: "Bob"}), wantExit: 1},
		{name: "missing diff file", diffPath: filepath.Join(t.TempDir(), "nope.gob"), wantExit: 2, wantStderr: "opening diff target"},
		{name: "corrupt diff file", diffPath: corrupt, wantExit: 2, wantStderr: "decoding diff target"},
		{name: "corrupt input", diffPath: same, input: []byte("\x07this is not gob"), wantExit: 2, wantStderr: "decoding input"},
		{name: "write error", diffPath: same, stdout: &errorWriter{err: errors.New("disk full")}, wantExit: 2, wantStderr: "disk full"},
		{name: "broken pipe, identical", diffPath: same, stdout: &errorWriter{err: syscall.EPIPE}, wantExit: 0},
		{
			name: "broken pipe, different", diffPath: writeTempGob(t, testPerson{Name: "Bob"}),
			stdout: &errorWriter{err: syscall.EPIPE}, wantExit: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := tt.input
			if input == nil {
				input = encodeStream(t, testPerson{Name: "Alice"}).Bytes()
			}
			stdout := tt.stdout
			if stdout == nil {
				stdout = io.Discard
			}
			var stderr bytes.Buffer
			exitCode := run([]string{"-diff", tt.diffPath}, bytes.NewReader(input), stdout, &stderr)
			assert.Equal(t, tt.wantExit, exitCode, "stderr: %s", stderr.String())
			if tt.wantStderr == "" {
				assert.Empty(t, stderr.String())
			} else {
				assert.Contains(t, stderr.String(), tt.wantStderr)
			}
		})
	}
}

// TestRun_Count verifies that -count reports the number of query matches.
func TestRun_Count(t *testing.T) {
	r := gobEncodeValues(t,
		testPerson{Name: "Alice"},
		testPerson{Name: "Bob"},
		testPerson{Name: "Charlie"},
	)
	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-count"}, r, &stdout, &stderr)
	require.Equal(t, 0, exitCode, "stderr: %s", stderr.String())
	assert.Equal(t, "3\n", stdout.String())
}

// TestRun_SumMinMaxAvg verifies the numeric aggregators.
func TestRun_SumMinMaxAvg(t *testing.T) {
	type rec struct{ Score int }
	raw := encodeStream(t, rec{Score: 10}, rec{Score: 20}, rec{Score: 30})

	cases := []struct {
		flag, value string
		want        string
	}{
		{"sum", "Score", "60\n"},
		{"min", "Score", "10\n"},
		{"max", "Score", "30\n"},
		{"avg", "Score", "20\n"},
	}
	for _, tc := range cases {
		t.Run(tc.flag, func(t *testing.T) {
			input := bytes.NewReader(raw.Bytes())
			var stdout, stderr bytes.Buffer
			args := []string{"-" + tc.flag, tc.value}
			exitCode := run(args, input, &stdout, &stderr)
			require.Equal(t, 0, exitCode, "stderr: %s", stderr.String())
			assert.Equal(t, tc.want, stdout.String())
		})
	}
}

// TestRun_AggregateFanOutPath verifies that an aggregation path that fans
// out, through a wildcard or recursive descent, aggregates every value it
// reaches, as matching those values with the query does.
func TestRun_AggregateFanOutPath(t *testing.T) {
	type item struct{ Price int }
	type order struct{ Items []item }
	raw := encodeStream(t,
		order{Items: []item{{1}, {10}}},
		order{Items: []item{{100}, {1000}}},
	)

	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "query fans out", args: []string{"-sum", "Price", ".Items.*"}, want: "1111\n"},
		{name: "wildcard path", args: []string{"-sum", "Items.*.Price"}, want: "1111\n"},
		{name: "recursive descent", args: []string{"-sum", "..Price"}, want: "1111\n"},
		{name: "max", args: []string{"-max", "Items.*.Price"}, want: "1000\n"},
		{name: "avg divides by the numbers", args: []string{"-avg", "..Price"}, want: "277.75\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			exitCode := run(tt.args, bytes.NewReader(raw.Bytes()), &stdout, &stderr)
			require.Equal(t, exitOK, exitCode, "stderr: %s", stderr.String())
			assert.Equal(t, tt.want, stdout.String())
		})
	}
}

// corruptStream gob-encodes one testPerson per name and breaks each value
// whose name begins with "corrupt": its string length is made to overrun
// the message, so that value fails to decode while the framing around it
// stays intact, and -skip-errors skips it.
func corruptStream(t *testing.T, names ...string) []byte {
	t.Helper()
	vals := make([]any, len(names))
	for i, n := range names {
		vals[i] = testPerson{Name: n}
	}
	stream := encodeStream(t, vals...).Bytes()
	for _, n := range names {
		if !strings.HasPrefix(n, "corrupt") {
			continue
		}
		i := bytes.Index(stream, []byte(n))
		require.Positive(t, i)
		require.Equal(t, byte(len(n)), stream[i-1], "the name's length must precede it")
		stream[i-1] = 0x7f
	}
	return stream
}

// TestRun_SkipErrorsIndex verifies that -index counts stream positions,
// skipped values included, and that naming a skipped value is an error.
func TestRun_SkipErrorsIndex(t *testing.T) {
	t.Parallel()
	stream := corruptStream(t, "a", "corrupt", "c")

	tests := []struct {
		name       string
		index      string
		wantExit   int
		wantStdout string
		wantStderr string
	}{
		{name: "after the skipped value", index: "2", wantStdout: "c\n", wantStderr: "gq: skipped 1 corrupt value\n"},
		{
			name: "the skipped value", index: "1", wantExit: exitFailure,
			wantStderr: "gq: skipped 1 corrupt value\ngq: index names a skipped value: value 1 is corrupt and was skipped\n",
		},
		{
			name: "past the end", index: "3", wantExit: exitFailure,
			wantStderr: "gq: skipped 1 corrupt value\ngq: index out of range: index 3, stream has 3 values\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var stdout, stderr bytes.Buffer
			exitCode := run([]string{"-skip-errors", "-r", "-index", tt.index, ".Name"}, bytes.NewReader(stream), &stdout, &stderr)

			assert.Equal(t, tt.wantExit, exitCode)
			assert.Equal(t, tt.wantStdout, stdout.String())
			assert.Equal(t, tt.wantStderr, stderr.String())
		})
	}
}

// TestRun_SkipErrorsWithDiff verifies that -skip-errors and -diff are a
// usage error: a skipped value would shift the pairing of the two streams.
func TestRun_SkipErrorsWithDiff(t *testing.T) {
	t.Parallel()
	before := writeTempGob(t, testPerson{Name: "a"})
	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-skip-errors", "-diff", before}, bytes.NewReader(corruptStream(t, "corrupt", "a")), &stdout, &stderr)

	assert.Equal(t, exitUsage, exitCode)
	assert.Equal(t, "gq: -skip-errors cannot be combined with -diff: a skipped value would shift the pairing\n", stderr.String())
	assert.Empty(t, stdout.String())
}

// TestRun_SkipNote verifies that every mode that reads values with
// -skip-errors reports on stderr how many it skipped, and says nothing when
// it skipped none.
func TestRun_SkipNote(t *testing.T) {
	t.Parallel()
	one := corruptStream(t, "a", "corrupt", "c")
	two := corruptStream(t, "corrupt1", "b", "corrupt2")
	intact := corruptStream(t, "a", "b", "c") // nothing to break

	modes := [][]string{
		{},
		{".Name"},
		{"-format", "csv"},
		{"-count"},
		{"-schema"},
		{"-types"},
		{"-stats"},
	}
	for _, mode := range modes {
		t.Run(strings.Join(append([]string{"gq"}, mode...), " "), func(t *testing.T) {
			t.Parallel()
			args := append([]string{"-skip-errors"}, mode...)
			for _, tc := range []struct {
				stream []byte
				want   string
			}{
				{one, "gq: skipped 1 corrupt value\n"},
				{two, "gq: skipped 2 corrupt values\n"},
				{intact, ""},
			} {
				var stderr bytes.Buffer
				exitCode := run(args, bytes.NewReader(tc.stream), io.Discard, &stderr)
				require.Equal(t, exitOK, exitCode, "stderr: %s", stderr.String())
				assert.Equal(t, tc.want, stderr.String())
			}
		})
	}
}

// encodeStream mirrors the helper used elsewhere but kept local since main_test
// already imports encoding/gob.
func encodeStream(t *testing.T, vals ...any) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	enc := gob.NewEncoder(&buf)
	for _, v := range vals {
		require.NoError(t, enc.Encode(v))
	}
	return &buf
}

// writeTempGob encodes vals to a temp .gob file and returns its path; the
// file is cleaned up automatically via t.TempDir.
func writeTempGob(t *testing.T, vals ...any) string {
	t.Helper()
	dir := t.TempDir()
	path := dir + "/data.gob"
	buf := encodeStream(t, vals...)
	require.NoError(t, os.WriteFile(path, buf.Bytes(), 0o600))
	return path
}

// TestRun_DiffColor verifies that -diff output honors -color by wrapping
// additions green and removals red.
func TestRun_DiffColor(t *testing.T) {
	leftBuf := encodeStream(t, testPerson{Name: "Alice"})
	rightPath := writeTempGob(t, testPerson{Name: "Alicia"})

	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-diff", rightPath, "-color"}, leftBuf, &stdout, &stderr)
	assert.Equal(t, 1, exitCode, "changes present; stderr: %s", stderr.String())
	out := stdout.String()
	assert.Contains(t, out, "\x1b[31m", "expected red (removed) ANSI wrapping")
	assert.Contains(t, out, "\x1b[32m", "expected green (added) ANSI wrapping")
	assert.Contains(t, out, "Alice")
	assert.Contains(t, out, "Alicia")
}

// TestRun_DiffNoColor confirms that -no-color suppresses ANSI output even on
// a terminal.
func TestRun_DiffNoColor(t *testing.T) {
	leftBuf := encodeStream(t, testPerson{Name: "Alice"})
	rightPath := writeTempGob(t, testPerson{Name: "Alicia"})

	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-diff", rightPath, "-no-color"}, leftBuf, &stdout, &stderr)
	assert.Equal(t, 1, exitCode, "stderr: %s", stderr.String())
	assert.NotContains(t, stdout.String(), "\x1b[", "-no-color must suppress ANSI escapes")
}

// TestRun_HelpExitsZero verifies that explicit -h prints usage to stdout and
// exits 0 (help is not a usage error).
func TestRun_HelpExitsZero(t *testing.T) {
	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-h"}, strings.NewReader(""), &stdout, &stderr)

	assert.Equal(t, 0, exitCode)
	assert.Contains(t, stdout.String(), "usage: gq [flags] [query]")
	assert.Contains(t, stdout.String(), "Flags may come before or after")
	assert.Contains(t, stdout.String(), "-read-limit")
	assert.Empty(t, stderr.String())
}

// TestRun_HelpWriteError verifies that -h fails when its output cannot be
// written, as gq -h > /dev/full must, while a closed pipe, as with head(1),
// is no error.
func TestRun_HelpWriteError(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		err        error
		wantExit   int
		wantStderr string
	}{
		{name: "disk full", err: syscall.ENOSPC, wantExit: exitFailure, wantStderr: "gq: no space left on device\n"},
		{name: "broken pipe", err: syscall.EPIPE, wantExit: exitOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var stderr bytes.Buffer
			exitCode := run([]string{"-h"}, strings.NewReader(""), &errorWriter{err: tt.err}, &stderr)

			assert.Equal(t, tt.wantExit, exitCode)
			assert.Equal(t, tt.wantStderr, stderr.String())
		})
	}
}

// TestRun_BadFlagExitsTwo verifies that an unknown flag prints the error,
// the usage line and a pointer to -h on stderr, not the whole flag list,
// and exits 2.
func TestRun_BadFlagExitsTwo(t *testing.T) {
	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-definitely-not-a-flag"}, strings.NewReader(""), &stdout, &stderr)

	assert.Equal(t, 2, exitCode)
	assert.Equal(t, "gq: flag provided but not defined: -definitely-not-a-flag\n"+
		"usage: gq [flags] [query]\n"+
		"run 'gq -h' for help\n", stderr.String())
	assert.Empty(t, stdout.String())
}

// TestRun_GzipFileWithoutSuffix verifies that gzip detection for -f files is
// content-based: a gzipped file works regardless of its extension.
func TestRun_GzipFileWithoutSuffix(t *testing.T) {
	var raw bytes.Buffer
	require.NoError(t, gob.NewEncoder(&raw).Encode(testPerson{Name: "Zipped"}))

	f, err := os.CreateTemp(t.TempDir(), "data.gob") // no .gz suffix
	require.NoError(t, err)
	gz := gzip.NewWriter(f)
	_, err = gz.Write(raw.Bytes())
	require.NoError(t, err)
	require.NoError(t, gz.Close())
	require.NoError(t, f.Close())

	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-f", f.Name()}, strings.NewReader(""), &stdout, &stderr)

	require.Equal(t, 0, exitCode, "stderr: %s", stderr.String())
	assert.Contains(t, stdout.String(), "Zipped")
}

type testScore struct{ ID int64 }

// TestRun_SumLargeIntsExact verifies integer aggregation stays exact above
// 2^53, where float64 accumulation would silently round.
func TestRun_SumLargeIntsExact(t *testing.T) {
	// 2^60 + 1 and 2: float64 accumulation would lose the +1.
	r := gobEncodeValues(t,
		testScore{ID: 1<<60 + 1},
		testScore{ID: 2},
	)

	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-sum", "ID"}, r, &stdout, &stderr)

	require.Equal(t, 0, exitCode, "stderr: %s", stderr.String())
	assert.Equal(t, "1152921504606846979\n", stdout.String(), "sum must be exact, not float64-rounded")
}

// TestRun_SumDegradesToFloat verifies mixed int/float aggregation produces a
// float result.
func TestRun_SumDegradesToFloat(t *testing.T) {
	type mixed struct{ V float64 }
	r := gobEncodeValues(t, mixed{V: 1.5}, mixed{V: 2})

	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-sum", "V"}, r, &stdout, &stderr)

	require.Equal(t, 0, exitCode, "stderr: %s", stderr.String())
	assert.Equal(t, "3.5\n", stdout.String())
}

// TestRun_SumFloatAtInt64Boundary verifies a float sum landing exactly on 2^63
// prints in float form end-to-end.
func TestRun_SumFloatAtInt64Boundary(t *testing.T) {
	type rec struct{ V float64 }
	r := gobEncodeValues(t, rec{V: 1 << 62}, rec{V: 1 << 62})

	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-sum", "V"}, r, &stdout, &stderr)

	require.Equal(t, 0, exitCode, "stderr: %s", stderr.String())
	assert.Equal(t, "9.223372036854776e+18\n", stdout.String())
}

// TestRun_IndexValidation verifies -index rejects values below -1.
func TestRun_IndexValidation(t *testing.T) {
	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-index", "-2"}, strings.NewReader(""), &stdout, &stderr)

	assert.Equal(t, 2, exitCode)
	assert.Contains(t, stderr.String(), "-index must be non-negative")
}

// TestRun_NonFiniteJSON verifies NaN floats serialize as strings by default
// and as null under -nonfinite null, instead of failing the document.
func TestRun_NonFiniteJSON(t *testing.T) {
	type withNaN struct{ F float64 }
	v := withNaN{F: math.NaN()}

	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-format", "json"}, gobEncodeValues(t, v), &stdout, &stderr)
	require.Equal(t, 0, exitCode, "stderr: %s", stderr.String())
	assert.Contains(t, stdout.String(), `"NaN"`)

	stdout.Reset()
	stderr.Reset()
	exitCode = run([]string{"-format", "json", "-nonfinite", "null"}, gobEncodeValues(t, v), &stdout, &stderr)
	require.Equal(t, 0, exitCode, "stderr: %s", stderr.String())
	assert.Contains(t, stdout.String(), `"v": null`)
}

// TestRun_LargeIntsJSON verifies integers beyond ±(2^53-1) are JSON numbers
// by default and decimal strings under -large-ints strings, in json and
// jsonl alike, while integers JavaScript holds exactly stay numbers.
func TestRun_LargeIntsJSON(t *testing.T) {
	type ids struct {
		Small int64
		Big   int64
		Huge  uint64
	}
	v := ids{Small: 42, Big: math.MinInt64, Huge: math.MaxUint64}

	tests := []struct {
		name string
		args []string
		want []string
	}{
		{
			name: "default numbers",
			args: []string{"-format", "jsonl", "-large-ints", "numbers"},
			want: []string{`"v":42`, `"v":-9223372036854775808`, `"v":18446744073709551615`},
		},
		{
			name: "strings jsonl",
			args: []string{"-format", "jsonl", "-large-ints", "strings"},
			want: []string{`"v":42`, `"v":"-9223372036854775808"`, `"v":"18446744073709551615"`},
		},
		{
			name: "strings json",
			args: []string{"-format", "json", "-large-ints", "strings"},
			want: []string{`"v": 42`, `"v": "-9223372036854775808"`, `"v": "18446744073709551615"`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			exitCode := run(tt.args, gobEncodeValues(t, v), &stdout, &stderr)
			require.Equal(t, 0, exitCode, "stderr: %s", stderr.String())
			for _, w := range tt.want {
				assert.Contains(t, stdout.String(), w)
			}
		})
	}
}

// TestRun_TSVIsNotQuotedCSV verifies -format tsv writes real TSV: no CSV
// quoting, and tabs, newlines and backslashes inside a cell escaped.
func TestRun_TSVIsNotQuotedCSV(t *testing.T) {
	type rec struct{ Name, Note string }
	r := gobEncodeValues(t, rec{Name: `say "hi"`, Note: "a\tb\nc\\d"})

	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-format", "tsv"}, r, &stdout, &stderr)

	require.Equal(t, 0, exitCode, "stderr: %s", stderr.String())
	assert.Equal(t, "Name\tNote\nsay \"hi\"\ta\\tb\\nc\\\\d\n", stdout.String())
}

// TestRun_IndexOutOfRange verifies an -index past the end of the stream is
// an error, not a silent exit 0 with no output.
func TestRun_IndexOutOfRange(t *testing.T) {
	for _, args := range [][]string{
		{"-index", "5"},
		{"-index", "5", "-format", "csv"},
		{"-index", "5", "-sort", "Name"},
		{"-index", "5", ".Name"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			r := gobEncodeValues(t, testPerson{Name: "Alice"}, testPerson{Name: "Bob"})
			var stdout, stderr bytes.Buffer
			exitCode := run(args, r, &stdout, &stderr)

			assert.Equal(t, 1, exitCode)
			assert.Equal(t, "gq: index out of range: index 5, stream has 2 values\n", stderr.String())
			assert.NotContains(t, stdout.String(), "Alice")
		})
	}
}

// TestRun_MinMaxSurviveSumOverflow is the sweep's repro: once the int64 sum
// of these IDs overflowed, -min and -max both printed 1600000000000000000.
func TestRun_MinMaxSurviveSumOverflow(t *testing.T) {
	var ids []any
	for i := range int64(6) {
		ids = append(ids, testScore{ID: 1600000000000000001 + i})
	}
	raw := encodeStream(t, ids...).Bytes()

	for flag, want := range map[string]string{
		"-min": "1600000000000000001\n",
		"-max": "1600000000000000006\n",
		"-sum": "9600000000000000021\n",
	} {
		t.Run(flag, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			exitCode := run([]string{flag, "ID"}, bytes.NewReader(raw), &stdout, &stderr)
			require.Equal(t, 0, exitCode, "stderr: %s", stderr.String())
			assert.Equal(t, want, stdout.String())
		})
	}
}

// TestRun_TypesEmptyStream verifies -types prints an empty JSON array, not
// null, for a stream without type definitions.
func TestRun_TypesEmptyStream(t *testing.T) {
	var stdout, stderr bytes.Buffer
	exitCode := run([]string{"-types"}, strings.NewReader(""), &stdout, &stderr)
	require.Equal(t, 0, exitCode, "stderr: %s", stderr.String())
	assert.Equal(t, "[]\n", stdout.String())
}

// heapAtEOF is a reader over a gob stream produced on the fly. When the
// stream is exhausted it runs a GC and records the live heap, which is then
// what the decoder side still retains of everything it has read.
type heapAtEOF struct {
	r        io.Reader
	liveHeap uint64
	measured bool
}

func (h *heapAtEOF) Read(p []byte) (int, error) {
	n, err := h.r.Read(p)
	if err == io.EOF && !h.measured {
		h.measured = true
		runtime.GC()
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		h.liveHeap = ms.HeapAlloc
	}
	return n, err
}

// TestRun_SchemaAndTypesDoNotRetainValues verifies -schema and -types keep
// memory flat: they used to collect every decoded value before rendering
// the type definitions (an 800 KB .gz reached 911 MB RSS).
func TestRun_SchemaAndTypesDoNotRetainValues(t *testing.T) {
	const (
		values    = 128
		valueSize = 256 << 10 // 32 MiB of string data in all
	)
	type blob struct{ S string }

	for _, mode := range []string{"-schema", "-types"} {
		t.Run(mode, func(t *testing.T) {
			pr, pw := io.Pipe()
			go func() {
				enc := gob.NewEncoder(pw)
				payload := strings.Repeat("x", valueSize)
				for range values {
					if err := enc.Encode(blob{S: payload}); err != nil {
						pw.CloseWithError(err)
						return
					}
				}
				pw.Close()
			}()
			in := &heapAtEOF{r: pr}

			var stdout, stderr bytes.Buffer
			exitCode := run([]string{mode}, in, &stdout, &stderr)

			require.Equal(t, 0, exitCode, "stderr: %s", stderr.String())
			require.True(t, in.measured)
			assert.Less(t, in.liveHeap, uint64(values*valueSize/4),
				"live heap at end of input: %d MiB", in.liveHeap>>20)
		})
	}
}

// TestRun_NullOnMiss verifies -null-on-miss prints null in the value formats
// and nothing at all in the tabular ones, exiting 0 either way.
func TestRun_NullOnMiss(t *testing.T) {
	for format, want := range map[string]string{
		"pretty": "null\n",
		"json":   "null\n",
		"jsonl":  "null\n",
		"csv":    "",
		"tsv":    "",
	} {
		t.Run(format, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			exitCode := run([]string{"-null-on-miss", "-format", format, ".Missing"},
				gobEncodeValues(t, testPerson{Name: "Alice"}), &stdout, &stderr)
			require.Equal(t, 0, exitCode, "stderr: %s", stderr.String())
			assert.Equal(t, want, stdout.String())
		})
	}
}

// TestRun_CSVSafe verifies -csv-safe neutralizes formula-looking cells in
// both tabular formats, and that output is untouched without it.
func TestRun_CSVSafe(t *testing.T) {
	type rec struct {
		Name  string
		Delta int
	}
	vals := []any{rec{Name: "=HYPERLINK(\"http://x\")", Delta: -5}, rec{Name: "@SUM(A1)", Delta: 2}}

	tests := []struct {
		args []string
		want string
	}{
		{[]string{"-format", "csv", "-csv-safe"}, "Name,Delta\n\"'=HYPERLINK(\"\"http://x\"\")\",-5\n'@SUM(A1),2\n"},
		{[]string{"-format", "tsv", "-csv-safe"}, "Name\tDelta\n'=HYPERLINK(\"http://x\")\t-5\n'@SUM(A1)\t2\n"},
		{[]string{"-format", "tsv"}, "Name\tDelta\n=HYPERLINK(\"http://x\")\t-5\n@SUM(A1)\t2\n"},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			exitCode := run(tt.args, gobEncodeValues(t, vals...), &stdout, &stderr)
			require.Equal(t, 0, exitCode, "stderr: %s", stderr.String())
			assert.Equal(t, tt.want, stdout.String())
		})
	}

	var stderr bytes.Buffer
	exitCode := run([]string{"-csv-safe"}, gobEncodeValues(t, vals...), io.Discard, &stderr)
	assert.Equal(t, 2, exitCode)
	assert.Contains(t, stderr.String(), "-csv-safe has no effect with -format pretty")
}

// TestRun_RootReadmeExamples runs the gq examples from the repository
// README. Two of them used to fail: "gq --schema data.gob" took the file
// name for a query, and ".Orders.*.ID orders.gob" passed two positionals.
func TestRun_RootReadmeExamples(t *testing.T) {
	type order struct{ ID int }
	type doc struct {
		Header map[string]string
		Orders []order
	}
	path := writeTempGob(t, doc{Header: map[string]string{"v": "1"}, Orders: []order{{ID: 7}, {ID: 9}}})

	tests := []struct {
		args  []string
		stdin bool
		want  string
	}{
		{args: []string{"-schema", "-f", path}, want: "type doc struct"},
		{args: []string{"-f", path, ".Orders.*.ID"}, want: "7\n9\n"},
		{args: []string{"-format", "json", ".Header"}, stdin: true, want: `"kind": "map"`},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			var stdin io.Reader = strings.NewReader("")
			if tt.stdin {
				f, err := os.Open(path)
				require.NoError(t, err)
				t.Cleanup(func() { f.Close() })
				stdin = f
			}
			var stdout, stderr bytes.Buffer
			exitCode := run(tt.args, stdin, &stdout, &stderr)
			require.Equal(t, 0, exitCode, "stderr: %s", stderr.String())
			assert.Contains(t, stdout.String(), tt.want)
		})
	}
}
