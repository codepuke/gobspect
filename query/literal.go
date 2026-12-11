package query

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/codepuke/gobspect"
)

// cmpOp is the operator of a comparison filter.
type cmpOp uint8

const (
	cmpEq  cmpOp = iota // ==
	cmpLT               // <
	cmpGT               // >
	cmpLTE              // <=
	cmpGTE              // >=
)

func (op cmpOp) String() string {
	switch op {
	case cmpLT:
		return "<"
	case cmpGT:
		return ">"
	case cmpLTE:
		return "<="
	case cmpGTE:
		return ">="
	}
	return "=="
}

// holds reports whether a three-way comparison result c satisfies op.
func (op cmpOp) holds(c int) bool {
	switch op {
	case cmpEq:
		return c == 0
	case cmpLT:
		return c < 0
	case cmpGT:
		return c > 0
	case cmpLTE:
		return c <= 0
	case cmpGTE:
		return c >= 0
	}
	return false
}

// litKind classifies a comparison literal.
type litKind uint8

const (
	litInt    litKind = iota // sign and digits, within int64 and/or uint64
	litBigInt                // sign and digits, beyond both int64 and uint64
	litFloat                 // any other number strconv.ParseFloat accepts, including ±Inf
	litNaN                   // NaN: unordered, so it never compares true
	litBool                  // true or false, any letter case; == only
)

// numLit is the literal of a comparison filter, parsed once at parse time.
type numLit struct {
	src  string // as written (after quoted-string unescaping); String() emits it
	kind litKind

	i   int64 // litInt, when iOK
	iOK bool
	u   uint64 // litInt, when uOK
	uOK bool
	neg bool     // litBigInt: below the int64 range rather than above uint64
	big *big.Int // litBigInt: the exact value
	f   float64  // litFloat: nearest float64 (±Inf beyond range)
	b   bool     // litBool
}

// parseNumLit parses the literal of a comparison filter. Integer syntax (an
// optional sign and decimal digits) is kept exact; anything else must be a
// number strconv.ParseFloat accepts (decimals, exponents, hex floats, Inf,
// NaN) or, for ==, a bool.
func parseNumLit(src string, op cmpOp) (numLit, error) {
	lit := numLit{src: src}
	if isIntegerSyntax(src) {
		if i, err := strconv.ParseInt(src, 10, 64); err == nil {
			lit.i, lit.iOK = i, true
		}
		// ParseUint rejects any sign; "-0" is covered by the int parse.
		if u, err := strconv.ParseUint(strings.TrimPrefix(src, "+"), 10, 64); err == nil {
			lit.u, lit.uOK = u, true
		} else if lit.iOK && lit.i >= 0 {
			lit.u, lit.uOK = uint64(lit.i), true
		}
		if !lit.iOK && !lit.uOK {
			lit.kind = litBigInt
			lit.neg = src[0] == '-'
			lit.big, _ = new(big.Int).SetString(src, 10) // integer syntax always parses
		}
		return lit, nil
	}

	f, err := strconv.ParseFloat(src, 64)
	if err == nil || errors.Is(err, strconv.ErrRange) {
		// Out-of-range literals saturate to ±Inf (or round to zero), which
		// keeps every comparison against them mathematically correct.
		lit.f = f
		lit.kind = litFloat
		if math.IsNaN(f) {
			lit.kind, lit.f = litNaN, 0
		}
		return lit, nil
	}

	switch {
	case strings.EqualFold(src, "true"):
		lit.kind, lit.b = litBool, true
	case strings.EqualFold(src, "false"):
		lit.kind, lit.b = litBool, false
	default:
		return numLit{}, fmt.Errorf("invalid filter value %q: expected a number or bool literal (true/false)", src)
	}
	if op != cmpEq {
		return numLit{}, fmt.Errorf("invalid filter value %q: %s needs a number; bools support only ==", src, op)
	}
	return lit, nil
}

// isIntegerSyntax reports whether s is an optional sign followed by one or
// more ASCII digits.
func isIntegerSyntax(s string) bool {
	if s != "" && (s[0] == '+' || s[0] == '-') {
		s = s[1:]
	}
	return isDigits(s)
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// compare compares v against the literal: c < 0 when v is less, 0 when
// equal, > 0 when greater. ok is false when the two are not comparable (a
// non-numeric value, a NaN on either side, or a bool against a number).
// Integer fields compare exactly against every literal, and float fields
// against integer literals; a float literal is rounded to float64 first.
func (lit numLit) compare(v gobspect.Value) (c int, ok bool) {
	switch n := v.(type) {
	case gobspect.BoolValue:
		if lit.kind != litBool {
			return 0, false
		}
		if n.V == lit.b {
			return 0, true
		}
		return 1, true // unequal; only == is ever applied to bools
	case gobspect.IntValue:
		switch lit.kind {
		case litInt:
			if lit.iOK {
				return cmpOrdered(n.V, lit.i), true
			}
			return -1, true // a uint64-only literal is above MaxInt64
		case litBigInt:
			return beyond(lit.neg), true
		case litFloat:
			return cmpIntFloat(n.V, lit.f), true
		}
	case gobspect.UintValue:
		switch lit.kind {
		case litInt:
			if lit.uOK {
				return cmpOrdered(n.V, lit.u), true
			}
			return 1, true // an int64-only literal is negative
		case litBigInt:
			return beyond(lit.neg), true
		case litFloat:
			return cmpUintFloat(n.V, lit.f), true
		}
	case gobspect.FloatValue:
		if math.IsNaN(n.V) {
			return 0, false
		}
		switch lit.kind {
		case litInt:
			if lit.iOK {
				return -cmpIntFloat(lit.i, n.V), true
			}
			return -cmpUintFloat(lit.u, n.V), true
		case litBigInt:
			return cmpFloatBig(n.V, lit.big), true
		case litFloat:
			return cmpOrdered(n.V, lit.f), true
		}
	}
	return 0, false
}

func cmpOrdered[T int64 | uint64 | float64](a, b T) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// beyond is the comparison result of any in-range integer against a literal
// outside both the int64 and uint64 ranges.
func beyond(litNegative bool) int {
	if litNegative {
		return 1
	}
	return -1
}

// cmpIntFloat compares an int64 with a non-NaN float64 exactly, without
// rounding the integer to float64.
func cmpIntFloat(x int64, f float64) int {
	switch {
	case f >= 0x1p63:
		return -1
	case f < -0x1p63:
		return 1
	}
	t := math.Trunc(f) // now exactly representable as int64
	if c := cmpOrdered(x, int64(t)); c != 0 {
		return c
	}
	return cmpOrdered(0, f-t) // x == trunc(f): the fraction decides
}

// cmpUintFloat compares a uint64 with a non-NaN float64 exactly.
func cmpUintFloat(x uint64, f float64) int {
	switch {
	case f >= 0x1p64:
		return -1
	case f < 0:
		return 1
	}
	t := math.Trunc(f)
	if c := cmpOrdered(x, uint64(t)); c != 0 {
		return c
	}
	return cmpOrdered(0, f-t)
}

// cmpFloatBig compares a non-NaN float64 with an integer exactly. Both
// convert to big.Float without rounding: SetFloat64 keeps all 53 bits, and
// SetInt widens a zero-precision Float to the integer's length.
func cmpFloatBig(f float64, n *big.Int) int {
	if math.IsInf(f, 0) {
		return int(math.Copysign(1, f))
	}
	return new(big.Float).SetFloat64(f).Cmp(new(big.Float).SetInt(n))
}
