package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/codepuke/gobspect"
	"github.com/codepuke/gobspect/gq"
	"github.com/codepuke/gobspect/query"
	"github.com/codepuke/gobspect/sortval"
	"github.com/codepuke/gobspect/tabular"
)

// mode is the job a gq invocation performs. Exactly one is active.
type mode int

const (
	modeValues    mode = iota // print query results (no mode flag)
	modeDiff                  // -diff
	modeSchema                // -schema
	modeTypes                 // -types
	modeStats                 // -stats
	modeAggregate             // -count, -sum, -min, -max, -avg
)

// config is a parsed and validated gq command line.
type config struct {
	// Input.
	file       string
	readLimit  int64
	skipErrors bool

	// Mode selectors.
	diffPath             string
	schema, types, stats bool
	count                bool
	sum, min, max, avg   string

	// Output.
	format       string
	schemaFormat string
	raw          bool
	compact      bool
	noHeaders    bool
	csvSafe      bool
	hetero       string
	nonfinite    string
	largeInts    string
	bytes        string
	maxBytes     int
	timeFormat   string
	color        bool
	noColor      bool

	// Selection.
	index      int
	offset     int
	limit      int
	sort       string
	sortDesc   bool
	sortFold   bool
	sortDrop   bool
	nullOnMiss bool

	// Derived by parseConfig.
	set         map[string]bool // flags passed explicitly, "f" folded into "file"
	fileFlag    string          // "-f" or "-file", as passed, for messages
	query       string          // normalized query expression
	queryArg    string          // the query as given, a lone positional argument
	path        query.Path
	mode        mode
	modeFlag    string // the flag that selected mode, e.g. "-sum"; "" for modeValues
	heteroMode  tabular.HeterogeneousMode
	bytesFormat gobspect.BytesFormat
	sortSpec    sortval.SortSpec
	aggOp       gq.AggregateOp
	aggExpr     string     // the aggregation path as typed
	aggPath     query.Path // parsed aggExpr; empty for -count
}

// formats lists the -format values, in the order the usage text names them.
var formats = []string{"pretty", "json", "jsonl", "csv", "tsv"}

// tabularFormats are the -format values written by the tabular printer.
var tabularFormats = []string{"csv", "tsv"}

// byteFormats are the -format values that render []byte through -bytes and
// -max-bytes; JSON always writes untruncated base64.
var byteFormats = []string{"pretty", "csv", "tsv"}

// newFlagSet defines every gq flag, bound to c.
func newFlagSet(c *config) *flag.FlagSet {
	fs := flag.NewFlagSet("gq", flag.ContinueOnError)

	fs.StringVar(&c.file, "file", "", "input file (default: stdin)")
	fs.StringVar(&c.file, "f", "", "input file (shorthand for -file)")
	fs.StringVar(&c.format, "format", "pretty", "output format: pretty, json, jsonl, csv, or tsv")
	fs.BoolVar(&c.schema, "schema", false, "print type schema and exit")
	fs.StringVar(&c.schemaFormat, "schema-format", "go", "schema output format: go or json")
	fs.BoolVar(&c.types, "types", false, "print raw type definitions as JSON and exit")
	fs.BoolVar(&c.stats, "stats", false, "print stream-level statistics and exit")
	fs.IntVar(&c.index, "index", -1, "print only the Nth value (0-based); -1 = all")
	fs.StringVar(&c.bytes, "bytes", "hex", "byte rendering: hex, base64, or literal")
	fs.IntVar(&c.maxBytes, "max-bytes", 64, "truncation limit for byte slices (0 = no limit)")
	fs.BoolVar(&c.color, "color", false, "force color output on")
	fs.BoolVar(&c.noColor, "no-color", false, "force color output off")
	fs.BoolVar(&c.raw, "r", false, "raw string: for string results, omit surrounding quotes")
	fs.BoolVar(&c.compact, "compact", false, "compact JSON output (no indentation)")
	fs.BoolVar(&c.nullOnMiss, "null-on-miss", false, "print null/nothing instead of exiting 1 when path not found")
	fs.StringVar(&c.timeFormat, "time-format", "", "layout for time.Time values (default: RFC3339Nano)")
	fs.BoolVar(&c.noHeaders, "no-headers", false, "suppress header row in csv/tsv output")
	fs.BoolVar(&c.csvSafe, "csv-safe", false, "in csv/tsv output, quote-prefix cells a spreadsheet would run as formulas")
	fs.StringVar(&c.hetero, "hetero", "first", "heterogeneous-type handling for csv/tsv: first, reject, union, or partition")
	fs.IntVar(&c.limit, "limit", 0, "stop after N results (0 = no limit)")
	fs.IntVar(&c.offset, "offset", 0, "skip the first N results")
	fs.StringVar(&c.sort, "sort", "", "comma-separated sort keys: column names or paths, each with an optional :asc or :desc suffix")
	fs.BoolVar(&c.sortDesc, "sort-desc", false, "default direction for sort keys without an explicit suffix")
	fs.BoolVar(&c.sortFold, "sort-fold", false, "case-insensitive string comparison in sort (Unicode simple case folding)")
	fs.BoolVar(&c.sortDrop, "sort-drop-missing", false, "exclude rows missing all sort keys")
	fs.BoolVar(&c.skipErrors, "skip-errors", false, "skip value messages that fail to decode and continue")
	fs.StringVar(&c.diffPath, "diff", "", "path to another .gob file; emit a structural diff against the input, aligned by index")
	fs.BoolVar(&c.count, "count", false, "after filtering, print the number of matches and exit")
	fs.StringVar(&c.sum, "sum", "", "path to a numeric field to sum over the matches and exit")
	fs.StringVar(&c.min, "min", "", "path to a numeric field to take the minimum over and exit")
	fs.StringVar(&c.max, "max", "", "path to a numeric field to take the maximum over and exit")
	fs.StringVar(&c.avg, "avg", "", "path to a numeric field to average over the matches and exit")
	fs.StringVar(&c.nonfinite, "nonfinite", "strings", "JSON rendering of NaN/±Inf floats: strings or null")
	fs.StringVar(&c.largeInts, "large-ints", "numbers", "JSON rendering of integers beyond ±(2^53-1), which JavaScript rounds: numbers or strings")
	fs.Int64Var(&c.readLimit, "read-limit", 0, "max decompressed bytes to read from the input (0 = no limit)")

	return fs
}

// usageLine is the one-line synopsis printed by -h and after a malformed
// command line.
const usageLine = "usage: gq [flags] [query]"

// parseConfig parses and validates args. Flags may come before or after the
// query, as in jq; "--" ends them. Usage problems come back as an
// *exitError with code 2; a malformed command line is reported here, with
// the usage line and a pointer to -h. -h/-help prints the full usage to
// stdout and comes back as a silent exit 0.
func parseConfig(args []string, stdout, stderr io.Writer) (*config, error) {
	c := &config{}
	fs := newFlagSet(c)
	// Errors and usage are printed here rather than by the flag package, so
	// that -h goes to stdout with exit 0, while a parse error goes to stderr
	// with the gq prefix, the usage line and exit 2.
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	usageError := func(err error) error {
		fmt.Fprintf(stderr, "gq: %v\n%s\nrun 'gq -h' for help\n", err, usageLine)
		return &exitError{code: exitUsage}
	}

	flagArgs, positional := splitArgs(fs, args)
	if err := fs.Parse(flagArgs); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printHelp(stdout, fs)
			return nil, &exitError{code: exitOK}
		}
		return nil, usageError(err)
	}

	// Record which flags were set explicitly: conflict validation must not
	// mistake a default value for a user choice.
	c.set = map[string]bool{}
	fs.Visit(func(f *flag.Flag) { c.set[f.Name] = true })
	c.fileFlag = "-file"
	if c.set["f"] {
		c.set["file"] = true
		delete(c.set, "f")
		c.fileFlag = "-f"
	}

	switch len(positional) {
	case 0:
	case 1:
		c.query = positional[0]
		c.queryArg = positional[0]
	default:
		if slices.ContainsFunc(positional, isFile) {
			return nil, errPassWithF
		}
		return nil, usageError(errors.New("too many arguments"))
	}
	c.query = query.NormalizeQuery(c.query)

	if err := c.checkValues(); err != nil {
		return nil, err
	}
	if err := c.selectMode(); err != nil {
		return nil, err
	}
	if err := c.checkCombinations(); err != nil {
		return nil, err
	}
	if err := c.parseExpressions(); err != nil {
		return nil, err
	}
	return c, nil
}

// printHelp writes the full usage, flag by flag, to w.
func printHelp(w io.Writer, fs *flag.FlagSet) {
	fmt.Fprintln(w, usageLine)
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Reads a gob stream from -f FILE or stdin. Flags may come before or after")
	fmt.Fprintln(w, "the query; \"--\" ends them.")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "flags:")
	fs.SetOutput(w)
	defer fs.SetOutput(io.Discard)
	fs.PrintDefaults()
}

// splitArgs separates args into flags, with their values, and positional
// arguments, so that flags may follow the query. It reads args as the flag
// package does: an argument of one or two dashes and a name is a flag, a
// flag that takes a value and has no "=" takes the next argument whatever
// it looks like, and "--" ends the flags. Unknown flags are kept for
// [flag.FlagSet.Parse] to reject.
func splitArgs(fs *flag.FlagSet, args []string) (flags, positional []string) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return flags, append(positional, args[i+1:]...)
		}
		if len(arg) < 2 || arg[0] != '-' {
			positional = append(positional, arg)
			continue
		}
		flags = append(flags, arg)
		name := strings.TrimPrefix(arg[1:], "-")
		if strings.Contains(name, "=") {
			continue
		}
		if f := fs.Lookup(name); f != nil && !isBoolFlag(f) && i+1 < len(args) {
			i++
			flags = append(flags, args[i])
		}
	}
	return flags, positional
}

// isBoolFlag reports whether f is a boolean flag, which takes no value
// argument.
func isBoolFlag(f *flag.Flag) bool {
	b, ok := f.Value.(interface{ IsBoolFlag() bool })
	return ok && b.IsBoolFlag()
}

// errPassWithF answers a command line that names the input file without -f.
var errPassWithF = usageErrorf("pass the input with -f: gq -f FILE 'QUERY'")

// isFile reports whether path names an existing file other than a
// directory. Only a command line that is already wrong is checked, to say
// how to fix it: one with two positional arguments, one with a positional
// argument in a mode that takes no query, or one whose lone positional
// argument, otherwise the query, meets an empty input.
func isFile(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && !fi.IsDir()
}

// checkValues validates each flag's value on its own.
func (c *config) checkValues() error {
	var ok bool
	if !slices.Contains(formats, c.format) {
		return usageErrorf("unknown -format value %q; use %s", c.format, orList(formats))
	}
	if c.schemaFormat = strings.ToLower(c.schemaFormat); c.schemaFormat != "go" && c.schemaFormat != "json" {
		return usageErrorf("unknown -schema-format value %q; use go or json", c.schemaFormat)
	}
	// The parsers read "" as the default; on the command line it is a
	// mistake, like any other value they do not know.
	if c.heteroMode, ok = tabular.ParseHeterogeneousMode(c.hetero); !ok || c.hetero == "" {
		return usageErrorf("unknown -hetero value %q; use first, reject, union, or partition", c.hetero)
	}
	if c.bytesFormat, ok = gobspect.ParseBytesFormat(c.bytes); !ok || c.bytes == "" {
		return usageErrorf("unknown -bytes value %q; use hex, base64, or literal", c.bytes)
	}
	if c.nonfinite != "strings" && c.nonfinite != "null" {
		return usageErrorf("unknown -nonfinite value %q; use strings or null", c.nonfinite)
	}
	if c.largeInts != "numbers" && c.largeInts != "strings" {
		return usageErrorf("unknown -large-ints value %q; use numbers or strings", c.largeInts)
	}
	// An empty value would quietly mean the flag was left out: stdin for
	// -file, the default layout for -time-format. An empty -sort fails in
	// parseExpressions; an empty aggregation path is the result itself.
	switch {
	case c.set["file"] && c.file == "":
		return usageErrorf("%s needs a file name; leave it out to read stdin", c.fileFlag)
	case c.set["diff"] && c.diffPath == "":
		return usageErrorf("-diff needs a file name")
	case c.set["time-format"] && c.timeFormat == "":
		return usageErrorf("-time-format needs a layout, such as 2006-01-02")
	}
	switch {
	case c.limit < 0:
		return usageErrorf("-limit must be non-negative")
	case c.offset < 0:
		return usageErrorf("-offset must be non-negative")
	case c.maxBytes < 0:
		return usageErrorf("-max-bytes must be non-negative")
	case c.index < -1:
		return usageErrorf("-index must be non-negative (or -1 for all)")
	case c.readLimit < 0:
		return usageErrorf("-read-limit must be non-negative")
	}
	return nil
}

// selectMode derives the mode from the mode-selector flags, rejecting
// combinations that select more than one.
func (c *config) selectMode() error {
	if c.set["color"] && c.set["no-color"] {
		return usageErrorf("cannot use -color and -no-color together")
	}

	aggs := []struct {
		flag string
		op   gq.AggregateOp
		expr string
	}{
		{"count", gq.OpCount, ""},
		{"sum", gq.OpSum, c.sum},
		{"min", gq.OpMin, c.min},
		{"max", gq.OpMax, c.max},
		{"avg", gq.OpAvg, c.avg},
	}
	var aggSet []string
	for _, a := range aggs {
		if c.set[a.flag] {
			aggSet = append(aggSet, "-"+a.flag)
			c.aggOp, c.aggExpr = a.op, a.expr
		}
	}
	if len(aggSet) > 1 {
		return usageErrorf("aggregation flags %s are mutually exclusive", strings.Join(aggSet, ", "))
	}

	var selected []string
	for _, m := range []struct {
		flag string
		mode mode
	}{
		{"diff", modeDiff},
		{"schema", modeSchema},
		{"types", modeTypes},
		{"stats", modeStats},
	} {
		if c.set[m.flag] {
			selected = append(selected, "-"+m.flag)
			c.mode, c.modeFlag = m.mode, "-"+m.flag
		}
	}
	if len(aggSet) == 1 {
		selected = append(selected, aggSet[0])
		c.mode, c.modeFlag = modeAggregate, aggSet[0]
	}
	if len(selected) > 1 {
		return usageErrorf("%s select conflicting modes; use one", strings.Join(selected, ", "))
	}
	return nil
}

// universalFlags have an effect in every mode: input selection, decode
// behavior, and the mode selectors themselves. -no-color is universal
// because its promise, no color, holds in every mode; -color is not,
// because most outputs cannot honor it. -skip-errors would have an effect
// everywhere, but -diff refuses it (see flagConflicts).
var universalFlags = []string{
	"file", "read-limit", "no-color",
	"diff", "schema", "types", "stats", "count", "sum", "min", "max", "avg",
}

// flagScopes maps every other flag to the modes where it has an effect, and
// within each mode to the output formats it affects there (nil: all of
// them). The output format is -schema-format in schema mode and -format
// elsewhere. A flag passed outside its scope is a usage error: gq never
// silently ignores a flag.
var flagScopes = map[string]map[mode][]string{
	"format":            {modeValues: nil, modeDiff: nil, modeStats: nil},
	"schema-format":     {modeSchema: nil},
	"index":             {modeValues: nil},
	"offset":            {modeValues: nil},
	"limit":             {modeValues: nil},
	"sort":              {modeValues: nil},
	"sort-desc":         {modeValues: nil},
	"sort-fold":         {modeValues: nil},
	"sort-drop-missing": {modeValues: nil},
	"null-on-miss":      {modeValues: nil},
	"r":                 {modeValues: {"pretty"}},
	"compact":           {modeValues: {"json"}},
	"nonfinite":         {modeValues: {"json", "jsonl"}},
	"large-ints":        {modeValues: {"json", "jsonl"}},
	"no-headers":        {modeValues: tabularFormats},
	"csv-safe":          {modeValues: tabularFormats},
	"hetero":            {modeValues: tabularFormats},
	"bytes":             {modeValues: byteFormats},
	"max-bytes":         {modeValues: byteFormats},
	"color":             {modeValues: {"pretty"}, modeDiff: {"pretty"}, modeSchema: {"go"}},
	"time-format":       {modeValues: nil, modeDiff: nil},
	"skip-errors":       {modeValues: nil, modeSchema: nil, modeTypes: nil, modeStats: nil, modeAggregate: nil},
}

// flagConflicts explains why a flag is refused in a mode where it would
// have an effect, but the wrong one.
var flagConflicts = map[string]map[mode]string{
	"skip-errors": {modeDiff: "a skipped value would shift the pairing"},
}

// flagNeeds lists flags that only have an effect alongside another choice,
// with the phrase that names it in the error message.
var flagNeeds = map[string]struct {
	ok      func(c *config) bool
	without string
}{
	"sort-desc":         {func(c *config) bool { return c.set["sort"] }, "-sort"},
	"sort-fold":         {func(c *config) bool { return c.set["sort"] }, "-sort"},
	"sort-drop-missing": {func(c *config) bool { return c.set["sort"] }, "-sort"},
	"null-on-miss":      {func(c *config) bool { return c.query != "" }, "a query expression"},
}

// formatHints add an explanation to a flag/format mismatch message.
var formatHints = map[[2]string]string{
	{"compact", "jsonl"}: " (jsonl is always compact)",
}

// modeFormats narrows the -format values accepted by the special modes
// that take -format at all.
var modeFormats = map[mode][]string{
	modeDiff:  {"pretty", "json", "jsonl"},
	modeStats: {"pretty", "json"},
}

// outputFormat is the format that format-scoped flags are checked against.
func (c *config) outputFormat() string {
	if c.mode == modeSchema {
		return c.schemaFormat
	}
	return c.format
}

// formatFlagName names the flag that sets outputFormat, for messages.
func (c *config) formatFlagName() string {
	if c.mode == modeSchema {
		return "-schema-format"
	}
	return "-format"
}

// checkCombinations rejects flags that would have no effect in the selected
// mode and output format, using the flagScopes and flagNeeds tables.
func (c *config) checkCombinations() error {
	for _, name := range allFlagNames {
		if !c.set[name] || slices.Contains(universalFlags, name) {
			continue
		}
		scope := flagScopes[name]
		formatsInScope, ok := scope[c.mode]
		if why, conflict := flagConflicts[name][c.mode]; !ok && conflict {
			return usageErrorf("-%s cannot be combined with %s: %s", name, c.modeFlag, why)
		}
		if !ok {
			if modes := slices.Collect(maps.Keys(scope)); c.mode == modeValues && len(modes) == 1 {
				// A flag that belongs to one special mode, like -schema-format.
				return usageErrorf("-%s has no effect without %s", name, modeName(modes[0]))
			}
			return usageErrorf("-%s has no effect with %s", name, c.modeFlag)
		}
		if formatsInScope != nil && !slices.Contains(formatsInScope, c.outputFormat()) {
			return usageErrorf("-%s has no effect with %s %s%s",
				name, c.formatFlagName(), c.outputFormat(), formatHints[[2]string{name, c.outputFormat()}])
		}
		if need, ok := flagNeeds[name]; ok && !need.ok(c) {
			return usageErrorf("-%s has no effect without %s", name, need.without)
		}
	}

	if c.query != "" && c.mode != modeValues && c.mode != modeAggregate {
		if !c.set["file"] && isFile(c.queryArg) {
			// No query has a use here, so a file can only be the input.
			form := c.modeFlag
			if c.mode == modeDiff {
				form = "-diff BEFORE"
			}
			return usageErrorf("pass the input with -f: gq %s -f FILE", form)
		}
		return usageErrorf("query expression has no effect with %s", c.modeFlag)
	}
	if allowed, ok := modeFormats[c.mode]; ok && !slices.Contains(allowed, c.format) {
		return usageErrorf("-format %s is not supported with %s; use %s", c.format, c.modeFlag, orList(allowed))
	}
	return nil
}

// modeName returns the flag that selects m, for messages.
func modeName(m mode) string {
	switch m {
	case modeDiff:
		return "-diff"
	case modeSchema:
		return "-schema"
	case modeTypes:
		return "-types"
	case modeStats:
		return "-stats"
	case modeAggregate:
		return "an aggregation flag"
	default:
		return "a mode flag"
	}
}

// orList renders items as "a, b, or c".
func orList(items []string) string {
	if len(items) < 3 {
		return strings.Join(items, " or ")
	}
	return strings.Join(items[:len(items)-1], ", ") + ", or " + items[len(items)-1]
}

// parseExpressions parses the query, sort, and aggregation expressions.
func (c *config) parseExpressions() error {
	var err error
	if c.path, err = query.Parse(c.query); err != nil {
		return usageErrorf("invalid query expression %q: %v", c.query, err)
	}
	if c.set["sort"] {
		c.sortSpec, err = sortval.ParseSortSpec(c.sort, sortval.ParseOptions{
			Desc:        c.sortDesc,
			Comparer:    gobspect.Comparer{Fold: c.sortFold},
			DropMissing: c.sortDrop,
		})
		if err != nil {
			return usageErrorf("%v", err)
		}
	}
	if c.aggExpr != "" {
		if c.aggPath, err = query.Parse(query.NormalizeQuery(c.aggExpr)); err != nil {
			return usageErrorf("invalid aggregation path %q: %v", c.aggExpr, err)
		}
	}
	return nil
}

// allFlagNames lists every gq flag in a stable order, for deterministic
// validation messages. The shorthand "f" is folded into "file".
var allFlagNames = []string{
	"file", "format", "schema", "schema-format", "types", "stats", "index",
	"bytes", "max-bytes", "color", "no-color", "r", "compact", "null-on-miss",
	"time-format", "no-headers", "hetero", "limit", "offset", "sort",
	"sort-desc", "sort-fold", "sort-drop-missing", "skip-errors", "diff",
	"count", "sum", "min", "max", "avg", "nonfinite", "large-ints", "read-limit",
	"csv-safe",
}
