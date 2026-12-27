package gobspect

// Internal tests for the built-in opaque decoders. Each format is tested in
// isolation against what the real type renders, and through the stream
// decoder. Differential tests against github.com/google/uuid and
// github.com/shopspring/decimal, which this module does not import, live in
// the nested module in testdata/gen.

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"encoding/hex"
	"math"
	"math/big"
	"math/rand/v2"
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// blobRenderer is the signature of a built-in's render function.
type blobRenderer = func(raw []byte, timeLayout string) (string, error)

// requireRender renders raw and fails the test on error.
func requireRender(t *testing.T, render blobRenderer, raw []byte) string {
	t.Helper()
	s, err := render(raw, "")
	require.NoError(t, err, "raw %x", raw)
	return s
}

// — time.Time ————————————————————————————————————————————————————————————————

// timeBlobOf builds a time.Time blob by hand, for values MarshalBinary
// cannot produce or that this test wants exactly.
func timeBlobOf(version byte, sec int64, nsec int32, offMin int16, offSec int8) []byte {
	b := []byte{version}
	b = binary.BigEndian.AppendUint64(b, uint64(sec))
	b = binary.BigEndian.AppendUint32(b, uint32(nsec))
	b = binary.BigEndian.AppendUint16(b, uint16(offMin))
	if version == 2 {
		b = append(b, byte(offSec))
	}
	return b
}

// TestRenderTime checks that a time renders exactly as time.Time.Format
// renders the original. The old hand-rolled formatter differed for negative
// years, for offsets in (-60s, 0), and for sub-minute offsets.
func TestRenderTime(t *testing.T) {
	t.Parallel()
	zone := time.FixedZone
	cases := []struct {
		name string
		t    time.Time
	}{
		{"UTC", time.Date(2024, 6, 15, 12, 0, 0, 0, time.UTC)},
		{"nanoseconds", time.Date(2024, 1, 15, 9, 30, 0, 123456789, time.UTC)},
		{"positive offset", time.Date(2024, 6, 15, 12, 0, 0, 0, zone("IST", 5*3600+30*60))},
		{"negative offset", time.Date(2024, 6, 15, 12, 0, 0, 0, zone("CST", -6*3600))},
		{"zero offset, not UTC", time.Date(2024, 6, 15, 12, 0, 0, 0, zone("GMT", 0))},
		{"sub-minute positive offset", time.Date(2024, 6, 15, 12, 0, 0, 0, zone("", 5*3600+30*60+15))},
		{"LMT negative sub-minute offset", time.Date(1880, 1, 1, 0, 0, 0, 0, zone("LMT", -(4*3600+56*60+2)))},
		{"offset in (-60s, 0)", time.Date(1900, 1, 1, 0, 0, 0, 0, zone("", -30))},
		{"offset in (0, 60s)", time.Date(1900, 1, 1, 0, 0, 0, 0, zone("", 30))},
		{"pre-1970", time.Date(1965, 7, 4, 12, 0, 0, 500000000, time.UTC)},
		{"year 1", time.Time{}},
		{"year 0", time.Date(0, 3, 1, 0, 0, 0, 0, time.UTC)},
		{"negative year", time.Date(-1, 12, 31, 23, 59, 59, 0, time.UTC)},
		{"far future", time.Date(99999, 1, 1, 0, 0, 0, 0, zone("", 14*3600))},
		// MarshalBinary takes any offset whose minutes fit an int16.
		{"offset of a day", time.Date(2024, 6, 15, 12, 0, 0, 0, zone("", 86400))},
		{"offset of minus a day", time.Date(2024, 6, 15, 12, 0, 0, 0, zone("", -86400))},
		{"largest offset", time.Date(2024, 6, 15, 12, 0, 0, 0, zone("", math.MaxInt16*60+59))},
		{"smallest offset", time.Date(2024, 6, 15, 12, 0, 0, 0, zone("", math.MinInt16*60-59))},
		{"largest whole-minute offset", time.Date(2024, 6, 15, 12, 0, 0, 0, zone("", math.MaxInt16*60))},
		{"smallest whole-minute offset", time.Date(2024, 6, 15, 12, 0, 0, 0, zone("", math.MinInt16*60))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			raw := mustMarshalTime(t, tc.t)
			assert.Equal(t, tc.t.Format(time.RFC3339Nano), requireRender(t, renderTime, raw))
			got, err := renderTime(raw, time.RFC1123Z)
			require.NoError(t, err)
			assert.Equal(t, tc.t.Format(time.RFC1123Z), got)
		})
	}
}

// TestRenderTime_ExtremeInstants checks the int64-extreme instants that
// overflowed the old formatter's epoch conversion against the stdlib.
func TestRenderTime_ExtremeInstants(t *testing.T) {
	t.Parallel()
	for _, raw := range [][]byte{
		timeBlobOf(1, math.MaxInt64, 999999999, -1, 0),
		timeBlobOf(1, math.MinInt64, 0, -1, 0),
		timeBlobOf(1, math.MaxInt64, 0, 14*60, 0),
		timeBlobOf(1, math.MinInt64, 0, -12*60, 0),
		timeBlobOf(1, math.MinInt64+1, 1, 0, 0),
	} {
		var ref time.Time
		require.NoError(t, ref.UnmarshalBinary(raw))
		assert.Equal(t, ref.Format(time.RFC3339Nano), requireRender(t, renderTime, raw), "raw %x", raw)
	}
}

func TestParseTime_Rejects(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		raw  []byte
		want string
	}{
		{"empty", nil, "empty"},
		{"version 3", timeBlobOf(3, 0, 0, -1, 0), "unsupported version 3"},
		{"version 1 too long", append(timeBlobOf(1, 0, 0, -1, 0), 0), "length 16, want 15"},
		{"version 2 too short", timeBlobOf(2, 0, 0, 0, 1)[:15], "length 15, want 16"},
		{"negative nanoseconds", timeBlobOf(1, 0, -1, -1, 0), "nanoseconds"},
		{"nanoseconds of a whole second", timeBlobOf(1, 0, 1e9, -1, 0), "nanoseconds"},
		{"version 2 with no sub-minute part", timeBlobOf(2, 0, 0, 60, 0), "inconsistent"},
		{"version 2 with the UTC sentinel", timeBlobOf(2, 0, 0, -1, -5), "inconsistent"},
		{"version 2 with mixed signs", timeBlobOf(2, 0, 0, 60, -5), "inconsistent"},
		{"version 2 with a minute of seconds", timeBlobOf(2, 0, 0, 60, 60), "inconsistent"},
		{"version 2 with minus a minute of seconds", timeBlobOf(2, 0, 0, -60, -60), "inconsistent"},
		{"version 2 with a seconds byte out of range", timeBlobOf(2, 0, 0, 0, math.MinInt8), "inconsistent"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := parseTime(tc.raw)
			require.ErrorContains(t, err, tc.want)
		})
	}
}

func TestPlausibleTime(t *testing.T) {
	t.Parallel()
	assert.True(t, plausibleTime(mustMarshalTime(t, time.Time{})), "year 1")
	assert.True(t, plausibleTime(mustMarshalTime(t, time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC))))
	assert.False(t, plausibleTime(mustMarshalTime(t, time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC))))
	assert.False(t, plausibleTime(mustMarshalTime(t, time.Date(0, 12, 31, 0, 0, 0, 0, time.UTC))))
	assert.False(t, plausibleTime([]byte{1, 2, 3}))
	// Offsets of a day or more are valid, but no zone has one.
	assert.True(t, plausibleTime(mustMarshalTime(t, time.Date(2024, 1, 1, 0, 0, 0, 0, time.FixedZone("", 86399)))))
	assert.False(t, plausibleTime(mustMarshalTime(t, time.Date(2024, 1, 1, 0, 0, 0, 0, time.FixedZone("", 86400)))))
	assert.False(t, plausibleTime(mustMarshalTime(t, time.Date(2024, 1, 1, 0, 0, 0, 0, time.FixedZone("", -86400)))))
}

// — math/big.Int —————————————————————————————————————————————————————————————

func mustBigInt(t *testing.T, s string) *big.Int {
	t.Helper()
	n, ok := new(big.Int).SetString(s, 0)
	require.True(t, ok, "invalid big.Int literal %q", s)
	return n
}

func TestRenderBigInt(t *testing.T) {
	t.Parallel()
	for _, s := range []string{
		"0", "1", "-1", "12345", "-99999", "65536", "4294967295", "4294967296", "-4294967296",
		"18446744073709551616", "-18446744073709551616", "12345678901234567890123456789",
	} {
		n := mustBigInt(t, s)
		assert.Equal(t, s, requireRender(t, renderBigInt, mustGobEncode(t, n)))
	}
	// The last magnitude within the budget renders exactly; the first one
	// past it renders bounded.
	edge := new(big.Int).Lsh(big.NewInt(1), maxExactBits-1)
	assert.Equal(t, edge.String(), requireRender(t, renderBigInt, mustGobEncode(t, edge)))
	past := new(big.Int).Lsh(big.NewInt(1), maxExactBits)
	assert.Equal(t, "0x0100000000000000…(~9865 digits)", requireRender(t, renderBigInt, mustGobEncode(t, past)))
	assert.Equal(t, "-0x0100000000000000…(~9865 digits)", requireRender(t, renderBigInt, mustGobEncode(t, past.Neg(past))))
}

func TestParseBigInt_Rejects(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		raw  []byte
		want string
	}{
		{"empty", nil, "empty"},
		{"version 0", []byte{0x00, 0x01}, "version"},
		{"version 2", []byte{0x04, 0x01}, "version"},
		{"negative zero", []byte{0x03}, "negative zero"},
		{"leading zero", []byte{0x02, 0x00, 0x01}, "leading zero"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, _, err := parseBigInt(tc.raw)
			require.ErrorContains(t, err, tc.want)
		})
	}
}

// — math/big.Rat —————————————————————————————————————————————————————————————

func TestRenderBigRat(t *testing.T) {
	t.Parallel()
	rat := func(a, b int64) *big.Rat { return big.NewRat(a, b) }
	cases := []*big.Rat{
		new(big.Rat), rat(0, 1), rat(1, 1), rat(7, 1), rat(-3, 1), rat(1, 2), rat(355, 113), rat(-1, 3),
		rat(1000000, 999999), rat(127, 128), rat(16777215, 2),
		new(big.Rat).SetFrac(mustBigInt(t, "12345678901234567890123"), mustBigInt(t, "98765432109876543211")),
	}
	for _, r := range cases {
		assert.Equal(t, r.RatString(), requireRender(t, renderBigRat, mustGobEncode(t, r)))
	}
	// A numerator set directly on the zero Rat leaves the denominator out.
	var direct big.Rat
	direct.Num().SetInt64(5)
	assert.Equal(t, "5", requireRender(t, renderBigRat, mustGobEncode(t, &direct)))
}

func TestParseBigRat_Rejects(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		raw  []byte
		want string
	}{
		{"too short", []byte{0x02, 0, 0, 0}, "length"},
		{"version", []byte{0x06, 0, 0, 0, 0}, "version"},
		{"numerator length past the end", []byte{0x02, 0xff, 0xff, 0xff, 0xff, 1}, "numerator length"},
		// The old decoder rendered these "-0" and "5/0".
		{"negative zero", []byte{0x03, 0, 0, 0, 0}, "negative zero"},
		{"zero denominator", []byte{0x02, 0, 0, 0, 1, 5, 0}, "leading zero byte in denominator"},
		{"leading zero numerator", []byte{0x02, 0, 0, 0, 2, 0, 5, 1}, "leading zero byte in numerator"},
		{"zero over five", []byte{0x02, 0, 0, 0, 0, 5}, "zero with a denominator"},
		{"two quarters", []byte{0x02, 0, 0, 0, 1, 2, 4}, "lowest terms"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := parseBigRat(tc.raw)
			require.ErrorContains(t, err, tc.want)
		})
	}
}

// TestSniff_LargeIntIsNotARat is a regression test: a big.Int of 16 MiB or
// more whose magnitude starts 01 00 00 00 also parses as a big.Rat, and the
// old auto-detector picked the Rat.
func TestSniff_LargeIntIsNotARat(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a 16 MiB stream")
	}
	t.Parallel()
	raw := make([]byte, 1+1<<24+16)
	raw[0], raw[1], raw[len(raw)-1] = 0x02, 0x01, 0x07
	raw[5] = 0x01 // a canonical numerator, were it a Rat
	ov := firstOpaque(t, New(), opaqueStream(wireGob, "", raw))
	assert.Equal(t, "math/big.Int", ov.DecodedBy)
	assert.True(t, strings.HasPrefix(ov.Decoded.(string), "0x0100000001000000…"), ov.Decoded)
}

// — math/big.Float ———————————————————————————————————————————————————————————

func TestRenderBigFloat(t *testing.T) {
	t.Parallel()
	sqrt2 := func(prec uint) *big.Float { return new(big.Float).SetPrec(prec).Sqrt(big.NewFloat(2)) }
	// atExp returns mant × 2^exp at precision prec, in an 18-byte blob.
	atExp := func(prec uint, mant float64, exp int) *big.Float {
		return new(big.Float).SetMantExp(big.NewFloat(mant), exp).SetPrec(prec)
	}
	pi, _, err := big.ParseFloat("3.14159265358979323846264338327950288419716939937510", 10, 200, big.ToNearestEven)
	require.NoError(t, err)
	within := []*big.Float{
		big.NewFloat(1.5), big.NewFloat(-2.25), big.NewFloat(0), big.NewFloat(math.Copysign(0, -1)),
		big.NewFloat(math.Inf(1)), big.NewFloat(math.Inf(-1)), big.NewFloat(1e300), big.NewFloat(-1e-300),
		big.NewFloat(math.SmallestNonzeroFloat64), big.NewFloat(math.MaxFloat64), pi,
		big.NewFloat(1.5).SetPrec(1024), sqrt2(maxFloatPrec), new(big.Float).SetMode(big.AwayFromZero).SetFloat64(0.1),
		// Any 64-bit precision at the extreme exponents, in an 18-byte blob.
		atExp(64, -0.75, -maxFloatExp), atExp(64, 0.75, maxFloatExp), atExp(1400, 0.75, maxFloatExp),
	}
	for _, f := range within {
		assert.Equal(t, f.Text('f', -1), requireRender(t, renderBigFloat, mustGobEncode(t, f)), "prec %d", f.Prec())
	}
	// Past the budget: exact hexadecimal.
	beyond := []*big.Float{
		big.NewFloat(1.5).SetPrec(2048),  // precision the mantissa does not carry
		atExp(1024, -0.75, -maxFloatExp), // 130µs for 18 bytes before
		atExp(100, -0.75, -maxFloatExp),
		atExp(2800, 0.75, maxFloatExp),
		sqrt2(maxFloatPrec + 64),
		new(big.Float).SetMantExp(big.NewFloat(0.75), maxFloatExp+1),
		new(big.Float).SetMantExp(big.NewFloat(-0.75), -maxFloatExp-1),
	}
	for _, f := range beyond {
		assert.Equal(t, f.Text('x', -1), requireRender(t, renderBigFloat, mustGobEncode(t, f)), "prec %d", f.Prec())
	}
	huge := sqrt2(maxExactBits + 1024)
	assert.Equal(t, "~"+huge.Text('x', 16), requireRender(t, renderBigFloat, mustGobEncode(t, huge)))
}

// floatBlob builds a finite big.Float blob by hand.
func floatBlob(flags byte, prec uint32, exp int32, mant ...byte) []byte {
	b := []byte{1, flags}
	b = binary.BigEndian.AppendUint32(b, prec)
	if (flags>>1)&3 == 1 {
		b = binary.BigEndian.AppendUint32(b, uint32(exp))
	}
	return append(b, mant...)
}

// mustHex decodes the hexadecimal s.
func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	require.NoError(t, err)
	return b
}

// finite is the flags byte of a finite, exact, positive big.Float rounded to
// nearest even.
const finite = 1<<3 | 1<<1

var word = []byte{0x80, 0, 0, 0, 0, 0, 0, 1}

func TestParseBigFloat_Rejects(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		raw  []byte
		want string
	}{
		{"too short", []byte{1, 0, 0, 0, 0}, "length"},
		{"version", []byte{2, 0, 0, 0, 0, 0}, "version"},
		{"rounding mode 7", floatBlob(7<<5|finite, 64, 1, word...), "rounding mode"},
		{"accuracy 3", floatBlob(3<<3|1<<1, 64, 1, word...), "accuracy"},
		{"form 3", floatBlob(1<<3|3<<1, 64, 1), "form"},
		{"zero with a body", append(floatBlob(1<<3, 64, 0), 0), "after a zero"},
		{"finite without a mantissa", floatBlob(finite, 64, 1), "mantissa of 0 bytes"},
		{"a mantissa of 3 bytes", floatBlob(finite, 32, 1, 0x80, 0, 0), "mantissa of 3 bytes"},
		{"a mantissa of 6 bytes", floatBlob(finite, 64, 1, 0x80, 0, 0, 0, 0, 0), "mantissa of 6 bytes"},
		{"unnormalized mantissa", floatBlob(finite, 64, 1, 0x40, 0, 0, 0, 0, 0, 0, 0), "not normalized"},
		{"unnormalized 32-bit mantissa", floatBlob(finite, 32, 1, 0x40, 0, 0, 0), "not normalized"},
		{"zero precision", floatBlob(finite, 0, 1, word...), "zero precision"},
		{"zero precision, 32-bit words", floatBlob(finite, 0, 1, 0x80, 0, 0, 0), "zero precision"},
		{"more words than the precision needs", floatBlob(finite, 64, 1, slices.Concat(word, word)...), "exceeds precision"},
		// A 32-bit platform writes at most ceil(prec/32) words: 2 for 64
		// bits, so 12 bytes is no platform's encoding.
		{"more 32-bit words than the precision needs", floatBlob(finite, 64, 1, 0x80, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1), "exceeds precision"},
		{"a 32-bit word past a precision of 32", floatBlob(finite, 32, 1, 0x80, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 1), "exceeds precision"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := parseBigFloat(tc.raw)
			require.ErrorContains(t, err, tc.want)
		})
	}
}

// float32Words holds big.Float blobs that big.Float.GobEncode writes on a
// 32-bit platform (GOARCH=386), whose mantissa is whole 32-bit words, with
// the value each holds, as that platform renders it with Text('f', -1). On
// a 64-bit platform, big.Float.GobDecode rejects the first, third and
// fourth, whose mantissas are an odd number of 32-bit words.
var float32Words = []struct {
	blob string // hex
	f    func() *big.Float
}{
	{"010a0000001800000001c0000000", func() *big.Float { return big.NewFloat(1.5).SetPrec(24) }},
	{"010a0000003500000001c000000000000000", func() *big.Float { return big.NewFloat(1.5) }},
	{"0112000000c8ffffffffaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaab000000",
		func() *big.Float { return new(big.Float).SetPrec(200).Quo(big.NewFloat(1), big.NewFloat(3)) }},
	{"01030000006000000000aaaaaaaaaaaaaaaaaaaaaaab",
		func() *big.Float { return new(big.Float).SetPrec(96).Quo(big.NewFloat(-2), big.NewFloat(3)) }},
	{"010200000020fffffffe92492492",
		func() *big.Float { return new(big.Float).SetPrec(32).Quo(big.NewFloat(1), big.NewFloat(7)) }},
}

// TestRenderBigFloat_32BitWords checks that a blob written on a 32-bit
// platform renders as the same value written on this one does. Such blobs
// used to be rejected: "mantissa of 4 bytes, want a positive multiple of 8".
func TestRenderBigFloat_32BitWords(t *testing.T) {
	t.Parallel()
	for _, tc := range float32Words {
		t.Run(tc.blob, func(t *testing.T) {
			t.Parallel()
			raw := mustHex(t, tc.blob)
			f := tc.f()
			got := requireRender(t, renderBigFloat, raw)
			assert.Equal(t, f.Text('f', -1), got)
			assert.Equal(t, requireRender(t, renderBigFloat, mustGobEncode(t, f)), got)

			parsed, err := parseBigFloat(raw)
			require.NoError(t, err)
			assert.Zero(t, parsed.Cmp(f))
			assert.Equal(t, f.Prec(), parsed.Prec())
			assert.Equal(t, f.Mode(), parsed.Mode())
			assert.Equal(t, f.Acc(), parsed.Acc())
		})
	}
}

// TestRenderBigFloat_32BitWordsBudget checks that a 32-bit platform's blob
// renders as the same value's 64-bit form does at the edge of the rendering
// budget, which is measured against the blob's length: the 32-bit mantissa
// counts as padded to whole 64-bit words.
func TestRenderBigFloat_32BitWordsBudget(t *testing.T) {
	t.Parallel()
	for prec := uint32(1); prec <= 256; prec++ {
		for _, exp := range []int32{-maxFloatExp, -300, 0, 700} {
			for words := 1; words <= int((prec+31)/32); words += 2 {
				mant32 := make([]byte, 4*words)
				mant32[0] = 0x80
				mant32[len(mant32)-1] |= 1
				mant64 := append(slices.Clone(mant32), 0, 0, 0, 0)
				a, err := renderBigFloat(floatBlob(finite, prec, exp, mant32...), "")
				require.NoError(t, err, "prec %d exp %d words %d", prec, exp, words)
				b, err := renderBigFloat(floatBlob(finite, prec, exp, mant64...), "")
				require.NoError(t, err)
				assert.Equal(t, b, a, "prec %d exp %d words %d", prec, exp, words)
			}
		}
	}
}

// — shopspring/decimal.Decimal ———————————————————————————————————————————————

// decimalRaw builds a decimal.Decimal blob: exponent, then coefficient.
func decimalRaw(t *testing.T, coef *big.Int, exp int32) []byte {
	t.Helper()
	return append(binary.BigEndian.AppendUint32(nil, uint32(exp)), mustGobEncode(t, coef)...)
}

// TestRenderDecimal checks the rendering against decimal.Decimal.String,
// whose results are spelled out here; testdata/gen checks it against the
// library itself.
func TestRenderDecimal(t *testing.T) {
	t.Parallel()
	// The plain-notation limit for a one-byte coefficient, in a six-byte blob.
	const limit = decimalExpPerByte*6 + decimalExpBase
	zeros := strings.Repeat("0", 200)
	cases := []struct {
		coef string
		exp  int32
		want string
	}{
		{"0", 0, "0"},
		{"0", -5, "0"},
		{"0", 7, "0"},
		{"1", 3, "1000"},
		{"-1", 3, "-1000"},
		{"12345", -2, "123.45"},
		{"-12345", -2, "-123.45"},
		{"12340", -2, "123.4"}, // trailing zeros are trimmed, as String does
		{"100", -2, "1"},
		{"1500", -1, "150"},
		{"5", -10, "0.0000000005"},
		{"-5", -10, "-0.0000000005"},
		{"123456789012345678901234567890123456789", -9, "123456789012345678901234567890.123456789"},
		{"1", limit, "1" + zeros[:limit]},
		{"1", limit + 1, "1e113"},
		{"1", 1024, "1e1024"},   // 1,025 characters from six bytes before
		{"1", 10001, "1e10001"}, // rejected outright before
		{"-7", math.MaxInt32, "-7e2147483647"},
		{"1", -limit, "0." + zeros[:limit-1] + "1"},
		{"1", -limit - 1, "1e-113"},
		{"10", -limit - 2, "1e-113"}, // trailing zeros move into the exponent first
		// A larger coefficient allows a larger exponent, 8 more per byte:
		// 1500 takes seven bytes, and 4294967295 nine.
		{"1500", -122, "0." + zeros[:118] + "15"},
		{"1500", -123, "15e-121"},
		{"4294967295", -136, "0." + zeros[:126] + "4294967295"},
		{"4294967295", -137, "4294967295e-137"},
		{"3", math.MinInt32, "3e-2147483648"},
	}
	for _, tc := range cases {
		raw := decimalRaw(t, mustBigInt(t, tc.coef), tc.exp)
		got := requireRender(t, renderDecimal, raw)
		if len(tc.want) > 40 {
			assert.True(t, got == tc.want, "%se%d: got %.40s…", tc.coef, tc.exp, got)
			continue
		}
		assert.Equal(t, tc.want, got, "%se%d", tc.coef, tc.exp)
	}
	// The zero Decimal{} has no coefficient at all.
	assert.Equal(t, "0", requireRender(t, renderDecimal, []byte{0, 0, 0, 0}))
	// A coefficient past the budget renders bounded.
	huge := new(big.Int).Lsh(big.NewInt(1), maxExactBits)
	assert.Equal(t, "0x0100000000000000…(~9865 digits)e-2", requireRender(t, renderDecimal, decimalRaw(t, huge, -2)))
}

func TestParseDecimal_Rejects(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		raw  []byte
		want string
	}{
		{"too short", []byte{0, 0, 0}, "length"},
		{"exponent without a coefficient", []byte{0, 0, 0, 5}, "without a coefficient"},
		{"bad coefficient version", []byte{0, 0, 0, 0, 0x09}, "coefficient: unsupported version"},
		{"coefficient with a leading zero", []byte{0, 0, 0, 0, 0x02, 0, 1}, "coefficient: leading zero"},
		{"negative zero coefficient", []byte{0, 0, 0, 0, 0x03}, "coefficient: negative zero"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := parseDecimal(tc.raw)
			require.ErrorContains(t, err, tc.want)
		})
	}
	assert.True(t, plausibleDecimal([]byte{0xff, 0xff, 0xff, 0xfe, 0x02, 0x01}))
	assert.False(t, plausibleDecimal([]byte{0x01, 0, 0, 0, 0x02, 0x01}))
}

// TestDecimal_RealFixture decodes testdata/decimal_interface.gob, which the
// real shopspring/decimal library encoded through an interface; testdata/gen
// regenerates it.
func TestDecimal_RealFixture(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile("testdata/decimal_interface.gob")
	require.NoError(t, err)
	vals, err := New().Stream(bytes.NewReader(data)).Collect()
	require.NoError(t, err)
	require.Len(t, vals, 1)
	iv, ok := vals[0].(InterfaceValue)
	require.True(t, ok, "expected InterfaceValue, got %T", vals[0])
	assert.Equal(t, "github.com/shopspring/decimal.Decimal", iv.TypeName)
	ov, ok := iv.Value.(OpaqueValue)
	require.True(t, ok, "expected OpaqueValue, got %T", iv.Value)
	assert.Equal(t, "Decimal", ov.TypeName)
	assert.Equal(t, opaqueResult{"123.45", "github.com/shopspring/decimal.Decimal", false}, resultOf(ov))
}

// — UUID and net/netip ———————————————————————————————————————————————————————

func TestRenderUUID(t *testing.T) {
	t.Parallel()
	raw := []byte{0x55, 0x0e, 0x84, 0x00, 0xe2, 0x9b, 0x41, 0xd4, 0xa7, 0x16, 0x44, 0x66, 0x55, 0x44, 0x00, 0x00}
	assert.Equal(t, "550e8400-e29b-41d4-a716-446655440000", requireRender(t, renderUUID, raw))
	for _, n := range []int{0, 15, 17} {
		_, err := renderUUID(make([]byte, n), "")
		assert.ErrorContains(t, err, "want 16")
	}
}

func TestRenderNetip(t *testing.T) {
	t.Parallel()
	marshal := func(v interface{ MarshalBinary() ([]byte, error) }) []byte {
		b, err := v.MarshalBinary()
		require.NoError(t, err)
		return b
	}
	valid := []struct {
		render blobRenderer
		v      interface {
			MarshalBinary() ([]byte, error)
			String() string
		}
	}{
		{renderAddr, netip.MustParseAddr("1.2.3.4")},
		{renderAddr, netip.MustParseAddr("::1")},
		{renderAddr, netip.MustParseAddr("fe80::1%eth0")},
		{renderAddr, netip.MustParseAddr("::ffff:10.0.0.1")},
		{renderPrefix, netip.MustParsePrefix("10.0.0.0/24")},
		{renderPrefix, netip.MustParsePrefix("2001:db8::/32")},
		{renderAddrPort, netip.MustParseAddrPort("1.2.3.4:80")},
		{renderAddrPort, netip.MustParseAddrPort("[fe80::1%eth0]:8080")},
	}
	for _, tc := range valid {
		assert.Equal(t, tc.v.String(), requireRender(t, tc.render, marshal(tc.v)))
	}
	invalid := []struct {
		name   string
		render blobRenderer
		raw    []byte
	}{
		{"zero Addr", renderAddr, marshal(netip.Addr{})},
		{"3-byte Addr", renderAddr, []byte{1, 2, 3}},
		{"zero Prefix", renderPrefix, marshal(netip.Prefix{})},
		{"prefix longer than the address", renderPrefix, []byte{10, 0, 0, 0, 33}},
		{"zone on a Prefix", renderPrefix, append(make([]byte, 16), 'z', 64)},
		{"zero AddrPort", renderAddrPort, marshal(netip.AddrPort{})},
	}
	for _, tc := range invalid {
		_, err := tc.render(tc.raw, "")
		assert.Error(t, err, tc.name)
	}
}

// — Through the stream decoder ———————————————————————————————————————————————

// TestBuiltins_StdlibRoundTrip encodes stdlib values with encoding/gob in
// several shapes and checks the decoded form. It does not check names or
// guesses: gob's process-wide name cache makes those depend on what other
// tests encoded first, so the nested module in testdata/gen checks them in
// fresh processes.
func TestBuiltins_StdlibRoundTrip(t *testing.T) {
	t.Parallel()
	tm := time.Date(2024, 6, 1, 12, 0, 0, 5, time.FixedZone("X", -5*3600))
	i, r, f := big.NewInt(-777), big.NewRat(-1, 3), big.NewFloat(-2.25)
	addr := netip.MustParseAddr("10.1.2.3")
	type holder struct {
		T  time.Time
		PT *time.Time
		I  big.Int
		PI *big.Int
		R  big.Rat
		PR *big.Rat
		F  big.Float
		PF *big.Float
		A  netip.Addr
		TS []time.Time
		MI map[string]*big.Int
	}
	h := holder{T: tm, PT: &tm, I: *i, PI: i, R: *r, PR: r, F: *f, PF: f, A: addr,
		TS: []time.Time{tm}, MI: map[string]*big.Int{"k": big.NewInt(99)}}
	var buf bytes.Buffer
	require.NoError(t, gob.NewEncoder(&buf).Encode(&h))
	vals, err := New().Stream(&buf).Collect()
	require.NoError(t, err)

	got := map[string]opaqueResult{}
	var walk func(path string, v Value)
	walk = func(path string, v Value) {
		switch v := v.(type) {
		case StructValue:
			for _, fl := range v.Fields {
				walk(path+"."+fl.Name, fl.Value)
			}
		case SliceValue:
			for _, e := range v.Elems {
				walk(path+"[]", e)
			}
		case MapValue:
			for _, e := range v.Entries {
				walk(path+"[]", e.Value)
			}
		case OpaqueValue:
			got[path] = opaqueResult{v.Decoded, v.DecodedBy, false}
		}
	}
	walk("", vals[0])
	const want = "2024-06-01T12:00:00.000000005-05:00"
	assert.Equal(t, map[string]opaqueResult{
		".T":    {want, "time.Time", false},
		".PT":   {want, "time.Time", false},
		".I":    {"-777", "math/big.Int", false},
		".PI":   {"-777", "math/big.Int", false},
		".R":    {"-1/3", "math/big.Rat", false},
		".PR":   {"-1/3", "math/big.Rat", false},
		".F":    {"-2.25", "math/big.Float", false},
		".PF":   {"-2.25", "math/big.Float", false},
		".A":    {"10.1.2.3", "net/netip.Addr", false},
		".TS[]": {want, "time.Time", false},
		".MI[]": {"99", "math/big.Int", false},
	}, got)
}

// — The rendering budget —————————————————————————————————————————————————————

// TestBuiltins_HostileBlobsDecodeFast runs the opaque lookup on blobs that
// used to burn seconds to minutes (#17, #21), named and unnamed, and
// requires each to finish quickly with bounded output. It times the lookup
// alone: reading a large message costs time linear in its size, which is
// not what this test is about.
func TestBuiltins_HostileBlobsDecodeFast(t *testing.T) {
	t.Parallel()
	bigMag := func(n int) []byte {
		b := make([]byte, n+1)
		b[0] = 0x02
		for i := 1; i < len(b); i++ {
			b[i] = 0xA5
		}
		return b
	}
	ratOf := func(num, den []byte) []byte {
		return slices.Concat([]byte{0x02}, binary.BigEndian.AppendUint32(nil, uint32(len(num))), num, den)
	}
	mag := bigMag(1 << 22)[1:]
	fullMantissa := bytes.Repeat([]byte{0xA5}, maxFloatPrec/8)
	fullMantissa[0] = 0xC5
	cases := []struct {
		name string
		raw  []byte
		wire string
	}{
		{"float prec 2^28", floatBlob(finite, 1<<28, 1, word...), "Float"},
		{"float prec 2^20", floatBlob(finite, 1<<20, -64, word...), "Float"},
		{"float exp 2^23", floatBlob(finite, 64, 1<<23, word...), "Float"},
		{"float exp -2^16", floatBlob(finite, 64, -(1 << 16), word...), "Float"},
		{"float exp max", floatBlob(finite, math.MaxUint32, math.MaxInt32, word...), ""},
		{"float exp min", floatBlob(finite, math.MaxUint32, math.MinInt32, word...), ""},
		{"float at the edge of the budget", floatBlob(finite, 64, -maxFloatExp, word...), "Float"},
		{"float past the edge of the budget", floatBlob(finite, 1024, -maxFloatExp, word...), "Float"},
		{"full float mantissa at the edge of the budget", floatBlob(finite, maxFloatPrec, -maxFloatExp, fullMantissa...), "Float"},
		{"16 MiB big.Int", bigMag(1 << 24), "Int"},
		{"4 MiB big.Int unnamed", bigMag(1 << 22), ""},
		{"4 MiB rat parts", ratOf(mag, append([]byte{0x01}, mag[1:]...)), "Rat"},
		{"decimal exp max", []byte{0x7f, 0xff, 0xff, 0xff, 0x02, 0x01}, "Decimal"},
		{"decimal exp min", []byte{0x80, 0x00, 0x00, 0x00, 0x02, 0x01}, "Decimal"},
		{"decimal 4 MiB coefficient", append([]byte{0xff, 0xff, 0xff, 0xfe}, bigMag(1<<22)...), ""},
	}
	ins := New()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ov := OpaqueValue{TypeName: tc.wire, Encoding: "gob", Raw: tc.raw}
			start := time.Now()
			ins.decodeOpaque(&ov, "")
			elapsed := time.Since(start)
			require.NotNil(t, ov.Decoded, "blob rejected: %s", ov.DecodeErr)
			assert.Less(t, elapsed, 100*time.Millisecond)
			assert.Less(t, len(ov.Decoded.(string)), 1<<12, "output %.60s…", ov.Decoded)
		})
	}
	t.Run("49-byte stream", func(t *testing.T) {
		t.Parallel()
		stream := opaqueStream(wireGob, "Float", floatBlob(finite, 1<<24, 1, word...))
		require.LessOrEqual(t, len(stream), 49)
		start := time.Now()
		firstOpaque(t, New(), stream)
		assert.Less(t, time.Since(start), 100*time.Millisecond)
	})
}

// — CompareOpaque ————————————————————————————————————————————————————————————

func TestCompareOpaque(t *testing.T) {
	t.Parallel()
	ov := func(by string, raw []byte) OpaqueValue { return OpaqueValue{DecodedBy: by, Raw: raw} }
	intOf := func(s string) OpaqueValue { return ov("math/big.Int", mustGobEncode(t, mustBigInt(t, s))) }
	ratOf := func(a, b int64) OpaqueValue { return ov("math/big.Rat", mustGobEncode(t, big.NewRat(a, b))) }
	floatOf := func(f *big.Float) OpaqueValue { return ov("math/big.Float", mustGobEncode(t, f)) }
	decOf := func(coef string, exp int32) OpaqueValue {
		return ov("github.com/shopspring/decimal.Decimal", decimalRaw(t, mustBigInt(t, coef), exp))
	}
	timeOf := func(tm time.Time) OpaqueValue { return ov("time.Time", mustMarshalTime(t, tm)) }
	day := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

	// Each pair is strictly ascending.
	ascending := []struct {
		name string
		a, b OpaqueValue
	}{
		{"9 < 10", intOf("9"), intOf("10")},
		{"-2 < -1", intOf("-2"), intOf("-1")},
		{"-1 < 0", intOf("-1"), intOf("0")},
		{"2^63 < 2^64", intOf("9223372036854775808"), intOf("18446744073709551616")},
		{"-2^64 < -2^63", intOf("-18446744073709551616"), intOf("-9223372036854775808")},
		{"1/3 < 1/2", ratOf(1, 3), ratOf(1, 2)},
		{"-1/2 < -1/3", ratOf(-1, 2), ratOf(-1, 3)},
		{"3 < 355/113", ratOf(3, 1), ratOf(355, 113)},
		{"1/1000000 < 1", ratOf(1, 1000000), ratOf(1, 1)},
		{"1.5 < 2.25", floatOf(big.NewFloat(1.5)), floatOf(big.NewFloat(2.25))},
		{"-0 < +0", floatOf(big.NewFloat(math.Copysign(0, -1))), floatOf(big.NewFloat(0))},
		{"-Inf < -1e300", floatOf(big.NewFloat(math.Inf(-1))), floatOf(big.NewFloat(-1e300))},
		{"1e300 < +Inf", floatOf(big.NewFloat(1e300)), floatOf(big.NewFloat(math.Inf(1)))},
		{"32-bit 1.5 < 2.25", ov("math/big.Float", mustHex(t, float32Words[0].blob)), floatOf(big.NewFloat(2.25))},
		{"-2/3 < 32-bit 1/7", ov("math/big.Float", mustHex(t, float32Words[3].blob)), ov("math/big.Float", mustHex(t, float32Words[4].blob))},
		{"9 < 1e1 as decimals", decOf("9", 0), decOf("1", 1)},
		{"0.5 < 5", decOf("5", -1), decOf("5", 0)},
		{"-1.5 < -1.4", decOf("-15", -1), decOf("-14", -1)},
		{"9e1024 < 1e1025", decOf("9", 1024), decOf("1", 1025)},
		{"1e-2147483648 < 1e2147483647", decOf("1", math.MinInt32), decOf("1", math.MaxInt32)},
		{"5s < 5.5s", timeOf(day.Add(5 * time.Second)), timeOf(day.Add(5500 * time.Millisecond))},
		{"by instant across zones", timeOf(day.In(time.FixedZone("", 3600))), timeOf(day.Add(time.Second))},
		{"same instant, by offset", timeOf(day.In(time.FixedZone("", -3600))), timeOf(day.In(time.FixedZone("", 3600)))},
		{"UTC before offset zero", timeOf(day), timeOf(day.In(time.FixedZone("", 0)))},
	}
	for _, tc := range ascending {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c, ok := CompareOpaque(tc.a, tc.b)
			require.True(t, ok)
			assert.Equal(t, -1, c)
			c, ok = CompareOpaque(tc.b, tc.a)
			require.True(t, ok)
			assert.Equal(t, 1, c)
			c, ok = CompareOpaque(tc.a, tc.a)
			require.True(t, ok)
			assert.Equal(t, 0, c)
		})
	}

	// Equal values encoded differently are ordered, but not equal.
	for _, pair := range [][2]OpaqueValue{
		{decOf("15", -1), decOf("150", -2)},
		{floatOf(big.NewFloat(1.5)), floatOf(big.NewFloat(1.5).SetPrec(100))},
		{floatOf(big.NewFloat(1.5).SetPrec(24)), ov("math/big.Float", mustHex(t, float32Words[0].blob))},
		{floatOf(float32Words[3].f()), ov("math/big.Float", mustHex(t, float32Words[3].blob))},
		{ov("math/big.Rat", []byte{0x02, 0, 0, 0, 1, 7}), ov("math/big.Rat", []byte{0x02, 0, 0, 0, 1, 7, 1})},
	} {
		c1, ok1 := CompareOpaque(pair[0], pair[1])
		c2, ok2 := CompareOpaque(pair[1], pair[0])
		require.True(t, ok1 && ok2)
		assert.NotZero(t, c1)
		assert.Equal(t, -c1, c2)
	}

	unordered := []struct {
		name string
		a, b OpaqueValue
	}{
		{"different decoders", intOf("1"), ratOf(1, 1)},
		{"not decoded", OpaqueValue{Raw: []byte{2, 1}}, OpaqueValue{Raw: []byte{2, 2}}},
		{"no order for UUIDs", ov("github.com/google/uuid.UUID", make([]byte, 16)), ov("github.com/google/uuid.UUID", make([]byte, 16))},
		{"a user decoder", ov("Token", []byte{1}), ov("Token", []byte{2})},
		{"a malformed blob", intOf("1"), ov("math/big.Int", []byte{0x02, 0x00})},
	}
	for _, tc := range unordered {
		_, ok := CompareOpaque(tc.a, tc.b)
		assert.False(t, ok, tc.name)
	}
}

// TestCompareOpaque_Property sorts random values with CompareOpaque and
// checks the order against exact arithmetic.
func TestCompareOpaque_Property(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(1, 2))
	randInt := func() *big.Int {
		b := make([]byte, rng.IntN(25))
		for i := range b {
			b[i] = byte(rng.Uint32())
		}
		n := new(big.Int).SetBytes(b)
		if rng.IntN(2) == 0 {
			n.Neg(n)
		}
		return n
	}
	type item struct {
		ov  OpaqueValue
		val *big.Rat
	}
	check := func(t *testing.T, items []item) {
		slices.SortFunc(items, func(a, b item) int {
			c, ok := CompareOpaque(a.ov, b.ov)
			require.True(t, ok)
			return c
		})
		for i := 1; i < len(items); i++ {
			require.LessOrEqual(t, items[i-1].val.Cmp(items[i].val), 0, "%s before %s", items[i-1].val, items[i].val)
		}
	}
	t.Run("big.Int", func(t *testing.T) {
		var items []item
		for range 300 {
			n := randInt()
			items = append(items, item{OpaqueValue{DecodedBy: "math/big.Int", Raw: mustGobEncode(t, n)}, new(big.Rat).SetInt(n)})
		}
		check(t, items)
	})
	t.Run("big.Rat", func(t *testing.T) {
		var items []item
		for range 300 {
			den := randInt()
			if den.Sign() == 0 {
				den.SetInt64(1)
			}
			r := new(big.Rat).SetFrac(randInt(), den)
			items = append(items, item{OpaqueValue{DecodedBy: "math/big.Rat", Raw: mustGobEncode(t, r)}, r})
		}
		check(t, items)
	})
	t.Run("decimal", func(t *testing.T) {
		var items []item
		for range 300 {
			coef, exp := randInt(), int32(rng.IntN(120)-60)
			val := new(big.Rat).SetInt(coef)
			scale := new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(max(exp, -exp))), nil))
			if exp >= 0 {
				val.Mul(val, scale)
			} else {
				val.Quo(val, scale)
			}
			raw := decimalRaw(t, coef, exp)
			items = append(items, item{OpaqueValue{DecodedBy: "github.com/shopspring/decimal.Decimal", Raw: raw}, val})
		}
		check(t, items)
	})
}

// TestCompareOpaque_Budget mixes values within and beyond the comparison
// budget and checks that CompareOpaque is still a total order: sorted, every
// earlier value compares below every later one. It also checks the order
// it promises: by sign, then, within a sign, values within the budget
// exactly, and positive values beyond the budget after them (negative ones
// before).
func TestCompareOpaque_Budget(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(3, 4))
	// randMag returns a random positive magnitude of about the given bits.
	randMag := func(bits int) *big.Int {
		b := make([]byte, bits/8+1)
		for i := range b {
			b[i] = byte(rng.Uint32())
		}
		b[0] |= 1
		return new(big.Int).SetBytes(b)
	}
	bitsOf := func() int {
		if rng.IntN(3) == 0 {
			return maxExactBits + rng.IntN(64)
		}
		return rng.IntN(64)
	}
	type item struct {
		ov     OpaqueValue
		sign   int
		beyond bool
		val    *big.Rat // the exact value, for those within the budget
	}
	randRat := func() item {
		num, den := randMag(bitsOf()), randMag(bitsOf())
		if rng.IntN(2) == 0 {
			num.Neg(num)
		}
		beyond := num.BitLen() > maxExactBits || den.BitLen() > maxExactBits
		// big.Rat would reduce the fraction at a cost this test does not
		// need to pay; the blob need not be in lowest terms to compare.
		raw := slices.Concat([]byte{0x02 | byte(num.Sign()>>1&1)},
			binary.BigEndian.AppendUint32(nil, uint32(len(num.Bytes()))), num.Bytes(), den.Bytes())
		return item{OpaqueValue{DecodedBy: "math/big.Rat", Raw: raw}, num.Sign(), beyond, new(big.Rat).SetFrac(num, den)}
	}
	randDecimal := func() item {
		coef, exp := randMag(bitsOf()), int32(rng.IntN(40000)-20000)
		if rng.IntN(2) == 0 {
			coef.Neg(coef)
		}
		var val *big.Rat
		beyond := coef.BitLen() > maxExactBits
		if !beyond {
			val = new(big.Rat).SetInt(coef)
			scale := new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(max(exp, -exp))), nil))
			if exp >= 0 {
				val.Mul(val, scale)
			} else {
				val.Quo(val, scale)
			}
		}
		raw := decimalRaw(t, coef, exp)
		return item{OpaqueValue{DecodedBy: "github.com/shopspring/decimal.Decimal", Raw: raw}, coef.Sign(), beyond, val}
	}
	for name, gen := range map[string]func() item{"big.Rat": randRat, "decimal": randDecimal} {
		// The values are drawn here, from the one generator, before the
		// subtests run in parallel.
		items := make([]item, 60)
		for i := range items {
			items[i] = gen()
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			compare := func(a, b item) int {
				c, ok := CompareOpaque(a.ov, b.ov)
				require.True(t, ok)
				return c
			}
			slices.SortFunc(items, compare)
			for i := range items {
				for j := i + 1; j < len(items); j++ {
					a, b := items[i], items[j]
					require.Equal(t, -1, compare(a, b), "%d before %d", i, j)
					require.Equal(t, 1, compare(b, a), "%d after %d", j, i)
					require.LessOrEqual(t, a.sign, b.sign)
					if a.sign != b.sign {
						continue
					}
					if a.beyond != b.beyond {
						assert.Equal(t, a.sign > 0, b.beyond, "%d and %d", i, j)
					}
					if !a.beyond && !b.beyond {
						assert.LessOrEqual(t, a.val.Cmp(b.val), 0, "%d and %d", i, j)
					}
				}
			}
		})
	}
	t.Run("4 MiB parts", func(t *testing.T) {
		t.Parallel()
		mag := bytes.Repeat([]byte{0xA5}, 1<<22)
		rat := func(den byte) OpaqueValue {
			raw := slices.Concat([]byte{0x02}, binary.BigEndian.AppendUint32(nil, uint32(len(mag))), mag, mag[:len(mag)-1], []byte{den})
			return OpaqueValue{DecodedBy: "math/big.Rat", Raw: raw}
		}
		dec := func(exp int32) OpaqueValue {
			return OpaqueValue{DecodedBy: "github.com/shopspring/decimal.Decimal",
				Raw: slices.Concat(binary.BigEndian.AppendUint32(nil, uint32(exp)), []byte{0x02}, mag)}
		}
		ratA, ratB, decA, decB := rat(0xA5), rat(0xA7), dec(-5), dec(-6)
		start := time.Now()
		// Beyond the budget, values whose leading bytes agree order by Raw.
		c, ok := CompareOpaque(ratA, ratB) // took 10s each
		assert.True(t, ok)
		assert.Equal(t, -1, c)
		c, ok = CompareOpaque(ratB, ratA)
		assert.True(t, ok)
		assert.Equal(t, 1, c)
		c, ok = CompareOpaque(decA, decB)
		assert.True(t, ok)
		assert.Equal(t, 1, c)
		assert.Less(t, time.Since(start), time.Second)
	})
}

// TestBuiltins_DecodedTextIsBounded checks that no blob decodes to text
// more than a small multiple of its own length: a six-byte decimal used to
// become 1,025 characters, so a 64 MiB message could hold gigabytes of
// decoded text. It tries each format at the edges of its limits.
func TestBuiltins_DecodedTextIsBounded(t *testing.T) {
	t.Parallel()
	const factor = 24
	ins := New()
	var blobs [][]byte
	for _, exp := range []int32{-1 << 20, -2000, -137, -120, -113, -112, -100, 100, 112, 113, 120, 2000, 1 << 20} {
		for _, coef := range []int64{1, 7, -9, 255, 1500, 1 << 40, -1 << 62} {
			blobs = append(blobs, decimalRaw(t, big.NewInt(coef), exp))
		}
	}
	for _, prec := range []uint32{1, 24, 53, 64, 83, 84, 200, 1024, 1400, 4096} {
		for _, exp := range []int32{-maxFloatExp - 1, -maxFloatExp, -500, -1, 1, 500, maxFloatExp, maxFloatExp + 1} {
			for _, words := range []int{1, 2, 4, 16, 64} {
				if uint32(words-1)*64 >= prec {
					continue
				}
				mant := bytes.Repeat([]byte{0xA5}, 8*words)
				mant[0] |= 0x80
				blobs = append(blobs, floatBlob(finite, prec, exp, mant...))
			}
		}
	}
	for _, raw := range blobs {
		ov := OpaqueValue{Encoding: EncodingGob, Raw: raw}
		ins.decodeOpaque(&ov, "")
		s, ok := ov.Decoded.(string)
		require.True(t, ok, "raw %x: %s", raw, ov.DecodeErr)
		assert.LessOrEqual(t, len(s), factor*len(raw), "raw %x renders as %.60s…", raw, s)
	}
}
