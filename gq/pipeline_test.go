package gq_test

import (
	"bytes"
	"encoding/csv"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/codepuke/gobspect"
	"github.com/codepuke/gobspect/gq"
	"github.com/codepuke/gobspect/query"
	"github.com/codepuke/gobspect/sortval"
	"github.com/codepuke/gobspect/tabular"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type person struct {
	Name  string
	Score int
}

type animal struct {
	Species string
	Legs    int
}

// encodeValues gob-encodes vals into a fresh buffer.
func encodeValues(t *testing.T, vals ...any) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	enc := gob.NewEncoder(&buf)
	for _, v := range vals {
		require.NoError(t, enc.Encode(v))
	}
	return &buf
}

// streamOf returns a fresh Stream over the encoded vals.
func streamOf(t *testing.T, vals ...any) *gobspect.Stream {
	t.Helper()
	return gobspect.New().Stream(encodeValues(t, vals...))
}

// mustPath parses a query expression.
func mustPath(t *testing.T, expr string) query.Path {
	t.Helper()
	p, err := query.Parse(query.NormalizeQuery(expr))
	require.NoError(t, err)
	return p
}

// collectSink returns a Sink appending .Name strings (or the value's kind)
// into out.
func namesSink(t *testing.T, out *[]string) gq.Sink {
	t.Helper()
	return func(v gobspect.Value) error {
		if sv, ok := gobspect.Unwrap(v).(gobspect.StringValue); ok {
			*out = append(*out, sv.V)
			return nil
		}
		if sv, ok := gobspect.Unwrap(v).(gobspect.StructValue); ok {
			for _, f := range sv.Fields {
				if f.Name == "Name" {
					*out = append(*out, f.Value.(gobspect.StringValue).V)
					return nil
				}
			}
		}
		*out = append(*out, v.Kind().String())
		return nil
	}
}

func TestPipelineRun(t *testing.T) {
	people := []any{
		person{Name: "Eve", Score: 5},
		person{Name: "Bob", Score: 2},
		person{Name: "Dave", Score: 4},
		person{Name: "Alice", Score: 1},
		person{Name: "Charlie", Score: 3},
	}

	tests := []struct {
		name        string
		pipeline    gq.Pipeline
		queryExpr   string
		wantNames   []string
		wantMatched bool
	}{
		{
			name:        "identity all values stream order",
			pipeline:    gq.Pipeline{Index: gq.IndexAll},
			wantNames:   []string{"Eve", "Bob", "Dave", "Alice", "Charlie"},
			wantMatched: true,
		},
		{
			name:        "query projects a field",
			pipeline:    gq.Pipeline{Index: gq.IndexAll},
			queryExpr:   ".Name",
			wantNames:   []string{"Eve", "Bob", "Dave", "Alice", "Charlie"},
			wantMatched: true,
		},
		{
			name:        "offset skips",
			pipeline:    gq.Pipeline{Index: gq.IndexAll, Offset: 3},
			wantNames:   []string{"Alice", "Charlie"},
			wantMatched: true,
		},
		{
			name:        "limit stops",
			pipeline:    gq.Pipeline{Index: gq.IndexAll, Limit: 2},
			wantNames:   []string{"Eve", "Bob"},
			wantMatched: true,
		},
		{
			name:        "offset and limit compose",
			pipeline:    gq.Pipeline{Index: gq.IndexAll, Offset: 1, Limit: 2},
			wantNames:   []string{"Bob", "Dave"},
			wantMatched: true,
		},
		{
			name:        "index selects the Nth top-level value",
			pipeline:    gq.Pipeline{Index: 2},
			wantNames:   []string{"Dave"},
			wantMatched: true,
		},
		{
			name:        "index zero is the first value, not all",
			pipeline:    gq.Pipeline{},
			wantNames:   []string{"Eve"},
			wantMatched: true,
		},
		{
			name: "sort orders before offset and limit",
			pipeline: gq.Pipeline{
				Index:  gq.IndexAll,
				Offset: 1,
				Limit:  2,
				Sort:   sortSpec(t, "Name", false),
			},
			// Sorted: Alice, Bob, Charlie, Dave, Eve → offset 1, limit 2.
			wantNames:   []string{"Bob", "Charlie"},
			wantMatched: true,
		},
		{
			name: "sort descending",
			pipeline: gq.Pipeline{
				Index: gq.IndexAll,
				Sort:  sortSpec(t, "Score", true),
			},
			wantNames:   []string{"Eve", "Dave", "Charlie", "Bob", "Alice"},
			wantMatched: true,
		},
		{
			name: "sort with index restricts first",
			pipeline: gq.Pipeline{
				Index: 1,
				Sort:  sortSpec(t, "Name", false),
			},
			wantNames:   []string{"Bob"},
			wantMatched: true,
		},
		{
			name:        "matched true even when offset consumes everything",
			pipeline:    gq.Pipeline{Index: gq.IndexAll, Offset: 99},
			wantNames:   nil,
			wantMatched: true,
		},
		{
			name:        "no match on missing path",
			pipeline:    gq.Pipeline{Index: gq.IndexAll},
			queryExpr:   ".Nope",
			wantNames:   nil,
			wantMatched: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := tt.pipeline
			if tt.queryExpr != "" {
				p.Path = mustPath(t, tt.queryExpr)
			}
			var got []string
			matched, err := p.Run(streamOf(t, people...), namesSink(t, &got))
			require.NoError(t, err)
			assert.Equal(t, tt.wantMatched, matched)
			assert.Equal(t, tt.wantNames, got)
		})
	}
}

// TestPipelineIndexOutOfRange verifies an Index past the end of the stream
// is reported as ErrIndexOutOfRange rather than an indistinguishable "no
// match", whether or not a sort is set.
func TestPipelineIndexOutOfRange(t *testing.T) {
	tests := []struct {
		name     string
		pipeline gq.Pipeline
		vals     []any
	}{
		{name: "past the end", pipeline: gq.Pipeline{Index: 3}, vals: []any{person{Name: "A"}, person{Name: "B"}}},
		{name: "first value of an empty stream", pipeline: gq.Pipeline{Index: 0}},
		{name: "sorted", pipeline: gq.Pipeline{Index: 5, Sort: sortSpec(t, "Name", false)}, vals: []any{person{Name: "A"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			matched, err := tt.pipeline.Run(streamOf(t, tt.vals...), func(gobspect.Value) error {
				t.Fatal("sink must not be called")
				return nil
			})
			require.ErrorIs(t, err, gq.ErrIndexOutOfRange)
			assert.Contains(t, err.Error(), fmt.Sprintf("stream has %d values", len(tt.vals)))
			assert.False(t, matched)
			var sinkErr *gq.SinkError
			assert.False(t, errors.As(err, &sinkErr), "an index error is not a sink error")
		})
	}

	// The last valid index is in range, even when the query misses there.
	matched, err := gq.Pipeline{Index: 1, Path: mustPath(t, ".Nope")}.Run(
		streamOf(t, person{Name: "A"}, person{Name: "B"}), func(gobspect.Value) error { return nil })
	require.NoError(t, err)
	assert.False(t, matched)
}

// corruptStream gob-encodes one person per name and breaks the value whose
// name is "corrupt": its string length is made to overrun the message, so
// that value fails to decode while the framing around it stays intact.
func corruptStream(t *testing.T, names ...string) []byte {
	t.Helper()
	vals := make([]any, len(names))
	for i, n := range names {
		vals[i] = person{Name: n}
	}
	stream := encodeValues(t, vals...).Bytes()
	i := bytes.Index(stream, []byte("corrupt"))
	require.Positive(t, i, "no value is named corrupt")
	require.Equal(t, byte(len("corrupt")), stream[i-1], "the name's length must precede it")
	stream[i-1] = 0x7f
	return stream
}

// TestPipelineIndexCountsSkippedValues verifies that under
// WithSkipCorruptValues an Index counts stream positions, skipped values
// included, so a skipped value does not shift the values after it, and
// naming a skipped value is an error matching ErrIndexSkipped.
func TestPipelineIndexCountsSkippedValues(t *testing.T) {
	ins := gobspect.New(gobspect.WithSkipCorruptValues(true))

	tests := []struct {
		name    string
		names   []string
		index   int
		want    string // the Name delivered, or "" for an error
		wantErr error
		errText string
	}{
		{name: "before the skipped value", names: []string{"a", "corrupt", "c", "d"}, index: 0, want: "a"},
		{name: "after the skipped value", names: []string{"a", "corrupt", "c", "d"}, index: 2, want: "c"},
		{name: "last value", names: []string{"a", "corrupt", "c", "d"}, index: 3, want: "d"},
		{
			name: "the skipped value", names: []string{"a", "corrupt", "c", "d"}, index: 1,
			wantErr: gq.ErrIndexSkipped, errText: "value 1 is corrupt and was skipped",
		},
		{
			name: "a skipped last value", names: []string{"a", "b", "corrupt"}, index: 2,
			wantErr: gq.ErrIndexSkipped, errText: "value 2 is corrupt and was skipped",
		},
		{
			name: "past the end counts the skipped value", names: []string{"a", "corrupt", "c"}, index: 3,
			wantErr: gq.ErrIndexOutOfRange, errText: "index 3, stream has 3 values",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stream := ins.Stream(bytes.NewReader(corruptStream(t, tt.names...)))
			var got []string
			_, err := gq.Pipeline{Index: tt.index, Path: mustPath(t, ".Name")}.Run(stream, func(v gobspect.Value) error {
				got = append(got, v.(gobspect.StringValue).V)
				return nil
			})
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				assert.Contains(t, err.Error(), tt.errText)
				assert.Empty(t, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, []string{tt.want}, got)
		})
	}
}

// TestPipelineResults verifies Results yields exactly what Run delivers, and
// that breaking out of it early stops reading the stream.
func TestPipelineResults(t *testing.T) {
	people := []any{
		person{Name: "Eve", Score: 5},
		person{Name: "Bob", Score: 2},
		person{Name: "Dave", Score: 4},
	}
	pipelines := []gq.Pipeline{
		{Index: gq.IndexAll},
		{Index: gq.IndexAll, Offset: 1, Limit: 1},
		{Index: gq.IndexAll, Sort: sortSpec(t, "Name", false), Limit: 2},
		{Index: 2},
	}
	for i, p := range pipelines {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			var viaRun []string
			_, err := p.Run(streamOf(t, people...), namesSink(t, &viaRun))
			require.NoError(t, err)

			var viaResults []string
			sink := namesSink(t, &viaResults)
			for v, err := range p.Results(streamOf(t, people...)) {
				require.NoError(t, err)
				require.NoError(t, sink(v))
			}
			assert.Equal(t, viaRun, viaResults)
		})
	}

	t.Run("early break stops decoding", func(t *testing.T) {
		buf := encodeValues(t, person{Name: "A"}, person{Name: "B"})
		raw := buf.Bytes()
		// Corrupt the tail: a full read would hit a decode error.
		stream := gobspect.New().Stream(bytes.NewReader(raw[:len(raw)-3]))
		all := gq.Pipeline{Index: gq.IndexAll}
		for v, err := range all.Results(stream) {
			require.NoError(t, err)
			require.NotNil(t, v)
			break
		}
	})

	t.Run("decode error is the final element", func(t *testing.T) {
		stream := gobspect.New().Stream(strings.NewReader("\x07this is not gob"))
		all := gq.Pipeline{Index: gq.IndexAll}
		var errs int
		for v, err := range all.Results(stream) {
			require.Error(t, err)
			assert.Nil(t, v)
			errs++
		}
		assert.Equal(t, 1, errs)
	})
}

func sortSpec(t *testing.T, keys string, desc bool) sortval.SortSpec {
	t.Helper()
	spec, err := sortval.ParseSortSpec(keys, sortval.ParseOptions{Desc: desc})
	require.NoError(t, err)
	return spec
}

// TestPipelineRunStreamsWithoutSort proves the unsorted branch delivers
// results incrementally: values decoded before a mid-stream corruption reach
// the sink even though Run ultimately returns the decode error.
func TestPipelineRunStreamsWithoutSort(t *testing.T) {
	buf := encodeValues(t,
		person{Name: "Alice", Score: 1},
		person{Name: "Bob", Score: 2},
	)
	// Truncate inside the last message so the second value fails to decode.
	raw := buf.Bytes()
	truncated := raw[:len(raw)-3]

	stream := gobspect.New().Stream(bytes.NewReader(truncated))
	var got []string
	matched, err := gq.Pipeline{Index: gq.IndexAll}.Run(stream, namesSink(t, &got))

	require.Error(t, err)
	var sinkErr *gq.SinkError
	assert.False(t, errors.As(err, &sinkErr), "decode errors must not be wrapped in SinkError")
	assert.True(t, matched)
	assert.Equal(t, []string{"Alice"}, got, "first value must reach the sink before the error")
}

func TestPipelineRunSinkError(t *testing.T) {
	sentinel := errors.New("downstream closed")
	stream := streamOf(t, person{Name: "Alice", Score: 1})

	matched, err := gq.Pipeline{Index: gq.IndexAll}.Run(stream, func(gobspect.Value) error {
		return sentinel
	})

	require.Error(t, err)
	var sinkErr *gq.SinkError
	require.True(t, errors.As(err, &sinkErr), "sink errors must wrap in *SinkError")
	assert.True(t, errors.Is(err, sentinel), "errors.Is must reach the sink's error")
	assert.Equal(t, sentinel.Error(), err.Error(), "SinkError must not alter the message")
	assert.True(t, matched)
}

func TestPipelineRunSinkErrorSorted(t *testing.T) {
	sentinel := errors.New("boom")
	stream := streamOf(t, person{Name: "B"}, person{Name: "A"})

	p := gq.Pipeline{Index: gq.IndexAll, Sort: sortSpec(t, "Name", false)}
	_, err := p.Run(stream, func(gobspect.Value) error { return sentinel })

	var sinkErr *gq.SinkError
	require.True(t, errors.As(err, &sinkErr))
	assert.True(t, errors.Is(err, sentinel))
}

func TestPipelineRunDecodeErrorPassthrough(t *testing.T) {
	stream := gobspect.New().Stream(strings.NewReader("\x07this is not gob"))
	matched, err := gq.Pipeline{Index: gq.IndexAll}.Run(stream, func(gobspect.Value) error {
		t.Fatal("sink must not be called")
		return nil
	})
	require.Error(t, err)
	assert.False(t, matched)
}

func TestPipelineRunRender(t *testing.T) {
	var out bytes.Buffer
	stream := streamOf(t, person{Name: "Alice", Score: 1})

	matched, err := gq.Pipeline{Index: gq.IndexAll}.RunRender(stream, &out, gq.RenderOptions{Format: gq.FormatJSONL})
	require.NoError(t, err)
	assert.True(t, matched)
	// One compact structural-JSON object per line, exactly as gq -format jsonl.
	line := strings.TrimSuffix(out.String(), "\n")
	assert.NotContains(t, line, "\n", "jsonl output must be a single line")
	assert.Contains(t, line, `"typeName":"person"`)
	assert.Contains(t, line, `"v":"Alice"`)
}

// TestPipelineRunTabularPartitionSort is the regression guard for the
// partition-sort divergence: with hetero=partition and a sort spec, rows must
// sort within each struct-type partition (in first-arrival order), not
// globally across partitions.
func TestPipelineRunTabularPartitionSort(t *testing.T) {
	vals := []any{
		person{Name: "Zed", Score: 3},
		animal{Species: "ant", Legs: 6},
		person{Name: "Amy", Score: 1},
		animal{Species: "zebra", Legs: 4},
		person{Name: "Mel", Score: 2},
	}

	stream := streamOf(t, vals...)
	var out bytes.Buffer
	tp := tabular.NewPrinter(&out,
		tabular.WithDelimiter(','),
		tabular.WithStream(stream),
		tabular.WithHeterogeneousMode(tabular.HeterogeneousPartition),
	)

	p := gq.Pipeline{Index: gq.IndexAll, Sort: sortSpec(t, "Name,Species", false)}
	matched, err := p.RunTabular(stream, tp)
	require.NoError(t, err)
	require.NoError(t, tp.Flush())
	assert.True(t, matched)

	// The person partition arrives first and must be sorted internally
	// (Amy, Mel, Zed), followed by the animal partition sorted internally
	// (ant, zebra). A global sort would interleave the two types.
	output := out.String()
	order := []string{"Amy", "Mel", "Zed", "ant", "zebra"}
	last := -1
	for _, name := range order {
		pos := strings.Index(output, name)
		require.NotEqual(t, -1, pos, "missing %q in output:\n%s", name, output)
		assert.Greater(t, pos, last, "%q out of order in output:\n%s", name, output)
		last = pos
	}
}

// TestPipelineRunTabularGlobalSort verifies non-partition modes keep the
// plain global sort.
func TestPipelineRunTabularGlobalSort(t *testing.T) {
	vals := []any{
		person{Name: "Zed", Score: 3},
		person{Name: "Amy", Score: 1},
		person{Name: "Mel", Score: 2},
	}
	stream := streamOf(t, vals...)
	var out bytes.Buffer
	tp := tabular.NewPrinter(&out, tabular.WithStream(stream))

	p := gq.Pipeline{Index: gq.IndexAll, Sort: sortSpec(t, "Name", false)}
	_, err := p.RunTabular(stream, tp)
	require.NoError(t, err)
	require.NoError(t, tp.Flush())

	r := csv.NewReader(strings.NewReader(out.String()))
	rows, err := r.ReadAll()
	require.NoError(t, err)
	require.Len(t, rows, 4, "header + 3 rows")
	assert.Equal(t, "Amy", rows[1][0])
	assert.Equal(t, "Mel", rows[2][0])
	assert.Equal(t, "Zed", rows[3][0])
}

// TestPipelineRunTabularLimitOffset mirrors gq's tabular offset/limit
// behavior through the shared pipeline.
func TestPipelineRunTabularLimitOffset(t *testing.T) {
	vals := []any{
		person{Name: "A", Score: 1},
		person{Name: "B", Score: 2},
		person{Name: "C", Score: 3},
		person{Name: "D", Score: 4},
	}
	stream := streamOf(t, vals...)
	var out bytes.Buffer
	tp := tabular.NewPrinter(&out, tabular.WithStream(stream))

	p := gq.Pipeline{Index: gq.IndexAll, Offset: 1, Limit: 2}
	_, err := p.RunTabular(stream, tp)
	require.NoError(t, err)
	require.NoError(t, tp.Flush())

	r := csv.NewReader(strings.NewReader(out.String()))
	rows, err := r.ReadAll()
	require.NoError(t, err)
	require.Len(t, rows, 3, "header + 2 rows")
	assert.Equal(t, "B", rows[1][0])
	assert.Equal(t, "C", rows[2][0])
}

// TestPipelineRunEmptyStream verifies EOF-at-start yields no results, no
// match, and no error.
func TestPipelineRunEmptyStream(t *testing.T) {
	stream := gobspect.New().Stream(io.LimitReader(strings.NewReader(""), 0))
	matched, err := gq.Pipeline{Index: gq.IndexAll}.Run(stream, func(gobspect.Value) error {
		t.Fatal("sink must not be called")
		return nil
	})
	require.NoError(t, err)
	assert.False(t, matched)
}
