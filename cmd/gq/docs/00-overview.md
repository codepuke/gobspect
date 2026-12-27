---
title: "gq: a jq for gob streams"
---

## What gq is

`gq` is a command-line tool for inspecting Go gob binary streams, in the spirit of jq. It decodes arbitrary `.gob` files **without requiring the original Go type definitions** — the gob wire format embeds enough type information to reconstruct every value, and `gq` reads that directly.

It is strictly decode-only: `gq` never writes or re-encodes gob data. What it does do:

- Dump any gob stream as human-readable, colorized output.
- Navigate and filter values with jq-style query expressions (`'[Status=shipped].Customer'`).
- Export to JSON, JSON Lines, CSV, or TSV for downstream tools.
- Recover the Go-style type schema embedded in a stream, summarize stream statistics, aggregate numeric fields, and diff two streams structurally.

Opaque types that gob encodes as binary blobs — `time.Time`, `math/big.Int`, UUIDs, decimals — are recognized and rendered as readable values, not hex dumps.

`gq` is built on [gobspect](../../../docs/00-overview.md), the Go library that does the decoding, so a Go program can do everything `gq` does. For an AI assistant, [gobspect-mcp](https://github.com/codepuke/gobspect-mcp/blob/main/docs/00-overview.md) offers the same decoding, querying and export as MCP tools.

## Installation

```sh
go install github.com/codepuke/gobspect/cmd/gq@latest
```

Requires Go 1.26 or later to build. The result is a single static binary; the machine you run it on needs nothing else.

`go install` puts the binary in `$(go env GOPATH)/bin`. If your shell cannot find `gq`, add that directory to your `PATH`:

```sh
export PATH="$PATH:$(go env GOPATH)/bin"
```

## Getting sample data

The gobspect module ships a small generator that writes a synthetic stream of 1500 orders, with nested slices, a map and `time.Time` values. It needs Go but no checkout:

```sh
go run github.com/codepuke/gobspect/cmd/demo@latest demo_data.gob
```

The examples on these pages run on `demo_data.gob` and show its real output. An example that needs a stream of another shape says so. Any other gob file works too: anything written by Go's `encoding/gob` package, compressed or not.

Like most gob files, `demo_data.gob` is a sequence of top-level records, one per `Encode` call, and a query addresses their fields directly: `.Customer`, not `.Orders.*.Customer`.

## First look at a file

Point `gq` at a file with `-f` (or pipe the stream into stdin) and it prints every value in the stream as an indented tree. `demo_data.gob` holds 1500 orders, so start with the first, `-index 0`:

```sh
gq -index 0 -f demo_data.gob
```

```text
Order{
  Customer: "Bob"
  ID: 1000
  Items: []LineItem{
    LineItem{
      Price: 47.5
      Quantity: 9
      SKU: "D2"
    }
  }
  PlacedAt: 2024-03-26T21:56:00Z
  Status: "cancelled"
  Tags: map[string]string{"region": "US", "source": "web"}
}
```

Before diving into values, it often pays to look at the shape of the data. `-schema` renders the Go-style type declarations embedded in the stream:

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

And `-stats` sizes the stream without printing individual values — message and byte counts, the dominant types, and how often each struct field is actually populated:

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

[Schema, stats, aggregation, diff](04-schema-stats-aggregation-diff.md) covers these modes in depth.

## A taste of queries

The optional positional argument is a query expression — dot-separated path segments in the spirit of jq. Each query runs against every top-level record, and each match prints on its own line:

```sh
# A field of each record: the first three customers
gq -limit 3 -f demo_data.gob .Customer
```

```text
"Bob"
"Eve"
"Charlie"
```

```sh
# Filter: how many orders have shipped?
gq -count -f demo_data.gob '[Status=shipped]'
```

```text
292
```

```sh
# Filter inside each order: the SKUs of line items over 30
gq -limit 5 -f demo_data.gob '.Items[Price>30].SKU'
```

```text
"D2"
"Y12"
"X9"
"B1"
"D2"
```

```sh
# Project fields and export as CSV
gq -format csv -limit 3 -f demo_data.gob 'ID,Customer,Status'
```

```text
ID,Customer,Status
1000,Bob,cancelled
1001,Eve,delivered
1002,Charlie,delivered
```

Quote expressions containing `*`, `[`, or `!` so the shell passes them through untouched. Flags may come before or after the query. The full syntax (wildcards, recursive descent, filters, projections) is on the [Query language](01-query-language.md) page, and the output side (`-format`, colors, tabular options) is on the [Output formats](02-output-formats.md) page.

## Compressed input

Compressed input — gzip, zstd, xz, bzip2, or a single-file zip archive — is detected by content, not filename. A compressed file passed to `-f` or `-diff` is decompressed automatically regardless of its extension, and the same applies to stdin:

```sh
gzip -k demo_data.gob
gq -count -f demo_data.gob.gz
cat demo_data.gob.gz | gq -count
```

Both commands print `1500`. One compression layer is removed; a gzipped file inside a zip is not unwrapped twice.

A zip archive keeps its directory at the end, so it needs random access. A file passed to `-f` (or redirected with `<`) is read in place. A zip piped into stdin has to be buffered in memory first; `gq` caps that buffer at 1 GiB, or at the `-read-limit` value plus 1 MiB of headroom for the archive's own metadata when `-read-limit` is set.

An xz file declares the dictionary its decoder needs, and `gq` refuses one that declares more than 64 MiB, the dictionary of `xz -9` and so of every preset. A file made with a larger custom dictionary is reported as an error; decompress it with `xz -d` first.

When inspecting untrusted files, set `-read-limit N` to cap the number of decompressed bytes read — a small compressed input can expand enormously (a "zip bomb"). `gq` errors out instead of decoding past the cap; the default of 0 means no limit. For a file you did not produce, here `untrusted.gob.zst`:

```sh
gq -read-limit 104857600 -f untrusted.gob.zst
```

## Exit codes

| Code | Meaning |
|------|---------|
| 0 | Success, or broken pipe (stdout closed early, e.g. by `head`) |
| 1 | Decode error, write error, an `-index` out of range or naming a skipped value, or path not found (without `-null-on-miss`) |
| 2 | Usage error: bad flags, invalid query expression, too many arguments, no input (no `-f` and stdin is a terminal), or a non-numeric value under `-sum`, `-min`, `-max` or `-avg` |

`-diff` follows the `diff(1)` convention instead: 0 when the two streams are identical, 1 when any position differs, and 2 on any error. With `-null-on-miss`, a query that matches nothing prints `null` (nothing, in `csv`/`tsv`) and exits 0 instead of 1 — see [Misses and null](01-query-language.md#misses-and-null). The [Flag reference](05-reference.md#exit-codes) has the details.
