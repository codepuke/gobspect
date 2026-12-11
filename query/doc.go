// Package query provides path-based navigation of decoded gobspect Value trees.
//
// Navigate nested structs, arrays, slices, and maps without writing type switches.
// Paths are dot-separated segment expressions:
//
//	v, ok   := query.Get(root, "Orders.0.Customer.Name")
//	names   := query.All(root, "Orders.*.Customer.Name")
//	keys, _ := query.Keys(root, "Orders.0")
//
//	// Recursive descent: find Price anywhere in a deep struct
//	prices  := query.All(root, "..Price")
//
//	// Wildcard descent with a contains filter
//	active  := query.All(root, "..[Tags~devops][Status=active]")
//
// # Path syntax
//
// Segments are separated by dots. Supported segment forms:
//
//   - Named field (e.g. "Name") — navigates a struct field or a map[string]T entry
//   - Integer (e.g. "0", "42") — indexes into a slice or array; on a map it
//     looks up the string key spelled exactly the same way ("02134", "-1")
//   - Negative integer (e.g. "-1") — counts from the end; -1 is the last element
//   - Wildcard "*" — expands to all elements of a slice, array, or map
//   - Existence filter "[Field!]" / absence filter "[Field!!]"
//   - Glob filter "[Field=pattern]" / "[Field!=pattern]" — Field is a string that
//     matches (does not match) pattern
//   - Contains filter "[Field~pattern]" / "[Field!~pattern]" — Field is a slice,
//     array, or map that contains (does not contain) a string matching pattern
//   - Comparison filter "[Field==value]", "<", ">", "<=", ">=" — numbers, and
//     bools with "=="
//   - Recursive descent "..Name" — finds all nodes named Name at any depth
//   - Wildcard recursive descent "..[Filter]" — traverses all depths, keeping nodes matching Filter
//   - Field projection "A,B" — returns a synthetic struct, whose TypeName is
//     [gobspect.ProjectionTypeName], with only the selected fields. Within a projection, "/" navigates nested structs ("SKU,Address/Zip";
//     the column takes the last component's name). A bare token containing "/"
//     with no comma is a literal field/key name — string map keys may contain
//     slashes — so use "Address.Zip" for single-value nested navigation.
//
// An empty path resolves to the root value (identity).
// InterfaceValue nodes are unwrapped transparently at every step, however
// deeply they nest (see [gobspect.Unwrap]) — during navigation, in filters and
// projections, when matching map keys (e.g. a map[any]T whose keys are
// strings), and in returned values. A nil interface behaves as NilValue, and
// so does a Go nil Value in a hand-built tree.
// Out-of-bounds indices return (nil, false) rather than panicking.
//
// # Filters
//
// A filter run is one or more bracket groups written back to back. Adjacent
// groups AND together, and "|" between groups ORs them, binding tighter than
// adjacency: "[a][b]|[c]" means a AND (b OR c).
//
// Where the run sits decides what it tests:
//
//   - Right after "*" or "..", it tests each node that fan-out produces and
//     keeps the ones that pass: "Orders.*[Status=shipped]".
//   - Anywhere else, if the current node is a slice, array, or map, it keeps
//     the elements (map values) that pass: "Orders[Status=shipped]". Any other
//     node is kept or dropped as a whole: "Order[Status=shipped]".
//
// Either way each candidate is tested as a record, so struct records and
// map[string]T records behave the same, and "[a][b]" is exactly "[a && b]".
//
// # Panicking helpers
//
// [Get], [All], [AllSeq], and [Keys] accept a path expression as a plain string
// and panic if the expression is syntactically invalid, following the
// [regexp.MustCompile] convention: the path is meant to be a constant in the
// caller's code, so a bad one is a programming error. [MustGet] and [MustAll]
// additionally panic when the path matches nothing; they are for tests and
// scripts where the data shape is known. Every other function returns errors.
//
// [Get] returns the first match of [All] in document order (depth-first
// pre-order), evaluated lazily — a fan-out segment (*, a filter, or ..) tries
// later elements when the rest of the path fails on earlier ones.
//
//	v, ok   := query.Get(root, "Orders.0.Customer.Name")
//	names   := query.All(root, "Orders.*.Customer.Name")
//	keys, _ := query.Keys(root, "")
//	name    := query.MustGet(root, "Orders.0.Customer.Name") // panics if not found
//	items   := query.MustAll(root, "Orders.*.Items.*")       // panics if nothing matched
//
// # Pre-compiled paths
//
// Use [Parse] with [GetPath], [AllPath], [AllPathSeq], and [KeysPath] when
// evaluating the same path expression against many roots, or when you need to
// handle syntax errors without panicking:
//
//	p, err := query.Parse("Orders.*.Customer[Name=?*].Address")
//	if err != nil {
//	    log.Fatal(err)
//	}
//	for _, root := range roots {
//	    addrs := query.AllPath(root, p)
//	    // ...
//	}
//
// # Filter patterns
//
// "=", "!=", "~" and "!~" take glob patterns, compiled when the path is
// parsed. "*" matches any run of characters, including none and including "/";
// "?" matches exactly one character; "[a-z]" and "[^a-z]" match one character
// from (or not from) a class; "\" makes the next character literal. Matching
// is byte-exact: each byte of invalid UTF-8 is one character, matching only
// the same byte, never U+FFFD. Use
// "[Field=?*]" to require a non-empty string. A malformed pattern, such as an
// unclosed class, is a parse error. A pattern containing "]" must be quoted:
// [Note="x]y"].
//
// Globs test strings only. A field holding a number, a bool, a time.Time or
// any other opaque value fails both "[F=p]" and "[F!=p]". The "~" filters
// test only the string elements (or keys) of a collection field.
//
// Comparison literals with integer syntax ("42", "-7") are compared exactly
// against integer and float fields alike, including literals beyond both the
// int64 and uint64 ranges. Any other number strconv.ParseFloat accepts
// ("1.5", "1e3", "0x1p4", "Inf") is rounded to float64 first; literals past
// the float64 range become ±Inf. A NaN literal never compares true.
//
// See the package README for the full path syntax reference and examples.
package query
