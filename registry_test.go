package gobspect

import (
	"bytes"
	"encoding/gob"
	"errors"
	"math/big"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The tests in this file build their streams by hand, so the wire and
// interface names are exactly what each case says. Streams from encoding/gob
// cannot promise that: gob caches type names for the whole process, and an
// earlier test that encodes a pointer at the top level blanks them.

// wireType fields of the three opaque type-definition variants.
const (
	wireGob    = 5 // GobEncoderT
	wireBinary = 6 // BinaryMarshalerT
	wireText   = 7 // TextMarshalerT
)

// opaqueTypeDef returns a message defining type 65 as an opaque type of the
// given wireType variant and name. Like gob, it omits an empty name.
func opaqueTypeDef(variant int, name string) []byte {
	common := structBody(fieldEntry(2, gobInt(65)))
	if name != "" {
		common = structBody(fieldEntry(1, gobStr(name)), fieldEntry(2, gobInt(65)))
	}
	def := structBody(fieldEntry(variant, structBody(fieldEntry(1, common))))
	return frame(append(gobInt(-65), def...))
}

// opaqueSingleton encodes raw as the singleton value of an opaque type.
func opaqueSingleton(raw []byte) []byte {
	return slices.Concat(gobUint(0), gobUint(uint64(len(raw))), raw)
}

// opaqueStream returns a stream of one top-level opaque value.
func opaqueStream(variant int, wireName string, raw []byte) []byte {
	value := slices.Concat(gobInt(65), opaqueSingleton(raw))
	return slices.Concat(opaqueTypeDef(variant, wireName), frame(value))
}

// ifaceOpaqueStream returns a stream of one Holder{I any} whose interface
// holds an opaque value registered as ifaceName.
func ifaceOpaqueStream(ifaceName string, variant int, wireName string, raw []byte) []byte {
	field := structBody(fieldEntry(1, gobStr("I")), fieldEntry(2, gobInt(8)))
	structT := structBody(
		fieldEntry(1, structBody(fieldEntry(1, gobStr("Holder")), fieldEntry(2, gobInt(66)))),
		fieldEntry(2, slices.Concat(gobUint(1), field)),
	)
	holderDef := frame(append(gobInt(-66), structBody(fieldEntry(3, structT))...))
	concrete := opaqueSingleton(raw)
	iface := slices.Concat(gobStr(ifaceName), gobInt(65), gobUint(uint64(len(concrete))), concrete)
	value := slices.Concat(gobInt(66), gobUint(1), iface, gobUint(0))
	return slices.Concat(opaqueTypeDef(variant, wireName), holderDef, frame(value))
}

// firstOpaque decodes stream with ins and returns its first opaque value.
func firstOpaque(t *testing.T, ins *Inspector, stream []byte) OpaqueValue {
	t.Helper()
	vals, err := ins.Stream(bytes.NewReader(stream)).Collect()
	require.NoError(t, err)
	require.Len(t, vals, 1)
	ov, ok := findOpaque(vals[0])
	require.True(t, ok, "no opaque value in %#v", vals[0])
	return ov
}

// findOpaque returns the first opaque value in v, depth first.
func findOpaque(v Value) (OpaqueValue, bool) {
	switch v := v.(type) {
	case OpaqueValue:
		return v, true
	case InterfaceValue:
		return findOpaque(v.Value)
	case StructValue:
		for _, f := range v.Fields {
			if ov, ok := findOpaque(f.Value); ok {
				return ov, true
			}
		}
	case SliceValue:
		for _, e := range v.Elems {
			if ov, ok := findOpaque(e); ok {
				return ov, true
			}
		}
	}
	return OpaqueValue{}, false
}

func mustMarshalTime(t *testing.T, tm time.Time) []byte {
	t.Helper()
	raw, err := tm.MarshalBinary()
	require.NoError(t, err)
	return raw
}

func mustGobEncode(t *testing.T, v interface{ GobEncode() ([]byte, error) }) []byte {
	t.Helper()
	raw, err := v.GobEncode()
	require.NoError(t, err)
	return raw
}

// opaqueResult is what a lookup test checks of a decoded OpaqueValue.
type opaqueResult struct {
	Decoded   any
	DecodedBy string
	Guessed   bool
}

func resultOf(ov OpaqueValue) opaqueResult {
	return opaqueResult{ov.Decoded, ov.DecodedBy, ov.Guessed}
}

// TestOpaqueLookup_Builtins checks which built-in, if any, claims a blob,
// given its wire name, interface name and encoding.
func TestOpaqueLookup_Builtins(t *testing.T) {
	t.Parallel()
	utc := time.Date(2024, 6, 1, 12, 0, 0, 5, time.UTC)
	lmt := time.Date(1880, 1, 1, 0, 0, 0, 0, time.FixedZone("LMT", -(4*3600+56*60+2)))
	timeRaw, lmtRaw := mustMarshalTime(t, utc), mustMarshalTime(t, lmt)
	uuidRaw := []byte{0x02, 0, 0, 0, 0, 0, 0x40, 0, 0x80, 0, 0, 0, 0, 0, 0xab, 0xcd}
	intRaw := mustGobEncode(t, big.NewInt(12345))
	floatRaw := mustGobEncode(t, big.NewFloat(1.5))

	cases := []struct {
		name   string
		stream []byte
		want   opaqueResult
	}{
		{"time by wire name", opaqueStream(wireGob, "Time", timeRaw),
			opaqueResult{"2024-06-01T12:00:00.000000005Z", "time.Time", false}},
		{"time with no name is guessed", opaqueStream(wireGob, "", timeRaw),
			opaqueResult{"2024-06-01T12:00:00.000000005Z", "time.Time", true}},
		{"time by interface name", ifaceOpaqueStream("time.Time", wireGob, "Time", timeRaw),
			opaqueResult{"2024-06-01T12:00:00.000000005Z", "time.Time", false}},
		{"pointer time by interface name", ifaceOpaqueStream("*time.Time", wireGob, "", timeRaw),
			opaqueResult{"2024-06-01T12:00:00.000000005Z", "time.Time", false}},
		{"time under a custom registered name", ifaceOpaqueStream("ts", wireGob, "Time", timeRaw),
			opaqueResult{"2024-06-01T12:00:00.000000005Z", "time.Time", false}},
		// #3: an LMT-offset *time.Time used to render as a 28-digit integer.
		{"unnamed LMT time is a time, not an integer", opaqueStream(wireGob, "", lmtRaw),
			opaqueResult{"1880-01-01T00:00:00-04:56", "time.Time", true}},
		// #3: a binary blob never reaches the big-number sniffers.
		{"unnamed binary 16 bytes starting 0x02 is a UUID", opaqueStream(wireBinary, "", uuidRaw),
			opaqueResult{"02000000-0000-4000-8000-00000000abcd", "github.com/google/uuid.UUID", true}},
		{"uuid by wire name", opaqueStream(wireBinary, "UUID", uuidRaw),
			opaqueResult{"02000000-0000-4000-8000-00000000abcd", "github.com/google/uuid.UUID", false}},
		{"pointer uuid by short interface name", ifaceOpaqueStream("*uuid.UUID", wireBinary, "UUID", uuidRaw),
			opaqueResult{"02000000-0000-4000-8000-00000000abcd", "github.com/google/uuid.UUID", false}},
		// #3: an empty blob used to render "0".
		{"unnamed empty blob", opaqueStream(wireGob, "", nil), opaqueResult{}},
		// #2: value fields of big types arrive named Int, Rat, Float.
		{"big.Int by wire name", opaqueStream(wireGob, "Int", intRaw),
			opaqueResult{"12345", "math/big.Int", false}},
		{"big.Int with no name", opaqueStream(wireGob, "", intRaw),
			opaqueResult{"12345", "math/big.Int", true}},
		{"big.Float by wire name", opaqueStream(wireGob, "Float", floatRaw),
			opaqueResult{"1.5", "math/big.Float", false}},
		{"big.Float with no name", opaqueStream(wireGob, "", floatRaw),
			opaqueResult{"1.5", "math/big.Float", true}},
		{"pointer big.Float by interface name", ifaceOpaqueStream("*big.Float", wireGob, "", floatRaw),
			opaqueResult{"1.5", "math/big.Float", false}},
		// #4: a bare Addr is taken at its word, but a qualified interface
		// name for another package's Addr shows the bare name collides.
		{"Addr by wire name", opaqueStream(wireBinary, "Addr", []byte{1, 2, 3, 4}),
			opaqueResult{"1.2.3.4", "net/netip.Addr", false}},
		{"Addr by interface name", ifaceOpaqueStream("net/netip.Addr", wireBinary, "Addr", []byte{1, 2, 3, 4}),
			opaqueResult{"1.2.3.4", "net/netip.Addr", false}},
		{"another package's Addr", ifaceOpaqueStream("myapp.Addr", wireBinary, "Addr", []byte{1, 2, 3, 4}),
			opaqueResult{}},
		{"another package's pointer Addr", ifaceOpaqueStream("*myapp.Addr", wireBinary, "Addr", []byte{1, 2, 3, 4}),
			opaqueResult{}},
		{"netip is never sniffed", opaqueStream(wireBinary, "", []byte{1, 2, 3, 4}), opaqueResult{}},
		{"a named type of the user's is not sniffed", opaqueStream(wireGob, "SessionToken", intRaw), opaqueResult{}},
		// An interface name no built-in has does not stop a guess: the
		// same blob in a pointer field is guessed too.
		{"an unnamed blob in an interface of another type is guessed",
			ifaceOpaqueStream("*myapp.Tok", wireGob, "", intRaw),
			opaqueResult{"12345", "math/big.Int", true}},
		{"a qualified interface name that is not the wire name's leaves the wire name",
			ifaceOpaqueStream("myapp.Stamp", wireGob, "Time", timeRaw),
			opaqueResult{"2024-06-01T12:00:00.000000005Z", "time.Time", false}},
		{"gofrs uuid by interface name", ifaceOpaqueStream("github.com/gofrs/uuid.UUID", wireBinary, "UUID", uuidRaw),
			opaqueResult{"02000000-0000-4000-8000-00000000abcd", "github.com/google/uuid.UUID", false}},
		{"gofrs v5 uuid by interface name", ifaceOpaqueStream("github.com/gofrs/uuid/v5.UUID", wireBinary, "UUID", uuidRaw),
			opaqueResult{"02000000-0000-4000-8000-00000000abcd", "github.com/google/uuid.UUID", false}},
		{"satori uuid by interface name", ifaceOpaqueStream("github.com/satori/go.uuid.UUID", wireBinary, "UUID", uuidRaw),
			opaqueResult{"02000000-0000-4000-8000-00000000abcd", "github.com/google/uuid.UUID", false}},
		{"an interface name decides over a different wire name",
			ifaceOpaqueStream("*big.Int", wireGob, "Time", intRaw),
			opaqueResult{"12345", "math/big.Int", false}},
		{"an interface name of a built-in with the other encoding",
			ifaceOpaqueStream("time.Time", wireBinary, "Time", timeRaw), opaqueResult{}},
		{"a time blob sent as a BinaryMarshaler", opaqueStream(wireBinary, "Time", timeRaw), opaqueResult{}},
		{"TextMarshaler blob", opaqueStream(wireText, "Regexp", []byte("a+b")),
			opaqueResult{"a+b", "encoding.TextMarshaler", false}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ov := firstOpaque(t, New(), tc.stream)
			assert.Equal(t, tc.want, resultOf(ov))
			assert.Empty(t, ov.DecodeErr)
		})
	}
}

// TestOpaqueLookup_DecodeErr checks that a decoder chosen by name reports
// why it failed, and that sniffers that fail do not.
func TestOpaqueLookup_DecodeErr(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		stream  []byte
		wantErr string
	}{
		{"named time that is not a time", opaqueStream(wireGob, "Time", []byte{9, 9}), "time.Time: unsupported version 9"},
		{"interface-named big.Int that is not canonical", ifaceOpaqueStream("*big.Int", wireGob, "", []byte{0x02, 0x00, 0x01}),
			"math/big.Int: leading zero byte in magnitude"},
		// The interface name is reliable, so a blob it does not fit is not
		// guessed to be something else.
		{"interface-named big.Int holding a time is not sniffed",
			ifaceOpaqueStream("*big.Int", wireGob, "", mustMarshalTime(t, time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC))),
			"math/big.Int: unsupported version byte 0x01"},
		{"interface-named big.Int with a time wire name",
			ifaceOpaqueStream("*big.Int", wireGob, "Time", mustMarshalTime(t, time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC))),
			"math/big.Int: unsupported version byte 0x01"},
		{"interface-named UUID of the wrong length", ifaceOpaqueStream("github.com/satori/go.uuid.UUID", wireBinary, "", []byte{1, 2}),
			"github.com/google/uuid.UUID: length 2, want 16"},
		{"unnamed blob no sniffer matches", opaqueStream(wireGob, "", []byte{0x7f, 1, 2}), ""},
		{"named blob no built-in knows", opaqueStream(wireGob, "Token", []byte{0x7f}), ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ov := firstOpaque(t, New(), tc.stream)
			assert.Nil(t, ov.Decoded)
			assert.Empty(t, ov.DecodedBy)
			assert.Equal(t, tc.wantErr, ov.DecodeErr)
		})
	}
}

// TestOpaqueLookup_UserDecoders checks how the caller's decoders combine with
// each other and with the built-ins.
func TestOpaqueLookup_UserDecoders(t *testing.T) {
	t.Parallel()
	timeRaw := mustMarshalTime(t, time.Date(2025, 1, 1, 12, 0, 0, 0, time.UTC))
	echo := func(prefix string) DecoderFunc {
		return func(_ OpaqueInfo, raw []byte) (any, error) { return prefix + string(raw), nil }
	}
	fail := func(_ OpaqueInfo, _ []byte) (any, error) { return nil, errors.New("intentional") }
	decline := func(_ OpaqueInfo, _ []byte) (any, error) { return nil, nil }

	cases := []struct {
		name    string
		opts    []Option
		stream  []byte
		want    opaqueResult
		wantErr string
	}{
		{"overrides a built-in by wire name",
			[]Option{WithDecoder("Time", echo("user:"))}, opaqueStream(wireGob, "Time", []byte("x")),
			opaqueResult{"user:x", "Time", false}, ""},
		{"interface name before wire name",
			[]Option{WithDecoder("Token", echo("wire:")), WithDecoder("myapp.Token", echo("iface:"))},
			ifaceOpaqueStream("myapp.Token", wireGob, "Token", []byte("x")),
			opaqueResult{"iface:x", "myapp.Token", false}, ""},
		{"a failing decoder falls through to the built-in",
			[]Option{WithDecoder("Time", fail)}, opaqueStream(wireGob, "Time", timeRaw),
			opaqueResult{"2025-01-01T12:00:00Z", "time.Time", false}, ""},
		{"a declining decoder falls through to the built-in",
			[]Option{WithDecoder("Time", decline)}, opaqueStream(wireGob, "Time", timeRaw),
			opaqueResult{"2025-01-01T12:00:00Z", "time.Time", false}, ""},
		{"the last error is kept when nothing succeeds",
			[]Option{WithDecoder("Token", fail)}, opaqueStream(wireGob, "Token", []byte("x")),
			opaqueResult{}, "Token: intentional"},
		{"unnamed decoders run before the built-in sniffers",
			[]Option{WithUnnamedDecoder(echo("anon:"))}, opaqueStream(wireGob, "", []byte("x")),
			opaqueResult{"anon:x", "unnamed[0]", false}, ""},
		{"unnamed decoders are tried in order",
			[]Option{WithUnnamedDecoder(fail), WithUnnamedDecoder(echo("second:")), WithUnnamedDecoder(echo("third:"))},
			opaqueStream(wireGob, "", []byte("x")),
			opaqueResult{"second:x", "unnamed[1]", false}, ""},
		{"unnamed decoders skip named blobs",
			[]Option{WithUnnamedDecoder(echo("anon:"))}, opaqueStream(wireGob, "Token", []byte("x")),
			opaqueResult{}, ""},
		{"unnamed decoders see unnamed blobs inside interfaces",
			[]Option{WithUnnamedDecoder(echo("anon:"))}, ifaceOpaqueStream("*myapp.Tok", wireGob, "", []byte("x")),
			opaqueResult{"anon:x", "unnamed[0]", false}, ""},
		{"a panicking decoder is contained",
			[]Option{WithDecoder("Token", func(OpaqueInfo, []byte) (any, error) { panic("boom") })},
			opaqueStream(wireGob, "Token", []byte("x")),
			opaqueResult{}, "Token: decoder panicked: boom"},
		{"an empty name matches nothing",
			[]Option{WithDecoder("", echo("empty:"))}, opaqueStream(wireGob, "", []byte("x")),
			opaqueResult{}, ""},
		{"a nil decoder is ignored",
			[]Option{WithDecoder("Time", nil), WithUnnamedDecoder(nil)}, opaqueStream(wireGob, "Time", timeRaw),
			opaqueResult{"2025-01-01T12:00:00Z", "time.Time", false}, ""},
		{"WithoutBuiltins",
			[]Option{WithoutBuiltins()}, opaqueStream(wireGob, "Time", timeRaw),
			opaqueResult{}, ""},
		{"WithoutBuiltins keeps the caller's decoders",
			[]Option{WithoutBuiltins(), WithDecoder("Time", echo("user:"))}, opaqueStream(wireGob, "Time", []byte("x")),
			opaqueResult{"user:x", "Time", false}, ""},
		{"WithoutBuiltins keeps text blobs",
			[]Option{WithoutBuiltins()}, opaqueStream(wireText, "Regexp", []byte("a+")),
			opaqueResult{"a+", "encoding.TextMarshaler", false}, ""},
		{"a later registration for a name wins",
			[]Option{WithDecoder("Token", echo("first:")), WithDecoder("Token", echo("second:"))},
			opaqueStream(wireGob, "Token", []byte("x")),
			opaqueResult{"second:x", "Token", false}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ov := firstOpaque(t, New(tc.opts...), tc.stream)
			assert.Equal(t, tc.want, resultOf(ov))
			assert.Equal(t, tc.wantErr, ov.DecodeErr)
		})
	}
}

// TestOpaqueLookup_OptionOrder checks that WithTimeFormat no longer replaces
// a decoder the caller registered for "Time", whichever comes first.
func TestOpaqueLookup_OptionOrder(t *testing.T) {
	t.Parallel()
	timeRaw := mustMarshalTime(t, time.Date(2025, 1, 1, 12, 0, 0, 0, time.UTC))
	user := WithDecoder("Time", func(OpaqueInfo, []byte) (any, error) { return "user", nil })
	for _, opts := range [][]Option{
		{WithTimeFormat("2006"), user},
		{user, WithTimeFormat("2006")},
	} {
		ov := firstOpaque(t, New(opts...), opaqueStream(wireGob, "Time", timeRaw))
		assert.Equal(t, "user", ov.Decoded)
	}
	// The layout still applies to the built-in, guessed or not.
	ins := New(WithTimeFormat("2006"))
	assert.Equal(t, "2025", firstOpaque(t, ins, opaqueStream(wireGob, "Time", timeRaw)).Decoded)
	assert.Equal(t, "2025", firstOpaque(t, ins, opaqueStream(wireGob, "", timeRaw)).Decoded)
}

// TestOpaqueLookup_Info checks what a decoder is told about its blob.
func TestOpaqueLookup_Info(t *testing.T) {
	t.Parallel()
	var got []OpaqueInfo
	record := func(info OpaqueInfo, _ []byte) (any, error) {
		got = append(got, info)
		return nil, nil
	}
	ins := New(WithDecoder("myapp.Token", record), WithDecoder("Token", record))
	firstOpaque(t, ins, ifaceOpaqueStream("myapp.Token", wireBinary, "Token", []byte("x")))
	want := OpaqueInfo{WireName: "Token", InterfaceName: "myapp.Token", TypeID: 65, Encoding: "binary"}
	assert.Equal(t, []OpaqueInfo{want, want}, got)
}

type innerStamp struct{ At time.Time }

// TestOpaqueLookup_InterfaceNameIsNotInherited checks that only the direct
// concrete value of an interface sees its name, not values nested in it.
func TestOpaqueLookup_InterfaceNameIsNotInherited(t *testing.T) {
	t.Parallel()
	gob.Register(innerStamp{})
	var buf bytes.Buffer
	require.NoError(t, gob.NewEncoder(&buf).Encode(struct{ V any }{innerStamp{time.Unix(0, 0).UTC()}}))

	var names []string
	ins := New(WithUnnamedDecoder(func(info OpaqueInfo, _ []byte) (any, error) {
		names = append(names, info.InterfaceName)
		return nil, nil
	}), WithDecoder("Time", func(info OpaqueInfo, _ []byte) (any, error) {
		names = append(names, info.InterfaceName)
		return nil, nil
	}))
	_, err := ins.Stream(&buf).Collect()
	require.NoError(t, err)
	assert.Equal(t, []string{""}, names)
}

type cents int64

type stringerValue struct{ s string }

func (s stringerValue) String() string { return "S(" + s.s + ")" }

type ptrStringer struct{ n int }

func (p *ptrStringer) String() string { return "P" + strconv.Itoa(p.n) }

// cyclic is a pointer type that can point to itself.
type cyclic *cyclic

// TestNormalizeDecoded checks that whatever a caller's decoder returns,
// Decoded holds only strings, bools and predeclared numbers, and never an
// address.
func TestNormalizeDecoded(t *testing.T) {
	t.Parallel()
	var nilMap map[string]int
	str, n, u8, c := "s", 7, uint8(9), cents(5)
	ps, pn := &str, &n
	var iface any = &ptrStringer{3}
	var loop cyclic
	loop = &loop
	cases := []struct {
		name string
		in   any
		want any
	}{
		{"string", "s", "s"},
		{"bool", true, true},
		{"int", 3, 3},
		{"uint8", uint8(3), uint8(3)},
		{"float32", float32(1.5), float32(1.5)},
		{"defined int", cents(5), int64(5)},
		{"stdlib type", time.Duration(90) * time.Second, int64(90 * time.Second)},
		{"stringer", stringerValue{"x"}, "S(x)"},
		{"time", time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC), "2024-01-02 03:04:05 +0000 UTC"},
		{"map", map[string]int{"b": 2, "a": 1}, "map[a:1 b:2]"},
		{"bytes", []byte{1, 2}, "[1 2]"},
		{"nil", nil, nil},
		{"nil map", nilMap, nil},
		{"nil pointer", (*big.Int)(nil), nil},
		{"pointer to string", ps, "s"},
		{"pointer to pointer to int", &pn, 7},
		{"pointer to uint8", &u8, uint8(9)},
		{"pointer to defined int", &c, int64(5)},
		{"pointer with a String method", big.NewInt(42), "42"},
		{"pointer to pointer with a String method", new(big.NewInt(-1)), "-1"},
		{"pointer-receiver String through an interface", &iface, "P3"},
		{"pointer to struct", &struct{ A int }{4}, "&{4}"},
		{"pointer to nil pointer", new((*int)(nil)), nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := normalizeDecoded(tc.in)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
	t.Run("pointer cycle", func(t *testing.T) {
		t.Parallel()
		got, err := normalizeDecoded(loop)
		assert.Nil(t, got)
		assert.ErrorContains(t, err, "pointers to follow")
	})
}

// TestOpaqueLookup_NormalizesUserOutput checks normalization end to end.
func TestOpaqueLookup_NormalizesUserOutput(t *testing.T) {
	t.Parallel()
	ins := New(WithDecoder("Token", func(OpaqueInfo, []byte) (any, error) { return big.NewInt(42), nil }))
	ov := firstOpaque(t, ins, opaqueStream(wireGob, "Token", []byte("x")))
	assert.Equal(t, "42", ov.Decoded)

	// A *string used to be stored as its address, which differs between runs.
	ins = New(WithDecoder("Token", func(_ OpaqueInfo, raw []byte) (any, error) { return new(string(raw)), nil }))
	ov = firstOpaque(t, ins, opaqueStream(wireGob, "Token", []byte("x")))
	assert.Equal(t, "x", ov.Decoded)
}

// panicky is a value whose String and Error methods panic with value.
type panicky struct{ value any }

func (p panicky) String() string { panic(p.value) }
func (p panicky) Error() string  { panic(p.value) }

// errorPanic is an error whose Error method panics with a value whose own
// Error method panics: fmt recovers the first panic but not the second.
type errorPanic struct{}

func (errorPanic) Error() string { panic(panicky{"inner"}) }

// TestOpaqueLookup_PanicsAreContained checks that nothing a caller's decoder
// does escapes decoding: a panic in the decoder, in the Error method of its
// error, in formatting its result, or in formatting the panic value.
func TestOpaqueLookup_PanicsAreContained(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		fn      DecoderFunc
		wantErr string
	}{
		{"panic", func(OpaqueInfo, []byte) (any, error) { panic("boom") },
			"Token: decoder panicked: boom"},
		{"panic with a value whose Error panics", func(OpaqueInfo, []byte) (any, error) { panic(errorPanic{}) },
			"Token: decoder panicked: a gobspect.errorPanic value whose formatting panics"},
		{"error whose Error panics", func(OpaqueInfo, []byte) (any, error) { return nil, panicky{"e"} },
			"Token: decoder panicked: e"},
		{"result whose String panics", func(OpaqueInfo, []byte) (any, error) { return stringerOf(panicky{"s"}), nil },
			"Token: formatting a gobspect.panickyStringer panicked: s"},
		{"result whose String panics with a value whose Error panics",
			func(OpaqueInfo, []byte) (any, error) { return stringerOf(panicky{errorPanic{}}), nil },
			"Token: formatting a gobspect.panickyStringer panicked: a gobspect.errorPanic value whose formatting panics"},
		{"result whose Error panics", func(OpaqueInfo, []byte) (any, error) { return panicky{"r"}, nil },
			"Token: formatting a gobspect.panicky panicked: r"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ins := New(WithDecoder("Token", tc.fn))
			var ov OpaqueValue
			require.NotPanics(t, func() { ov = firstOpaque(t, ins, opaqueStream(wireGob, "Token", []byte("x"))) })
			assert.Nil(t, ov.Decoded)
			assert.Empty(t, ov.DecodedBy)
			assert.Equal(t, tc.wantErr, ov.DecodeErr)
		})
	}
}

// panickyStringer is a fmt.Stringer, not an error, whose String panics.
type panickyStringer struct{ p panicky }

func (s panickyStringer) String() string { return s.p.String() }

func stringerOf(p panicky) panickyStringer { return panickyStringer{p} }

// TestRunDecoder is a focused unit test on the recovering wrapper.
func TestRunDecoder(t *testing.T) {
	t.Parallel()
	v, errText := runDecoder(func() (any, error) { panic("kaboom") })
	assert.Nil(t, v)
	assert.Equal(t, "decoder panicked: kaboom", errText)

	v, errText = runDecoder(func() (any, error) { return cents(3), nil })
	assert.Equal(t, int64(3), v)
	assert.Empty(t, errText)

	v, errText = runDecoder(func() (any, error) { return "partial", errors.New("bad") })
	assert.Nil(t, v)
	assert.Equal(t, "bad", errText)
}

// TestTextMarshalerWire decodes TextMarshalerT values built byte by byte, as
// a Go 1.25 or older encoder wrote them; newer encoders send such types as
// plain structs, so encoding/gob cannot produce this test's input.
func TestTextMarshalerWire(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		stream []byte
		want   string
	}{
		{"top level", opaqueStream(wireText, "Regexp", []byte("^a+$")), "^a+$"},
		{"empty text", opaqueStream(wireText, "Level", nil), ""},
		{"unnamed", opaqueStream(wireText, "", []byte("x")), "x"},
		{"in an interface", ifaceOpaqueStream("regexp.Regexp", wireText, "Regexp", []byte("b*")), "b*"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := New().Stream(bytes.NewReader(tc.stream))
			vals, err := s.Collect()
			require.NoError(t, err)
			ov, ok := findOpaque(vals[0])
			require.True(t, ok)
			assert.Equal(t, EncodingText, ov.Encoding)
			assert.Equal(t, tc.want, ov.Decoded)
			assert.Equal(t, "encoding.TextMarshaler", ov.DecodedBy)
			ti, ok := s.TypeByID(65)
			require.True(t, ok)
			assert.Equal(t, TypeTextMarshaler, ti.Kind)
		})
	}
}

// TestInspector_ConcurrentUse decodes with one Inspector from many
// goroutines; run with -race. Registration used to race with decoding.
func TestInspector_ConcurrentUse(t *testing.T) {
	t.Parallel()
	ins := New(
		WithDecoder("Token", func(_ OpaqueInfo, raw []byte) (any, error) { return string(raw), nil }),
		WithUnnamedDecoder(func(OpaqueInfo, []byte) (any, error) { return nil, nil }),
	)
	timeRaw := mustMarshalTime(t, time.Date(2025, 1, 1, 12, 0, 0, 0, time.UTC))
	streams := [][]byte{
		opaqueStream(wireGob, "Token", []byte("x")),
		opaqueStream(wireGob, "", timeRaw),
		ifaceOpaqueStream("*big.Int", wireGob, "", []byte{0x02, 0x07}),
	}
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			stream := streams[i%len(streams)]
			for range 50 {
				if _, err := ins.Stream(bytes.NewReader(stream)).Collect(); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	wg.Wait()
}
