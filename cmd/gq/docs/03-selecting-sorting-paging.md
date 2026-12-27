---
title: Selecting, sorting, and paging
---

A gob stream often holds many top-level values, and a query with wildcards or filters can produce many matches. This page covers the flags that narrow, order, and window that match set: `-index`, `-offset`, `-limit`, and the `-sort` family.

## Picking values by position

`-index N` prints only the Nth top-level value in the stream (0-based). The default, `-1`, prints all values.

```sh
# Print the very first value
gq -index 0 -f demo_data.gob

# The third value, as JSON
gq -index 2 -format json -f demo_data.gob
```

An index past the end of the stream is an error (exit 1), reported with the number of values the stream actually holds, so a typo never passes for an empty result:

```sh
gq -index 1500 -f demo_data.gob
```

```text
gq: index out of range: index 1500, stream has 1500 values
```

With `-skip-errors`, a value skipped as corrupt keeps its position, so the values after it keep their numbers, and an `-index` that names the skipped value is an error (exit 1): `gq: index names a skipped value: value 1 is corrupt and was skipped`.

Positions follow **wire order** — the order in which values were written to the stream. That order is not guaranteed to be stable across re-encodings: if the producing program encodes from a Go map or another unordered source, the same data can arrive in a different order next time. Treat `-index` as a way to poke at a specific file, not as a durable identifier for a record.

## Pagination

`-offset` and `-limit` window the match set produced by the query:

- `-offset N` skips the first N matches.
- `-limit N` stops after N matches (0, the default, means no limit).

```sh
# First 10 results
gq -limit 10 -f demo_data.gob

# Results 21 to 30
gq -offset 20 -limit 10 -f demo_data.gob
```

Without `-sort`, pagination follows wire order, with the same stability caveat as `-index`. With `-sort`, `-offset` and `-limit` apply to the **sorted** result set, so pages are stable across invocations as long as the sort keys are unique (or the input is otherwise stable):

```sh
# Page 3 of results sorted by date (10 per page)
gq -sort PlacedAt -offset 20 -limit 10 -f demo_data.gob
```

As a bonus, `-limit` without `-sort` lets gq stop reading the stream early — useful for a quick peek at a huge file.

## Sorting

`-sort` accepts a single sort key or a comma-separated list, and sorts all matches before emitting output. A key is a column name or, more generally, a path into each match written in the query syntax: `Name`, `Address.Zip` for a nested field, or `.` for the match itself. Each entry may take a `:asc` or `:desc` suffix; entries without a suffix use the default direction, which is ascending unless `-sort-desc` is set.

```sh
# Sort orders by customer name
gq -sort Customer -f demo_data.gob

# Multi-key sort: status then date, both descending
gq -sort Status,PlacedAt -sort-desc -f demo_data.gob

# Mixed directions: status ascending, date descending
gq -sort Status,PlacedAt:desc -f demo_data.gob
```

The last, projected to three columns and cut to its first three rows:

```sh
gq -sort Status,PlacedAt:desc -limit 3 -format csv -f demo_data.gob 'ID,Status,PlacedAt'
```

```text
ID,Status,PlacedAt
1934,cancelled,2024-03-30T20:54:00Z
1021,cancelled,2024-03-30T20:16:00Z
1198,cancelled,2024-03-30T20:04:00Z
```

Sorting works with every output format and on match sets produced by both whole records and field projections (`.Items.*.SKU,Price`). Keys apply to the matches, after the query, so a key must name a part of what the query yields, and a query that yields scalars sorts with `.`:

```sh
# Nested key: orders by the price of their first line item
gq -sort Items.0.Price -f demo_data.gob

# Scalar matches: every price, cheapest first
gq -sort . -limit 5 -f demo_data.gob '.Items.*.Price'
```

The second prints:

```text
0.05
0.06
0.13
0.14
0.16
```

A key that matches several values in one match (`Items.*.Price`) sorts by the first of them. A comma inside a filter, as in `Items[SKU=A,B].Qty` or `Items[Note="x,y"].Qty`, is part of the key; every comma outside a filter separates keys, so a map key that contains a comma cannot be a sort key.

Only `:asc` and `:desc` (in any letter case) are directions. Any other colon belongs to the path, where it is an ordinary name character: `-sort Labels.app:tier` sorts by the map key `app:tier`, and `Log[At=12:30].Msg` is one key. A misspelled direction is therefore a path too: `Name:dsc` sorts by a field named `Name:dsc`, which is usually missing. To sort by a key that itself ends in `:asc` or `:desc`, add an explicit direction after it: `Labels.x:desc:asc`.

Two more flags tune comparison behavior:

- `-sort-fold` makes string comparison case-insensitive under Unicode simple case folding, the folding Go's `strings.EqualFold` uses: `Go`, `GO` and `go` tie, and so do `k` and the Kelvin sign `K`. It is not full case folding — `ß` and `SS` stay distinct — and it is not locale-aware: characters compare by their lower-case code point, not by any language's collation order. It reaches every string a key selects, including strings inside composite keys.
- `-sort-drop-missing` excludes rows that are missing **all** sort keys. By default such rows are kept and sort as if the key were nil — the lowest rank, so they come first in ascending order and last in descending order.

```sh
# Case-insensitive, dropping records without a Customer field
gq -sort Customer -sort-fold -sort-drop-missing -f demo_data.gob
```

Note that gob omits zero-valued fields on the wire, so a field that was encoded as `""` or `0` looks identical to one that was never set — both count as missing for `-sort-drop-missing`.

The three `-sort-*` flags are only meaningful alongside `-sort`; passing one without it is a usage error (exit 2).

## How mixed values compare

A sort key can land on values of different kinds — a field that holds a string in one record and a number in another. gq imposes a total ordering across kinds so the sort is always well-defined:

```text
nil < bool < number < complex < string < bytes < opaque < struct < map < slice < array
```

Within the numeric group, signed integers, unsigned integers, and floats compare by exact magnitude: there is no rounding through `float64`, so integers past 2^53 compare correctly against each other and against floats. `NaN` sorts before every other number. Numbers held in an `any` field sort by value whatever their concrete types, so `1`, `100.0`, `50` and `2.5` come out as `1`, `2.5`, `50`, `100.0`; equal numbers of different types (`5` and `5.0`) order int, uint, float.

Opaque values that gobspect decodes as numbers (`big.Int`, `big.Rat`, `big.Float`, decimals) and times sort by the value they encode, not by their text: 9 before 10, and 5 s before 5.5 s. Other opaque values sort by their raw bytes.

Composite values (structs, maps, slices, arrays) compare structurally: structs by type name and then field by field in name order, maps entry by entry in key order, slices and arrays element by element. That keeps the ordering total, but it is rarely a meaningful sort order, so pick a scalar key when you can.

## Sorting projected columns

Field projections can reach into nested structs with `/`: the projection `Address/Zip` pulls `Zip` out of the nested `Address` struct, and the resulting column is named after the **last** `/`-component. `-sort` matches on that column name:

On a stream of orders whose line items have a nested `Address` struct:

```sh
# The projection Address/Zip produces a column named "Zip"
gq -sort Zip -f data.gob '.Items.*.SKU,Price,Address/Zip'
```

So the rule is: whatever name appears in the header row of csv/tsv output is the name `-sort` expects.

## Memory and large streams

`-sort` must see every match before it can emit the first row, so it **materializes the full match set in memory**. For most files this is fine; for very large streams it may not be. The streaming alternative is to leave `-sort` off and sort externally — for example, pipe csv output through `sort(1)`:

```sh
# Sort by the second column without holding the stream in memory
gq -format csv -no-headers -f demo_data.gob 'ID,Customer' | sort -t, -k2
```

`-offset`/`-limit` without `-sort` also stream, stopping early once the window is filled.

Sorting interacts with the `-hetero` table modes (described in [Heterogeneous types in tables](02-output-formats.md#heterogeneous-types-in-tables)):

- **`-hetero partition`** — `-sort` sorts within each partition independently; the partitions themselves are emitted in the order each type first appears in the stream.
- **`-hetero union`** — `-sort` sorts across the unified row set. Rows from one type that lack a sort key contributed by another type's columns follow the usual missing-key rule: nil-ranked by default, excluded with `-sort-drop-missing`. Note that `union` buffers all rows anyway, so it adds no extra memory cost on top of `-sort`.
