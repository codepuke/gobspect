package query

import (
	"strconv"

	"github.com/codepuke/gobspect"
)

// KeysPath returns the navigable keys at the node resolved by p against root.
//   - StructValue: field names in declaration order.
//   - SliceValue/ArrayValue: index strings ("0", "1", …).
//   - MapValue: string-coerced keys (StringValue keys, unwrapping any
//     InterfaceValue wrapper first). Returns (nil, false) if the map is
//     non-empty but has no string-typed keys.
//   - InterfaceValue: unwrapped before dispatch.
//   - Scalar, OpaqueValue, NilValue: returns (nil, false).
//
// Returns (nil, false) if the path does not resolve.
func KeysPath(root gobspect.Value, p Path) ([]string, bool) {
	v, ok := GetPath(root, p)
	if !ok {
		return nil, false
	}
	return keysOf(v)
}

// Keys returns the navigable keys at the node resolved by expr against root.
// Returns (nil, false) if the path does not resolve, or if the node is a
// type that cannot be navigated by key (e.g. a scalar or a map with no string
// keys). It panics if expr is syntactically invalid (see [Get]).
func Keys(root gobspect.Value, expr string) ([]string, bool) {
	return KeysPath(root, mustParse("query.Keys", expr))
}

// keysOf returns the navigable keys of v, unwrapping InterfaceValue first:
// a struct's field names, a slice's or array's indices, or a map's string
// keys. Scalars, opaques and nil have none, and neither does a non-empty
// map without a string key.
func keysOf(v gobspect.Value) ([]string, bool) {
	v = gobspect.Unwrap(v)
	if v == nil || !v.Kind().IsComposite() {
		return nil, false
	}
	keys := []string{}
	n := 0 // keys and map entries seen
	for st, c := range gobspect.Children(v) {
		switch st.Kind {
		case gobspect.StepField:
			keys = append(keys, st.Name)
		case gobspect.StepIndex:
			keys = append(keys, strconv.Itoa(st.Index))
		case gobspect.StepMapKey:
			if k, ok := keyString(c); ok {
				keys = append(keys, k)
			}
		default:
			continue // a map value
		}
		n++
	}
	if len(keys) == 0 && n > 0 {
		return nil, false
	}
	return keys, true
}
