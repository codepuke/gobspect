// Command gq is a jq-inspired CLI for inspecting gob binary streams.
//
// Usage:
//
//	gq [flags] [query]
//
// With no arguments, reads from stdin and prints all top-level values.
// With one positional argument, it is the query expression; input comes from
// -file or stdin. If it names a file and there is no -file and no input on
// stdin, gq says to pass the file with -file.
// Two or more positional arguments is an error.
//
// Flags may come before or after the query, as in jq; "--" ends them, so
// every argument after it is positional.
//
// Use -f / -file to specify an input file. Without it, stdin is used, unless
// stdin is a terminal, which is a usage error.
//
// Query expressions use the gobspect/query path syntax (dot-separated field
// names, integer indices, wildcards, filters). An empty or "." expression is
// the identity: it matches the whole value.
//
// Examples:
//
//	gq -f data.gob
//	gq -f data.gob .Header.Timestamp
//	gq -f data.gob.gz           # compressed input (gzip, zstd, xz, bzip2, zip) is
//	                            # detected by content and decompressed automatically
//	cat data.gob | gq '.Items.*'
//	gq -schema -f data.gob
//	gq -format json -f data.gob .Name
//	gq -f data.gob .Name -format json   # flags may follow the query
package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"golang.org/x/term"
)

// Exit codes. -diff follows diff(1) instead: 0 identical, 1 different,
// 2 trouble.
const (
	exitOK      = 0
	exitFailure = 1 // decode error, write error, path not found
	exitUsage   = 2 // bad flags or expressions

	exitDiffers     = 1 // -diff: the streams differ
	exitDiffTrouble = 2 // -diff: any error
)

func main() {
	// A closed stdout must surface as an EPIPE write error that run treats
	// as a normal end of output. Without this, the Go runtime kills the
	// process with SIGPIPE (exit 141) on the first write to a broken stdout.
	signal.Ignore(syscall.SIGPIPE)
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

// run executes one gq invocation and returns its exit code. All output,
// -h's included, goes through a single buffered writer over stdout, flushed
// once at the end; the first error writing stdout decides the exit code.
func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	sink := &stdoutTracker{w: stdout}
	out := bufio.NewWriterSize(sink, 64<<10)
	c, err := parseConfig(args, out, stderr)
	if err != nil {
		out.Flush() // -h's usage; a failure is recorded in sink.err
		return exitStatus(err, sink.err, exitFailure, stderr)
	}

	color := c.color
	if !c.color && !c.noColor {
		if f, ok := stdout.(*os.File); ok {
			color = term.IsTerminal(int(f.Fd()))
		}
	}

	skipped, err := execute(c, stdin, out, color)
	out.Flush() // the single flush point; a failure is recorded in sink.err
	if skipped > 0 {
		fmt.Fprintf(stderr, "gq: skipped %d corrupt %s\n", skipped, plural(skipped, "value", "values"))
	}
	return exitStatus(err, sink.err, c.failCode(), stderr)
}

// plural returns one when n is 1 and many otherwise.
func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// exitError ends a run with a specific exit code. A nil err exits without a
// message; otherwise err is reported on stderr.
type exitError struct {
	code int
	err  error
}

func (e *exitError) Error() string {
	if e.err == nil {
		return fmt.Sprintf("exit status %d", e.code)
	}
	return e.err.Error()
}

func (e *exitError) Unwrap() error { return e.err }

// usageErrorf returns an exit-2 error for a bad command line.
func usageErrorf(format string, args ...any) error {
	return &exitError{code: exitUsage, err: fmt.Errorf(format, args...)}
}

// exitStatus turns the outcome of a run into an exit code, reporting errors
// on stderr. err is the mode's result; werr is the first error writing
// stdout, if any. Untyped errors exit with failCode.
//
// A broken pipe (EPIPE) on stdout means the reader stopped early, as with
// head(1): it is not an error, and the run's own result stands. Any other
// write error fails the run. Either way an error that merely carries the
// write error up the stack is not reported a second time.
func exitStatus(err, werr error, failCode int, stderr io.Writer) int {
	if werr != nil {
		if errors.Is(err, werr) {
			err = nil // the write failure, already captured in werr
		}
		if !errors.Is(werr, syscall.EPIPE) {
			report(stderr, err)
			report(stderr, werr)
			return failCode
		}
	}
	if err == nil {
		return exitOK
	}
	report(stderr, err)
	if e, ok := errors.AsType[*exitError](err); ok {
		return e.code
	}
	return failCode
}

// report prints err on stderr with the gq prefix. Silent exit errors and
// nil print nothing.
func report(stderr io.Writer, err error) {
	if e, ok := errors.AsType[*exitError](err); ok && e.err == nil {
		return
	}
	if err != nil {
		fmt.Fprintf(stderr, "gq: %v\n", err)
	}
}

// stdoutTracker records the first error writing to the real stdout, so the
// exit code reflects a failed write whichever layer observed it first.
type stdoutTracker struct {
	w   io.Writer
	err error
}

func (t *stdoutTracker) Write(p []byte) (int, error) {
	n, err := t.w.Write(p)
	if err == nil && n < len(p) {
		err = io.ErrShortWrite
	}
	if err != nil && t.err == nil {
		t.err = err
	}
	return n, err
}
