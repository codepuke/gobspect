package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"os"
	"runtime"
	"slices"

	"github.com/codepuke/gobspect"
	"github.com/codepuke/gobspect/decompress"
	"github.com/codepuke/gobspect/diff"
	"github.com/codepuke/gobspect/gq"
	"github.com/codepuke/gobspect/tabular"
	"golang.org/x/term"
)

// execute opens the input and runs the selected mode, writing to out. color
// reports whether color output is on. skipped is the number of corrupt
// values -skip-errors skipped in the input.
func execute(c *config, stdin io.Reader, out *bufio.Writer, color bool) (skipped int, err error) {
	in, closeIn, err := c.openInput(stdin)
	if err != nil {
		return 0, err
	}
	defer closeIn()

	ins := c.inspector()
	if c.mode == modeDiff {
		return 0, runDiff(c, ins, in, out, color) // -skip-errors is refused with -diff
	}
	stream := ins.Stream(in)
	switch c.mode {
	case modeSchema:
		err = runSchema(c, stream, out, color)
	case modeTypes:
		err = runTypes(stream, out)
	case modeStats:
		err = runStats(c, stream, out)
	case modeAggregate:
		err = runAggregate(c, stream, out)
	default:
		err = runValues(c, stream, out, color)
	}
	return stream.SkipCount(), err
}

// openInput opens the input, the -f file or else stdin, behind transparent
// decompression. The returned func releases it. A stdin that is a terminal
// is a usage error: nobody types a gob stream, so gq would only sit
// waiting.
func (c *config) openInput(stdin io.Reader) (io.Reader, func(), error) {
	if c.file != "" {
		return c.openFile(c.file)
	}
	if stdin == nil {
		return nil, nil, errors.New("no input: stdin is not available")
	}
	if waitsForTyping(stdin) {
		return nil, nil, usageErrorf("no input: pass -f FILE or pipe a gob stream")
	}
	// A lone positional argument is the query. When it names a file and
	// stdin is empty, the user meant the file as the input: say how to pass
	// it, before any mode writes a count of 0 or a miss.
	if c.queryArg != "" && isFile(c.queryArg) {
		var empty bool
		if stdin, empty = isEmpty(stdin); empty {
			return nil, nil, errPassWithF
		}
	}
	r, err := decompress.Reader(stdin, zipOptions(c.readLimit)...)
	if err != nil {
		return nil, nil, err
	}
	return r, func() { r.Close() }, nil
}

// isEmpty reports whether r has nothing to read, and returns a reader to
// use in its place, which still holds whatever r had. A regular file is
// checked without reading, so it stays seekable, as a zip archive read in
// place needs; anything else is peeked through a buffer.
func isEmpty(r io.Reader) (io.Reader, bool) {
	if f, ok := r.(*os.File); ok {
		if fi, err := f.Stat(); err == nil && fi.Mode().IsRegular() {
			pos, err := f.Seek(0, io.SeekCurrent)
			return r, err == nil && pos >= fi.Size()
		}
	}
	br := bufio.NewReader(r)
	_, err := br.Peek(1)
	return br, errors.Is(err, io.EOF)
}

// openFile opens the file at path behind transparent decompression. The
// returned func releases both.
func (c *config) openFile(path string) (io.Reader, func(), error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	r, err := decompress.Reader(f, zipOptions(c.readLimit)...)
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return r, func() { r.Close(); f.Close() }, nil
}

// waitsForTyping reports whether reading r would wait for someone to type
// a stream: whether r is a terminal (a console on Windows) or, on Unix, any
// other character device but the null device, which reads as an empty
// stream. Windows stat cannot tell a console from NUL, since both are
// character devices without file IDs, so there only a console counts. It
// is a variable so that tests can stand in for a terminal.
var waitsForTyping = func(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	if term.IsTerminal(int(f.Fd())) {
		return true
	}
	if runtime.GOOS == "windows" {
		return false
	}
	fi, err := f.Stat()
	if err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	null, err := os.Stat(os.DevNull)
	return err != nil || !os.SameFile(fi, null)
}

// zipSlack is the headroom -read-limit grants a buffered zip archive over
// the decompressed byte budget, for the archive's own headers and directory.
const zipSlack = 1 << 20

// zipOptions returns the decompress options for a -read-limit value. A zip
// archive that must be buffered (one arriving on a pipe) may not exceed the
// read limit plus zipSlack; with no read limit, decompress's own default cap
// applies.
func zipOptions(readLimit int64) []decompress.Option {
	if readLimit <= 0 {
		return nil
	}
	return []decompress.Option{decompress.WithMaxZipSize(readLimit + zipSlack)}
}

// inspector builds the decoder from the decode flags.
func (c *config) inspector() *gobspect.Inspector {
	var opts []gobspect.Option
	if c.timeFormat != "" {
		opts = append(opts, gobspect.WithTimeFormat(c.timeFormat))
	}
	if c.skipErrors {
		opts = append(opts, gobspect.WithSkipCorruptValues(true))
	}
	if c.readLimit > 0 {
		opts = append(opts, gobspect.WithReadLimit(c.readLimit))
	}
	return gobspect.New(opts...)
}

// runValues prints the query results: the default mode.
func runValues(c *config, stream *gobspect.Stream, out *bufio.Writer, color bool) error {
	pipeline := gq.Pipeline{
		Path:   c.path,
		Index:  c.index,
		Offset: c.offset,
		Limit:  c.limit,
		Sort:   c.sortSpec,
	}

	var matched bool
	var err error
	if c.isTabular() {
		dialect := tabular.CSV
		if c.format == "tsv" {
			dialect = tabular.TSV
		}
		tp := tabular.NewPrinter(out,
			tabular.WithFormat(dialect),
			tabular.WithNoHeaders(c.noHeaders),
			tabular.WithFormulaGuard(c.csvSafe),
			tabular.WithStream(stream),
			tabular.WithBytesFormat(c.bytesFormat),
			tabular.WithMaxBytes(c.maxBytes),
			tabular.WithHeterogeneousMode(c.heteroMode),
		)
		matched, err = pipeline.RunTabular(stream, tp)
		// Flush even after an error: union mode holds its rows until now,
		// and rows written before a decode error stand. A flush can only
		// fail writing stdout, which run records on its own, so it must not
		// mask an earlier decode error.
		if ferr := tp.Flush(); err == nil {
			err = ferr
		}
	} else {
		format, _ := gq.ParseFormat(c.format) // validated by parseConfig
		var jsonOpts []gobspect.JSONOption
		if c.nonfinite == "null" {
			jsonOpts = append(jsonOpts, gobspect.WithNonFiniteAsNull(true))
		}
		if c.largeInts == "strings" {
			jsonOpts = append(jsonOpts, gobspect.WithLargeIntsAsStrings(true))
		}
		matched, err = pipeline.RunRender(stream, out, gq.RenderOptions{
			Format:  format,
			Raw:     c.raw,
			Compact: c.compact,
			Color:   color,
			FormatOptions: []gobspect.FormatOption{
				gobspect.WithBytesFormat(c.bytesFormat),
				gobspect.WithMaxBytes(c.maxBytes),
			},
			JSONOptions: jsonOpts,
		})
	}
	if err != nil {
		return err
	}

	if c.query != "" && !matched {
		if c.nullOnMiss {
			if c.isTabular() {
				return nil // an empty table: there is no null cell to write
			}
			_, err := fmt.Fprintln(out, "null")
			return err
		}
		return &exitError{code: exitFailure, err: fmt.Errorf("path %q not found", c.query)}
	}
	return nil
}

// isTabular reports whether values are written by the tabular printer.
func (c *config) isTabular() bool { return slices.Contains(tabularFormats, c.format) }

// runAggregate reduces the query matches to one number and prints it.
func runAggregate(c *config, stream *gobspect.Stream, out *bufio.Writer) error {
	matches := gq.Pipeline{Path: c.path, Index: gq.IndexAll}.Results(stream)
	res, err := gq.Aggregate(matches, c.aggOp, c.aggPath)
	if err != nil {
		if errors.Is(err, gq.ErrNonNumeric) {
			return usageErrorf("%s %q: %v", c.modeFlag, c.aggExpr, err)
		}
		return err
	}
	_, err = fmt.Fprintln(out, res.String())
	return err
}

// runSchema prints the type schema. Stream.Schema discards each value as it
// is decoded, so memory stays flat on large streams.
func runSchema(c *config, stream *gobspect.Stream, out *bufio.Writer, color bool) error {
	schema, err := stream.Schema()
	if err != nil {
		return err
	}
	if c.schemaFormat == "json" {
		doc, err := schema.JSONIndent("", "  ")
		if err != nil {
			return fmt.Errorf("marshaling schema: %w", err)
		}
		return writeLine(out, doc)
	}
	var opts []gobspect.SchemaFormatOption
	if color {
		opts = append(opts, gobspect.SchemaWithColor(gobspect.ANSIColorScheme))
	}
	return writeLine(out, []byte(schema.Format(opts...)))
}

// runTypes prints the raw type definitions as JSON: an array, empty for a
// stream without type definitions. Stream.Schema is the stream's drain that
// keeps no values; its formatted schema is not needed here, only the type
// definitions the pass registers.
func runTypes(stream *gobspect.Stream, out *bufio.Writer) error {
	if _, err := stream.Schema(); err != nil {
		return err
	}
	doc, err := json.MarshalIndent(stream.Types(), "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling types: %w", err)
	}
	return writeLine(out, doc)
}

// runStats prints stream-level statistics.
func runStats(c *config, stream *gobspect.Stream, out *bufio.Writer) error {
	stats, err := stream.Stats()
	if err != nil {
		return err
	}
	if c.format == "json" {
		doc, err := stats.JSONIndent("", "  ")
		if err != nil {
			return fmt.Errorf("marshaling stats: %w", err)
		}
		return writeLine(out, doc)
	}
	return stats.Format(out)
}

// runDiff compares the -diff file (the "before" side) with the input (the
// "after" side) and prints the delta. Like diff(1), it exits 0 when the
// streams are identical, 1 when they differ, and 2 on any error (see
// config.failCode).
//
// Both streams are decoded in step, one value of each at a time, and each
// differing position is written as soon as it is found, so neither stream
// is held in memory. A decode error therefore ends the output partway.
func runDiff(c *config, ins *gobspect.Inspector, in io.Reader, out *bufio.Writer, color bool) error {
	before, closeBefore, err := c.openFile(c.diffPath)
	if err != nil {
		return fmt.Errorf("opening diff target: %w", err)
	}
	defer closeBefore()

	differs := false
	deltas := func(yield func(diff.ElemDelta, error) bool) {
		for d, err := range diff.DiffSeq(
			decodeErrors(ins.Stream(before).Values(), "decoding diff target"),
			decodeErrors(ins.Stream(in).Values(), "decoding input"),
		) {
			differs = differs || err == nil
			if !yield(d, err) {
				return
			}
		}
	}

	w := &errorTracker{w: out}
	switch c.format {
	case "json", "jsonl":
		indent := "  "
		if c.format == "jsonl" {
			indent = "" // the whole document, compact, on one line
		}
		if _, err = diff.WriteStreamJSON(w, deltas, indent); err == nil {
			_, err = w.Write([]byte{'\n'})
		}
	default:
		var opts []diff.FormatOption
		if color {
			opts = append(opts, diff.WithColor(diff.ANSIColorScheme))
		}
		var n int
		n, err = diff.WriteStream(w, deltas, opts...)
		if err == nil && n == 0 {
			// Still emit a visible marker so callers can tell "no change"
			// from "program didn't run".
			_, err = io.WriteString(w, "(no differences)\n")
		}
	}
	switch {
	case err != nil && differs && w.err != nil && errors.Is(err, w.err):
		// A failed write after a difference was found: the streams differ
		// whatever became of the output. run reports the write error itself,
		// and a broken pipe, like head(1) closing it, is no error at all.
		return &exitError{code: exitDiffers}
	case err != nil:
		return err
	case differs:
		return &exitError{code: exitDiffers}
	}
	return nil
}

// decodeErrors prefixes the errors seq yields with context.
func decodeErrors(seq iter.Seq2[gobspect.Value, error], context string) iter.Seq2[gobspect.Value, error] {
	return func(yield func(gobspect.Value, error) bool) {
		for v, err := range seq {
			if err != nil {
				err = fmt.Errorf("%s: %w", context, err)
			}
			if !yield(v, err) {
				return
			}
		}
	}
}

// errorTracker records the first error writing to w.
type errorTracker struct {
	w   io.Writer
	err error
}

func (t *errorTracker) Write(p []byte) (int, error) {
	n, err := t.w.Write(p)
	if err != nil && t.err == nil {
		t.err = err
	}
	return n, err
}

// failCode is the exit code for an error without one of its own: 2 in
// diff mode, where 1 means "the streams differ", and 1 everywhere else.
func (c *config) failCode() int {
	if c.mode == modeDiff {
		return exitDiffTrouble
	}
	return exitFailure
}

// writeLine writes b followed by a newline.
func writeLine(w *bufio.Writer, b []byte) error {
	if _, err := w.Write(b); err != nil {
		return err
	}
	return w.WriteByte('\n')
}
