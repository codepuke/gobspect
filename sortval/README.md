# gobspect/sortval

Package `sortval` sorts sequences of [`gobspect.Value`](../README.md) nodes by keys that [query](../query/README.md) paths select from each value.

```
import "github.com/codepuke/gobspect/sortval"
```

## Overview

`sortval` is designed for pipelines that collect decoded values and need to present them in a user-specified order. It handles multi-key sorting, per-key direction, nested keys, a configurable `gobspect.Comparer` (for example case-insensitive strings), and optional exclusion of rows that lack every sort key.

```go
stream := ins.Stream(r)

// Collect all results, then sort by "Name" ascending.
spec, err := sortval.ParseSortSpec("Name", sortval.ParseOptions{})
if err != nil { ... }

var results []gobspect.Value
for v, err := range stream.Values() {
    if err != nil { ... }
    results = append(results, v)
}

sorted := sortval.SortMatches(sortval.SeqOf(results), spec)
for _, v := range sorted {
    fmt.Println(gobspect.Format(v))
}
```

## SortSpec

```go
type SortKey struct {
    Path query.Path // selects the key from each value; the empty Path is the value itself
    Desc bool       // true = descending for this key
}

type SortSpec struct {
    Keys        []SortKey         // in priority order (first key is primary)
    Comparer    gobspect.Comparer // orders the keys; the zero Comparer is gobspect.CompareValues
    DropMissing bool              // exclude rows missing ALL sort keys
}
```

Each key carries its own direction, so a single spec can mix ascending and descending. A key's `Path` is resolved against each value as `query.GetPath` resolves it: `Name` selects a field (or a string map key), `Address.Zip` a nested field, and the empty path the value itself, which is how a sequence of scalars sorts. A path that matches several values sorts by the first. Build a `SortSpec` with `ParseSortSpec` or by constructing it directly.

### ParseSortSpec

```go
type ParseOptions struct {
    Desc        bool              // direction of keys without a suffix
    Comparer    gobspect.Comparer // copied into the SortSpec
    DropMissing bool              // copied into the SortSpec
}

func ParseSortSpec(expr string, opts ParseOptions) (SortSpec, error)
```

`expr` is the syntax of gq's `-sort` flag: a comma-separated list of keys, each a query path with an optional leading `.` (`.` alone is the value itself) and an optional direction suffix, `:asc` or `:desc` (case-insensitive). Keys without a suffix take `opts.Desc`. Returns an error if `expr` is empty, a key is empty, a direction has no path before it, or a path does not parse.

Keys are split with `query.SplitPaths`, which uses the query parser's own reading of filters: a comma inside a filter, quoted pattern or not, belongs to the path (`Tags[Name=a,b]`, `[Note="x,y"]`, `[A=x"y]`), and every comma outside one separates keys.

Only `:asc` and `:desc` are directions. Any other colon is part of the path, where it is an ordinary name character, so `Labels.app:tier` sorts by the map key `app:tier`, and a misspelled direction such as `Name:dsc` sorts by a field named `Name:dsc`, which is usually missing. A key whose last name itself ends in `:asc` or `:desc` needs an explicit direction after it: `Labels.x:desc:asc` sorts ascending by the key `x:desc`. A map key that contains a comma cannot be a sort key, as no query path can name it outside a projection.

```go
// Sort by "Name" ascending, then "Score" descending.
spec, err := sortval.ParseSortSpec("Name,Score:desc", sortval.ParseOptions{})

// Sort everything descending unless an explicit ":asc" suffix appears,
// comparing strings case-insensitively.
spec, err = sortval.ParseSortSpec("Score,Name", sortval.ParseOptions{
    Desc:     true,
    Comparer: gobspect.Comparer{Fold: true},
})

// Sort scalar values, such as the matches of ".Items.*.Price", by value.
spec, err = sortval.ParseSortSpec(".", sortval.ParseOptions{})
```

### Compare

```go
func (s SortSpec) Compare(a, b gobspect.Value) int
```

Compares two values by the spec's `Keys` in priority order, with `s.Comparer`. Returns -1, 0, or +1. Each key's `Desc` flag is applied independently. A key missing from a value compares as `NilValue{}`. `Compare` resolves the keys on every call; `SortMatches` resolves them once per value.

## SortMatches

```go
func SortMatches(matches iter.Seq[gobspect.Value], spec SortSpec) []gobspect.Value
```

Drains the sequence into a slice, resolving each value's keys once, optionally filters rows missing all sort keys (when `spec.DropMissing` is true), and sorts the result stably. Returns the sorted slice.

```go
sorted := sortval.SortMatches(sortval.SeqOf(results), spec)
```

## SeqOf

```go
func SeqOf(vals []gobspect.Value) iter.Seq[gobspect.Value]
```

Converts a `[]gobspect.Value` slice into an `iter.Seq[gobspect.Value]`. Useful when you have already accumulated results and want to pass them to `SortMatches`.

## Missing keys

A value lacks a key when its path matches nothing: the field is absent, or the value is not a struct or map at all. Missing keys sort as `NilValue{}`, below every other value in ascending order. `InterfaceValue` wrappers, any number of them, are looked through at every step of the path.

Fields that exist on some rows but not others are handled gracefully: present rows sort by the real value, absent rows produce `NilValue{}`. Gob omits zero-valued struct fields from the wire, so a field encoded as `0` or `""` is missing too.

## DropMissing

When `SortSpec.DropMissing` is true, `SortMatches` excludes any row that is missing **all** sort keys. If a row has at least one of the specified keys, it is kept.

```go
// Exclude rows where none of "Score" or "Rank" are present.
spec, _ := sortval.ParseSortSpec("Score,Rank", sortval.ParseOptions{DropMissing: true})
sorted := sortval.SortMatches(sortval.SeqOf(results), spec)
```

## Value comparison

Keys compare with `spec.Comparer`, a [`gobspect.Comparer`](../docs/01-api.md#comparing-values); nothing is compared by its rendered text. The values a key selects order by value first: interface layers only break ties, so the numbers in an `any` field sort by magnitude whatever their concrete types. Across kinds the order is:

| Kind | Notes |
|------|-------|
| `NilValue` | lowest; also every missing key |
| `BoolValue` | false < true |
| `IntValue`, `UintValue`, `FloatValue` | one group, by exact numeric value (no `float64` rounding); `NaN` first; equal values order int, uint, float, and `-0` just before `0` |
| `ComplexValue` | by real part, then imaginary part |
| `StringValue` | byte by byte (code point order); with `Comparer{Fold: true}`, under Unicode simple case folding (`strings.EqualFold`'s: `"ß"` and `"SS"` stay distinct) |
| `BytesValue` | byte by byte |
| `OpaqueValue` | by decoder, then by the value it encodes where `gobspect.CompareOpaque` orders it (`big.Int`, `big.Rat`, `big.Float`, decimals, and times by instant), else by raw bytes |
| `StructValue` | by type name, then field by field in name order |
| `MapValue` | by type labels, then entry by entry in key order |
| `SliceValue`, `ArrayValue` | by type labels, then element by element |
