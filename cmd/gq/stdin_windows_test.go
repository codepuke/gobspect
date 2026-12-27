//go:build windows

package main

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestWaitsForTypingConsole verifies that a console counts as waiting for
// typing on Windows, while NUL reads as an empty stream. Stat cannot tell
// them apart: both are character devices without file IDs, so os.SameFile
// reports a console to be NUL.
func TestWaitsForTypingConsole(t *testing.T) {
	con, err := os.Open("CONIN$")
	if err != nil {
		t.Skipf("no console to open: %v", err)
	}
	t.Cleanup(func() { con.Close() })
	assert.True(t, waitsForTyping(con), "a console must count as a terminal")

	null, err := os.Open(os.DevNull)
	require.NoError(t, err)
	t.Cleanup(func() { null.Close() })
	assert.False(t, waitsForTyping(null), "NUL reads as an empty stream")
}
