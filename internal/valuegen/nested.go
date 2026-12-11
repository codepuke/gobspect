package valuegen

import (
	"math"

	"github.com/codepuke/gobspect"
)

// The builders below make deep values whose maps must be sorted by more
// than their keys. Comparing, keying, rendering and diffing them used to
// take time superlinear in their depth, because every level repeated the
// work of the levels below it. Each call returns a fresh tree that shares
// nothing with another, as two decoded values never do.

// TiedKeys returns a value nested depth levels deep through maps whose two
// keys are both NaN, so every map's entries tie on their keys and order by
// their values. It is what gob gives for
//
//	var v any = leaf
//	for i := range depth {
//		m := map[float64]any{}
//		m[math.NaN()] = v
//		m[math.NaN()] = i
//		v = m
//	}
func TiedKeys(depth int, leaf string) gobspect.Value {
	var v gobspect.Value = gobspect.InterfaceValue{TypeName: "string", Value: gobspect.StringValue{V: leaf}}
	for i := range depth {
		v = gobspect.InterfaceValue{TypeName: "map[float64]interface {}", Value: gobspect.MapValue{
			KeyType: "float64", ElemType: "interface", Entries: []gobspect.MapEntry{
				{Key: gobspect.FloatValue{V: math.NaN()}, Value: v},
				{Key: gobspect.FloatValue{V: math.NaN()}, Value: gobspect.InterfaceValue{
					TypeName: "int", Value: gobspect.IntValue{V: int64(i)}}},
			}}}
	}
	return v
}

// CompositeKeys returns a value nested depth levels deep through map keys:
// each level is a Node struct whose map holds the next level as one key and
// a small Node as another, so the map sorts by comparing composite keys and
// its keys render on many lines. It is what gob gives for a chain of
//
//	type Node struct {
//		M map[*Node]int
//		N int
//		S string
//	}
//
// since gob sends a pointer as the value it points to.
func CompositeKeys(depth int, leaf string) gobspect.Value {
	v := gobspect.StructValue{TypeName: "Node", Fields: []gobspect.Field{{Name: "S", Value: gobspect.StringValue{V: leaf}}}}
	for i := range depth {
		small := gobspect.StructValue{TypeName: "Node", Fields: []gobspect.Field{{Name: "N", Value: gobspect.IntValue{V: int64(i)}}}}
		v = gobspect.StructValue{TypeName: "Node", Fields: []gobspect.Field{
			{Name: "M", Value: gobspect.MapValue{KeyType: "Node", ElemType: "int", Entries: []gobspect.MapEntry{
				{Key: small, Value: gobspect.IntValue{V: 2}},
				{Key: v, Value: gobspect.IntValue{V: 1}},
			}}},
			{Name: "N", Value: gobspect.IntValue{V: int64(i)}},
		}}
	}
	return v
}
