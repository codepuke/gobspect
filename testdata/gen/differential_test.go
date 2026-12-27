package main

import (
	"bytes"
	"encoding/gob"
	"fmt"
	"io"
	"math"
	"math/big"
	"math/rand/v2"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	_ "time/tzdata" // the historical zones below

	"github.com/codepuke/gobspect"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These tests encode random values with the real types, through an
// interface so that gob names them whatever this process encoded before,
// and require gobspect to render each exactly as the type itself does.

// register registers the types these tests put in interfaces. It runs on
// first use rather than in init, so that it does not run in the child
// processes of TestShapes, which register the types their own way.
var register = sync.OnceFunc(func() {
	gob.Register(time.Time{})
	gob.Register(uuid.UUID{})
	gob.Register(&big.Int{})
	gob.Register(&big.Rat{})
	gob.Register(&big.Float{})
	gob.Register(decimal.Decimal{})
})

var ins = gobspect.New()

// checkRendering encodes each value through an interface and compares the
// decoded form with want(value, raw), raw being the value's blob.
func checkRendering[T any](t *testing.T, builtin string, values []T, want func(v T, raw []byte) string) {
	t.Helper()
	for i, ov := range decodeInInterfaces(t, values) {
		if !assert.Equal(t, want(values[i], ov.Raw), ov.Decoded, "value %d, raw %x: %s", i, ov.Raw, ov.DecodeErr) {
			continue
		}
		assert.Equal(t, builtin, ov.DecodedBy)
		assert.False(t, ov.Guessed)
	}
}

// decodeInInterfaces encodes each value through an interface and returns
// the opaque values gobspect decodes them to.
func decodeInInterfaces[T any](t *testing.T, values []T) []gobspect.OpaqueValue {
	t.Helper()
	register()
	var buf bytes.Buffer
	enc := gob.NewEncoder(&buf)
	for _, v := range values {
		require.NoError(t, enc.Encode(&iface{v}))
	}
	vals, err := ins.Stream(&buf).Collect()
	require.NoError(t, err)
	require.Len(t, vals, len(values))
	ovs := make([]gobspect.OpaqueValue, len(vals))
	for i, v := range vals {
		ov, _, ok := findOpaque(v, "")
		require.True(t, ok)
		ovs[i] = ov
	}
	return ovs
}

// ignoreRaw adapts a rendering function that does not depend on the blob.
func ignoreRaw[T any](render func(T) string) func(T, []byte) string {
	return func(v T, _ []byte) string { return render(v) }
}

func newRand(t *testing.T) *rand.Rand {
	t.Helper()
	seed := rand.Uint64()
	t.Logf("seed %d", seed)
	return rand.New(rand.NewPCG(seed, 0))
}

// randInt returns a random integer of up to maxBytes bytes and either sign.
func randInt(rng *rand.Rand, maxBytes int) *big.Int {
	b := make([]byte, rng.IntN(maxBytes+1))
	for i := range b {
		b[i] = byte(rng.Uint32())
	}
	n := new(big.Int).SetBytes(b)
	if rng.IntN(2) == 0 {
		n.Neg(n)
	}
	return n
}

func TestDifferential_Time(t *testing.T) {
	t.Parallel()
	rng := newRand(t)
	var zones []*time.Location
	for _, name := range []string{"America/New_York", "Europe/Dublin", "Asia/Kolkata", "Pacific/Chatham", "Africa/Monrovia", "Australia/Lord_Howe"} {
		loc, err := time.LoadLocation(name)
		require.NoError(t, err)
		zones = append(zones, loc)
	}
	values := []time.Time{
		{},
		time.Date(1880, 1, 1, 0, 0, 0, 0, zones[0]), // LMT, -4:56:02
		time.Date(1900, 6, 1, 0, 0, 0, 0, zones[1]), // Dublin Mean Time, -0:25:21
		time.Date(1960, 1, 1, 0, 0, 0, 0, zones[4]), // Monrovia, -0:44:30
		time.Unix(math.MaxInt64/2, 999999999).UTC(),
		time.Unix(math.MinInt64/2, 0).In(time.FixedZone("", -30)),
		// MarshalBinary takes any offset whose minutes fit an int16.
		time.Unix(0, 0).In(time.FixedZone("", 86400)),
		time.Unix(0, 0).In(time.FixedZone("", -86400)),
		time.Unix(0, 0).In(time.FixedZone("", maxOffset)),
		time.Unix(0, 0).In(time.FixedZone("", minOffset)),
		time.Unix(math.MaxInt64/2, 0).In(time.FixedZone("", maxOffset)),
	}
	const span = 315537897600 // seconds from year 1 to year 10000
	for range 2000 {
		tm := time.Unix(rng.Int64N(span)-62135596800, rng.Int64N(1e9))
		switch rng.IntN(4) {
		case 0:
			tm = tm.UTC()
		case 1:
			tm = tm.In(time.FixedZone("", randOffset(rng, -86399, 86399)))
		case 2:
			tm = tm.In(zones[rng.IntN(len(zones))])
		case 3:
			tm = tm.In(time.FixedZone("", randOffset(rng, minOffset, maxOffset)))
		}
		values = append(values, tm)
	}
	checkRendering(t, "time.Time", values, ignoreRaw(func(tm time.Time) string { return tm.Format(time.RFC3339Nano) }))
}

// The zone offsets, in seconds, that time.Time.MarshalBinary can encode:
// whole minutes that fit an int16, and a seconds part.
const (
	maxOffset = math.MaxInt16*60 + 59
	minOffset = math.MinInt16*60 - 59
)

// randOffset returns a random zone offset in [lo, hi] that MarshalBinary can
// encode: it rejects offsets in [-119s, -60s], whose minutes part would be
// the -1 that means UTC.
func randOffset(rng *rand.Rand, lo, hi int) int {
	off := lo + rng.IntN(hi-lo+1)
	if off/60 == -1 {
		off = -off
	}
	return off
}

func TestDifferential_BigInt(t *testing.T) {
	t.Parallel()
	rng := newRand(t)
	var values []*big.Int
	for range 2000 {
		values = append(values, randInt(rng, 600))
	}
	checkRendering(t, "math/big.Int", values, ignoreRaw((*big.Int).String))
}

func TestDifferential_BigRat(t *testing.T) {
	t.Parallel()
	rng := newRand(t)
	values := []*big.Rat{new(big.Rat), big.NewRat(-1, 1)}
	for range 2000 {
		den := randInt(rng, 40)
		if den.Sign() == 0 {
			den.SetInt64(1)
		}
		values = append(values, new(big.Rat).SetFrac(randInt(rng, 40), den))
	}
	checkRendering(t, "math/big.Rat", values, ignoreRaw((*big.Rat).RatString))
}

func TestDifferential_BigFloat(t *testing.T) {
	t.Parallel()
	rng := newRand(t)
	values := []*big.Float{
		big.NewFloat(0), big.NewFloat(math.Copysign(0, -1)), big.NewFloat(math.Inf(1)), big.NewFloat(math.Inf(-1)),
		big.NewFloat(math.MaxFloat64), big.NewFloat(math.SmallestNonzeroFloat64),
	}
	for range 1000 {
		f := math.Float64frombits(rng.Uint64())
		if math.IsNaN(f) {
			continue
		}
		values = append(values, big.NewFloat(f))
	}
	// Every float64 renders in decimal, as the documentation promises.
	checkRendering(t, "math/big.Float", values, ignoreRaw(func(f *big.Float) string { return f.Text('f', -1) }))

	values = randFloats(rng, 1000)
	checkRendering(t, "math/big.Float", values, func(f *big.Float, raw []byte) string {
		if floatInDecimal(f, len(raw)) {
			return f.Text('f', -1)
		}
		return f.Text('x', -1)
	})
}

// randFloats returns n random big.Floats: precisions up to and past the
// 4096-bit limit, exponents up to and past ±1100, mantissas of any length
// the precision allows, and every rounding mode.
func randFloats(rng *rand.Rand, n int) []*big.Float {
	modes := []big.RoundingMode{big.ToNearestEven, big.ToNearestAway, big.ToZero, big.AwayFromZero, big.ToNegativeInf, big.ToPositiveInf}
	values := make([]*big.Float, 0, n)
	for range n {
		prec := 1 + uint(rng.IntN(4200))
		mant := randInt(rng, rng.IntN(int(prec/8)+2))
		f := new(big.Float).SetPrec(prec).SetMode(modes[rng.IntN(len(modes))]).SetInt(mant)
		f.SetMantExp(f, rng.IntN(2400)-1200-f.MantExp(nil))
		values = append(values, f)
	}
	return values
}

// floatRecord is a big.Float as a 32-bit program writes it, for
// TestDifferential_BigFloat32Bit, with its own renderings of it.
type floatRecord struct {
	V     any        // the value in an interface, named by gob.Register
	P     *big.Float // the value in a pointer field, unnamed
	Text  string     // Text('f', -1)
	Hex   string     // Text('x', -1)
	Exact string     // Text('p', 0), exact, to rebuild the value
	Prec  uint
}

// encodeFloats writes a floatRecord for each of a set of big.Floats, random
// ones from seed among them, for TestDifferential_BigFloat32Bit. It runs in
// a child built for GOARCH=386.
func encodeFloats(w io.Writer, seed string) error {
	n, err := strconv.ParseUint(seed, 10, 64)
	if err != nil {
		return fmt.Errorf("parsing seed: %w", err)
	}
	if runtime.GOARCH != "386" {
		return fmt.Errorf("running on %s, want 386", runtime.GOARCH)
	}
	register()
	rng := rand.New(rand.NewPCG(n, 0))
	values := []*big.Float{
		big.NewFloat(0), big.NewFloat(math.Copysign(0, -1)), big.NewFloat(math.Inf(1)), big.NewFloat(math.Inf(-1)),
		big.NewFloat(1.5).SetPrec(24), big.NewFloat(math.MaxFloat64), big.NewFloat(math.SmallestNonzeroFloat64),
		new(big.Float).SetPrec(200).Quo(big.NewFloat(1), big.NewFloat(3)),
	}
	values = append(values, randFloats(rng, 2000)...)
	enc := gob.NewEncoder(w)
	for _, f := range values {
		rec := floatRecord{V: f, P: f, Text: f.Text('f', -1), Hex: f.Text('x', -1), Exact: f.Text('p', 0), Prec: f.Prec()}
		if err := enc.Encode(&rec); err != nil {
			return err
		}
	}
	return nil
}

// TestDifferential_BigFloat32Bit builds this test binary for GOARCH=386 and
// has it encode random big.Floats. On a 32-bit platform a big.Float's
// mantissa is whole 32-bit words, which big.Float.GobDecode on a 64-bit
// platform rejects when there is an odd number of them. gobspect must render
// each value as the 32-bit program's big.Float does, under the rendering
// budget of the blob padded to whole 64-bit words, whether it is named
// through an interface or recognized by its content in a pointer field. The
// test is skipped where a 386 binary cannot be built or run.
func TestDifferential_BigFloat32Bit(t *testing.T) {
	t.Parallel()
	bin := filepath.Join(t.TempDir(), "gen386.test")
	build := exec.Command("go", "test", "-c", "-o", bin, ".")
	build.Env = append(os.Environ(), "GOARCH=386", "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Skipf("cannot build for GOARCH=386: %v\n%s", err, out)
	}
	seed := rand.Uint64()
	t.Logf("seed %d", seed)
	cmd := exec.Command(bin)
	cmd.Env = append(os.Environ(), floatsEnv+"="+strconv.FormatUint(seed, 10))
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Start(); err != nil {
		t.Skipf("cannot run a GOARCH=386 binary: %v", err)
	}
	require.NoError(t, cmd.Wait(), "386 child: %s", stderr.String())

	vals, err := ins.Stream(&stdout).Collect()
	require.NoError(t, err)
	require.Greater(t, len(vals), 2000)
	odd := 0
	for i, v := range vals {
		rec := v.(gobspect.StructValue)
		strs := map[string]string{}
		var prec uint
		var opaques []gobspect.OpaqueValue
		for _, f := range rec.Fields {
			switch fv := gobspect.Unwrap(f.Value).(type) {
			case gobspect.StringValue:
				strs[f.Name] = fv.V
			case gobspect.UintValue:
				prec = uint(fv.V)
			case gobspect.OpaqueValue:
				opaques = append(opaques, fv)
			}
		}
		require.Len(t, opaques, 2, "record %d", i)
		require.NotZero(t, prec, "record %d", i)
		f, _, err := big.ParseFloat(strs["Exact"], 0, prec, big.ToNearestEven)
		require.NoError(t, err, "record %d: %q", i, strs["Exact"])
		raw := opaques[0].Raw
		size := len(raw)
		if m := len(raw) - 10; m > 0 && m%8 != 0 {
			odd++
			size += 4
		}
		want := strs["Hex"]
		if floatInDecimal(f, size) {
			want = strs["Text"]
		}
		if want == "" {
			want = "0" // a zero-valued string field is not sent
		}
		for j, ov := range opaques {
			assert.Equal(t, raw, ov.Raw, "record %d", i)
			assert.Equal(t, want, ov.Decoded, "record %d, raw %x: %s", i, ov.Raw, ov.DecodeErr)
			assert.Equal(t, "math/big.Float", ov.DecodedBy, "record %d", i)
			assert.Equal(t, j == 1, ov.Guessed, "record %d: only the pointer field is a guess", i)
		}
	}
	assert.Greater(t, odd, 500, "too few blobs with an odd number of 32-bit words to tell")
}

// floatInDecimal is the rule docs/02-opaque-types.md gives for rendering a
// big.Float in decimal rather than in hexadecimal: an exponent within ±1100,
// a precision of at most 4096 bits, and, with f = prec - exp, a work
// estimate f × max(prec, f) of at most 77,824 per byte of the blob, its
// mantissa counted in whole 64-bit words.
func floatInDecimal(x *big.Float, blobLen int) bool {
	if x.IsInf() || x.Sign() == 0 {
		return true
	}
	prec, exp := int(x.Prec()), x.MantExp(nil)
	work := 0
	if f := prec - exp; f > 0 {
		work = f * max(prec, f)
	}
	return exp >= -1100 && exp <= 1100 && prec <= 4096 && work <= 77824*blobLen
}

func TestDifferential_UUID(t *testing.T) {
	t.Parallel()
	rng := newRand(t)
	values := []uuid.UUID{uuid.Nil, uuid.Max, uuid.MustParse("02000000-0000-4000-8000-00000000abcd")}
	for range 2000 {
		var u uuid.UUID
		for i := range u {
			u[i] = byte(rng.Uint32())
		}
		values = append(values, u)
	}
	checkRendering(t, "github.com/google/uuid.UUID", values, ignoreRaw(uuid.UUID.String))
}

// decodePointerFields encodes each value in a pointer field, which gob
// always leaves unnamed, and returns the opaque values gobspect decodes.
func decodePointerFields[T any](t *testing.T, values []T) []gobspect.OpaqueValue {
	t.Helper()
	var buf bytes.Buffer
	enc := gob.NewEncoder(&buf)
	for i := range values {
		require.NoError(t, enc.Encode(&field[*T]{&values[i]}))
	}
	vals, err := ins.Stream(&buf).Collect()
	require.NoError(t, err)
	require.Len(t, vals, len(values))
	ovs := make([]gobspect.OpaqueValue, len(vals))
	for i, v := range vals {
		ov, _, ok := findOpaque(v, "")
		require.True(t, ok)
		require.Empty(t, ov.TypeName)
		ovs[i] = ov
	}
	return ovs
}

// TestDifferential_UUIDGuesses decodes random UUIDs that gob leaves unnamed
// (pointer fields). A built-in is tried only for its own encoding, and the
// UUID is the only BinaryMarshaler one that is sniffed, so every one is
// guessed to be a UUID, never a number. The ambiguity runs the other way:
// any 16-byte BinaryMarshaler blob, such as an IPv6 netip.Addr with no
// zone, is guessed to be a UUID too.
func TestDifferential_UUIDGuesses(t *testing.T) {
	t.Parallel()
	rng := newRand(t)
	values := []uuid.UUID{uuid.Nil, uuid.Max, uuid.MustParse("02000000-0000-4000-8000-00000000abcd")}
	for range 4000 {
		var u uuid.UUID
		for i := range u {
			u[i] = byte(rng.Uint32())
		}
		values = append(values, u)
	}
	for i, ov := range decodePointerFields(t, values) {
		assert.Equal(t, "github.com/google/uuid.UUID", ov.DecodedBy, "%s", values[i])
		assert.Equal(t, values[i].String(), ov.Decoded)
		assert.True(t, ov.Guessed)
	}

	addrs := []netip.Addr{netip.MustParseAddr("fe80::1"), netip.MustParseAddr("1.2.3.4"), netip.MustParseAddr("fe80::1%eth0")}
	ovs := decodePointerFields(t, addrs)
	assert.Equal(t, "github.com/google/uuid.UUID", ovs[0].DecodedBy, "a zoneless IPv6 address is 16 bytes")
	assert.Equal(t, "fe800000-0000-0000-0000-000000000001", ovs[0].Decoded)
	assert.True(t, ovs[0].Guessed)
	for _, ov := range ovs[1:] {
		assert.Nil(t, ov.Decoded, "%x", ov.Raw)
	}
}

// TestDifferential_RatGuesses decodes random rationals that gob leaves
// unnamed. A positive big.Rat whose blob is exactly 16 bytes has the layout
// of a version 2 time.Time, and about 1 in 360 also has a plausible date and
// zone offset; time.Time is sniffed first, so those are guessed to be
// times. No other rational can be: a negative one starts with 3, and a time
// is 15 or 16 bytes starting with 1 or 2.
func TestDifferential_RatGuesses(t *testing.T) {
	t.Parallel()
	rng := newRand(t)
	var values []*big.Rat
	for range 4000 {
		num, den := randInt(rng, 11), randInt(rng, 11)
		if rng.IntN(2) == 0 {
			// Numerator and denominator of 11 bytes together: a 16-byte blob.
			n := 1 + rng.IntN(10)
			num, den = randBytesInt(rng, n), randBytesInt(rng, 11-n)
		}
		if den.Sign() == 0 {
			den.SetInt64(1)
		}
		values = append(values, new(big.Rat).SetFrac(num, den))
	}
	sixteen, asTime := 0, 0
	for i, ov := range decodePointerFields(t, values) {
		require.True(t, ov.Guessed)
		r := values[i]
		if len(ov.Raw) == 16 && r.Sign() > 0 {
			sixteen++
		}
		if ov.DecodedBy == "time.Time" {
			asTime++
			assert.True(t, len(ov.Raw) == 16 && r.Sign() > 0, "%s guessed to be a time", r)
			continue
		}
		assert.Equal(t, "math/big.Rat", ov.DecodedBy, "%s", r)
		assert.Equal(t, r.RatString(), ov.Decoded)
	}
	require.Greater(t, sixteen, 1000, "too few 16-byte rationals to tell")
	assert.Less(t, asTime, sixteen/50, "%d of %d 16-byte rationals guessed to be times", asTime, sixteen)
}

// randBytesInt returns a random positive integer of exactly n bytes.
func randBytesInt(rng *rand.Rand, n int) *big.Int {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(rng.Uint32())
	}
	b[0] |= 1
	return new(big.Int).SetBytes(b)
}

func TestDifferential_Decimal(t *testing.T) {
	t.Parallel()
	rng := newRand(t)
	values := []decimal.Decimal{{}, decimal.Zero, decimal.New(0, -5), decimal.New(-1500, -1), decimal.New(1, 1024),
		decimal.New(-1, -1024), decimal.RequireFromString("123.4500"), decimal.NewFromFloat(0.1),
		decimal.New(1, 112), decimal.New(-1, -112), decimal.New(1, 113), decimal.New(-1, -113), decimal.New(1500, -123),
		decimal.NewFromFloat(math.SmallestNonzeroFloat64), decimal.NewFromFloat(math.MaxFloat64)}
	for range 2000 {
		var d decimal.Decimal
		exp := int32(rng.IntN(240) - 120)
		switch rng.IntN(3) {
		case 0:
			d = decimal.New(rng.Int64()-math.MaxInt64/2, exp)
		case 1:
			d = decimal.NewFromBigInt(randInt(rng, 60), exp)
		case 2:
			d = decimal.NewFromFloat(math.Float64frombits(rng.Uint64()&^(0x7ff<<52) | uint64(rng.IntN(2046)+1)<<52))
		}
		values = append(values, d)
	}
	for i, ov := range decodeInInterfaces(t, values) {
		d := values[i]
		require.Equal(t, "github.com/shopspring/decimal.Decimal", ov.DecodedBy, "value %d, raw %x: %s", i, ov.Raw, ov.DecodeErr)
		got, ok := ov.Decoded.(string)
		require.True(t, ok)
		// Within its limit a decimal renders as String does, and past it in
		// exponent form; either way, the text is the decimal's value.
		if decimalInPlain(d, len(ov.Raw)) {
			assert.Equal(t, d.String(), got, "value %d, raw %x", i, ov.Raw)
		} else {
			assert.Contains(t, got, "e", "value %d, raw %x", i, ov.Raw)
		}
		parsed, err := decimal.NewFromString(got)
		if assert.NoError(t, err, "value %d renders as %q", i, got) {
			assert.True(t, parsed.Equal(d), "value %d: %s renders as %s", i, d, got)
		}
	}
}

// decimalInPlain is the rule docs/02-opaque-types.md gives for rendering a
// decimal in plain notation: an exponent, once any trailing zeros of the
// coefficient are moved into a negative one, within ±(8 × the blob's length
// + 64).
func decimalInPlain(d decimal.Decimal, blobLen int) bool {
	exp := int(d.Exponent())
	if digits := d.Coefficient().String(); exp < 0 && d.Sign() != 0 {
		exp += len(digits) - len(strings.TrimRight(digits, "0"))
	}
	limit := 8*blobLen + 64
	return d.Sign() == 0 || (exp >= -limit && exp <= limit)
}
