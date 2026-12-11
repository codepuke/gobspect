package gq

import "github.com/codepuke/gobspect"

// ToNumericForTest exposes toNumeric for white-box tests that need to feed
// hand-built Value trees (e.g. nested interface wrappers) into the numeric
// coercion directly. exact is the integer value in decimal when isInt is
// true, and empty otherwise.
func ToNumericForTest(v gobspect.Value) (exact string, f float64, isInt, ok bool) {
	i, f, isInt, ok := toNumeric(v)
	if isInt {
		exact = i.bigInt().String()
	}
	return exact, f, isInt, ok
}

// FormatFloatForTest exposes formatFloat so its int64 fast-path bounds can be
// pinned directly.
var FormatFloatForTest = formatFloat
