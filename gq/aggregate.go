package gq

import (
	"cmp"
	"errors"
	"fmt"
	"iter"
	"math"
	"math/big"
	"math/bits"
	"strconv"

	"github.com/codepuke/gobspect"
	"github.com/codepuke/gobspect/query"
)

// AggregateOp selects the reduction applied by [Aggregate].
type AggregateOp int

const (
	// OpCount counts matches.
	OpCount AggregateOp = iota
	// OpSum sums the numeric targets.
	OpSum
	// OpMin takes the minimum numeric target.
	OpMin
	// OpMax takes the maximum numeric target.
	OpMax
	// OpAvg averages the numeric targets.
	OpAvg
)

// String returns the op's name: "count", "sum", "min", "max", or "avg".
func (op AggregateOp) String() string {
	switch op {
	case OpCount:
		return "count"
	case OpSum:
		return "sum"
	case OpMin:
		return "min"
	case OpMax:
		return "max"
	case OpAvg:
		return "avg"
	default:
		return fmt.Sprintf("AggregateOp(%d)", int(op))
	}
}

// ParseAggregateOp parses an op name as returned by [AggregateOp.String].
func ParseAggregateOp(s string) (AggregateOp, bool) {
	switch s {
	case "count":
		return OpCount, true
	case "sum":
		return OpSum, true
	case "min":
		return OpMin, true
	case "max":
		return OpMax, true
	case "avg":
		return OpAvg, true
	default:
		return OpCount, false
	}
}

// ErrNonNumeric is wrapped into the error returned by [Aggregate] when a
// numeric op reaches a non-numeric target value. Callers use [errors.Is] to
// distinguish this usage error from a stream decode error.
var ErrNonNumeric = errors.New("non-numeric value for aggregation")

// NumKind identifies which field of an [AggregateResult] holds the exact
// result.
type NumKind int

const (
	// NumFloat means the result is a float64, held in Float: a float input
	// took part, or an integer result fits neither int64 nor uint64.
	NumFloat NumKind = iota
	// NumInt means Int holds the exact integer result.
	NumInt
	// NumUint means Uint holds the exact integer result, which is above
	// math.MaxInt64 (results that fit int64 always use NumInt).
	NumUint
)

// AggregateResult is the outcome of one [Aggregate] call.
type AggregateResult struct {
	Op    AggregateOp
	Count int64 // results seen, not numbers; also the result value for OpCount

	// Valid reports whether a numeric result exists. It is false for OpMin,
	// OpMax, and OpAvg over zero numeric values, in which case String
	// returns "null". OpCount and OpSum are always valid (an empty sum is 0).
	Valid bool

	// Kind reports which of Int, Uint and Float holds the exact result.
	// Float always holds the result as a float64, rounded when Kind is not
	// NumFloat and the integer is beyond float64's 53-bit mantissa.
	Kind  NumKind
	Int   int64
	Uint  uint64
	Float float64
}

// String renders the result the way the gq command prints it: "null" when no
// numeric result exists, exact integers in full, and floats compactly
// (integer-valued floats drop the trailing ".0").
func (r AggregateResult) String() string {
	if !r.Valid {
		return "null"
	}
	switch r.Kind {
	case NumInt:
		return strconv.FormatInt(r.Int, 10)
	case NumUint:
		return strconv.FormatUint(r.Uint, 10)
	default:
		return formatFloat(r.Float)
	}
}

// Aggregate reduces results according to op. results is typically
// [Pipeline.Results], so the pipeline's query, index, sort, offset and
// limit all apply before the reduction.
//
// For numeric ops, value selects the numbers within each result: an empty
// (zero) Path uses the result itself, and a non-empty Path contributes every
// value it resolves to, as [query.AllPathSeq] finds them. A path that fans
// out, through a wildcard (Items.*.Price), a filter or recursive descent
// (..Price), therefore aggregates every match, and each node once. A result
// where the path resolves to nothing contributes nothing. Count is the
// number of results, not of numbers: OpAvg divides by the numbers
// aggregated. Interface wrappers around a target are unwrapped through
// every nested layer.
//
// Integers are reduced exactly across the whole int64 and uint64 range: a
// sum, minimum or maximum that fits int64 or uint64 is reported exactly,
// whatever the intermediate values were. Minimum and maximum stay exact even
// when float values take part, as long as an integer wins. A sum or average
// involving a float is computed in float64 from the exact integer subtotal.
//
// An error yielded by results is returned as-is. A non-numeric target
// returns an error matching [ErrNonNumeric].
func Aggregate(results iter.Seq2[gobspect.Value, error], op AggregateOp, value query.Path) (AggregateResult, error) {
	var acc numAcc
	var count int64

	for result, err := range results {
		if err != nil {
			return AggregateResult{}, err
		}
		count++
		if op == OpCount {
			continue
		}
		for target := range query.AllPathSeq(result, value) {
			i, f, isInt, ok := toNumeric(target)
			if !ok {
				return AggregateResult{}, fmt.Errorf("%w: %s", ErrNonNumeric, kindOf(target))
			}
			if isInt {
				acc.pushInt(i)
			} else {
				acc.pushFloat(f)
			}
		}
	}

	res := AggregateResult{Op: op, Count: count}
	switch op {
	case OpCount:
		res.Valid = true
		res.setInt(int128FromInt(count))
	case OpSum:
		// The empty sum is 0, never "null".
		res.Valid = true
		if acc.floats == 0 {
			res.setInt(acc.sumInt)
		} else {
			res.Float = acc.total()
		}
	case OpMin:
		res.Valid = acc.n() > 0
		res.setExtreme(acc.ints > 0, acc.minInt, acc.floats > 0, acc.minFloat, -1)
	case OpMax:
		res.Valid = acc.n() > 0
		res.setExtreme(acc.ints > 0, acc.maxInt, acc.floats > 0, acc.maxFloat, +1)
	case OpAvg:
		res.Valid = acc.n() > 0
		if res.Valid {
			res.Float = acc.total() / float64(acc.n())
		}
	}
	return res, nil
}

// setInt stores the exact integer v, in Int or Uint when it fits and as a
// rounded Float otherwise.
func (r *AggregateResult) setInt(v int128) {
	r.Float = v.float()
	switch {
	case v.fitsInt64():
		r.Kind, r.Int = NumInt, int64(v.lo)
	case v.hi == 0:
		r.Kind, r.Uint = NumUint, v.lo
	default:
		r.Kind = NumFloat
	}
}

// setExtreme stores the minimum (dir -1) or maximum (dir +1) of an integer
// candidate and a float candidate, comparing them exactly. A NaN float wins,
// as with the min and max builtins; on a tie the exact integer is kept.
func (r *AggregateResult) setExtreme(haveInt bool, i int128, haveFloat bool, f float64, dir int) {
	switch {
	case !haveInt && !haveFloat:
	case !haveFloat:
		r.setInt(i)
	case !haveInt, math.IsNaN(f), i.cmpFloat(f) == -dir: // f is beyond i
		r.Kind, r.Float = NumFloat, f
	default:
		r.setInt(i)
	}
}

// numAcc accumulates numeric aggregation state. Integer inputs are tracked
// exactly in 128 bits, separately from float inputs, so neither a large
// uint64 nor an intermediate int64 overflow costs precision.
type numAcc struct {
	ints   int64 // integer inputs seen
	floats int64 // float inputs seen

	sumInt, minInt, maxInt int128

	sumFloat, minFloat, maxFloat float64
}

func (a *numAcc) n() int64 { return a.ints + a.floats }

func (a *numAcc) pushInt(v int128) {
	if a.ints == 0 || v.cmp(a.minInt) < 0 {
		a.minInt = v
	}
	if a.ints == 0 || v.cmp(a.maxInt) > 0 {
		a.maxInt = v
	}
	a.sumInt = a.sumInt.add(v)
	a.ints++
}

func (a *numAcc) pushFloat(f float64) {
	if a.floats == 0 {
		a.minFloat, a.maxFloat = f, f
	} else {
		a.minFloat = min(a.minFloat, f)
		a.maxFloat = max(a.maxFloat, f)
	}
	a.sumFloat += f
	a.floats++
}

// total returns the float64 sum of every input: the exact integer subtotal,
// rounded once, plus the float subtotal.
func (a *numAcc) total() float64 {
	if a.ints == 0 {
		return a.sumFloat
	}
	return a.sumInt.float() + a.sumFloat
}

// int128 is a two's-complement 128-bit integer. It holds any int64 or
// uint64 exactly, and any sum of fewer than 2^63 of them, so the running
// sum cannot overflow on its way to a result that fits 64 bits.
type int128 struct {
	hi int64
	lo uint64
}

func int128FromInt(v int64) int128 { return int128{hi: v >> 63, lo: uint64(v)} }

func int128FromUint(v uint64) int128 { return int128{lo: v} }

func (a int128) add(b int128) int128 {
	lo, carry := bits.Add64(a.lo, b.lo, 0)
	return int128{hi: a.hi + b.hi + int64(carry), lo: lo}
}

func (a int128) cmp(b int128) int {
	if c := cmp.Compare(a.hi, b.hi); c != 0 {
		return c
	}
	return cmp.Compare(a.lo, b.lo)
}

// fitsInt64 reports whether a is in the int64 range: the high word is just
// the sign extension of the low word.
func (a int128) fitsInt64() bool { return a.hi == int64(a.lo)>>63 }

func (a int128) bigInt() *big.Int {
	v := new(big.Int).Lsh(big.NewInt(a.hi), 64)
	return v.Or(v, new(big.Int).SetUint64(a.lo))
}

// float returns a rounded to the nearest float64.
func (a int128) float() float64 {
	f, _ := new(big.Float).SetInt(a.bigInt()).Float64()
	return f
}

// cmpFloat compares a with the non-NaN float f exactly.
func (a int128) cmpFloat(f float64) int {
	return new(big.Float).SetInt(a.bigInt()).Cmp(big.NewFloat(f))
}

// toNumeric extracts a numeric value from v, unwrapping any interface
// layers. For integer kinds isInt is true and i holds the exact value; for
// floats f holds it. Returns ok=false for non-numeric kinds (including
// strings and opaques).
func toNumeric(v gobspect.Value) (i int128, f float64, isInt, ok bool) {
	switch n := gobspect.Unwrap(v).(type) {
	case gobspect.IntValue:
		return int128FromInt(n.V), 0, true, true
	case gobspect.UintValue:
		return int128FromUint(n.V), 0, true, true
	case gobspect.FloatValue:
		return int128{}, n.V, false, true
	}
	return int128{}, 0, false, false
}

// kindOf names the kind of v's concrete value, inside any interface layers,
// for an error message. A Go nil Value is "nil".
func kindOf(v gobspect.Value) gobspect.Kind {
	if v = gobspect.Unwrap(v); v == nil {
		return gobspect.KindNil
	}
	return v.Kind()
}

// formatFloat renders a numeric accumulator compactly. Integer-valued floats
// drop the trailing ".0" so e.g. a count-like sum of 10 reads as "10" instead
// of "10.000000". The bounds check keeps the int64 conversion in range: out of
// range it is implementation-defined (arm64 saturates, making exactly 2^63
// print as MaxInt64).
func formatFloat(f float64) string {
	if f >= math.MinInt64 && f < math.MaxInt64 && f == float64(int64(f)) {
		return strconv.FormatInt(int64(f), 10)
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}
