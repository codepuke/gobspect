---
title: "Schema, stats, aggregation, diff"
---

Beyond printing values, `gq` has a set of special modes that answer questions *about* a stream: what types it contains (`-schema`, `-types`), how big it is and what dominates it (`-stats`), a single number computed over the matches (`-count`, `-sum`, `-min`, `-max`, `-avg`), and how it differs from another stream (`-diff`). This page covers each in turn.

## Mode flags

Each of these flags selects an exclusive mode:

| Flag | Mode |
|------|------|
| `-schema` | Print the recovered type schema and exit |
| `-types` | Print raw type definitions as JSON and exit |
| `-stats` | Print stream-level statistics and exit |
| `-diff PATH` | Structural diff against another gob file |
| `-count`, `-sum`, `-min`, `-max`, `-avg` | Aggregate the match set to a single value |

Only one mode may be active at a time. Combining two mode flags — say `-schema` with `-diff`, or `-sum` with `-count` — is a usage error: `gq` exits 2 with a message naming the conflict rather than guessing which one you meant.

The same strictness applies to flags that a mode would ignore. Passing `-format csv` with `-stats`, or `-sort` with `-schema`, is rejected with a usage error instead of being silently dropped. Input-selection and decode flags (`-f`, `-read-limit`, and `-skip-errors` everywhere but `-diff`) and `-no-color` work in every mode; `-color` only where there is color to force (`pretty` diffs and `go` schemas). The [Flag reference](05-reference.md#flag-compatibility) has the full compatibility table.

## Schema

`-schema` renders the Go-style type declarations embedded in the stream — the shape of the data, recovered without any access to the original source code:

```sh
gq -schema -f demo_data.gob
```

```text
type LineItem struct {
  Price     float
  Quantity  int
  SKU       string
}

type Order struct {
  Customer  string
  ID        uint
  Items     []LineItem
  PlacedAt  Time  // GobEncoder
  Status    string
  Tags      map[string]string
}

type Time // GobEncoder
```

Types are declared in order of name, and each struct's fields in the order the stream defines them, which is the order of the Go declaration. Types whose values were encoded as opaque byte blobs get a declaration of their own and a comment on every field that uses them (`// GobEncoder`, and similar annotations for the other marshaling interfaces), so you can see where custom binary encodings hide inside otherwise plain structs. gob records only an opaque type's bare name, so there is no structure to declare.

Pass `-schema-format json` for a machine-readable rendering suitable for downstream tooling — code generators, documentation pipelines, compatibility checkers:

```sh
gq -schema -schema-format json -f demo_data.gob
```

The output is a JSON array of type declarations with `name`, `id` (the stream type ID behind the declaration), `kind`, and kind-specific keys (`fields`, `target`, `annotation`).

For a lower-level view, `-types` prints the raw wire-format type definitions as JSON — each type's stream-scoped ID, name and kind, its fields with their type IDs, and its key and element type references, exactly as they appear in the stream. It is mostly useful for debugging gob encodings themselves; for everyday "what's in this file" questions, `-schema` is the friendlier answer.

```sh
gq -types -f demo_data.gob
```

```json
[
  {
    "id": 64,
    "name": "Order",
    "kind": "struct",
    "fields": [
      {
        "name": "Customer",
        "typeId": 6
      },
      {
        "name": "ID",
        "typeId": 3
      },
      {
        "name": "Items",
        "typeId": 66
      },
      {
        "name": "PlacedAt",
        "typeId": 67
      },
      {
        "name": "Status",
        "typeId": 6
      },
      {
        "name": "Tags",
        "typeId": 68
      }
    ]
  },
  {
    "id": 66,
    "name": "[]main.LineItem",
    "kind": "slice",
    "elem": {
      "id": 65,
      "name": "LineItem"
    }
  },
  {
    "id": 65,
    "name": "LineItem",
    "kind": "struct",
    "fields": [
      {
        "name": "Price",
        "typeId": 4
      },
      {
        "name": "Quantity",
        "typeId": 2
      },
      {
        "name": "SKU",
        "typeId": 6
      }
    ]
  },
  {
    "id": 67,
    "name": "Time",
    "kind": "gob-encoder"
  },
  {
    "id": 68,
    "name": "map[string]string",
    "kind": "map",
    "key": {
      "id": 6,
      "name": "string"
    },
    "elem": {
      "id": 6,
      "name": "string"
    }
  }
]
```

Definitions appear in wire order. An anonymous composite such as the slice or the map carries the name gob gives it, which is how Go's `reflect` prints the type (`[]main.LineItem`), and an empty `name` when gob sends none, as it does for the slice when a stream's top-level value is a `[]LineItem`. Keys are lowercase, as in `-schema -schema-format json`, and `kind` is one of `struct`, `map`, `slice`, `array`, `gob-encoder`, `binary-marshaler`, or `text-marshaler`; keys that don't apply to a kind are omitted.

## Stream statistics

`-stats` summarizes a stream without emitting individual values. It is handy for sizing a file, spotting the dominant types, or seeing which struct fields are actually populated:

```sh
gq -stats -f demo_data.gob
```

```text
messages: 1505 (value messages: 1500, type defs: 5)
body bytes: 174840
opaque values: 1500 decoded, 0 undecoded

by type:
  Order                       1500 values      174624 bytes  (struct)
    Customer                  1500 (100.0%)
    ID                        1500 (100.0%)
    Items                     1500 (100.0%)
    PlacedAt                  1500 (100.0%)
    Status                    1500 (100.0%)
    Tags                      1500 (100.0%)
```

The per-type breakdown lists how many values of each type appear and how many bytes they occupy. Types are those of the top-level values as written on the wire, so a stream of plain `int` or `string` values gets an `int` or `string` row marked `(builtin)`. The counts include the extra messages gob writes when an interface field holds a type the stream has not seen yet — its type definitions count as type-definition messages, the rest toward the value that pulled them in. For struct types, and for top-level interface values holding a struct, it goes one level deeper: a field-presence table showing what fraction of values carry each field. Because gob omits zero-valued fields on the wire, presence percentages double as a quick profile of your data — a field at 12% is zero-valued in 88% of records.

The `opaque values` line counts binary blobs from `GobEncoder`-style types: how many `gq` decoded with a built-in decoder (such as `time.Time` or `math/big.Int`) versus how many it could only show as raw bytes. When some decodings were guesses, made from a blob's content because gob sent no type name, it adds how many, as in `2304 decoded (12 guessed)`. Type and field names are escaped as in pretty output, so a crafted stream can't inject terminal sequences.

Pair with `-format json` for machine-readable statistics suitable for scripting or trend tracking. The keys are lowercase (`totalMessages`, `byType`, `valueCount`, `bodyBytes`, `fieldPresence`, ...) and each type's `kind` is a string:

```sh
gq -stats -format json -f demo_data.gob | jq '.byType[0]'
```

```json
{
  "typeId": 64,
  "name": "Order",
  "kind": "struct",
  "valueCount": 1500,
  "bodyBytes": 174624,
  "fieldPresence": {
    "Customer": 1500,
    "ID": 1500,
    "Items": 1500,
    "PlacedAt": 1500,
    "Status": 1500,
    "Tags": 1500
  }
}
```

`-stats` supports only two output formats: `pretty` (the default) and `json`. Anything else is a usage error.

## Aggregation

The aggregation flags reduce the match set to a single scalar and print it. `-count` needs no path; `-sum`, `-min`, `-max`, and `-avg` take a path expression evaluated relative to each match:

```sh
# How many orders are in the stream? 1500
gq -count -f demo_data.gob

# Total quantity over all line items: 25169
gq -sum Quantity -f demo_data.gob '.Items.*'

# Average line-item price of shipped orders only: 50.50264058679703
gq -avg Price -f demo_data.gob '[Status=shipped].Items.*'

# Largest order ID: 2499
gq -max ID -f demo_data.gob
```

The query expression filters the match set first; the aggregation path then picks the numeric field out of each match. This composes naturally with everything on the [Query language](01-query-language.md) page: filters, wildcards, recursive descent. An aggregation path that fans out contributes every value it reaches, each node once, so these three commands all sum the price of every line item:

```sh
# Each prints 223358.07999999897
gq -sum 'Items.*.Price' -f demo_data.gob
gq -sum '..Price' -f demo_data.gob
gq -sum Price -f demo_data.gob '.Items.*'

# Highest line-item price: 99.99
gq -max 'Items.*.Price' -f demo_data.gob

# Average quantity per line item: 5.591868473672517
gq -avg 'Items.*.Quantity' -f demo_data.gob
```

`-avg` divides by the number of values aggregated, here the 4,501 line items, not by the 1,500 orders it found them in.

The aggregation path must reach a number: an integer, an unsigned integer or a float. Anything else, including a string, a `time.Time` and the opaque numbers (`big.Int`, `big.Rat`, `big.Float`, `decimal.Decimal`), is a usage error that names the path, exit 2:

```sh
gq -sum PlacedAt -f demo_data.gob
```

```text
gq: -sum "PlacedAt": non-numeric value for aggregation: opaque
```

`-count` counts matches of any kind.

Aggregations are **single-pass and constant-memory**: they stream through the file without materializing the match set, so they are safe on files far larger than RAM.

Integer arithmetic is exact across the whole `int64` and `uint64` range. A sum, minimum, or maximum that fits either type prints in full, even when the running sum passed the `int64` limit on the way, so `-max ID` over 64-bit IDs is always exact. When a float value appears in the data, `-sum` and `-avg` become floating point, computed from the exact integer subtotal; `-min` and `-max` still print an integer exactly when an integer wins. A sum too large even for `uint64` falls back to floating point.

One caveat comes from the wire format itself: gob omits zero-valued fields, so a match whose aggregation path is absent (an encoded zero) is *skipped*, not counted as zero. `-avg` divides by the count of present values only, and `-min`/`-max` never see the omitted zeros. If your data legitimately contains zeros in the aggregated field, the true minimum may be lower and the true average may differ from what `gq` reports — cross-check with `-count` on a `[Field!]` existence filter if the distinction matters:

```sh
# How many matches actually carry a Price on the wire? 4501
gq -count -f demo_data.gob '.Items.*[Price!]'
```

## Structural diff

`-diff` compares two gob streams, aligning top-level values by position (the first value of one stream against the first value of the other, and so on), and emits a per-position delta tree. It is useful for spotting regressions between archived snapshots, here two of them:

```sh
gq -diff snapshot-2025-01.gob -f snapshot-2025-02.gob
```

Two runs of the demo generator write the same orders, so they compare equal:

```sh
go run github.com/codepuke/gobspect/cmd/demo@latest demo_copy.gob
gq -diff demo_data.gob -f demo_copy.gob
```

```text
(no differences)
```

The file named by `-diff` is the **before** side and the main input (`-f` or stdin) is the **after** side, as with `diff old new`: a `-` line shows a value only the `-diff` file has, and a `+` line a value only the input has. Both sides get automatic decompression — a gzipped snapshot diffs against a zstd one without any extra flags.

### What counts as a difference

`-diff` compares values structurally, by what they hold on the wire, never by how they print:

- **Struct fields match by name**, in any order. Gob omits zero-valued fields, so a field that changed *to* its zero value (`0`, `""`, `false`, an empty slice) shows as removed (`-`), and one that changed *from* zero as added (`+`).
- **Map entries match by key** and are listed in key order, so the output is the same on every run.
- **Slices and arrays compare position by position.** An element inserted near the front shows every later element as changed, not as one insertion.
- **The concrete type behind an interface counts.** A field of type `any` that held `Miles(5)` and now holds `Kilos(5)` is a change, shown with both type names, even though both print as `5`.
- **Numbers compare exactly.** `-0` and `0` differ (gob keeps the sign), every `NaN` equals every other, and type labels such as a struct's or a map's type name are part of the value.
- **JSON output keeps numbers and names exact**: integers past 2^53, such as `18446744073709551615`, are written in full, not rounded through `float64`, and a type or field name that is not valid UTF-8 is written as base64 with a `typeNameEncoding` or `nameEncoding` marker, as in `-format json` output.

Because differences are found by value, not by text, the two lines of a change can print alike: a decimal `1.5` and `1.50` both decode to `1.5`, an `int` and a `uint` 5 both print `5`, and two long strings may differ only past the point where the line is cut. Such lines end in a `//` note that names what differs:

```text
[0]
  ~ Item {
    Price:
      - 1.5  // raw ffffffff020f
      + 1.5  // raw fffffffe0296
  }
```

The note gives the kinds (`// int`, `// uint`), an opaque value's type name, encoding or raw bytes, or, for text cut short, both renderings from the first byte where they differ (`// at byte 201: …b"`).

Both streams are read in step, one value from each at a time, and each differing position is written as soon as it is found, so `-diff` handles streams larger than memory. A decode error in either stream still exits 2, after the positions already written; with `-format json` or `jsonl` the document is then incomplete.

### Exit codes

The exit code follows the `diff(1)` convention: **0 when the streams are identical, 1 when any position differs, and 2 on any error**, such as an unreadable or corrupt file or a failed write. A closed pipe is not an error: `gq -diff old.gob -f new.gob | head` exits 1 if a difference was found before `head` stopped reading, as `diff` does. That makes `-diff` usable directly in shell conditionals and CI checks, without mistaking a failure for a difference:

```sh
gq -diff expected.gob -f actual.gob >/dev/null
case $? in
  0) echo "snapshot unchanged" ;;
  1) echo "snapshot drifted" ;;
  *) echo "diff failed" >&2; exit 2 ;;
esac
```

Text output is colorized when stdout is a terminal — additions in green, removals in red, struct/map/slice headers in bold cyan, stream-position markers (`[N]`) dimmed. Use `-no-color` to force plain output for redirects and pagers that don't pass ANSI escapes through, or `-color` to force color on regardless of detection.

For machine consumption, pair `-diff` with `-format json` (one indented delta document) or `-format jsonl` (the same document, compact, on a single line), both always plain, uncolored output:

```sh
gq -diff old.gob -f new.gob -format json > delta.json
```

`-diff` supports `pretty`, `json`, and `jsonl` output; `csv` and `tsv` are usage errors in this mode. `-time-format` also applies, so timestamps inside the delta render in the layout you choose.
