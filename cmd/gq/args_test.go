package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSplitArgs verifies that flags are told from positional arguments as
// the flag package tells them, wherever they sit.
func TestSplitArgs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		args           []string
		wantFlags      []string
		wantPositional []string
	}{
		{
			name:           "flags before the query",
			args:           []string{"-f", "x.gob", "-r", ".Name"},
			wantFlags:      []string{"-f", "x.gob", "-r"},
			wantPositional: []string{".Name"},
		},
		{
			name:           "flags after the query",
			args:           []string{".Name", "-format", "json", "-limit=2"},
			wantFlags:      []string{"-format", "json", "-limit=2"},
			wantPositional: []string{".Name"},
		},
		{
			name:           "double-dash flag",
			args:           []string{".Name", "--format", "json"},
			wantFlags:      []string{"--format", "json"},
			wantPositional: []string{".Name"},
		},
		{
			name:           "a value flag takes the next argument whatever it looks like",
			args:           []string{".Name", "-sort", "-x", "-index", "-1"},
			wantFlags:      []string{"-sort", "-x", "-index", "-1"},
			wantPositional: []string{".Name"},
		},
		{
			name:           "a bool flag takes no value",
			args:           []string{"-r", ".Name", "-compact", "x"},
			wantFlags:      []string{"-r", "-compact"},
			wantPositional: []string{".Name", "x"},
		},
		{
			name:           "double dash ends the flags",
			args:           []string{"-r", "--", "-Name", "-format", "json"},
			wantFlags:      []string{"-r"},
			wantPositional: []string{"-Name", "-format", "json"},
		},
		{
			name:           "double dash as a flag value",
			args:           []string{"-f", "--", ".Name", "-r"},
			wantFlags:      []string{"-f", "--", "-r"},
			wantPositional: []string{".Name"},
		},
		{
			name:           "a lone dash is positional",
			args:           []string{"-", "-r"},
			wantFlags:      []string{"-r"},
			wantPositional: []string{"-"},
		},
		{
			name:           "unknown flags are kept for Parse to reject",
			args:           []string{".Name", "-bogus", "x"},
			wantFlags:      []string{"-bogus"},
			wantPositional: []string{".Name", "x"},
		},
		{
			name:      "a value flag at the end",
			args:      []string{"-format"},
			wantFlags: []string{"-format"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			flags, positional := splitArgs(newFlagSet(&config{}), tt.args)
			assert.Equal(t, tt.wantFlags, flags)
			assert.Equal(t, tt.wantPositional, positional)
		})
	}
}

// TestRun_FlagsAfterQuery verifies that flags may follow the query, as in
// jq, and that "--" makes every later argument positional.
func TestRun_FlagsAfterQuery(t *testing.T) {
	t.Parallel()
	path := writeTempGob(t, testPerson{Name: "Alice"}, testPerson{Name: "Bob"})

	tests := []struct {
		name       string
		args       []string
		wantExit   int
		wantStdout string
		wantStderr string
	}{
		{
			name:       "format after the query",
			args:       []string{"-f", path, ".Name", "-format", "jsonl"},
			wantStdout: "{\"kind\":\"string\",\"v\":\"Alice\"}\n{\"kind\":\"string\",\"v\":\"Bob\"}\n",
		},
		{
			name:       "every flag after the query",
			args:       []string{".Name", "-f", path, "-limit", "1", "-r"},
			wantStdout: "Alice\n",
		},
		{
			name:       "flags on both sides",
			args:       []string{"-offset", "1", ".Name", "-f=" + path},
			wantStdout: "\"Bob\"\n",
		},
		{
			name:       "double dash before the query",
			args:       []string{"-f", path, "-r", "--", ".Name"},
			wantStdout: "Alice\nBob\n",
		},
		{
			name:       "a flag after double dash is an argument",
			args:       []string{"-f", path, "--", ".Name", "-r"},
			wantExit:   exitUsage,
			wantStderr: "gq: too many arguments\n",
		},
		{
			name:       "a bad flag after the query",
			args:       []string{"-f", path, ".Name", "-format", "yaml"},
			wantExit:   exitUsage,
			wantStderr: "gq: unknown -format value \"yaml\"",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var stdout, stderr bytes.Buffer
			exitCode := run(tt.args, strings.NewReader(""), &stdout, &stderr)

			assert.Equal(t, tt.wantExit, exitCode, "stderr: %s", stderr.String())
			if tt.wantExit == exitOK {
				assert.Equal(t, tt.wantStdout, stdout.String())
				assert.Empty(t, stderr.String())
			} else {
				assert.Contains(t, stderr.String(), tt.wantStderr)
			}
		})
	}
}

// TestRun_ExtraArgumentNamesAFile verifies that a positional argument
// beyond the query that names an existing file is answered with the -f
// form, and any other extra argument with the usage line.
func TestRun_ExtraArgumentNamesAFile(t *testing.T) {
	t.Parallel()
	path := writeTempGob(t, testPerson{Name: "Alice"})
	const hint = "gq: pass the input with -f: gq -f FILE 'QUERY'\n"
	const tooMany = "gq: too many arguments\nusage: gq [flags] [query]\nrun 'gq -h' for help\n"

	tests := []struct {
		name       string
		args       []string
		wantStderr string
	}{
		{name: "file after the query", args: []string{".Name", path}, wantStderr: hint},
		{name: "file before the query", args: []string{path, ".Name"}, wantStderr: hint},
		{name: "file after the query and a flag", args: []string{".Name", path, "-r"}, wantStderr: hint},
		{name: "missing file", args: []string{".Name", path + ".missing"}, wantStderr: tooMany},
		{name: "directory", args: []string{".Name", filepath.Dir(path)}, wantStderr: tooMany},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var stdout, stderr bytes.Buffer
			exitCode := run(tt.args, strings.NewReader(""), &stdout, &stderr)

			assert.Equal(t, exitUsage, exitCode)
			assert.Equal(t, tt.wantStderr, stderr.String())
			assert.Empty(t, stdout.String())
		})
	}
}

// TestRun_LoneFileArgumentWithEmptyInput verifies that a lone positional
// argument naming an existing file, given no -f and an empty stdin, is
// answered with the -f form: the user meant the file as the input, and
// reading it as a query would print a count of 0 or a miss.
func TestRun_LoneFileArgumentWithEmptyInput(t *testing.T) {
	t.Parallel()
	path := writeTempGob(t, testPerson{Name: "Alice"})
	const hint = "gq: pass the input with -f: gq -f FILE 'QUERY'\n"
	emptyFile := filepath.Join(t.TempDir(), "empty")
	require.NoError(t, os.WriteFile(emptyFile, nil, 0o600))

	stdins := []struct {
		name  string
		stdin func(t *testing.T) io.Reader
	}{
		{name: "empty reader", stdin: func(*testing.T) io.Reader { return strings.NewReader("") }},
		{name: "null device", stdin: func(t *testing.T) io.Reader { return openForTest(t, os.DevNull) }},
		{name: "empty regular file", stdin: func(t *testing.T) io.Reader { return openForTest(t, emptyFile) }},
		{name: "empty pipe", stdin: func(t *testing.T) io.Reader {
			pr, pw, err := os.Pipe()
			require.NoError(t, err)
			require.NoError(t, pw.Close())
			t.Cleanup(func() { pr.Close() })
			return pr
		}},
	}
	modes := [][]string{{"-count"}, {}, {"-format", "csv"}}
	for _, in := range stdins {
		for _, mode := range modes {
			args := append(slices.Clone(mode), path)
			t.Run(in.name+"/"+strings.Join(mode, " "), func(t *testing.T) {
				t.Parallel()
				var stdout, stderr bytes.Buffer
				exitCode := run(args, in.stdin(t), &stdout, &stderr)

				assert.Equal(t, exitUsage, exitCode)
				assert.Equal(t, hint, stderr.String())
				assert.Empty(t, stdout.String())
			})
		}
	}
}

// TestRun_LoneArgumentStaysTheQuery verifies the cases the -f hint leaves
// alone: a lone positional is the query unless it names a file and the
// input is empty.
func TestRun_LoneArgumentStaysTheQuery(t *testing.T) {
	t.Parallel()
	path := writeTempGob(t, testPerson{Name: "Alice"})

	tests := []struct {
		name       string
		args       []string
		stdin      func(t *testing.T) io.Reader
		wantStdout string
	}{
		{
			name: "not a file, empty input", args: []string{"-count", ".Name"},
			stdin: func(*testing.T) io.Reader { return strings.NewReader("") }, wantStdout: "0\n",
		},
		{
			name: "a file, input on stdin", args: []string{"-count", path},
			stdin: func(t *testing.T) io.Reader { return gobEncodeValues(t, testPerson{Name: "Bob"}) }, wantStdout: "0\n",
		},
		{
			name: "a file, input with -f", args: []string{"-count", "-f", path, path},
			stdin: func(*testing.T) io.Reader { return strings.NewReader("") }, wantStdout: "0\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var stdout, stderr bytes.Buffer
			exitCode := run(tt.args, tt.stdin(t), &stdout, &stderr)

			assert.Equal(t, exitOK, exitCode, "stderr: %s", stderr.String())
			assert.Equal(t, tt.wantStdout, stdout.String())
		})
	}
}

// TestRun_FileArgumentInQuerylessMode verifies that in a mode that takes no
// query, a lone positional argument naming an existing file, with no -f, is
// answered with the -f form, whatever stdin holds: there it can only have
// been meant as the input.
func TestRun_FileArgumentInQuerylessMode(t *testing.T) {
	t.Parallel()
	path := writeTempGob(t, testPerson{Name: "Alice"})

	modes := []struct {
		args []string
		want string
	}{
		{args: []string{"-schema"}, want: "gq: pass the input with -f: gq -schema -f FILE\n"},
		{args: []string{"-types"}, want: "gq: pass the input with -f: gq -types -f FILE\n"},
		{args: []string{"-stats"}, want: "gq: pass the input with -f: gq -stats -f FILE\n"},
		{args: []string{"-diff", path}, want: "gq: pass the input with -f: gq -diff BEFORE -f FILE\n"},
	}
	stdins := []struct {
		name  string
		stdin func(t *testing.T) io.Reader
	}{
		{name: "empty stdin", stdin: func(*testing.T) io.Reader { return strings.NewReader("") }},
		{name: "a stream on stdin", stdin: func(t *testing.T) io.Reader { return gobEncodeValues(t, testPerson{Name: "Bob"}) }},
	}
	for _, mode := range modes {
		for _, in := range stdins {
			args := append(slices.Clone(mode.args), path)
			t.Run(strings.Join(mode.args[:1], " ")+"/"+in.name, func(t *testing.T) {
				t.Parallel()
				var stdout, stderr bytes.Buffer
				exitCode := run(args, in.stdin(t), &stdout, &stderr)

				assert.Equal(t, exitUsage, exitCode)
				assert.Equal(t, mode.want, stderr.String())
				assert.Empty(t, stdout.String())
			})
		}
	}

	// Otherwise the positional is a stray query, as before.
	stray := []struct {
		name string
		args []string
	}{
		{name: "not a file", args: []string{"-schema", ".Name"}},
		{name: "a file, input with -f", args: []string{"-schema", "-f", path, path}},
	}
	for _, tt := range stray {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var stdout, stderr bytes.Buffer
			exitCode := run(tt.args, strings.NewReader(""), &stdout, &stderr)

			assert.Equal(t, exitUsage, exitCode)
			assert.Equal(t, "gq: query expression has no effect with -schema\n", stderr.String())
			assert.Empty(t, stdout.String())
		})
	}
}

// openForTest opens path for reading, closing it when the test ends.
func openForTest(t *testing.T, path string) *os.File {
	t.Helper()
	f, err := os.Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { f.Close() })
	return f
}

// TestRun_NoInputOnTerminal verifies that gq refuses to wait on a stdin
// that is a terminal when no -f is given. It replaces waitsForTyping, so it
// must not run in parallel.
func TestRun_NoInputOnTerminal(t *testing.T) {
	tty, err := os.Open(os.DevNull)
	require.NoError(t, err)
	t.Cleanup(func() { tty.Close() })
	saved := waitsForTyping
	waitsForTyping = func(r io.Reader) bool { return r == tty }
	t.Cleanup(func() { waitsForTyping = saved })
	path := writeTempGob(t, testPerson{Name: "Alice"})

	tests := []struct {
		name string
		args []string
	}{
		{name: "values", args: []string{".Name"}},
		{name: "schema", args: []string{"-schema"}},
		{name: "diff", args: []string{"-diff", path}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			exitCode := run(tt.args, tty, &stdout, &stderr)

			assert.Equal(t, exitUsage, exitCode)
			assert.Equal(t, "gq: no input: pass -f FILE or pipe a gob stream\n", stderr.String())
			assert.Empty(t, stdout.String())
		})
	}

	t.Run("a file with -f", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		exitCode := run([]string{"-r", "-f", path, ".Name"}, tty, &stdout, &stderr)

		assert.Equal(t, exitOK, exitCode, "stderr: %s", stderr.String())
		assert.Equal(t, "Alice\n", stdout.String())
	})
}

// TestWaitsForTyping verifies that the null device, a regular file and a
// pipe read as streams, not as waiting for typed input. Windows has its own
// test for a console, in stdin_windows_test.go.
func TestWaitsForTyping(t *testing.T) {
	t.Parallel()
	devNull, err := os.Open(os.DevNull)
	require.NoError(t, err)
	t.Cleanup(func() { devNull.Close() })
	regular, err := os.Open(writeTempGob(t, testPerson{Name: "Alice"}))
	require.NoError(t, err)
	t.Cleanup(func() { regular.Close() })
	pr, pw, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { pr.Close(); pw.Close() })

	tests := []struct {
		name string
		r    io.Reader
	}{
		{name: "null device", r: devNull},
		{name: "regular file", r: regular},
		{name: "pipe", r: pr},
		{name: "not a file", r: strings.NewReader("")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.False(t, waitsForTyping(tt.r))
		})
	}
}

// TestWaitsForTypingCharDevice verifies that on Unix a character device
// other than the null device counts as waiting for typed input, whether or
// not it is a terminal: reading it would not end.
func TestWaitsForTypingCharDevice(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("on Windows only a console waits; see stdin_windows_test.go")
	}
	t.Parallel()
	zero, err := os.Open("/dev/zero")
	if err != nil {
		t.Skipf("no /dev/zero: %v", err)
	}
	t.Cleanup(func() { zero.Close() })
	assert.True(t, waitsForTyping(zero))
}

// TestRun_NullDeviceIsEmpty verifies that a stdin redirected from the null
// device reads as an empty stream, not as a terminal.
func TestRun_NullDeviceIsEmpty(t *testing.T) {
	t.Parallel()
	devNull, err := os.Open(os.DevNull)
	require.NoError(t, err)
	t.Cleanup(func() { devNull.Close() })

	var stdout, stderr bytes.Buffer
	exitCode := run(nil, devNull, &stdout, &stderr)

	assert.Equal(t, exitOK, exitCode, "stderr: %s", stderr.String())
	assert.Empty(t, stdout.String())
	assert.Empty(t, stderr.String())
}
