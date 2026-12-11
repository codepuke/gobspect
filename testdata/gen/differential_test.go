package main

import (
	"bytes"
	"encoding/gob"
	"math"
	"math/big"
	"math/rand/v2"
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
// decoded form with want(value).
func checkRendering[T any](t *testing.T, builtin string, values []T, want func(T) string) {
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
	for i, v := range vals {
		ov, _, ok := findOpaque(v, "")
		require.True(t, ok)
		if !assert.Equal(t, want(values[i]), ov.Decoded, "value %d, raw %x: %s", i, ov.Raw, ov.DecodeErr) {
			continue
		}
		assert.Equal(t, builtin, ov.DecodedBy)
		assert.False(t, ov.Guessed)
	}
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
	checkRendering(t, "time.Time", values, func(tm time.Time) string { return tm.Format(time.RFC3339Nano) })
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
	checkRendering(t, "math/big.Int", values, (*big.Int).String)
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
	checkRendering(t, "math/big.Rat", values, (*big.Rat).RatString)
}

func TestDifferential_BigFloat(t *testing.T) {
	t.Parallel()
	rng := newRand(t)
	values := []*big.Float{
		big.NewFloat(0), big.NewFloat(math.Copysign(0, -1)), big.NewFloat(math.Inf(1)), big.NewFloat(math.Inf(-1)),
		big.NewFloat(math.MaxFloat64), big.NewFloat(math.SmallestNonzeroFloat64),
	}
	modes := []big.RoundingMode{big.ToNearestEven, big.ToNearestAway, big.ToZero, big.AwayFromZero, big.ToNegativeInf, big.ToPositiveInf}
	for range 1000 {
		f := math.Float64frombits(rng.Uint64())
		if math.IsNaN(f) {
			continue
		}
		values = append(values, big.NewFloat(f))
	}
	for range 1000 {
		// Within the rendering budget: up to 1024 bits of precision and
		// binary exponents within ±1100.
		prec := 1 + uint(rng.IntN(1024))
		mant := randInt(rng, int(prec/8)+1)
		f := new(big.Float).SetPrec(prec).SetMode(modes[rng.IntN(len(modes))]).SetInt(mant)
		f.SetMantExp(f, rng.IntN(2000)-1000-f.MantExp(nil))
		values = append(values, f)
	}
	checkRendering(t, "math/big.Float", values, func(f *big.Float) string { return f.Text('f', -1) })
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
	checkRendering(t, "github.com/google/uuid.UUID", values, uuid.UUID.String)
}

// TestDifferential_UUIDGuesses decodes random UUIDs that gob leaves unnamed
// (pointer fields): about 1 in 128 starts like a big.Int and is guessed to
// be one, and every other one is guessed to be a UUID.
func TestDifferential_UUIDGuesses(t *testing.T) {
	t.Parallel()
	rng := newRand(t)
	var buf bytes.Buffer
	enc := gob.NewEncoder(&buf)
	var values []uuid.UUID
	for range 4000 {
		var u uuid.UUID
		for i := range u {
			u[i] = byte(rng.Uint32())
		}
		values = append(values, u)
		require.NoError(t, enc.Encode(&field[*uuid.UUID]{&u}))
	}
	vals, err := ins.Stream(&buf).Collect()
	require.NoError(t, err)
	wrong := 0
	for i, v := range vals {
		ov, _, ok := findOpaque(v, "")
		require.True(t, ok)
		require.Empty(t, ov.TypeName)
		require.True(t, ov.Guessed)
		if ov.DecodedBy == "github.com/google/uuid.UUID" {
			assert.Equal(t, values[i].String(), ov.Decoded)
			continue
		}
		wrong++
		assert.Contains(t, []byte{0x00, 0x02, 0x03, 0xff}, values[i][0], "%s guessed as %s", values[i], ov.DecodedBy)
	}
	assert.Less(t, wrong, len(values)/50)
}

func TestDifferential_Decimal(t *testing.T) {
	t.Parallel()
	rng := newRand(t)
	values := []decimal.Decimal{{}, decimal.Zero, decimal.New(0, -5), decimal.New(-1500, -1), decimal.New(1, 1024),
		decimal.New(-1, -1024), decimal.RequireFromString("123.4500"), decimal.NewFromFloat(0.1)}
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
	checkRendering(t, "github.com/shopspring/decimal.Decimal", values, decimal.Decimal.String)
}
