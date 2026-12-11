// Package jsoncheck validates JSON documents of any nesting depth. The
// encoding/json scanner stops at 10000 levels, and gobspect.ToJSON output for
// a value near the decoder's depth limit nests about three times that, so
// the tests check such output with this package instead.
package jsoncheck

import (
	"encoding/json"
	"strings"
)

// Valid reports whether b is exactly one valid JSON value. It is json.Valid
// without the 10000-level nesting limit, which gobspect.ToJSON output for a
// deeply nested value exceeds: it checks brackets, commas and colons with an
// explicit stack, and hands each string, number and literal to json.Valid.
func Valid(b []byte) bool {
	const (
		wantValue = iota // a value; or the close of a just-opened array
		wantKey          // a key; or the close of a just-opened object
		wantNext         // a comma, or the close of the enclosing container
	)
	var stack []byte
	state, justOpened := wantValue, false
	i := 0
	skip := func() {
		for i < len(b) && strings.IndexByte(" \t\r\n", b[i]) >= 0 {
			i++
		}
	}
	scalar := func() bool {
		start := i
		if i < len(b) && b[i] == '"' {
			for i++; i < len(b) && b[i] != '"'; i++ {
				if b[i] == '\\' {
					i++
				}
			}
			i++
		} else {
			for i < len(b) && strings.IndexByte(",]} \t\r\n", b[i]) < 0 {
				i++
			}
		}
		return i <= len(b) && i > start && json.Valid(b[start:i])
	}
	for {
		skip()
		if state == wantNext && len(stack) == 0 {
			return i == len(b)
		}
		if i >= len(b) {
			return false
		}
		c := b[i]
		switch {
		case state == wantNext && c == ',':
			i++
			state, justOpened = wantValue, false
			if stack[len(stack)-1] == '{' {
				state = wantKey
			}
		case (state == wantNext || justOpened) && (c == ']' || c == '}'):
			if stack[len(stack)-1] != c-2 { // '[' is ']'-2, '{' is '}'-2
				return false
			}
			stack = stack[:len(stack)-1]
			i++
			state, justOpened = wantNext, false
		case state == wantValue && (c == '[' || c == '{'):
			stack = append(stack, c)
			i++
			state, justOpened = wantValue, true
			if c == '{' {
				state = wantKey
			}
		case state == wantValue:
			if !scalar() {
				return false
			}
			state, justOpened = wantNext, false
		case state == wantKey && c == '"':
			if !scalar() {
				return false
			}
			skip()
			if i >= len(b) || b[i] != ':' {
				return false
			}
			i++
			state, justOpened = wantValue, false
		default:
			return false
		}
	}
}
