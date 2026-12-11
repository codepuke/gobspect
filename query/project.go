package query

import (
	"github.com/codepuke/gobspect"
)

// ProjectionTypeName is the TypeName sentinel set on StructValues produced by
// a projection segment ("A,B"). The tabular printer uses this to bypass
// heterogeneous-type checking, since projections intentionally unify fields
// from disparate source types into a uniform synthetic struct.
const ProjectionTypeName = "gobspect:projection"

// buildProjection constructs a synthetic StructValue with one field per
// column. It works on StructValue (lookup by field name) and MapValue (lookup
// by string key). A column whose path misses is filled with NilValue so that
// every projected row has the same shape for downstream formatters.
//
// A column path such as "Address/Zip" walks to the Address field and then
// to Zip within it; the column is named after the last component ("Zip").
// Interface wrappers are unwrapped before every step and on the resolved
// value, exactly as in ordinary navigation.
//
// The returned StructValue carries TypeName == ProjectionTypeName. It
// returns false if v is not a StructValue or MapValue.
func buildProjection(v gobspect.Value, cols []projCol) (gobspect.Value, bool) {
	switch v.(type) {
	case gobspect.StructValue, gobspect.MapValue:
	default:
		return nil, false
	}
	out := make([]gobspect.Field, len(cols))
	for i, c := range cols {
		out[i] = gobspect.Field{Name: c.name(), Value: resolveColumn(v, c.path)}
	}
	return gobspect.StructValue{TypeName: ProjectionTypeName, Fields: out}, true
}

// resolveColumn follows a column path from v, returning NilValue if any step
// misses.
func resolveColumn(v gobspect.Value, path []string) gobspect.Value {
	cur := v
	for _, name := range path {
		next, _, ok := stepField(gobspect.Unwrap(cur), name)
		if !ok {
			return gobspect.NilValue{}
		}
		cur = next
	}
	return gobspect.Unwrap(cur)
}
