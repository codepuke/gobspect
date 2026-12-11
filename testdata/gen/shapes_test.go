package main

import (
	"encoding/gob"
	"fmt"
	"io"
	"math/big"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// field and iface hold a value in the ways a program might.
type field[T any] struct{ V T }

type iface struct{ V any }

// The shapes a value can take in a stream.
const (
	valueField       = "value field"
	pointerField     = "pointer field"
	topLevelValue    = "top-level value"
	topLevelPointer  = "top-level pointer"
	interfaceValue   = "interface value"
	interfacePointer = "interface pointer"
)

var shapes = []string{valueField, pointerField, topLevelValue, topLevelPointer, interfaceValue, interfacePointer}

// The shapes of a value inside a composite.
const (
	mapKey              = "map key"
	mapValue            = "map value"
	sliceElement        = "slice element"
	pointerSliceElement = "pointer slice element"
	arrayElement        = "array element"
)

var compositeShapes = []string{mapKey, mapValue, sliceElement, pointerSliceElement, arrayElement}

// shapeOf returns v in the given shape, registering it with gob for the
// interface shapes.
func shapeOf[T any](v T, shape string) any {
	switch shape {
	case valueField:
		return &field[T]{v}
	case pointerField:
		return &field[*T]{&v}
	case topLevelValue:
		return v
	case topLevelPointer:
		return &v
	case interfaceValue:
		gob.Register(v)
		return &iface{v}
	case interfacePointer:
		gob.Register(&v)
		return &iface{&v}
	case mapKey:
		// T need not be comparable, so the map is built by reflection; the
		// caller skips this shape for a type that cannot be a key.
		m := reflect.MakeMap(reflect.MapOf(reflect.TypeFor[T](), reflect.TypeFor[bool]()))
		m.SetMapIndex(reflect.ValueOf(v), reflect.ValueOf(true))
		return m.Interface()
	case mapValue:
		return map[string]T{"k": v}
	case sliceElement:
		return []T{v}
	case pointerSliceElement:
		return []*T{&v}
	case arrayElement:
		return [1]T{v}
	}
	panic("unknown shape " + shape)
}

// sample is a value of a type that has a built-in decoder.
type sample struct {
	builtin string // the built-in's DecodedBy
	want    string // what the real type renders
	wire    string // the name gob gives the type when it names it at all
	iface   string // the name gob.Register gives the value type
	ptrOnly bool   // GobEncode has a pointer receiver, so only pointers encode
	sniffed bool   // a blob of this type is recognized without a name
	shape   func(shape string) any
}

func newSample[T any](builtin string, v T, want, wire, iface string) sample {
	return sample{
		builtin: builtin, want: want, wire: wire, iface: iface, sniffed: true,
		shape: func(shape string) any { return shapeOf(v, shape) },
	}
}

func (s sample) pointerReceiver() sample { s.ptrOnly = true; return s }
func (s sample) notSniffed() sample      { s.sniffed = false; return s }

var (
	sampleTime    = time.Date(2024, 6, 1, 12, 0, 0, 5, time.FixedZone("X", -5*3600))
	sampleInt     = new(big.Int).Lsh(big.NewInt(-12345), 70)
	sampleRat     = big.NewRat(-355, 113)
	sampleFloat   = new(big.Float).SetPrec(200).Quo(big.NewFloat(1), big.NewFloat(3))
	sampleUUID    = uuid.MustParse("550e8400-e29b-41d4-a716-446655440000")
	sampleDecimal = decimal.RequireFromString("-123.4500")
	sampleAddr    = netip.MustParseAddr("fe80::1%eth0")
	samplePrefix  = netip.MustParsePrefix("10.0.0.0/24")
	sampleAP      = netip.MustParseAddrPort("[::1]:80")
)

var samples = map[string]sample{
	"time.Time": newSample("time.Time", sampleTime, sampleTime.Format(time.RFC3339Nano), "Time", "time.Time"),
	"big.Int":   newSample("math/big.Int", *sampleInt, sampleInt.String(), "Int", "math/big.Int").pointerReceiver(),
	"big.Rat":   newSample("math/big.Rat", *sampleRat, sampleRat.RatString(), "Rat", "math/big.Rat").pointerReceiver(),
	"big.Float": newSample("math/big.Float", *sampleFloat, sampleFloat.Text('f', -1), "Float", "math/big.Float").pointerReceiver(),
	"uuid.UUID": newSample("github.com/google/uuid.UUID", sampleUUID, sampleUUID.String(), "UUID", "github.com/google/uuid.UUID"),
	"decimal.Decimal": newSample("github.com/shopspring/decimal.Decimal", sampleDecimal, sampleDecimal.String(),
		"Decimal", "github.com/shopspring/decimal.Decimal"),
	"netip.Addr":     newSample("net/netip.Addr", sampleAddr, sampleAddr.String(), "Addr", "net/netip.Addr").notSniffed(),
	"netip.Prefix":   newSample("net/netip.Prefix", samplePrefix, samplePrefix.String(), "Prefix", "net/netip.Prefix").notSniffed(),
	"netip.AddrPort": newSample("net/netip.AddrPort", sampleAP, sampleAP.String(), "AddrPort", "net/netip.AddrPort").notSniffed(),
}

// encodeShape writes the stream for spec, "sample|shape|first": the
// sample in the shape, encoded after the process has encoded the sample in
// the shape first, if first is not empty.
func encodeShape(w io.Writer, spec string) error {
	parts := strings.Split(spec, "|")
	s, ok := samples[parts[0]]
	if !ok || len(parts) != 3 {
		return fmt.Errorf("bad shape spec %q", spec)
	}
	if parts[2] != "" {
		if err := gob.NewEncoder(io.Discard).Encode(s.shape(parts[2])); err != nil {
			return err
		}
	}
	return gob.NewEncoder(w).Encode(s.shape(parts[1]))
}

// TestShapes encodes a value of each built-in type, with the real type, in
// every shape a program can give it, each in a fresh process, and checks
// what gob names it and how gobspect decodes it. The expectations spell out
// gob's naming, which docs/02-opaque-types.md documents:
//
//   - gob names an opaque type, with its bare type name ("Time"), only
//     when the value is not behind a pointer;
//   - gob describes a type once per process, so if a process first encodes
//     the type behind a top-level pointer or in an interface, it sends the
//     type unnamed for the rest of its life; a pointer field does no harm
//     (TestCompositeShapes covers maps, slices and arrays);
//   - an interface carries the gob.Register name, "*pkg.T" for a pointer;
//   - an unnamed blob is identified by its content, as a guess, except for
//     net/netip, whose blobs are too short to tell apart from other bytes.
func TestShapes(t *testing.T) {
	t.Parallel()
	for name, s := range samples {
		for _, first := range []string{"", pointerField, topLevelPointer, interfacePointer} {
			for _, shape := range shapes {
				spec := name + "|" + shape + "|" + first
				t.Run(spec, func(t *testing.T) {
					t.Parallel()
					if s.ptrOnly && (shape == topLevelValue || shape == interfaceValue) {
						t.Skip("gob cannot encode this value: its GobEncode has a pointer receiver")
					}
					if first == interfacePointer && shape == interfaceValue {
						t.Skip("gob cannot register a type both as a value and as a pointer")
					}
					ov, iface, ok := findOpaque(decodeOne(t, inChild(t, shapeEnv+"="+spec)), "")
					require.True(t, ok, "no opaque value")

					poisoned := first == topLevelPointer || first == interfacePointer
					wantWire := ""
					if !poisoned && (shape == valueField || shape == topLevelValue || shape == interfaceValue) {
						wantWire = s.wire
					}
					wantIface := ""
					switch shape {
					case interfaceValue:
						wantIface = s.iface
					case interfacePointer:
						wantIface = "*" + s.iface[strings.LastIndex(s.iface, "/")+1:]
					}
					named := wantWire != "" || wantIface != ""

					assert.Equal(t, wantWire, ov.TypeName, "wire name")
					assert.Equal(t, wantIface, iface, "interface name")
					assert.Empty(t, ov.DecodeErr)
					if !named && !s.sniffed {
						assert.Nil(t, ov.Decoded)
						assert.Empty(t, ov.DecodedBy)
						return
					}
					assert.Equal(t, s.want, ov.Decoded)
					assert.Equal(t, s.builtin, ov.DecodedBy)
					assert.Equal(t, !named, ov.Guessed, "guessed")
				})
			}
		}
	}
}

// TestCompositeShapes checks what gob names a value inside a map, slice or
// array, each in a fresh process. gob describes a map's key and value types,
// an array's element type and the element type of a slice of pointers
// without a name; only a slice of values passes its element type's name on.
// And since gob describes a type once per process, the first of these
// shapes a process encodes decides the name for the rest of its life, as a
// top-level pointer does: a value field encoded afterwards is unnamed too.
func TestCompositeShapes(t *testing.T) {
	t.Parallel()
	for name, s := range samples {
		wantWire := map[string]string{} // spec to the wire name it arrives with
		for _, shape := range compositeShapes {
			wantWire[name+"|"+shape+"|"] = ""
			wantWire[name+"|"+valueField+"|"+shape] = ""
		}
		wantWire[name+"|"+sliceElement+"|"] = s.wire
		wantWire[name+"|"+valueField+"|"+sliceElement] = s.wire
		for spec, wire := range wantWire {
			t.Run(spec, func(t *testing.T) {
				t.Parallel()
				if s.ptrOnly && (strings.Contains(spec, mapKey) || strings.Contains(spec, mapValue) || strings.Contains(spec, arrayElement)) {
					t.Skip("gob cannot encode this value in a map or an array: its GobEncode has a pointer receiver")
				}
				ov, iface, ok := findOpaque(decodeOne(t, inChild(t, shapeEnv+"="+spec)), "")
				require.True(t, ok, "no opaque value")
				assert.Equal(t, wire, ov.TypeName, "wire name")
				assert.Empty(t, iface)
				assert.Empty(t, ov.DecodeErr)
				if wire == "" && !s.sniffed {
					assert.Nil(t, ov.Decoded)
					return
				}
				assert.Equal(t, s.want, ov.Decoded)
				assert.Equal(t, s.builtin, ov.DecodedBy)
				assert.Equal(t, wire == "", ov.Guessed, "guessed")
			})
		}
	}
}
