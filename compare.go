package gobspect

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Comparer compares and orders Values structurally. It is the single entry
// point for value comparison: [Equal] and [CompareValues] are the zero
// Comparer, and the diff and sortval packages take a Comparer to configure
// theirs.
//
// For every Comparer c, c.Compare is a total order and c.Equal is the
// equivalence it induces: c.Equal(a, b) holds exactly when c.Compare(a, b) is
// 0, and c.Key(a) == c.Key(b) exactly when c.Equal(a, b). No comparison
// renders a value to text.
//
// # Equality
//
// Two values are equal when they have the same shape and the same contents,
// compared as follows.
//
//   - Interfaces: every [InterfaceValue] layer counts, so the two values must
//     be wrapped in the same chain of interface type names, outermost first,
//     around equal concrete values. A value wrapped on one side only differs
//     from the bare value. IgnoreInterfaceTypeName drops every layer instead.
//     An InterfaceValue whose Value is nil holds [NilValue], as in [Unwrap].
//   - Numbers: the kinds must match, so IntValue{5}, UintValue{5} and
//     FloatValue{5} are three different values. Floats compare by value,
//     except that every NaN equals every other NaN, whatever its payload,
//     and -0 differs from 0: gob preserves the sign, and diff output shows it.
//     Complex parts follow the same rule.
//   - Strings compare byte for byte, or under Fold by simple case folding.
//     []byte values compare byte for byte.
//   - Opaques: TypeName, Encoding and Raw must match, and so must DecodedBy,
//     which decides how the blob orders. Decoded, Guessed and DecodeErr do not
//     participate: they follow from Raw and the decoder.
//   - Structs: TypeName must match, and the fields must match by name in any
//     order, as gob itself matches fields by name. GobTypeID never
//     participates.
//   - Maps: TypeName, KeyType and ElemType must match, and the entries must
//     match in any order.
//   - Slices: TypeName and ElemType must match, and the elements in order.
//     Arrays: TypeName, ElemType and Len must match, and the elements in
//     order.
//
// A Go nil Value counts as [NilValue].
//
// # Order
//
// Compare orders the concrete values (every interface layer removed) first,
// and only then, unless IgnoreInterfaceTypeName is set, the chains of
// interface type names, shorter chain first, then name by name. So values
// held in an interface sort by value whatever their concrete type: the
// numbers 1, 2.5, 50 and 100.0 in an `any` field sort in that order.
//
// Concrete values of different kinds order as
//
//	nil < bool < number < complex < string < []byte < opaque < struct < map < slice < array
//
// and values of one kind as follows.
//
//   - Bools: false before true.
//   - Numbers: int, uint and float values share one kind and order by exact
//     numeric value, with no conversion through float64: Int(2^53+1) sorts
//     after Float(2^53). NaN sorts before every other number. Numbers of
//     equal value order int, then uint, then float, and -0 sorts just before
//     0.
//   - Complex values order by real part, then imaginary part, each as a
//     float.
//   - Strings order byte by byte (by code point, for valid UTF-8), or under
//     Fold by case-folded code point. []byte values order byte by byte.
//   - Opaques order by DecodedBy, then by value: two blobs decoded by the
//     same built-in that defines an order compare as [CompareOpaque] orders
//     them, so the big.Int 9 sorts before 10. Blobs that cannot be ordered
//     that way follow those that can and compare by Raw. Ties break on Raw,
//     then TypeName, then Encoding.
//   - Structs order by TypeName, then by their fields taken in name order,
//     fields with equal names in value order, each by name and then value,
//     a struct whose fields run out first sorting first.
//   - Maps order by TypeName, KeyType and ElemType, then by their entries
//     taken in key order, entries with equal keys in value order, each by
//     key and then value. Slices order by
//     TypeName and ElemType, then element by element; arrays by TypeName,
//     ElemType and Len, then element by element. A shorter sequence sorts
//     before a longer one it is a prefix of.
//
// # Cost
//
// Fields and entries are matched as sets, so every struct whose fields are
// out of name order, and every map, is put into a canonical order before it
// is compared or keyed. Each call to Equal, Compare or Key does that once per
// struct and map it reaches, however deep the value, and a comparison made
// while sorting one set stops at the first difference, so a call takes time
// close to linear in the size of its arguments: sorting adds logarithmic
// factors, and nesting adds nothing. Separate calls share no work, so a sort
// that calls Compare once per pair canonicalizes a large map once per
// comparison it takes part in.
type Comparer struct {
	// IgnoreInterfaceTypeName removes every [InterfaceValue] layer before
	// comparing, at every depth, so that only the concrete values matter.
	//
	// By default the names participate: a gob stream records the concrete
	// type stored in an interface, and for a named scalar that name is the
	// only place the distinction survives. Miles(5) and Kilos(5) both decode
	// to InterfaceValue{Value: IntValue{5}} and differ solely by TypeName, so
	// ignoring it conflates them.
	//
	// Set this when comparing streams produced by different builds of the
	// same program. TypeName holds the fully-qualified type
	// ("example.com/m/pkg.Dog"), so a module path change or a package move
	// otherwise makes every interface-typed field read as modified even
	// though the data is unchanged. It also lets a value read through an
	// interface equal the same value read directly.
	IgnoreInterfaceTypeName bool

	// Fold compares every [StringValue], at any depth and including map
	// keys, under Unicode simple case folding, the folding
	// [strings.EqualFold] uses: "Go" equals "GO", and the Kelvin sign equals
	// "k", but "ß" does not equal "SS", which would take full case folding.
	// Folded strings order by the lower-case form of each character where
	// it has one. Bytes that are not valid UTF-8 compare as themselves,
	// after every character. Names (struct, field, interface and map type
	// names) never fold.
	Fold bool
}

// Equal reports whether a and b are equal under the zero [Comparer]. It is
// shorthand for Comparer{}.Equal(a, b).
func Equal(a, b Value) bool { return Comparer{}.Equal(a, b) }

// CompareValues orders a and b under the zero [Comparer], returning -1, 0 or
// +1. It is shorthand for Comparer{}.Compare(a, b).
func CompareValues(a, b Value) int { return Comparer{}.Compare(a, b) }

// Equal reports whether a and b are equal under c's settings. See [Comparer]
// for the rules. It agrees with Compare: c.Equal(a, b) == (c.Compare(a, b) == 0).
func (c Comparer) Equal(a, b Value) bool {
	s := comparison{c: c}
	return s.equal(a, b)
}

// Compare orders a and b under c's settings, returning -1, 0 or +1. See
// [Comparer] for the order.
func (c Comparer) Compare(a, b Value) int {
	s := comparison{c: c}
	return s.compare(a, b)
}

// comparison is the state of one call to Equal, Compare, Key or
// [CanonicalKey]: the canonical order of the field and entry lists it has
// sorted, so that none is sorted twice.
//
// Without it, comparing two maps sorts both entry lists, and sorting one
// compares its entries, which sorts the maps inside them again, so every
// level of nesting repeated the work of the levels below it. A call walks
// each value once, so a list met on that walk needs no memo; only a list met
// while sorting another one, which a sort may compare many times, is kept.
type comparison struct {
	c Comparer
	// exact switches to structural identity, CanonicalKey's equivalence:
	// floats by bit pattern, struct fields in order, and opaques by TypeName,
	// Encoding and Raw alone. c is then the zero Comparer.
	exact bool
	// sorting counts the sorts under way; the lists canonicalized meanwhile
	// are kept in fields and entries.
	sorting int
	fields  map[listID[Field]][]Field
	entries map[listID[MapEntry]][]MapEntry
}

// listID identifies a field or entry list by its backing array and length.
// Values are immutable, so a list's canonical order never changes during a
// call.
type listID[T any] struct {
	first *T
	n     int
}

// concrete returns v with every interface layer removed, and a Go nil as
// NilValue.
func concrete(v Value) Value {
	if v = Unwrap(v); v == nil {
		return NilValue{}
	}
	return v
}

// sameChain reports whether a and b are wrapped in the same chain of
// interface type names.
func sameChain(a, b Value) bool {
	for {
		ai, aok := a.(InterfaceValue)
		bi, bok := b.(InterfaceValue)
		if aok != bok {
			return false
		}
		if !aok {
			return true
		}
		if ai.TypeName != bi.TypeName {
			return false
		}
		a, b = ai.Value, bi.Value
	}
}

// compareChains orders the chains of interface type names around a and b:
// name by name from the outermost, a shorter chain before a longer one.
func compareChains(a, b Value) int {
	for {
		ai, aok := a.(InterfaceValue)
		bi, bok := b.(InterfaceValue)
		switch {
		case !aok && !bok:
			return 0
		case !aok:
			return -1
		case !bok:
			return 1
		}
		if r := strings.Compare(ai.TypeName, bi.TypeName); r != 0 {
			return r
		}
		a, b = ai.Value, bi.Value
	}
}

// Kind ranks, in the order Compare puts kinds in.
const (
	rankNil = iota
	rankBool
	rankNumber
	rankComplex
	rankString
	rankBytes
	rankOpaque
	rankStruct
	rankMap
	rankSlice
	rankArray
)

// kindRank returns the rank of a concrete value's kind.
func kindRank(v Value) int {
	switch v.(type) {
	case BoolValue:
		return rankBool
	case IntValue, UintValue, FloatValue:
		return rankNumber
	case ComplexValue:
		return rankComplex
	case StringValue:
		return rankString
	case BytesValue:
		return rankBytes
	case OpaqueValue:
		return rankOpaque
	case StructValue:
		return rankStruct
	case MapValue:
		return rankMap
	case SliceValue:
		return rankSlice
	case ArrayValue:
		return rankArray
	}
	return rankNil
}

// — Equality ————————————————————————————————————————————————————————————————

// equal reports whether a and b are equal under s.c. It is not used in exact
// mode.
func (s *comparison) equal(a, b Value) bool {
	if !s.c.IgnoreInterfaceTypeName && !sameChain(a, b) {
		return false
	}
	return s.equalConcrete(concrete(a), concrete(b))
}

// equalConcrete reports whether two concrete values are equal.
func (s *comparison) equalConcrete(a, b Value) bool {
	switch a := a.(type) {
	case NilValue:
		_, ok := b.(NilValue)
		return ok
	case BoolValue:
		b, ok := b.(BoolValue)
		return ok && a.V == b.V
	case IntValue:
		b, ok := b.(IntValue)
		return ok && a.V == b.V
	case UintValue:
		b, ok := b.(UintValue)
		return ok && a.V == b.V
	case FloatValue:
		b, ok := b.(FloatValue)
		return ok && floatsEqual(a.V, b.V)
	case ComplexValue:
		b, ok := b.(ComplexValue)
		return ok && floatsEqual(a.Real, b.Real) && floatsEqual(a.Imag, b.Imag)
	case StringValue:
		b, ok := b.(StringValue)
		return ok && s.c.stringsEqual(a.V, b.V)
	case BytesValue:
		b, ok := b.(BytesValue)
		return ok && bytes.Equal(a.V, b.V)
	case OpaqueValue:
		b, ok := b.(OpaqueValue)
		return ok && a.DecodedBy == b.DecodedBy && a.TypeName == b.TypeName &&
			a.Encoding == b.Encoding && bytes.Equal(a.Raw, b.Raw)
	case StructValue:
		b, ok := b.(StructValue)
		return ok && a.TypeName == b.TypeName && s.equalFields(a.Fields, b.Fields)
	case MapValue:
		b, ok := b.(MapValue)
		return ok && a.TypeName == b.TypeName && a.KeyType == b.KeyType &&
			a.ElemType == b.ElemType && s.equalEntries(a.Entries, b.Entries)
	case SliceValue:
		b, ok := b.(SliceValue)
		return ok && a.TypeName == b.TypeName && a.ElemType == b.ElemType &&
			s.equalLists(a.Elems, b.Elems)
	case ArrayValue:
		b, ok := b.(ArrayValue)
		return ok && a.TypeName == b.TypeName && a.ElemType == b.ElemType &&
			a.Len == b.Len && s.equalLists(a.Elems, b.Elems)
	}
	return false
}

// floatsEqual is float equality under Comparer: all NaNs are equal, and -0
// differs from 0.
func floatsEqual(x, y float64) bool {
	if math.IsNaN(x) || math.IsNaN(y) {
		return math.IsNaN(x) && math.IsNaN(y)
	}
	return x == y && math.Signbit(x) == math.Signbit(y)
}

func (c Comparer) stringsEqual(x, y string) bool {
	if x == y {
		return true
	}
	return c.Fold && compareFolded(x, y) == 0
}

func (s *comparison) equalLists(a, b []Value) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !s.equal(a[i], b[i]) {
			return false
		}
	}
	return true
}

// equalFields reports whether two field lists hold the same (name, value)
// pairs in any order.
func (s *comparison) equalFields(a, b []Field) bool {
	if len(a) != len(b) {
		return false
	}
	// Fast path: the names line up, as they do for two values of one type
	// from one stream, and are unique, so the pairs must match in place.
	aligned := true
	for i := range a {
		if a[i].Name != b[i].Name {
			aligned = false
			break
		}
	}
	if aligned && uniqueNames(a) {
		for i := range a {
			if !s.equal(a[i].Value, b[i].Value) {
				return false
			}
		}
		return true
	}
	return s.equalGroups(len(a), len(b),
		func(i int) string { return a[i].Name }, func(i int) string { return b[i].Name },
		func(i int) Value { return a[i].Value }, func(i int) Value { return b[i].Value })
}

// equalEntries reports whether two entry lists hold the same (key, value)
// pairs in any order: a hash join on the keys, linear for unique keys.
func (s *comparison) equalEntries(a, b []MapEntry) bool {
	if len(a) != len(b) {
		return false
	}
	switch len(a) {
	case 0:
		return true
	case 1:
		return s.equal(a[0].Key, b[0].Key) && s.equal(a[0].Value, b[0].Value)
	}
	return s.equalGroups(len(a), len(b),
		func(i int) string { return s.key(a[i].Key) }, func(i int) string { return s.key(b[i].Key) },
		func(i int) Value { return a[i].Value }, func(i int) Value { return b[i].Value })
}

// equalGroups matches two lists of (group, value) pairs as multisets. Pairs
// group by the string the group funcs return, which must identify each
// group exactly; within a group the values must match as multisets.
func (s *comparison) equalGroups(na, nb int, groupA, groupB func(int) string, valA, valB func(int) Value) bool {
	groups := make(map[string][]int, nb)
	for i := range nb {
		g := groupB(i)
		groups[g] = append(groups[g], i)
	}
	var dupA map[string][]int // a's indices in groups with duplicates
	for i := range na {
		g := groupA(i)
		bs, ok := groups[g]
		if !ok {
			return false
		}
		if len(bs) == 1 {
			if !s.equal(valA(i), valB(bs[0])) {
				return false
			}
			delete(groups, g)
			continue
		}
		if dupA == nil {
			dupA = make(map[string][]int)
		}
		dupA[g] = append(dupA[g], i)
	}
	// Every b group left has duplicates; it must match a's group of the
	// same size as a multiset of value keys.
	for g, bs := range groups {
		as := dupA[g]
		if len(as) != len(bs) {
			return false
		}
		counts := make(map[string]int, len(bs))
		for _, i := range bs {
			counts[s.key(valB(i))]++
		}
		for _, i := range as {
			k := s.key(valA(i))
			if counts[k] == 0 {
				return false
			}
			counts[k]--
		}
	}
	return true
}

// uniqueNames reports whether no two fields share a name.
func uniqueNames(fs []Field) bool {
	if len(fs) < 2 {
		return true
	}
	if len(fs) <= 8 {
		for i := range fs {
			for j := i + 1; j < len(fs); j++ {
				if fs[i].Name == fs[j].Name {
					return false
				}
			}
		}
		return true
	}
	seen := make(map[string]struct{}, len(fs))
	for _, f := range fs {
		if _, dup := seen[f.Name]; dup {
			return false
		}
		seen[f.Name] = struct{}{}
	}
	return true
}

// — Order ———————————————————————————————————————————————————————————————————

// compare orders a and b: concrete values first, then, unless interface
// type names are ignored, the chains of interface type names around them.
func (s *comparison) compare(a, b Value) int {
	if r := s.compareConcrete(concrete(a), concrete(b)); r != 0 || s.c.IgnoreInterfaceTypeName {
		return r
	}
	return compareChains(a, b)
}

// compareConcrete orders two concrete values.
func (s *comparison) compareConcrete(a, b Value) int {
	if ra, rb := kindRank(a), kindRank(b); ra != rb {
		return cmp.Compare(ra, rb)
	}
	switch a := a.(type) {
	case BoolValue:
		return compareBools(a.V, b.(BoolValue).V)
	case IntValue, UintValue, FloatValue:
		r := compareNumbers(a, b)
		if r == 0 && s.exact {
			if fa, ok := a.(FloatValue); ok {
				r = compareBits(fa.V, b.(FloatValue).V)
			}
		}
		return r
	case ComplexValue:
		b := b.(ComplexValue)
		r := cmp.Or(compareFloats(a.Real, b.Real), compareFloats(a.Imag, b.Imag))
		if r == 0 && s.exact {
			r = cmp.Or(compareBits(a.Real, b.Real), compareBits(a.Imag, b.Imag))
		}
		return r
	case StringValue:
		return s.c.compareStrings(a.V, b.(StringValue).V)
	case BytesValue:
		return bytes.Compare(a.V, b.(BytesValue).V)
	case OpaqueValue:
		b := b.(OpaqueValue)
		if s.exact {
			return cmp.Or(bytes.Compare(a.Raw, b.Raw), strings.Compare(a.TypeName, b.TypeName),
				strings.Compare(string(a.Encoding), string(b.Encoding)))
		}
		return compareOpaques(a, b)
	case StructValue:
		return s.compareStructs(a, b.(StructValue))
	case MapValue:
		return s.compareMaps(a, b.(MapValue))
	case SliceValue:
		b := b.(SliceValue)
		if r := cmp.Or(strings.Compare(a.TypeName, b.TypeName), strings.Compare(a.ElemType, b.ElemType)); r != 0 {
			return r
		}
		return s.compareLists(a.Elems, b.Elems)
	case ArrayValue:
		b := b.(ArrayValue)
		if r := cmp.Or(strings.Compare(a.TypeName, b.TypeName), strings.Compare(a.ElemType, b.ElemType),
			cmp.Compare(a.Len, b.Len)); r != 0 {
			return r
		}
		return s.compareLists(a.Elems, b.Elems)
	}
	return 0 // NilValue
}

func compareBools(x, y bool) int {
	switch {
	case x == y:
		return 0
	case x:
		return 1
	default:
		return -1
	}
}

// compareBits orders two floats by bit pattern, which tells NaNs with
// different payloads apart.
func compareBits(x, y float64) int { return cmp.Compare(math.Float64bits(x), math.Float64bits(y)) }

// Number ranks: numbers of equal value order int, uint, float.
func numberRank(v Value) int {
	switch v.(type) {
	case IntValue:
		return 0
	case UintValue:
		return 1
	}
	return 2
}

// compareNumbers orders two IntValue, UintValue or FloatValue values: by
// exact value, then int before uint before float, then -0 before 0.
func compareNumbers(a, b Value) int {
	if r := compareNumericValues(a, b); r != 0 {
		return r
	}
	if r := cmp.Compare(numberRank(a), numberRank(b)); r != 0 {
		return r
	}
	if fa, ok := a.(FloatValue); ok {
		return compareZeroSigns(fa.V, b.(FloatValue).V)
	}
	return 0
}

// compareNumericValues orders two numbers by exact value, with NaN below
// everything and equal to NaN, and -0 equal to 0.
func compareNumericValues(a, b Value) int {
	switch a := a.(type) {
	case IntValue:
		switch b := b.(type) {
		case IntValue:
			return cmp.Compare(a.V, b.V)
		case UintValue:
			return compareIntUint(a.V, b.V)
		case FloatValue:
			return -compareFloatInt(b.V, a.V)
		}
	case UintValue:
		switch b := b.(type) {
		case IntValue:
			return -compareIntUint(b.V, a.V)
		case UintValue:
			return cmp.Compare(a.V, b.V)
		case FloatValue:
			return -compareFloatUint(b.V, a.V)
		}
	case FloatValue:
		switch b := b.(type) {
		case IntValue:
			return compareFloatInt(a.V, b.V)
		case UintValue:
			return compareFloatUint(a.V, b.V)
		case FloatValue:
			return cmp.Compare(a.V, b.V)
		}
	}
	return 0
}

// Powers of two bounding the int64 and uint64 ranges, exact as float64.
const (
	twoTo63 = 1 << 63
	twoTo64 = 1 << 64
)

func compareIntUint(i int64, u uint64) int {
	if i < 0 {
		return -1
	}
	return cmp.Compare(uint64(i), u)
}

// compareFloatInt compares f and i exactly: inside the int64 range it
// compares the integer parts as integers, then the fraction.
func compareFloatInt(f float64, i int64) int {
	switch {
	case math.IsNaN(f) || f < -twoTo63:
		return -1
	case f >= twoTo63:
		return 1
	}
	t := math.Trunc(f)
	if r := cmp.Compare(int64(t), i); r != 0 {
		return r
	}
	return cmp.Compare(f, t)
}

// compareFloatUint compares f and u exactly, as compareFloatInt does.
func compareFloatUint(f float64, u uint64) int {
	switch {
	case math.IsNaN(f) || f < 0:
		return -1
	case f >= twoTo64:
		return 1
	}
	t := math.Trunc(f)
	if r := cmp.Compare(uint64(t), u); r != 0 {
		return r
	}
	return cmp.Compare(f, t)
}

// compareFloats is the float order: NaN first, then by value, -0 before 0.
func compareFloats(x, y float64) int {
	if r := cmp.Compare(x, y); r != 0 {
		return r
	}
	return compareZeroSigns(x, y)
}

// compareZeroSigns orders -0 before 0 when x and y are both zero.
func compareZeroSigns(x, y float64) int {
	if x != 0 || y != 0 {
		return 0
	}
	return compareBools(!math.Signbit(x), !math.Signbit(y))
}

func (c Comparer) compareStrings(x, y string) int {
	if c.Fold {
		return compareFolded(x, y)
	}
	return strings.Compare(x, y)
}

// compareOpaques orders two opaque values; see Comparer.
func compareOpaques(a, b OpaqueValue) int {
	if r := strings.Compare(a.DecodedBy, b.DecodedBy); r != 0 {
		return r
	}
	if r := compareBlobs(a, b); r != 0 {
		return r
	}
	return cmp.Or(strings.Compare(a.TypeName, b.TypeName), strings.Compare(string(a.Encoding), string(b.Encoding)))
}

// compareBlobs orders the blobs of two opaques with the same DecodedBy: by
// value when CompareOpaque can order both, with the blobs it cannot order
// after those it can, and otherwise by Raw.
func compareBlobs(a, b OpaqueValue) int {
	if r, ok := CompareOpaque(a, b); ok {
		return cmp.Or(r, bytes.Compare(a.Raw, b.Raw))
	}
	if a.DecodedBy != "" {
		_, aok := CompareOpaque(a, a)
		_, bok := CompareOpaque(b, b)
		if aok != bok {
			return compareBools(bok, aok)
		}
	}
	return bytes.Compare(a.Raw, b.Raw)
}

func (s *comparison) compareLists(a, b []Value) int {
	for i := range min(len(a), len(b)) {
		if r := s.compare(a[i], b[i]); r != 0 {
			return r
		}
	}
	return cmp.Compare(len(a), len(b))
}

func (s *comparison) compareStructs(a, b StructValue) int {
	if r := strings.Compare(a.TypeName, b.TypeName); r != 0 {
		return r
	}
	fa, fb := s.canonicalFields(a.Fields), s.canonicalFields(b.Fields)
	for i := range min(len(fa), len(fb)) {
		if r := strings.Compare(fa[i].Name, fb[i].Name); r != 0 {
			return r
		}
		if r := s.compare(fa[i].Value, fb[i].Value); r != 0 {
			return r
		}
	}
	return cmp.Compare(len(fa), len(fb))
}

func (s *comparison) compareMaps(a, b MapValue) int {
	if r := cmp.Or(strings.Compare(a.TypeName, b.TypeName), strings.Compare(a.KeyType, b.KeyType),
		strings.Compare(a.ElemType, b.ElemType)); r != 0 {
		return r
	}
	ea, eb := s.canonicalEntries(a.Entries), s.canonicalEntries(b.Entries)
	for i := range min(len(ea), len(eb)) {
		if r := s.compare(ea[i].Key, eb[i].Key); r != 0 {
			return r
		}
		if r := s.compare(ea[i].Value, eb[i].Value); r != 0 {
			return r
		}
	}
	return cmp.Compare(len(ea), len(eb))
}

// canonicalFields returns fs in name order, with fields that share a name
// in value order, so that equal field lists come out pairwise equal,
// whatever their wire order. In exact mode it returns fs as it is.
func (s *comparison) canonicalFields(fs []Field) []Field {
	if s.exact || namesAscending(fs) {
		return fs // in strict name order, so no name repeats
	}
	id := listID[Field]{&fs[0], len(fs)}
	if out, ok := s.fields[id]; ok {
		return out
	}
	out := slices.Clone(fs)
	slices.SortStableFunc(out, func(x, y Field) int { return strings.Compare(x.Name, y.Name) })
	for i := 0; i < len(out); {
		j := i + 1
		for j < len(out) && out[j].Name == out[i].Name {
			j++
		}
		if j-i > 1 {
			s.sorting++
			slices.SortFunc(out[i:j], func(x, y Field) int { return s.compare(x.Value, y.Value) })
			s.sorting--
		}
		i = j
	}
	if s.sorting > 0 {
		if s.fields == nil {
			s.fields = make(map[listID[Field]][]Field)
		}
		s.fields[id] = out
	}
	return out
}

// namesAscending reports whether fs is in strictly ascending name order.
func namesAscending(fs []Field) bool {
	for i := 1; i < len(fs); i++ {
		if fs[i-1].Name >= fs[i].Name {
			return false
		}
	}
	return true
}

// canonicalEntries returns es in key order, with entries whose keys are
// equal in value order, so that equal entry lists come out pairwise equal,
// whatever their wire order. The order depends only on the entries'
// equivalence classes, so comparing maps through it is a total order.
func (s *comparison) canonicalEntries(es []MapEntry) []MapEntry {
	if len(es) < 2 {
		return es
	}
	id := listID[MapEntry]{&es[0], len(es)}
	if out, ok := s.entries[id]; ok {
		return out
	}
	out := slices.Clone(es)
	s.sorting++
	slices.SortFunc(out, func(x, y MapEntry) int {
		if r := s.compare(x.Key, y.Key); r != 0 {
			return r
		}
		return s.compare(x.Value, y.Value)
	})
	s.sorting--
	if s.sorting > 0 {
		if s.entries == nil {
			s.entries = make(map[listID[MapEntry]][]MapEntry)
		}
		s.entries[id] = out
	}
	return out
}

// — Case folding ————————————————————————————————————————————————————————————

// invalidByteBase is where bytes that are not valid UTF-8 map in the folded
// order: past every code point, so they never collide with a character.
const invalidByteBase = unicode.MaxRune + 1

// compareFolded orders x and y by folded character, as Fold does.
func compareFolded(x, y string) int {
	i, j := 0, 0
	for i < len(x) && j < len(y) {
		rx, nx := foldedAt(x, i)
		ry, ny := foldedAt(y, j)
		if rx != ry {
			return cmp.Compare(rx, ry)
		}
		i, j = i+nx, j+ny
	}
	return cmp.Compare(len(x)-i, len(y)-j)
}

// foldedAt returns the folded character at s[i:] and its width in bytes.
func foldedAt(s string, i int) (rune, int) {
	if b := s[i]; b < utf8.RuneSelf {
		if 'A' <= b && b <= 'Z' {
			b += 'a' - 'A'
		}
		return rune(b), 1
	}
	r, n := utf8.DecodeRuneInString(s[i:])
	if r == utf8.RuneError && n == 1 {
		return invalidByteBase + rune(s[i]), 1
	}
	return foldRune(r), n
}

// foldRune returns the representative of r's simple case-folding orbit, the
// set of characters unicode.SimpleFold cycles through from r: the lower-case
// form of the orbit's smallest member when that is in the orbit, and
// otherwise the smallest member. It is always a member, so distinct orbits
// never share a representative.
func foldRune(r rune) rune {
	least := r
	for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
		least = min(least, f)
	}
	lower := unicode.ToLower(least)
	if lower == least {
		return least
	}
	for f := unicode.SimpleFold(r); ; f = unicode.SimpleFold(f) {
		if f == lower {
			return lower
		}
		if f == r {
			return least
		}
	}
}

// — Keys ————————————————————————————————————————————————————————————————————

// Key returns a binary string that identifies v's equivalence class under c:
// c.Key(a) == c.Key(b) exactly when c.Equal(a, b). It is meant for hashing
// and matching values, a map from Key to value being a set of values under
// c, and not for display or ordering; use Compare to order. It takes time
// close to linear in the size of v, as Compare does.
//
// For the zero Comparer it differs from [CanonicalKey], which identifies
// values up to structural identity, in three ways that follow from
// Comparer's equality: NaNs with different payloads share a Key, struct
// fields match in any order, and an opaque's DecodedBy participates. Under
// Fold strings are keyed by their folded form, and under
// IgnoreInterfaceTypeName interface layers are left out.
func (c Comparer) Key(v Value) string {
	s := comparison{c: c}
	return s.key(v)
}

// key returns the Key of v.
func (s *comparison) key(v Value) string { return string(s.appendKey(nil, v)) }

// Key node tags. Every variable-length part carries a length or count
// prefix, so encodings are self-delimiting and a concatenation of encodings
// is unambiguous.
const (
	keyNil       = 'N'
	keyBool      = 'b'
	keyInt       = 'i'
	keyUint      = 'u'
	keyFloat     = 'f'
	keyComplex   = 'c'
	keyString    = 's'
	keyFolded    = 'F'
	keyBytes     = 'y'
	keyOpaque    = 'o'
	keyInterface = 'I'
	keyStruct    = 'S'
	keyMap       = 'M'
	keySlice     = 'L'
	keyArray     = 'A'
)

// canonicalNaN is the bit pattern every NaN is keyed as outside exact mode.
const canonicalNaN = 0x7ff8000000000001

// appendKey appends the key of v to b: Comparer.Key's encoding, or in exact
// mode CanonicalKey's. A struct's fields and a map's entries are written in
// their canonical order, which equal values share, straight into b.
func (s *comparison) appendKey(b []byte, v Value) []byte {
	for {
		iv, ok := v.(InterfaceValue)
		if !ok {
			break
		}
		if !s.c.IgnoreInterfaceTypeName {
			b = appendKeyString(append(b, keyInterface), iv.TypeName)
		}
		v = iv.Value
	}
	switch v := v.(type) {
	case BoolValue:
		if v.V {
			return append(b, keyBool, 1)
		}
		return append(b, keyBool, 0)
	case IntValue:
		return binary.BigEndian.AppendUint64(append(b, keyInt), uint64(v.V))
	case UintValue:
		return binary.BigEndian.AppendUint64(append(b, keyUint), v.V)
	case FloatValue:
		return s.appendKeyFloat(append(b, keyFloat), v.V)
	case ComplexValue:
		return s.appendKeyFloat(s.appendKeyFloat(append(b, keyComplex), v.Real), v.Imag)
	case StringValue:
		if s.c.Fold {
			return appendKeyFolded(append(b, keyFolded), v.V)
		}
		return appendKeyString(append(b, keyString), v.V)
	case BytesValue:
		return appendKeyString(append(b, keyBytes), string(v.V))
	case OpaqueValue:
		b = append(b, keyOpaque)
		if !s.exact {
			b = appendKeyString(b, v.DecodedBy)
		}
		b = appendKeyString(b, v.TypeName)
		b = appendKeyString(b, string(v.Encoding))
		return appendKeyString(b, string(v.Raw))
	case StructValue:
		b = appendKeyString(append(b, keyStruct), v.TypeName)
		fields := s.canonicalFields(v.Fields)
		b = binary.AppendUvarint(b, uint64(len(fields)))
		for _, f := range fields {
			b = s.appendKey(appendKeyString(b, f.Name), f.Value)
		}
		return b
	case MapValue:
		b = appendKeyString(append(b, keyMap), v.TypeName)
		b = appendKeyString(b, v.KeyType)
		b = appendKeyString(b, v.ElemType)
		entries := s.canonicalEntries(v.Entries)
		b = binary.AppendUvarint(b, uint64(len(entries)))
		for _, e := range entries {
			b = s.appendKey(s.appendKey(b, e.Key), e.Value)
		}
		return b
	case SliceValue:
		b = appendKeyString(append(b, keySlice), v.TypeName)
		b = appendKeyString(b, v.ElemType)
		return s.appendKeyList(b, v.Elems)
	case ArrayValue:
		b = appendKeyString(append(b, keyArray), v.TypeName)
		b = appendKeyString(b, v.ElemType)
		b = binary.AppendVarint(b, int64(v.Len))
		return s.appendKeyList(b, v.Elems)
	}
	return append(b, keyNil) // NilValue, or a Go nil
}

// appendKeyFloat appends f's bit pattern, with every NaN made one outside
// exact mode.
func (s *comparison) appendKeyFloat(b []byte, f float64) []byte {
	bits := math.Float64bits(f)
	if math.IsNaN(f) && !s.exact {
		bits = canonicalNaN
	}
	return binary.BigEndian.AppendUint64(b, bits)
}

func appendKeyString(b []byte, s string) []byte {
	return append(binary.AppendUvarint(b, uint64(len(s))), s...)
}

// appendKeyFolded appends s's folded characters, prefixed with the length
// of their encoding.
func appendKeyFolded(b []byte, s string) []byte {
	var n int
	for i := 0; i < len(s); {
		r, w := foldedAt(s, i)
		n += uvarintLen(uint64(r))
		i += w
	}
	b = binary.AppendUvarint(b, uint64(n))
	for i := 0; i < len(s); {
		r, w := foldedAt(s, i)
		b = binary.AppendUvarint(b, uint64(r))
		i += w
	}
	return b
}

func uvarintLen(x uint64) int {
	n := 1
	for x >= 0x80 {
		x >>= 7
		n++
	}
	return n
}

func (s *comparison) appendKeyList(b []byte, elems []Value) []byte {
	b = binary.AppendUvarint(b, uint64(len(elems)))
	for _, e := range elems {
		b = s.appendKey(b, e)
	}
	return b
}
