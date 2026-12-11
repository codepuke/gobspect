# gobspect/query

Path-based navigation of decoded [`gobspect`](https://github.com/codepuke/gobspect) `Value` trees. Navigate nested structs, slices, and maps without writing type switches.

```
go get github.com/codepuke/gobspect/query
```

## Quick start

```go
root, _ := gobspect.New().Stream(r).Collect() // decode a gob stream

// Extract a single value
name, ok := query.Get(root[0], "Orders.0.Customer.Name")

// Collect all values matching a wildcard path
names := query.All(root[0], "Orders.*.Customer.Name")
```

`root` is a `[]gobspect.Value` — one entry per top-level value in the stream. `root[0]` is typically either a **struct** that contains a field like `Orders`, or a **slice** of records directly. Both shapes work:

```go
// Struct root: the encoded value is a struct with an Orders field
query.All(root[0], "Orders[Status=active]")       // navigate to Orders, then filter
query.All(root[0], "Orders.*.Customer.Name")       // navigate, expand, navigate

// Slice root: the encoded value is itself a slice of orders
query.All(root[0], "[Status=active]")              // filter the top-level slice directly
query.All(root[0], "*.Customer.Name")              // expand elements, then navigate
```

Every path feature composes with both shapes. `[Status=active].Items.*` on a slice root is equivalent to `Orders[Status=active].Items.*` on a struct root that has an `Orders` field.

```go
// Discover what keys are available at a node
keys, _ := query.Keys(root[0], "Orders.0")
// → ["ID", "Customer", "Items", "PlacedAt"]

// Panic-on-miss variant for tests and scripts
name := query.MustGet(root[0], "Orders.0.Customer.Name")
```

## Path syntax

Segments are separated by `.`.

| Segment | Navigates |
|---|---|
| `Name` | Named field of a struct, or the entry of a `map[string]T` whose key is `Name` |
| `0`, `42` | Index into a slice or array; on a map, the string key spelled exactly the same way |
| `-1`, `-2` | Negative index: `-1` = last element, `-2` = second-to-last, etc. |
| `*` | All elements of a slice, array, or map (produces multiple results; use with `All`) |
| `[Field!]` | Filter: `Field` is present |
| `[Field!!]` | Filter: `Field` is absent |
| `[Field=pattern]` | Filter: `Field` is a string matching the glob `pattern` |
| `[Field!=pattern]`| Filter: `Field` is a string NOT matching `pattern` |
| `[Field~pattern]` | Filter: `Field` is a slice or array with a string element matching `pattern`, or a map with such a key |
| `[Field!~pattern]`| Filter: `Field` is a slice, array or map with no such element or key |
| `[Field==value]`  | Filter: `Field` is a number equal to `value`, or a bool equal to `true`/`false` (also `<`, `>`, `<=`, `>=` for numbers) |
| `[A=x]\|[B=y]` | Filter: OR of the bracketed conditions (see [Combining filters](#combining-filters-and-and-or)) |
| `..Name` | Recursive descent: find all nodes named `Name` at any depth |
| `..[Filter]` | Wildcard recursive descent: traverse all depths, keep nodes matching `Filter` |
| `A,B,C` | Field projection: returns an anonymous struct containing only the requested fields (see [Field projection](#field-projection)) |

An empty path (`""`) resolves to the root value itself.

Names may contain any character except whitespace and `. [ ] | * , " ! = ~ < >`, so map keys such as `user-id`, `a/b`, or `日本` work as bare segments.

`InterfaceValue` nodes are unwrapped transparently, however deeply they nest (an `any` holding an `any`): you do not need to add extra segments to step through an interface wrapper. This applies during navigation, in filters and projections, to map keys (a `map[any]T` whose keys are strings navigates like `map[string]T`), and to returned values — results are the inner concrete values. A nil interface behaves as `NilValue`, and so does a Go nil `Value` in a hand-built tree.

`Get` returns the **first match of `All`** in document order (depth-first, pre-order), evaluated lazily: a fan-out segment (`*`, a filter, or `..`) tries later elements when the rest of the path fails on earlier ones.

## Filters

Filters appear inside `[…]`. A run of filters written back to back attaches to the segment before it, with no `.` in between.

### Where a filter applies

What a filter run tests depends on where it sits:

- **Right after `*` or `..`**, it tests each node that fan-out produces and keeps the ones that pass: `Orders.*[Status=shipped]`.
- **Anywhere else**, if the current node is a slice, array, or map, it keeps the elements (map values) that pass: `Orders[Status=shipped]`. Any other node — a struct, a scalar — is kept or dropped as a whole: `Order[Status=shipped]` yields `Order` itself when it passes.

Either way each candidate is tested as a **record**: a struct by its field names, a `map[string]T` by its keys. Struct records and map records therefore filter the same way:

```go
// Orders is []Order or []map[string]any — same results either way
query.All(root, "Orders[Status=active]")       // the active orders
query.All(root, "Orders.*[Status=shipped]")    // the shipped orders
```

A map reached by navigation (or at the root) is always treated as a collection of its values, so `Orders[Status=active]` also works when `Orders` is a `map[string]Order` keyed by ID. The flip side is that a single map-shaped record cannot be tested as a whole the way a struct can: filter it from the collection that holds it (`Orders[Status=active]`, `Orders.*[Status=active]`).

### Combining filters: AND and OR

Filters written back to back are ANDed: `[a][b]` means exactly `[a && b]`, a single test on each candidate.

`|` between bracketed filters ORs them. `|` binds tighter than writing filters back to back, so `[a][b]|[c]` means *a AND (b OR c)*, and `[a]|[b][c]` means *(a OR b) AND c*:

```go
query.All(root, "Orders[Status=shipped]|[Status=delivered]")        // shipped OR delivered
query.All(root, "Orders[Region=us][Status=shipped]|[Status=delivered]") // us AND (shipped OR delivered)
```

There is no way to group an AND inside an OR; write two queries instead.

### Quoting patterns

An unquoted pattern runs to the next `]`, so it may contain `.`, `*`, `|`, `!`, and spaces freely. Quote a pattern with `"` when it contains `]`, or when you want it to read unambiguously next to the operator characters (`!`, `=`, `~`, `<`, `>`). Inside quotes, `\"` is a quote, `\\` a backslash, and `\n`, `\t`, `\r` the usual control characters; any other backslash is passed to the glob, where it makes the next character literal.

```go
query.All(root, `Orders[Formula="a<b"]`)           // pattern contains <
query.All(root, `Orders[Status="done!"]`)          // pattern contains !
query.All(root, `Orders[Name="say \"hi\""]`)       // escaped quotes
query.All(root, `Orders[Note="x]y"]`)              // pattern contains ]
```

### Existence filter `[Field!]`

Keeps elements where `Field` is present and was encoded on the wire. `[Field!!]` keeps the elements where it is absent.

Go's `encoding/gob` omits struct fields holding zero values of basic types (`0`, `""`, `false`), empty slices and maps, and nil pointers and interfaces, so for those `[Field!]` means "non-zero when encoded". Struct-typed fields are always encoded, even when empty, so `[Customer!]` holds for every element whose type has a `Customer` struct field.

```go
// Orders that have a Customer field set
query.All(root, "Orders[Customer!]")

// Line items from orders that have a discount set
query.All(root, "Orders[Discount!].Items")
```

### Glob filter `[Field=pattern]`

Keeps elements where `Field` is a string matching the glob `pattern`. Patterns are compiled when the path is parsed:

| Pattern | Matches |
|---|---|
| `active` | exactly `"active"` |
| `err*` | any string starting with `"err"` |
| `*_v2` | any string ending with `"_v2"` |
| `*foo*` | any string containing `"foo"` |
| `*` | any string, **including empty string** |
| `?*` | any **non-empty** string (one or more characters) |
| `ERR_?` | `"ERR_"` followed by exactly one character |
| `https://*` | `*` matches `/` too: any `https://` URL |
| `"v[0-9]*"` | `v` followed by a digit, then anything (`[^0-9]` negates a class) |
| `"\*"` | a literal `*`: `\` makes the next character literal |

`?` matches one character (one rune, so `é` counts once). Matching is byte-exact: in a string that is not valid UTF-8 each invalid byte is one character, which matches `?`, `*`, a negated class, or the same byte in the pattern, and never U+FFFD (`\uFFFD` is a valid character of its own). Inside a class, escape a literal `-` or `]` with `\`. A malformed pattern — an unclosed or empty class, a reversed range like `[z-a]`, a trailing `\` — is a **parse error**, not a pattern that silently never matches. Because an unquoted pattern ends at the first `]`, a pattern with a class must be quoted.

Globs test strings only. A field holding a number, a bool, a `time.Time`, a UUID, or any other opaque value fails **both** `[Field=pattern]` and `[Field!=pattern]`, as does an absent field; compare numbers with `==` and friends instead.

> **Tip:** To filter for fields that are present and non-empty, use `[Field=?*]` rather than `[Field=*]`. The `?` requires at least one character, so empty strings are excluded. This is especially useful for optional string fields that gob may encode as `""` when explicitly set to the zero value through an interface or pointer.

```go
query.All(root, "Orders[Status=active]")           // exact match
query.All(root, "Orders[Status=err*]")             // prefix match
query.All(root, "Orders[Status=?*].Customer")      // customers of orders with a non-empty status
```

### Contains filter `[Field~pattern]`

Keeps elements where `Field` is a slice or array with at least one string element matching `pattern`, or a map with at least one string key matching it. A map's values are never checked, and non-string entries are silently skipped. `[Field!~pattern]` keeps the elements whose collection contains no match; both forms fail when `Field` is absent or not a collection.

| Pattern | Matches elements containing… |
|---|---|
| `devops` | exactly `"devops"` |
| `prod*` | any string starting with `"prod"` |
| `*svc` | any string ending with `"svc"` |
| `*infra*` | any string containing `"infra"` |
| `*` | any string, **including empty string** |
| `?*` | any **non-empty** string |
| `ERR_?` | `"ERR_"` followed by exactly one character |

> **Note:** Use `~` for collection membership (the field is a slice/array/map). Use `=` when the field is a scalar string.

> **Tip:** `[Tags~?*]` requires at least one non-empty tag to be present in the `Tags` collection.

```go
// Resources whose Tags slice contains "devops"
query.All(root, "Resources[Tags~devops]")

// Resources tagged with any "prod-*" tag
query.All(root, "Resources[Tags~prod*]")

// Require at least one non-empty tag
query.All(root, "Resources[Tags~?*]")
```

### Numeric and bool comparison filter `[Field==value]`

Keeps elements where `Field` is a number or bool matching `value`. The `==`, `<`, `>`, `<=`, and `>=` operators are supported for numeric fields (`IntValue`, `UintValue`, `FloatValue`). Only `==` is supported for `BoolValue` fields.

| Pattern | Matches |
|---|---|
| `[Count==5]` | `Count` is exactly 5 |
| `[Price<100]` | `Price` is less than 100 |
| `[Price>=0]` | `Price` is zero or positive |
| `[Enabled==true]` | `Enabled` is `true` |
| `[Enabled==false]` | `Enabled` is `false` (see the note below) |

Bool literals are case-insensitive: `true`, `True`, `TRUE` all match `BoolValue{true}`. Any other word (e.g. `banana`), or a bool after an ordering operator (`[Enabled<true]`), is a **parse-time error** — `Parse` returns a `*ParseError` and `All`/`Get`/`MustGet` panic.

How a literal compares depends on how it is written:

- **Integer syntax** — an optional sign and decimal digits (`42`, `+5`, `-0`, `18446744073709551615`) — compares **exactly** against every numeric field, including literals beyond both the `int64` and `uint64` ranges: every integer field is below `99999999999999999999`, and a float field holding exactly 2^64 equals `18446744073709551616` but not `18446744073709551617`.
- **Anything else** `strconv.ParseFloat` accepts — decimals, exponents, hex floats, `Inf` (`1.5`, `1e3`, `0x1p4`, `-Inf`) — is rounded to `float64` once, then compared exactly against integer fields (the integer is never rounded). A literal beyond the `float64` range saturates to `±Inf`, so `[N<1e400]` matches every finite number.
- **`NaN`** never compares true, under every operator.

A `FloatValue` field compares exactly against an integer literal and as `float64` against any other; a `NaN` field never matches.

```go
query.All(root, "Items[Count==5]")
query.All(root, "Items[Price<100]")
query.All(root, "Flags[Enabled==true]")   // bool field — exact match
query.All(root, "Flags[Enabled==TRUE]")   // case-insensitive — same result
```

> **Note:** Ordering operators (`<`, `>`, `<=`, `>=`) only work on numeric types. Applying them to a `BoolValue` field always returns no match.

> **Note:** gob omits a `false` (or `0`) struct field, so on struct records `[Enabled==false]` and `[Count==0]` find nothing: the field is absent. Use `[Enabled!!]` and `[Count!!]` there. Map records, which keep every entry, match `==false` and `==0` as written.

## Recursive descent

The `..Name` and `..[Filter]` operators descend into the full subtree of the current node, at any depth, rather than navigating a single step.

### Named descent `..Name`

`..Name` visits every node in the subtree (depth-first, pre-order) and collects the values of fields — and string map keys — named `Name`. The current node itself is also considered.

```go
// Find every Price field anywhere in a deep catalog struct
prices := query.All(root, "..Price")

// Descend, then keep navigating: all Name fields within all Orders fields at any depth
names := query.All(root, "..Orders.*.Name")
```

`Get` returns the first match in depth-first pre-order; `All` returns every match.

A projection cannot follow a descent directly (`..SKU,Price` is a parse error, since it would be ambiguous); select the records first, e.g. `..[SKU!].SKU,Price`.

### Wildcard descent `..[Filter]`

`..[Filter]` visits every node in the subtree and keeps those matching `Filter`. This is useful for heterogeneous data where different types share a common field name.

```go
// Infrastructure inventory: Server, Laptop, and NetworkDevice records mixed in one slice
// Find all resources with Status == "active", regardless of their type
active := query.All(root, "Resources.*..[Status=active]")

// Narrow further: only resources tagged "devops" that are also active
tagged := query.All(root, "Resources.*..[Tags~devops][Status=active]")
```

### Chained descents

Multiple descents compose: `..A..B` finds all `B` fields anywhere within all `A` fields anywhere in the tree. Each node is yielded **at most once**, even when it lies inside several matching `A`s (an `A` nested in an `A`), and the work stays linear in the size of the tree.

The same holds for a filter after a descent. A descent finds nodes at every depth, and a filter keeps a collection's elements but any other node itself, so in `..B[Status=x]` a map found as `B` and its own entry keyed `B` would both reach that entry. It is yielded once. Nodes that are merely equal, such as two entries with the same value, are still yielded separately.

```go
// Every Name inside any Orders field, at any depth, each once
names := query.All(root, "..Orders..Name")
```

## Field projection

You can extract multiple fields from a struct or map simultaneously using a comma-separated projection. The result is a synthetic, anonymous `StructValue` (its `TypeName` is `gobspect.ProjectionTypeName`) containing exactly the requested fields, in the order you name them. Whitespace around the commas is ignored.

If a requested field does not exist in the source node, it is included in the output with a `NilValue`. This ensures that projected collections have a perfectly uniform shape, which is helpful when piping to tabular formatters like CSV.

```go
// Extract only SKU and Price from all items
query.All(root, "Items.*.SKU,Price")

// Extract fields from a single struct
query.Get(root, "Orders.0.Customer.Name,Email")
```

### Nested fields in projections

Use `/` as a path separator *within* a projection field to reach a nested struct. The column name in the output is the last component after the final `/`. Interface wrappers are unwrapped at every step, so `Meta/Owner` works when `Meta` is an `any` field.

```go
// Items have a nested Address struct — pull Zip alongside flat fields
query.All(root, "Items.*.SKU,Price,Address/Zip")
// → each result: StructValue{SKU: …, Price: …, Zip: …}

// Three levels deep
query.All(root, "Items.*.ID,Shipping/Address/Zip")
// → each result: StructValue{ID: …, Zip: …}
```

`/` is only meaningful inside a projection segment (i.e. when a comma is also present). A bare token like `Address/Zip` with no comma is treated as a literal field name, not a nested path — use `Address.Zip` for regular single-value navigation.

Two projection fields that resolve to the same column name are a **parse-time error**:

```go
query.All(root, "Billing/Zip,Shipping/Zip")
// panics: ... duplicate projection column "Zip": "Billing/Zip" and "Shipping/Zip" both end in it
```

## Map key navigation

Map navigation matches path segments (and filter field names) against map keys that are `StringValue` — maps declared as `map[string]T`, and interface-keyed maps (`map[any]T`) for their entries whose keys hold strings (interface wrappers around keys are unwrapped transparently). Maps with non-string keys (`map[int]T`, `map[uint64]T`, etc.) cannot be navigated by path: entries with non-string keys are silently skipped.

Numeric-looking map keys ARE navigable: an integer segment on a map looks up the string key spelled **exactly** as written, so leading zeros and signs matter.

```go
// map[string]Address — works
query.Get(root, "AddressBook.home.Street")

// map[string]T where keys are "42", "02134", "-1" — also works
query.Get(root, "AddressBook.42.Street")
query.Get(root, "ByZip.02134")   // the key "02134", not "2134"
query.Get(root, "Offsets.-1")    // the key "-1", not the last entry

// map[int]Order — index 0 is NOT navigable; use * and a filter on a field instead
query.All(root, "OrdersByID.*[Status=active]")
```

## API reference

### One-off (string) functions

These accept a path expression as a plain string. Use them in scripts, tests, and one-shot exploration where the path is a literal.

```go
func Get(root gobspect.Value, expr string) (gobspect.Value, bool)
func All(root gobspect.Value, expr string) []gobspect.Value
func AllSeq(root gobspect.Value, expr string) iter.Seq[gobspect.Value]
func Keys(root gobspect.Value, expr string) ([]string, bool)
func MustGet(root gobspect.Value, expr string) gobspect.Value
func MustAll(root gobspect.Value, expr string) []gobspect.Value
```

**Panics.** All six panic if `expr` is syntactically invalid, following the `regexp.MustCompile` convention: a path written as a constant in your code is a programming error if it doesn't parse. `MustGet` and `MustAll` additionally panic when the path matches nothing; they are meant for tests and scripts where the data shape is known. Use `Parse` and the path-typed functions below for error-based handling.

`Get` returns the first match of `All` in document order, or `(nil, false)` when the path matches nothing. `All` returns `nil` (not an empty slice) when nothing matches. `AllSeq` is the lazy iterator variant — use it for early-break or streaming scenarios. `MustGet` and `MustAll` panic with a message naming the full expression and the furthest segment any branch of the evaluation reached — the one that stopped it:

```go
query.MustGet(root, "Orders.*.Discount.Code")
// panics: query.MustGet: path "Orders.*.Discount.Code" did not resolve at segment "Code"
```

### Pre-compiled path functions

Use these when evaluating the same path against many roots, or when you need to handle syntax errors explicitly. None of them panics.

```go
func Parse(expr string) (Path, error)
func GetPath(root gobspect.Value, p Path) (gobspect.Value, bool)
func AllPath(root gobspect.Value, p Path) []gobspect.Value
func AllPathSeq(root gobspect.Value, p Path) iter.Seq[gobspect.Value]
func KeysPath(root gobspect.Value, p Path) ([]string, bool)
```

```go
p, err := query.Parse("Orders.*.Customer[Name=?*].Address")
if err != nil {
    log.Fatal(err)
}
for _, root := range roots {
    addrs := query.AllPath(root, p)
    // ...
}
```

A syntax error is a `*query.ParseError` carrying the expression, the byte offset of the problem, and a message:

```go
_, err := query.Parse("Orders[Status")
// err.Error() == `at position 6 in "Orders[Status": unclosed '['`
```

`Path.String()` returns the canonical form of a path, which parses back to the same path.

`AllPathSeq` returns a lazy iterator; use it when you may break early or want to stream results without accumulating a slice:

```go
for addr := range query.AllPathSeq(root, p) {
    fmt.Println(addr)
    // break here is safe — iteration stops immediately
}
```

The one-off string counterpart is `AllSeq(root, expr)`, which panics on invalid expressions just like `All`.

### Splitting a list of paths: `SplitPaths`

```go
func SplitPaths(expr string) []string
```

`SplitPaths` splits a comma-separated list of path expressions, such as the keys of gq's `-sort` flag, at the commas outside filters: the commas a path would read as projection separators. It reads filters exactly as `Parse` does, so a comma inside one stays in its piece, whether the pattern is quoted or not, and a `"` in the middle of an unquoted pattern is plain text:

```go
query.SplitPaths(`Tags[Name=a,b].N,Score`) // ["Tags[Name=a,b].N", "Score"]
query.SplitPaths(`[Note="x,y"],[A=x"y],B`) // [`[Note="x,y"]`, `[A=x"y]`, "B"]
```

The pieces keep their whitespace and are not validated; parse each with `Parse`. A filter that does not parse ends the splitting, so the rest of the list is one piece and parsing it reports the problem. Since a list item cannot be a projection, a list cannot name a map key that contains a comma.

### `Keys` for exploration

`Keys` returns the navigable keys at a given path — useful when you do not know the schema ahead of time.

```go
keys, ok := query.Keys(root, "")
// StructValue root → ["Orders", "Meta", "CreatedAt"]

keys, ok = query.Keys(root, "Orders")
// SliceValue → ["0", "1", "2"]

keys, ok = query.Keys(root, "Orders.0")
// StructValue → ["ID", "Customer", "Items", "PlacedAt"]

keys, ok = query.Keys(root, "Meta")
// MapValue (map[string]string) → ["env", "region", "version"], in stream order
```

Returns `(nil, false)` for scalar, opaque, and nil nodes that have no navigable children.

### Static schema resolution: `SchemaAt`

```go
func SchemaAt(schema *gobspect.Schema, rootTypeExpr string, p Path) (string, error)
```

`SchemaAt` walks a `Path` against a `*gobspect.Schema` (not a value) and returns the type expression of the result. It is purely structural: use it to answer "what type will this query produce?" without running the query against any data.

```go
schema, _ := ins.Stream(r).Schema()
p, _ := query.Parse("Items.*.Price")
t, err := query.SchemaAt(schema, "Order", p)
// t == "float"
```

It works on schemas read from real streams. `gobspect.FormatSchema` writes composite field types in terms of the names it declares (`[]LineItem`, `map[string]Node`), so results come back in that form. A `rootTypeExpr` may also be written the way gob names composite types on the wire, as `reflect` prints them (`[]main.LineItem`, `map[string]*main.Node`): pointers are dropped, since gob flattens them, and a package-qualified name falls back to the bare one.

The result follows the runtime:

- A field step on a map needs string (or interface) keys, and so does an index, since an index on a map looks up a string key. `map[int]T` is not navigable by path, and `SchemaAt` reports an error for it.
- A step into an `interface{}` value yields `"interface{}"`: the concrete type is known only per value.
- A filter right after `*` or `..` keeps the type of the nodes it tests; a filter elsewhere yields the element type of a collection, or keeps the type of any other node. Either way `SchemaAt` reports an error when no value of the type could pass the filter (the type lacks the field).
- A projection yields a synthetic struct type, written as a Go anonymous struct: `Items.*.SKU,Address/Zip` gives `"struct { SKU string; Zip string }"`, and later segments navigate it like any struct (`Items.*.SKU,Price.Price` is `"float"`). A column whose path cannot resolve on the type is filled with `NilValue` at runtime, so its type is `"nil"`.

When a path contains a recursive-descent segment (`..`), `SchemaAt` widens its search to every type reachable from the current candidates and reports the **union** of distinct result types as a pipe-joined string (`"int|string"`) in sorted order. For `map[string]T` fields, the value type `T` is also a candidate because any runtime string key could match the descent name, and an `interface{}` could hold anything:

```go
// Order{Items []LineItem; ByKey map[string]LineItem}, LineItem{SKU string; Price float64}
p, _ := query.Parse("..Price")
t, _ := query.SchemaAt(schema, "Order", p)
// t == "LineItem|float": a ByKey entry keyed "Price" holds a LineItem
```

Filters directly following a wildcard descend (`..[Status=active]`) are per-node predicates, matching the runtime: the result is the union of reachable types that could satisfy the filter — named struct types declaring the field, plus string-keyed map types and interfaces. `[Field!!]` keeps every reachable type, since any node lacking the field passes.
