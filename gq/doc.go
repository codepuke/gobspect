// Package gq implements the gq query engine as a library: the shared logic
// behind the gq command-line tool, exported so that other frontends (such as
// MCP servers) can offer the same behavior without reimplementing it.
//
// The package provides three pieces:
//
//   - [Pipeline] drives a decoded [gobspect.Stream] through the standard
//     result-iteration steps — top-level value indexing, query matching,
//     sorting, offset, and limit. [Pipeline.Results] yields the results as an
//     iterator; [Pipeline.Run] delivers them to a [Sink]; and the turnkey
//     drivers [Pipeline.RunRender] and [Pipeline.RunTabular] write them out.
//   - [Render] writes a single [gobspect.Value] in one of the gq output
//     formats (pretty, json, jsonl) with the raw, compact, and color switches.
//   - [Aggregate] reduces a result sequence, typically [Pipeline.Results],
//     numerically (count, sum, min, max, avg), exactly across the whole
//     int64 and uint64 range and in float64 only when a float takes part or
//     a sum outgrows 64 bits.
//
// The semantics are the gq command's semantics: consult the gq README for the
// meaning of index, offset, limit, sort specs, and the output formats. When a
// behavior question arises, the answer is "whatever gq does" — the command is
// built on this package.
package gq
