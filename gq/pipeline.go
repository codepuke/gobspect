package gq

import (
	"errors"
	"fmt"
	"io"
	"iter"

	"github.com/codepuke/gobspect"
	"github.com/codepuke/gobspect/query"
	"github.com/codepuke/gobspect/sortval"
	"github.com/codepuke/gobspect/tabular"
)

// Sink consumes one matched value. Returning an error stops the pipeline; the
// error is surfaced to the caller wrapped in [SinkError].
type Sink func(gobspect.Value) error

// Pipeline drives a [gobspect.Stream] through the gq result-iteration steps:
// top-level value indexing, query matching, sorting, offset, and limit, in
// that order.
//
// The zero value applies the identity query to the first top-level value
// only, because an Index of 0 selects that value; set Index to [IndexAll] to
// process every value. Otherwise the zero value keeps stream order and
// applies no offset or limit.
//
// A Pipeline consumes its Stream via [gobspect.Stream.Values]; like the
// stream itself it is single-use per stream.
type Pipeline struct {
	// Path selects matches within each top-level value. The zero Path is the
	// identity: it matches the whole value.
	Path query.Path

	// Index restricts matching to the Nth top-level value (0-based).
	// Negative means all values. Note that the zero value of this field
	// selects only the first top-level value; use -1 (or [IndexAll]) for the
	// common match-everything case. An Index past the end of the stream is
	// an error matching [ErrIndexOutOfRange].
	//
	// Index counts stream positions: under [gobspect.WithSkipCorruptValues]
	// a skipped value keeps its position, so it does not shift the values
	// after it, and an Index naming it is an error matching
	// [ErrIndexSkipped].
	Index int

	// Offset skips the first N results after sorting.
	Offset int

	// Limit stops after N results have been delivered past the offset.
	// Zero means no limit.
	Limit int

	// Sort orders results before offset and limit apply. The zero SortSpec
	// keeps stream order and lets results stream incrementally; a non-empty
	// spec buffers all results before the first is delivered.
	Sort sortval.SortSpec

	// partitionSort sorts within each struct-type partition instead of
	// globally; RunTabular sets it for tabular.HeterogeneousPartition.
	partitionSort bool
}

// IndexAll is the [Pipeline.Index] value that matches every top-level value.
const IndexAll = -1

// ErrIndexOutOfRange is wrapped into the error a [Pipeline] reports when its
// Index names a top-level value past the end of the stream.
var ErrIndexOutOfRange = errors.New("index out of range")

// ErrIndexSkipped is wrapped into the error a [Pipeline] reports when its
// Index names a value the stream skipped as corrupt, under
// [gobspect.WithSkipCorruptValues].
var ErrIndexSkipped = errors.New("index names a skipped value")

// SinkError wraps an error returned by a [Sink], distinguishing output
// failures from stream decode failures. Error reports the underlying error's
// text unchanged, and Unwrap exposes it to [errors.Is] and [errors.As] — so
// e.g. a downstream pipe closure still matches errors.Is(err, syscall.EPIPE).
type SinkError struct{ Err error }

func (e *SinkError) Error() string { return e.Err.Error() }

// Unwrap returns the sink's error.
func (e *SinkError) Unwrap() error { return e.Err }

// Results returns an iterator over the pipeline's results: the query matches
// of the selected top-level values, sorted, then windowed by offset and
// limit. A stream decode error, or an Index past the end of the stream
// ([ErrIndexOutOfRange]), is yielded as the final element with a nil Value.
//
// Without a sort, results are yielded as they decode, and stopping the
// iteration early stops reading the stream. With a sort, every match is
// buffered before the first result is yielded.
//
// Results suits consumers that need neither a sink nor the matched flag of
// [Pipeline.Run], such as [Aggregate].
func (p Pipeline) Results(s *gobspect.Stream) iter.Seq2[gobspect.Value, error] {
	return p.results(s, new(bool))
}

// results chains the pipeline stages. *matched is set once the query has
// matched at least once, before offset and limit apply.
func (p Pipeline) results(s *gobspect.Stream, matched *bool) iter.Seq2[gobspect.Value, error] {
	return p.window(p.sorted(p.matches(s, matched)))
}

// matches is the index and query stage: it yields every query match inside
// the selected top-level values, in stream order.
func (p Pipeline) matches(s *gobspect.Stream, matched *bool) iter.Seq2[gobspect.Value, error] {
	return func(yield func(gobspect.Value, error) bool) {
		// n counts stream positions, skipped values included: the values
		// skipped before each one yielded are the growth of SkipCount.
		n, skips := 0, s.SkipCount()
		skipped := func() bool { // counts new skips; reports whether Index is one
			n, skips = n+s.SkipCount()-skips, s.SkipCount()
			return p.Index >= 0 && p.Index < n
		}
		for v, err := range s.Values() {
			if err != nil {
				yield(nil, err)
				return
			}
			if skipped() {
				yield(nil, fmt.Errorf("%w: value %d is corrupt and was skipped", ErrIndexSkipped, p.Index))
				return
			}
			n++
			if p.Index >= 0 && n-1 != p.Index {
				continue
			}
			for result := range query.AllPathSeq(v, p.Path) {
				*matched = true
				if !yield(result, nil) {
					return
				}
			}
			if p.Index >= 0 {
				return // the selected value is done; leave the rest unread
			}
		}
		switch {
		case p.Index < 0:
		case skipped():
			yield(nil, fmt.Errorf("%w: value %d is corrupt and was skipped", ErrIndexSkipped, p.Index))
		default:
			yield(nil, fmt.Errorf("%w: index %d, stream has %d values", ErrIndexOutOfRange, p.Index, n))
		}
	}
}

// sorted is the sort stage. Without sort keys it passes seq through;
// otherwise it buffers every result, sorts, and yields the sorted slice.
func (p Pipeline) sorted(seq iter.Seq2[gobspect.Value, error]) iter.Seq2[gobspect.Value, error] {
	if len(p.Sort.Keys) == 0 {
		return seq
	}
	return func(yield func(gobspect.Value, error) bool) {
		var all []gobspect.Value
		for v, err := range seq {
			if err != nil {
				yield(nil, err)
				return
			}
			all = append(all, v)
		}
		var sorted []gobspect.Value
		if p.partitionSort {
			sorted = sortPerPartition(all, p.Sort)
		} else {
			sorted = sortval.SortMatches(sortval.SeqOf(all), p.Sort)
		}
		for _, v := range sorted {
			if !yield(v, nil) {
				return
			}
		}
	}
}

// window is the offset and limit stage. It stops pulling from seq as soon
// as the limit is reached.
func (p Pipeline) window(seq iter.Seq2[gobspect.Value, error]) iter.Seq2[gobspect.Value, error] {
	return func(yield func(gobspect.Value, error) bool) {
		skipped, delivered := 0, 0
		for v, err := range seq {
			if err != nil {
				yield(nil, err)
				return
			}
			if skipped < p.Offset {
				skipped++
				continue
			}
			if !yield(v, nil) {
				return
			}
			delivered++
			if p.Limit > 0 && delivered >= p.Limit {
				return
			}
		}
	}
}

// Run drives s through the pipeline, delivering each result to sink.
//
// matched reports whether the query matched at least once, regardless of
// offset and limit; frontends use it to distinguish "no results" from "path
// not found". Decode errors from the stream, and [ErrIndexOutOfRange], are
// returned as-is; sink errors are returned wrapped in [SinkError]. Results
// already delivered before an error stand.
func (p Pipeline) Run(s *gobspect.Stream, sink Sink) (matched bool, err error) {
	for v, err := range p.results(s, &matched) {
		if err != nil {
			return matched, err
		}
		if err := sink(v); err != nil {
			return matched, &SinkError{Err: err}
		}
	}
	return matched, nil
}

// RunRender is [Pipeline.Run] with a sink that renders each result to w
// using [Render] with the given options.
func (p Pipeline) RunRender(s *gobspect.Stream, w io.Writer, o RenderOptions) (matched bool, err error) {
	return p.Run(s, func(v gobspect.Value) error { return Render(w, v, o) })
}

// RunTabular is [Pipeline.Run] with tp.WriteValue as the sink. When tp is in
// [tabular.HeterogeneousPartition] mode and a sort is set, results are sorted
// within each struct-type partition rather than globally, so row order agrees
// with the partitioned tables tp emits. RunTabular does not call tp.Flush;
// that remains the caller's responsibility (some heterogeneous modes buffer
// rows until Flush).
func (p Pipeline) RunTabular(s *gobspect.Stream, tp *tabular.Printer) (matched bool, err error) {
	p.partitionSort = tp.HeterogeneousMode() == tabular.HeterogeneousPartition
	return p.Run(s, tp.WriteValue)
}

// sortPerPartition buckets results by struct type (GobTypeID) in their first-
// arrival order, sorts within each bucket, and returns the concatenation.
// Values with GobTypeID == 0 (scalars, projections) form a single leading
// bucket. This matches the tabular partition printer's notion of a
// "partition", so sorted rows land inside the right table.
func sortPerPartition(results []gobspect.Value, spec sortval.SortSpec) []gobspect.Value {
	type bucket struct {
		id   int
		vals []gobspect.Value
	}
	order := []int{}          // bucket IDs in first-arrival order
	byID := map[int]*bucket{} // ID → bucket
	for _, v := range results {
		id := partitionID(v)
		b, ok := byID[id]
		if !ok {
			b = &bucket{id: id}
			byID[id] = b
			order = append(order, id)
		}
		b.vals = append(b.vals, v)
	}
	out := make([]gobspect.Value, 0, len(results))
	for _, id := range order {
		sorted := sortval.SortMatches(sortval.SeqOf(byID[id].vals), spec)
		out = append(out, sorted...)
	}
	return out
}

// partitionID returns the struct GobTypeID of v, unwrapping any interface
// layers. Non-struct values and structs with no type ID return 0.
func partitionID(v gobspect.Value) int {
	if sv, ok := gobspect.Unwrap(v).(gobspect.StructValue); ok {
		return sv.GobTypeID
	}
	return 0
}
