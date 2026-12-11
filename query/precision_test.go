package query

import (
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNumericPrecision(t *testing.T) {
	t.Run("UintValue MaxUint64", func(t *testing.T) {
		// math.MaxUint64 = 18446744073709551615
		items := makeSlice(
			makeStruct("Item", makeField("ID", makeUint(math.MaxUint64))),
		)

		got := All(items, "[ID==18446744073709551615]")
		require.Len(t, got, 1, "Should match MaxUint64")
	})

	t.Run("UintValue MaxUint64 - 5", func(t *testing.T) {
		// math.MaxUint64 - 5 = 18446744073709551610
		items := makeSlice(
			makeStruct("Item", makeField("ID", makeUint(math.MaxUint64-5))),
		)

		// A float64 comparison would collapse this value and MaxUint64 onto
		// the same float and report a match.
		got := All(items, "[ID==18446744073709551615]")
		assert.Empty(t, got, "Should NOT match MaxUint64-5 against MaxUint64 pattern")
	})

	t.Run("IntValue MinInt64", func(t *testing.T) {
		// math.MinInt64 = -9223372036854775808
		items := makeSlice(
			makeStruct("Item", makeField("ID", makeInt(math.MinInt64))),
			makeStruct("Item", makeField("ID", makeInt(math.MinInt64+100))),
		)

		// Matching both items would mean MinInt64 and MinInt64+100 collapsed
		// onto the same float64.
		got := All(items, "[ID==-9223372036854775808]")
		require.Len(t, got, 1, "Should match exactly MinInt64")
		assert.Equal(t, makeInt(math.MinInt64), MustGet(got[0], "ID"))
	})

	t.Run("IntValue 2^53 + 1", func(t *testing.T) {
		// 2^53 = 9007199254740992
		// 2^53 + 1 = 9007199254740993
		val := int64(1) << 53
		target := val + 1

		items := makeSlice(
			makeStruct("Item", makeField("N", makeInt(val))),    // 2^53
			makeStruct("Item", makeField("N", makeInt(target))), // 2^53 + 1
		)

		// Both items round to 2^53 as a float64, so only exact integer
		// comparison can tell them apart.
		got := All(items, "[N==9007199254740993]")
		require.Len(t, got, 1, "Should match ONLY 9007199254740993, not 9007199254740992")
		assert.Equal(t, makeInt(target), MustGet(got[0], "N"))
	})

	t.Run("IntValue vs uint-only pattern (2^63)", func(t *testing.T) {
		// 9223372036854775808 = MaxInt64+1 parses as uint64 only. An int64
		// value is necessarily below it; the old float64 fallback collapsed
		// MaxInt64 and 2^63 into the same float.
		items := makeSlice(
			makeStruct("Item", makeField("ID", makeInt(math.MaxInt64))),
		)
		assert.Empty(t, All(items, "[ID==9223372036854775808]"))
		assert.Len(t, All(items, "[ID<9223372036854775808]"), 1)
		assert.Len(t, All(items, "[ID<=9223372036854775808]"), 1)
		assert.Empty(t, All(items, "[ID>9223372036854775808]"))
		assert.Empty(t, All(items, "[ID>=9223372036854775808]"))
	})

	t.Run("UintValue vs negative pattern", func(t *testing.T) {
		items := makeSlice(
			makeStruct("Item", makeField("ID", makeUint(5))),
		)
		assert.Empty(t, All(items, "[ID==-1]"))
		assert.Len(t, All(items, "[ID>-1]"), 1)
		assert.Len(t, All(items, "[ID>=-1]"), 1)
		assert.Empty(t, All(items, "[ID<-1]"))
		assert.Empty(t, All(items, "[ID<=-1]"))
	})

	t.Run("Integer pattern beyond uint64", func(t *testing.T) {
		// 18446744073709551616 = 2^64 parses as neither int64 nor uint64;
		// every integer value is necessarily below it.
		items := makeSlice(
			makeStruct("Item", makeField("A", makeUint(math.MaxUint64))),
			makeStruct("Item", makeField("A", makeInt(math.MaxInt64))),
		)
		assert.Len(t, All(items, "[A<18446744073709551616]"), 2)
		assert.Empty(t, All(items, "[A==18446744073709551616]"))
		assert.Empty(t, All(items, "[A>18446744073709551616]"))
	})

	t.Run("Integer pattern below int64", func(t *testing.T) {
		// -9223372036854775809 = MinInt64-1; every integer value is above it.
		items := makeSlice(
			makeStruct("Item", makeField("A", makeInt(math.MinInt64))),
		)
		assert.Len(t, All(items, "[A>-9223372036854775809]"), 1)
		assert.Empty(t, All(items, "[A==-9223372036854775809]"))
		assert.Empty(t, All(items, "[A<-9223372036854775809]"))
	})

	t.Run("Float against integer patterns beyond uint64 and int64", func(t *testing.T) {
		// A float64 of exactly 2^64 once passed [F==2^64+1]: the literal
		// was rounded to the nearest float64, 2^64, before comparing.
		items := makeSlice(makeStruct("Item", makeField("F", makeFloat(0x1p64))))
		for expr, want := range map[string]bool{
			"[F==18446744073709551617]": false,
			"[F<18446744073709551617]":  true,
			"[F>18446744073709551615]":  true,
			"[F==18446744073709551616]": true,
			"[F>=18446744073709551616]": true,
			"[F>18446744073709551616]":  false,
		} {
			assert.Equal(t, want, len(All(items, expr)) == 1, expr)
		}

		below := makeSlice(makeStruct("Item", makeField("F", makeFloat(-0x1p63-2048))))
		for expr, want := range map[string]bool{
			"[F==-9223372036854777856]": true,
			"[F==-9223372036854777857]": false,
			"[F>-9223372036854777857]":  true,
			"[F<-9223372036854777855]":  true,
			"[F<-9223372036854775809]":  true,
		} {
			assert.Equal(t, want, len(All(below, expr)) == 1, expr)
		}

		huge := makeSlice(makeStruct("Item", makeField("F", makeFloat(math.MaxFloat64))))
		assert.Len(t, All(huge, "[F>99999999999999999999]"), 1)
		inf := makeSlice(makeStruct("Item", makeField("F", makeFloat(math.Inf(-1)))))
		assert.Len(t, All(inf, "[F<-99999999999999999999]"), 1)
		assert.Empty(t, All(inf, "[F==-"+strings.Repeat("9", 400)+"]"))
	})

	t.Run("Cross-type comparison", func(t *testing.T) {
		items := makeSlice(
			makeStruct("Item", makeField("Price", makeFloat(10.0))),
		)

		// "10" parses as int64 and uint64, but the value is a FloatValue, so
		// the comparison must fall back to float64.
		got := All(items, "[Price==10]")
		require.Len(t, got, 1)
		assert.Equal(t, makeFloat(10.0), MustGet(got[0], "Price"))
	})
}
