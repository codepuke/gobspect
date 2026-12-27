package gobspect

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"math/big"
	"math/bits"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// — The built-in table ———————————————————————————————————————————————————————

// builtin is one built-in opaque decoder. A built-in validates its input
// strictly, accepting only what the real type's encoder can produce, so a
// blob it does not recognize falls through to the next candidate.
type builtin struct {
	// name is the decoder's DecodedBy: the gob.Register name of the type's
	// value form.
	name string
	// encoding is the OpaqueValue.Encoding the type's values arrive with.
	encoding OpaqueEncoding
	// wireName is the bare CommonType.Name gob sends for the type.
	wireName string
	// ifaceNames are further gob.Register names of the type: the pointer
	// form, which gob spells with the short package name, and types of
	// other packages that share the format.
	ifaceNames []string
	// sniff reports whether a blob no name identifies may be matched by
	// content alone, and plausible, if set, is an extra check applied then.
	sniff     bool
	plausible func(raw []byte) bool
	// render validates raw and renders it.
	render func(raw []byte, timeLayout string) (string, error)
	// compare orders two blobs of the type; nil when it has no order.
	compare func(a, b []byte) (int, error)
}

// builtins lists the built-in decoders in the order sniffing tries them. The
// formats are almost disjoint; where they overlap, the earlier wins: a
// time.Time with a sub-minute zone offset can also parse as a big.Rat.
var builtins = []*builtin{
	{
		name: "time.Time", encoding: EncodingGob, wireName: "Time",
		ifaceNames: []string{"*time.Time"},
		sniff:      true, plausible: plausibleTime,
		render: renderTime, compare: compareTime,
	},
	{
		name: "github.com/shopspring/decimal.Decimal", encoding: EncodingGob, wireName: "Decimal",
		ifaceNames: []string{"*decimal.Decimal"},
		sniff:      true, plausible: plausibleDecimal,
		render: renderDecimal, compare: compareDecimal,
	},
	{
		name: "math/big.Float", encoding: EncodingGob, wireName: "Float",
		ifaceNames: []string{"*big.Float"},
		sniff:      true,
		render:     renderBigFloat, compare: compareBigFloat,
	},
	{
		name: "math/big.Int", encoding: EncodingGob, wireName: "Int",
		ifaceNames: []string{"*big.Int"},
		sniff:      true,
		render:     renderBigInt, compare: compareBigInt,
	},
	{
		name: "math/big.Rat", encoding: EncodingGob, wireName: "Rat",
		ifaceNames: []string{"*big.Rat"},
		sniff:      true,
		render:     renderBigRat, compare: compareBigRat,
	},
	{
		// Any 16 bytes are a valid UUID, so a sniffed UUID is only a guess:
		// an IPv6 netip.Addr behind a pointer or a ULID looks the same. The
		// gofrs and satori UUIDs marshal to the same 16 bytes, and all three
		// packages are named uuid, so their pointers share "*uuid.UUID".
		name: "github.com/google/uuid.UUID", encoding: EncodingBinary, wireName: "UUID",
		ifaceNames: []string{"*uuid.UUID", "github.com/gofrs/uuid.UUID", "github.com/gofrs/uuid/v5.UUID",
			"github.com/satori/go.uuid.UUID"},
		sniff:  true,
		render: renderUUID,
	},
	// The netip formats are too generic to sniff: four bytes are an IPv4
	// address, and many types marshal to four bytes.
	{
		name: "net/netip.Addr", encoding: EncodingBinary, wireName: "Addr",
		ifaceNames: []string{"*netip.Addr"},
		render:     renderAddr,
	},
	{
		name: "net/netip.Prefix", encoding: EncodingBinary, wireName: "Prefix",
		ifaceNames: []string{"*netip.Prefix"},
		render:     renderPrefix,
	},
	{
		name: "net/netip.AddrPort", encoding: EncodingBinary, wireName: "AddrPort",
		ifaceNames: []string{"*netip.AddrPort"},
		render:     renderAddrPort,
	},
}

// Lookup tables over builtins. Like builtins, they never change.
var (
	builtinsByName  = indexBuiltins(func(b *builtin) []string { return []string{b.name} })
	builtinsByIface = indexBuiltins(func(b *builtin) []string { return append([]string{b.name}, b.ifaceNames...) })
	builtinsByWire  = indexBuiltins(func(b *builtin) []string { return []string{b.wireName} })
)

func indexBuiltins(keys func(*builtin) []string) map[string]*builtin {
	m := make(map[string]*builtin)
	for _, b := range builtins {
		for _, k := range keys(b) {
			m[k] = b
		}
	}
	return m
}

// errImplausible rejects a blob that is valid for a built-in's format but
// too unlikely a value to guess from content alone.
var errImplausible = errors.New("implausible value for a guess")

// decode runs the built-in on raw; guessed applies the sniffing check.
func (b *builtin) decode(raw []byte, ins *Inspector, guessed bool) (any, error) {
	if guessed && b.plausible != nil && !b.plausible(raw) {
		return nil, errImplausible
	}
	s, err := b.render(raw, ins.timeLayout)
	if err != nil {
		return nil, err
	}
	return s, nil
}

// CompareOpaque orders two opaque values by the values they encode, for the
// built-in types that define an order: math/big.Int, math/big.Rat,
// math/big.Float and shopspring/decimal.Decimal numerically, and time.Time
// by instant, then by zone offset. It works on the Raw bytes, never on the
// rendered Decoded text, so 9 sorts before 10 and 5s before 5.5s.
//
// It reports ok only when a and b were decoded by the same built-in that
// defines an order (their DecodedBy is equal) and both blobs are well
// formed; it does not repeat the costliest check, that a big.Rat is in
// lowest terms. Values that are equal but encoded differently, such as the
// decimals 1.5 and 1.50 or a big.Float at two precisions, are ordered by
// their Raw bytes, so cmp is 0 only for identical blobs.
//
// Comparing two big.Rat values, or two decimals, exactly means multiplying
// them, at a cost that grows faster than their size. So a big.Rat with a
// numerator or denominator of more than 2^15 bits, or a decimal with a
// coefficient that large, is beyond the comparison budget: it sorts after
// every value of its sign within the budget (before them, if negative), and
// among such values by approximate magnitude, then by Raw. Each value's
// place in that order depends on the value alone, so the order stays total
// and consistent, and every comparison takes time linear in the blobs'
// size, or at most about a hundred microseconds within the budget.
func CompareOpaque(a, b OpaqueValue) (cmp int, ok bool) {
	if a.DecodedBy == "" || a.DecodedBy != b.DecodedBy {
		return 0, false
	}
	bi := builtinsByName[a.DecodedBy]
	if bi == nil || bi.compare == nil {
		return 0, false
	}
	c, err := bi.compare(a.Raw, b.Raw)
	if err != nil {
		return 0, false
	}
	return c, true
}

// — The rendering budget —————————————————————————————————————————————————————

// Converting a big number to decimal takes time superlinear in its size, and
// for a big.Float in its precision and exponent, all of which come off the
// wire. Within these bounds a built-in renders exactly what the type's own
// String or Text method would, at a cost of at most a few hundred
// microseconds; past them it renders an exact or clearly marked bounded form
// whose cost is linear in the blob, so a hostile blob decodes in
// milliseconds.
const (
	// maxExactBits bounds the magnitude, in bits, of a big.Int, of each part
	// of a big.Rat and of a decimal coefficient rendered in decimal: 4 KiB,
	// about 9,860 digits. Larger ones render as boundedHex, and CompareOpaque
	// does not multiply them.
	maxExactBits = 1 << 15
	// A decimal renders in plain notation when its exponent is within
	// ±(decimalExpPerByte × the blob's length + decimalExpBase), ±112 for a
	// one-byte coefficient; past it, as coefficient "e" exponent. Plain
	// notation spells out a zero per unit of exponent, so tying the bound
	// to the blob's size keeps the text within a small multiple of the
	// bytes that carried it: a six-byte blob once became 1,025 characters.
	decimalExpPerByte = 8
	decimalExpBase    = 64
	// A big.Float renders in decimal when its binary exponent is within
	// ±maxFloatExp, its precision is at most maxFloatPrec, and floatWork is
	// at most floatWorkPerByte per byte of its blob; otherwise in exact
	// hexadecimal ('x' format). The bounds admit every value of up to 64
	// bits of precision within ±maxFloatExp, and so every float64, and cost
	// at most a few microseconds per byte of the blob, and a millisecond
	// in all.
	maxFloatExp      = 1100
	maxFloatPrec     = 1 << 12
	floatWorkPerByte = 76 << 10
	// boundedHexBytes is how many leading bytes of a magnitude a bounded
	// form shows.
	boundedHexBytes = 8
)

// floatWork estimates the work of rendering a big.Float of precision prec
// and binary exponent exp with Text('f', -1). The shortest-decimal search
// works with the value's bounds at precision prec, which have f = prec - exp
// fractional bits; converting them to decimal takes time proportional to f
// times the length of the decimal, which is proportional to max(prec, f).
func floatWork(prec, exp int) int {
	f := prec - exp
	if f <= 0 {
		return 0
	}
	return f * max(prec, f)
}

// approxLog2 returns about log2 of a canonical big-endian magnitude, from its
// length and leading bytes, or 0 for zero. It orders values beyond the
// comparison budget: it is a function of the magnitude alone, so it orders
// them consistently, though values that agree in their leading 64 bits may
// order differently than their exact values would.
func approxLog2(abs []byte) float64 {
	n := min(len(abs), 8)
	var top uint64
	for _, b := range abs[:n] {
		top = top<<8 | uint64(b)
	}
	if top == 0 {
		return 0
	}
	return math.Log2(float64(top)) + float64(8*(len(abs)-n))
}

// bitLen returns the bit length of a canonical big-endian magnitude.
func bitLen(abs []byte) int {
	if len(abs) == 0 {
		return 0
	}
	return (len(abs)-1)*8 + bits.Len8(abs[0])
}

// formatMagnitude renders a signed canonical big-endian magnitude in
// decimal, or past the budget as boundedHex.
func formatMagnitude(neg bool, abs []byte) string {
	var s string
	if bitLen(abs) <= maxExactBits {
		s = new(big.Int).SetBytes(abs).String()
	} else {
		s = boundedHex(abs)
	}
	if neg {
		return "-" + s
	}
	return s
}

// boundedHex renders a magnitude too large for the budget: its leading bytes
// in hexadecimal and its approximate number of decimal digits, as in
// "0x9f3a5c0d4e2b1a08…(~9866 digits)".
func boundedHex(abs []byte) string {
	digits := int(float64(bitLen(abs))*math.Log10(2)) + 1
	return "0x" + hex.EncodeToString(abs[:boundedHexBytes]) + "…(~" + strconv.Itoa(digits) + " digits)"
}

// compareMagnitudes compares two canonical big-endian magnitudes.
func compareMagnitudes(a, b []byte) int {
	if c := cmp.Compare(len(a), len(b)); c != 0 {
		return c
	}
	return bytes.Compare(a, b)
}

// magnitudeSign returns the sign of a canonical signed magnitude.
func magnitudeSign(neg bool, abs []byte) int {
	switch {
	case len(abs) == 0:
		return 0
	case neg:
		return -1
	}
	return 1
}

// — time.Time ————————————————————————————————————————————————————————————————

// internalToUnix is the offset in seconds from Go's internal time epoch
// (January 1, year 1, 00:00:00 UTC) to the Unix epoch.
const internalToUnix int64 = -62135596800

// year10000 is the internal-epoch second at which year 10000 begins.
const year10000 int64 = 315537897600

// timeBlob is a parsed time.Time blob.
type timeBlob struct {
	sec    int64 // seconds since the internal epoch
	nsec   int32
	offset int  // zone offset in seconds east of UTC
	utc    bool // the UTC location, as opposed to a zone with offset zero
}

// parseTime parses a time.Time blob, the output of time.Time.MarshalBinary:
//
//	version(1) | seconds since the internal epoch(8, int64) | nanoseconds(4, int32) |
//	zone offset in minutes(2, int16; -1 means UTC) [| sub-minute offset seconds(1, int8)]
//
// all big-endian. Version 1 has no final byte; version 2 has it, and the
// encoder uses it only for an offset that is not a whole number of minutes.
// The seconds byte is signed: LMT offsets before standard time are often
// negative. (go1.26's time.Time.UnmarshalBinary reads it unsigned, which is
// why this parses the bytes itself.)
//
// Any int16 of minutes but -1 is an offset the encoder writes, so a zone
// may be up to about 546 hours from UTC; only a guess insists on less.
func parseTime(raw []byte) (timeBlob, error) {
	if len(raw) == 0 {
		return timeBlob{}, errors.New("empty blob")
	}
	want := 0
	switch raw[0] {
	case 1:
		want = 15
	case 2:
		want = 16
	default:
		return timeBlob{}, fmt.Errorf("unsupported version %d", raw[0])
	}
	if len(raw) != want {
		return timeBlob{}, fmt.Errorf("length %d, want %d for version %d", len(raw), want, raw[0])
	}
	t := timeBlob{
		sec:  int64(binary.BigEndian.Uint64(raw[1:9])),
		nsec: int32(binary.BigEndian.Uint32(raw[9:13])),
	}
	if t.nsec < 0 || t.nsec >= 1e9 {
		return timeBlob{}, fmt.Errorf("nanoseconds %d out of range", t.nsec)
	}
	offMin := int16(binary.BigEndian.Uint16(raw[13:15]))
	switch {
	case raw[0] == 1 && offMin == -1:
		t.utc = true
	case raw[0] == 1:
		t.offset = int(offMin) * 60
	default:
		// The encoder splits the offset by truncating division, so both
		// parts share its sign and the seconds part is under a minute, and
		// it cannot encode a -1 minute part.
		offSec := int8(raw[15])
		if offMin == -1 || offSec == 0 || offSec <= -60 || offSec >= 60 ||
			(offMin > 0 && offSec < 0) || (offMin < 0 && offSec > 0) {
			return timeBlob{}, fmt.Errorf("inconsistent zone offset %d min %d s", offMin, offSec)
		}
		t.offset = int(offMin)*60 + int(offSec)
	}
	return t, nil
}

// plausibleTime limits guesses to years 1 through 9999 and zone offsets
// under a day.
func plausibleTime(raw []byte) bool {
	t, err := parseTime(raw)
	return err == nil && t.sec >= 0 && t.sec < year10000 && t.offset > -86400 && t.offset < 86400
}

// renderTime renders a time.Time blob with layout, time.RFC3339Nano if
// empty, exactly as time.Time.Format renders the decoded time. A blob carries
// only an offset, never a zone name, so the location is UTC or an unnamed
// fixed zone; it is never the local zone, so the output does not depend on
// the machine.
func renderTime(raw []byte, layout string) (string, error) {
	t, err := parseTime(raw)
	if err != nil {
		return "", err
	}
	loc := time.UTC
	if !t.utc {
		loc = time.FixedZone("", t.offset)
	}
	if layout == "" {
		layout = time.RFC3339Nano
	}
	// For the most extreme instants the addition wraps, and time.Unix's
	// conversion back to the internal epoch unwraps it, so every instant
	// round-trips exactly, as it does through time.Time.UnmarshalBinary.
	return time.Unix(t.sec+internalToUnix, int64(t.nsec)).In(loc).Format(layout), nil
}

// compareTime orders time.Time blobs by instant, then by zone offset, with
// UTC before a zone of offset zero.
func compareTime(a, b []byte) (int, error) {
	x, err := parseTime(a)
	if err != nil {
		return 0, err
	}
	y, err := parseTime(b)
	if err != nil {
		return 0, err
	}
	c := cmp.Or(cmp.Compare(x.sec, y.sec), cmp.Compare(x.nsec, y.nsec), cmp.Compare(x.offset, y.offset))
	if c == 0 && x.utc != y.utc {
		c = 1
		if x.utc {
			c = -1
		}
	}
	return c, nil
}

// — math/big.Int and math/big.Rat ————————————————————————————————————————————

// parseBigInt parses a canonical math/big.Int blob: a byte holding the format
// version (1) shifted left once with the sign in bit 0, then the magnitude,
// big-endian with no leading zero byte. Zero is the version byte alone; the
// encoder never marks zero negative.
func parseBigInt(raw []byte) (neg bool, abs []byte, err error) {
	if len(raw) == 0 {
		return false, nil, errors.New("empty blob")
	}
	if raw[0]>>1 != 1 {
		return false, nil, fmt.Errorf("unsupported version byte %#02x", raw[0])
	}
	neg, abs = raw[0]&1 == 1, raw[1:]
	switch {
	case len(abs) == 0 && neg:
		return false, nil, errors.New("negative zero")
	case len(abs) > 0 && abs[0] == 0:
		return false, nil, errors.New("leading zero byte in magnitude")
	}
	return neg, abs, nil
}

// renderBigInt renders a math/big.Int blob as big.Int.String does.
func renderBigInt(raw []byte, _ string) (string, error) {
	neg, abs, err := parseBigInt(raw)
	if err != nil {
		return "", err
	}
	return formatMagnitude(neg, abs), nil
}

// compareBigInt orders math/big.Int blobs numerically.
func compareBigInt(a, b []byte) (int, error) {
	na, aa, err := parseBigInt(a)
	if err != nil {
		return 0, err
	}
	nb, ab, err := parseBigInt(b)
	if err != nil {
		return 0, err
	}
	sa, sb := magnitudeSign(na, aa), magnitudeSign(nb, ab)
	if sa != sb {
		return cmp.Compare(sa, sb), nil
	}
	return sa * compareMagnitudes(aa, ab), nil
}

// ratBlob is a parsed math/big.Rat blob. An empty den means 1.
type ratBlob struct {
	neg      bool
	num, den []byte
}

// parseBigRat parses a canonical math/big.Rat blob: the big.Int version and
// sign byte (the sign is the numerator's), a big-endian uint32 numerator
// length, the numerator magnitude, then the denominator magnitude. A big.Rat
// is always in lowest terms; its denominator is 1 for an integer, or absent
// for the zero value.
func parseBigRat(raw []byte) (ratBlob, error) {
	r, err := parseRatShape(raw)
	if err == nil && len(r.den) > 0 && !r.oneDen() && !coprime(r.num, r.den) {
		return ratBlob{}, errors.New("not in lowest terms")
	}
	return r, err
}

// oneDen reports whether r's denominator is spelled out as 1.
func (r ratBlob) oneDen() bool { return len(r.den) == 1 && r.den[0] == 1 }

// beyondBudget reports whether either part of r is too large for
// CompareOpaque to multiply.
func (r ratBlob) beyondBudget() bool {
	return bitLen(r.num) > maxExactBits || bitLen(r.den) > maxExactBits
}

// parseRatShape is parseBigRat without the check that the value is in
// lowest terms, which is the costly one.
func parseRatShape(raw []byte) (ratBlob, error) {
	if len(raw) < 5 {
		return ratBlob{}, fmt.Errorf("length %d, want at least 5", len(raw))
	}
	if raw[0]>>1 != 1 {
		return ratBlob{}, fmt.Errorf("unsupported version byte %#02x", raw[0])
	}
	n := binary.BigEndian.Uint32(raw[1:5])
	if uint64(n) > uint64(len(raw)-5) {
		return ratBlob{}, fmt.Errorf("numerator length %d exceeds the %d bytes left", n, len(raw)-5)
	}
	r := ratBlob{neg: raw[0]&1 == 1, num: raw[5 : 5+n], den: raw[5+n:]}
	switch {
	case len(r.num) > 0 && r.num[0] == 0:
		return ratBlob{}, errors.New("leading zero byte in numerator")
	case len(r.den) > 0 && r.den[0] == 0:
		return ratBlob{}, errors.New("leading zero byte in denominator")
	case len(r.num) == 0 && r.neg:
		return ratBlob{}, errors.New("negative zero")
	case len(r.num) == 0 && len(r.den) > 0 && !r.oneDen():
		return ratBlob{}, errors.New("zero with a denominator other than 1")
	}
	return r, nil
}

// coprime reports whether two magnitudes have no common factor. Past the
// rendering budget the check costs too much and is skipped.
func coprime(a, b []byte) bool {
	if bitLen(a) > maxExactBits || bitLen(b) > maxExactBits {
		return true
	}
	x, y := new(big.Int).SetBytes(a), new(big.Int).SetBytes(b)
	return x.GCD(nil, nil, x, y).IsInt64() && x.Int64() == 1
}

// renderBigRat renders a math/big.Rat blob as big.Rat.RatString does.
func renderBigRat(raw []byte, _ string) (string, error) {
	r, err := parseBigRat(raw)
	if err != nil {
		return "", err
	}
	s := formatMagnitude(r.neg, r.num)
	if len(r.den) == 0 || r.oneDen() {
		return s, nil
	}
	return s + "/" + formatMagnitude(false, r.den), nil
}

// compareBigRat orders math/big.Rat blobs numerically, within the
// comparison budget; see CompareOpaque.
func compareBigRat(a, b []byte) (int, error) {
	x, err := parseRatShape(a)
	if err != nil {
		return 0, err
	}
	y, err := parseRatShape(b)
	if err != nil {
		return 0, err
	}
	sx, sy := magnitudeSign(x.neg, x.num), magnitudeSign(y.neg, y.num)
	if sx != sy {
		return cmp.Compare(sx, sy), nil
	}
	c := 0
	switch bx, by := x.beyondBudget(), y.beyondBudget(); {
	case sx == 0:
	case bx != by:
		c = sx * budgetOrder(bx)
	case bx:
		c = sx * cmp.Compare(approxLog2(x.num)-approxLog2(x.den), approxLog2(y.num)-approxLog2(y.den))
	default:
		c = sx * compareFractions(x.num, x.den, y.num, y.den)
	}
	// Equal values: an integer with and without its denominator of 1.
	return cmp.Or(c, bytes.Compare(a, b)), nil
}

// budgetOrder orders a positive value beyond the comparison budget after
// one within it: it returns 1 if the first of two values is the one beyond
// it, and -1 if the second is.
func budgetOrder(firstBeyond bool) int {
	if firstBeyond {
		return 1
	}
	return -1
}

// compareFractions compares the positive fractions an/ad and bn/bd, where
// an empty denominator means 1.
func compareFractions(an, ad, bn, bd []byte) int {
	// log2(an/ad) lies strictly within 1 of bitLen(an)-bitLen(ad), so
	// estimates 2 or more apart decide without multiplying.
	ea, eb := bitLen(an)-bitLen(ad), bitLen(bn)-bitLen(bd)
	if ea-eb >= 2 {
		return 1
	}
	if eb-ea >= 2 {
		return -1
	}
	x := new(big.Int).SetBytes(an)
	y := new(big.Int).SetBytes(bn)
	if len(bd) > 0 {
		x.Mul(x, new(big.Int).SetBytes(bd))
	}
	if len(ad) > 0 {
		y.Mul(y, new(big.Int).SetBytes(ad))
	}
	return x.Cmp(y)
}

// — math/big.Float ———————————————————————————————————————————————————————————

// parseBigFloat validates a math/big.Float blob and decodes it with
// big.Float.GobDecode. The layout is:
//
//	version(1) | mode(3 bits) acc(2) form(2) neg(1) | prec(4, uint32)
//	[| exp(4, int32) | mantissa]
//
// all big-endian; the exponent and mantissa are present only for a finite
// nonzero value (form 1). The mantissa is whole words of the writing
// platform, most significant first, normalized so its top bit is set, and
// no longer than the precision needs: 64-bit words, or 32-bit words on a
// 32-bit platform. A mantissa whose length is a multiple of 8 may be either,
// so it is held to the 64-bit bound, which is never the tighter one.
//
// big.Float.GobDecode reads the mantissa as words of the platform it runs
// on, so on a 64-bit platform it rejects a mantissa of an odd number of
// 32-bit words. Such a mantissa is padded with a zero word, which leaves
// its value unchanged, before it is decoded.
func parseBigFloat(raw []byte) (*big.Float, error) {
	if len(raw) < 6 {
		return nil, fmt.Errorf("length %d, want at least 6", len(raw))
	}
	if raw[0] != 1 {
		return nil, fmt.Errorf("unsupported version %d", raw[0])
	}
	flags := raw[1]
	if mode := flags >> 5; mode > byte(big.ToPositiveInf) {
		return nil, fmt.Errorf("invalid rounding mode %d", mode)
	}
	if acc := (flags >> 3) & 3; acc > 2 {
		return nil, fmt.Errorf("invalid accuracy %d", acc)
	}
	prec := binary.BigEndian.Uint32(raw[2:6])
	switch form := (flags >> 1) & 3; form {
	case 0, 2: // zero, infinity
		if len(raw) != 6 {
			return nil, fmt.Errorf("%d bytes after a zero or infinite value", len(raw)-6)
		}
	case 1: // finite
		m := len(raw) - 10
		switch {
		case m < 4 || m%4 != 0:
			return nil, fmt.Errorf("mantissa of %d bytes, want a positive multiple of 4", max(m, 0))
		case raw[10]&0x80 == 0:
			return nil, errors.New("mantissa not normalized")
		case prec == 0:
			return nil, errors.New("finite value with zero precision")
		case m%8 == 0 && uint64(m/8) > (uint64(prec)+63)/64:
			return nil, fmt.Errorf("mantissa of %d 64-bit words exceeds precision %d", m/8, prec)
		case m%8 != 0 && uint64(m/4) > (uint64(prec)+31)/32:
			return nil, fmt.Errorf("mantissa of %d 32-bit words exceeds precision %d", m/4, prec)
		}
		if m%8 != 0 {
			raw = append(raw[:len(raw):len(raw)], 0, 0, 0, 0)
		}
	default:
		return nil, fmt.Errorf("invalid form %d", form)
	}
	f := new(big.Float)
	if err := f.GobDecode(raw); err != nil {
		return nil, err
	}
	return f, nil
}

// renderBigFloat renders a math/big.Float blob. Within the budget it renders
// as Text('f', -1) does: fixed-point, with the fewest digits that identify
// the value at its precision. Past it, it renders the exact value in
// hexadecimal as Text('x', -1) does, or, for a mantissa beyond maxExactBits,
// rounded to 16 hex digits and prefixed with "~".
//
// The budget grows with the blob's length, counting a mantissa of 32-bit
// words as padded to whole 64-bit words, so a value written on a 32-bit
// platform renders as it does written on a 64-bit one.
func renderBigFloat(raw []byte, _ string) (string, error) {
	f, err := parseBigFloat(raw)
	if err != nil {
		return "", err
	}
	if f.IsInf() || f.Sign() == 0 {
		return f.Text('f', -1), nil
	}
	exp, prec := f.MantExp(nil), int(f.Prec())
	size := len(raw) + (len(raw)-10)%8 // a finite blob, padded as parseBigFloat pads it
	switch {
	case exp >= -maxFloatExp && exp <= maxFloatExp && prec <= maxFloatPrec &&
		floatWork(prec, exp) <= floatWorkPerByte*size:
		return f.Text('f', -1), nil
	case f.MinPrec() <= maxExactBits:
		return f.Text('x', -1), nil
	}
	return "~" + f.Text('x', 2*boundedHexBytes), nil
}

// compareBigFloat orders math/big.Float blobs numerically, with -0 before +0.
func compareBigFloat(a, b []byte) (int, error) {
	x, err := parseBigFloat(a)
	if err != nil {
		return 0, err
	}
	y, err := parseBigFloat(b)
	if err != nil {
		return 0, err
	}
	c := x.Cmp(y)
	if c == 0 && x.Signbit() != y.Signbit() {
		c = 1
		if x.Signbit() {
			c = -1
		}
	}
	// Equal values: the same number at different precisions or modes.
	return cmp.Or(c, bytes.Compare(a, b)), nil
}

// — shopspring/decimal.Decimal ———————————————————————————————————————————————

// decimalBlob is a parsed decimal.Decimal blob: coefficient × 10^exp.
type decimalBlob struct {
	exp int32
	neg bool
	abs []byte
}

// parseDecimal parses a shopspring/decimal.Decimal blob, which GobEncode and
// MarshalBinary share: a big-endian int32 exponent, then the coefficient as
// a canonical math/big.Int blob. The zero Decimal{}, whose coefficient is
// nil, encodes as four zero bytes.
func parseDecimal(raw []byte) (decimalBlob, error) {
	if len(raw) < 4 {
		return decimalBlob{}, fmt.Errorf("length %d, want at least 4", len(raw))
	}
	d := decimalBlob{exp: int32(binary.BigEndian.Uint32(raw))}
	if len(raw) == 4 {
		if d.exp != 0 {
			return decimalBlob{}, fmt.Errorf("exponent %d without a coefficient", d.exp)
		}
		return d, nil
	}
	neg, abs, err := parseBigInt(raw[4:])
	if err != nil {
		return decimalBlob{}, fmt.Errorf("coefficient: %w", err)
	}
	d.neg, d.abs = neg, abs
	return d, nil
}

// plausibleDecimal limits guesses to exponents within ±2^24; real ones are
// tiny.
func plausibleDecimal(raw []byte) bool { return len(raw) > 0 && (raw[0] == 0 || raw[0] == 0xFF) }

// renderDecimal renders a decimal.Decimal blob as decimal.Decimal.String
// does: plain notation with trailing fractional zeros removed. A decimal
// beyond the budget renders exactly as coefficient "e" exponent instead, such
// as "1e10001", with the coefficient's trailing zeros moved into the
// exponent when it is negative.
func renderDecimal(raw []byte, _ string) (string, error) {
	d, err := parseDecimal(raw)
	if err != nil {
		return "", err
	}
	if len(d.abs) == 0 {
		return "0", nil
	}
	sign := ""
	if d.neg {
		sign = "-"
	}
	if bitLen(d.abs) > maxExactBits {
		return formatMagnitude(d.neg, d.abs) + "e" + strconv.Itoa(int(d.exp)), nil
	}
	digits := new(big.Int).SetBytes(d.abs).String()
	exp := int(d.exp)
	if exp < 0 {
		trimmed := strings.TrimRight(digits, "0")
		exp += len(digits) - len(trimmed)
		digits = trimmed
	}
	switch limit := decimalExpPerByte*len(raw) + decimalExpBase; {
	case exp > limit || exp < -limit:
		return sign + digits + "e" + strconv.Itoa(exp), nil
	case exp >= 0:
		return sign + digits + strings.Repeat("0", exp), nil
	case len(digits) > -exp:
		point := len(digits) + exp
		return sign + digits[:point] + "." + digits[point:], nil
	}
	return sign + "0." + strings.Repeat("0", -exp-len(digits)) + digits, nil
}

// compareDecimal orders decimal.Decimal blobs numerically, within the
// comparison budget; see CompareOpaque.
func compareDecimal(a, b []byte) (int, error) {
	x, err := parseDecimal(a)
	if err != nil {
		return 0, err
	}
	y, err := parseDecimal(b)
	if err != nil {
		return 0, err
	}
	sx, sy := magnitudeSign(x.neg, x.abs), magnitudeSign(y.neg, y.abs)
	if sx != sy {
		return cmp.Compare(sx, sy), nil
	}
	c := 0
	switch bx, by := bitLen(x.abs) > maxExactBits, bitLen(y.abs) > maxExactBits; {
	case sx == 0:
	case bx != by:
		c = sx * budgetOrder(bx)
	case bx:
		c = sx * cmp.Compare(x.approxLog2(), y.approxLog2())
	default:
		c = sx * compareScaled(x.abs, int64(x.exp), y.abs, int64(y.exp))
	}
	// Equal values: the same number at different scales, such as 1.5 and 1.50.
	return cmp.Or(c, bytes.Compare(a, b)), nil
}

// approxLog2 returns about log2 of d's magnitude; see the function of the
// same name.
func (d decimalBlob) approxLog2() float64 {
	const log2of10 = 3.321928094887362347870319429489390175864831393
	return approxLog2(d.abs) + float64(d.exp)*log2of10
}

// compareScaled compares the positive values a×10^ea and b×10^eb.
func compareScaled(a []byte, ea int64, b []byte, eb int64) int {
	// log10(a×10^ea) lies in [(bits-1)·log10(2)+ea, bits·log10(2)+ea).
	// Ranges more than one apart decide without exact arithmetic, and
	// otherwise the exponents differ by little more than the coefficients'
	// digit counts, so scaling one coefficient costs no more than the input.
	const log10of2 = 0.30102999566398120
	la, lb := float64(bitLen(a)), float64(bitLen(b))
	loA, hiA := (la-1)*log10of2+float64(ea), la*log10of2+float64(ea)
	loB, hiB := (lb-1)*log10of2+float64(eb), lb*log10of2+float64(eb)
	switch {
	case hiA+1 < loB:
		return -1
	case hiB+1 < loA:
		return 1
	}
	x, y := new(big.Int).SetBytes(a), new(big.Int).SetBytes(b)
	ten := big.NewInt(10)
	if d := ea - eb; d > 0 {
		x.Mul(x, new(big.Int).Exp(ten, big.NewInt(d), nil))
	} else if d < 0 {
		y.Mul(y, new(big.Int).Exp(ten, big.NewInt(-d), nil))
	}
	return x.Cmp(y)
}

// — UUID ————————————————————————————————————————————————————————————————————

// renderUUID renders a 16-byte UUID blob, the MarshalBinary output of
// github.com/google/uuid and github.com/gofrs/uuid, in the canonical
// 8-4-4-4-12 hexadecimal form.
func renderUUID(raw []byte, _ string) (string, error) {
	if len(raw) != 16 {
		return "", fmt.Errorf("length %d, want 16", len(raw))
	}
	var buf [36]byte
	hex.Encode(buf[0:8], raw[0:4])
	hex.Encode(buf[9:13], raw[4:6])
	hex.Encode(buf[14:18], raw[6:8])
	hex.Encode(buf[19:23], raw[8:10])
	hex.Encode(buf[24:], raw[10:])
	buf[8], buf[13], buf[18], buf[23] = '-', '-', '-', '-'
	return string(buf[:]), nil
}

// — net/netip ———————————————————————————————————————————————————————————————

// The netip decoders delegate to the stdlib's UnmarshalBinary to track its
// format exactly, after rejecting the lengths no valid value has (the zero
// Addr, for one, marshals to nothing); only the String form enters the AST.

// renderAddr renders a netip.Addr blob: 4 bytes for IPv4, 16 for IPv6, then
// any IPv6 zone.
func renderAddr(raw []byte, _ string) (string, error) {
	if len(raw) != 4 && len(raw) < 16 {
		return "", fmt.Errorf("length %d, want 4, 16 or more", len(raw))
	}
	var a netip.Addr
	if err := a.UnmarshalBinary(raw); err != nil {
		return "", err
	}
	return a.String(), nil
}

// renderPrefix renders a netip.Prefix blob: the address without its zone,
// then one byte of prefix length.
func renderPrefix(raw []byte, _ string) (string, error) {
	if len(raw) != 5 && len(raw) != 17 {
		return "", fmt.Errorf("length %d, want 5 or 17", len(raw))
	}
	var p netip.Prefix
	if err := p.UnmarshalBinary(raw); err != nil {
		return "", err
	}
	if !p.IsValid() {
		return "", fmt.Errorf("prefix length %d out of range", raw[len(raw)-1])
	}
	return p.String(), nil
}

// renderAddrPort renders a netip.AddrPort blob: the address, then a 2-byte
// little-endian port.
func renderAddrPort(raw []byte, _ string) (string, error) {
	if len(raw) != 6 && len(raw) < 18 {
		return "", fmt.Errorf("length %d, want 6, 18 or more", len(raw))
	}
	var ap netip.AddrPort
	if err := ap.UnmarshalBinary(raw); err != nil {
		return "", err
	}
	return ap.String(), nil
}
