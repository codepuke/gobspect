package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"testing"

	"github.com/codepuke/gobspect"
	"github.com/stretchr/testify/require"
)

// gob numbers types and caches their names for the whole process, so tests
// that depend on either run their encoding in a fresh copy of the test
// binary, selected by one of these environment variables.
const (
	shapeEnv    = "GOBSPECT_GEN_SHAPE"    // encode one shape to stdout
	fixturesEnv = "GOBSPECT_GEN_FIXTURES" // write the fixtures to this directory
	floatsEnv   = "GOBSPECT_GEN_FLOATS"   // encode random big.Floats from this seed to stdout
)

func TestMain(m *testing.M) {
	var err error
	switch {
	case os.Getenv(shapeEnv) != "":
		err = encodeShape(os.Stdout, os.Getenv(shapeEnv))
	case os.Getenv(fixturesEnv) != "":
		err = generate(os.Getenv(fixturesEnv))
	case os.Getenv(floatsEnv) != "":
		err = encodeFloats(os.Stdout, os.Getenv(floatsEnv))
	default:
		os.Exit(m.Run())
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	os.Exit(0)
}

// inChild runs the test binary with env set and returns its standard output.
func inChild(t *testing.T, env string) []byte {
	t.Helper()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), env)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	require.NoError(t, err, "child %s: %s", env, stderr.String())
	return out
}

// decodeOne decodes a stream holding one value.
func decodeOne(t *testing.T, data []byte) gobspect.Value {
	t.Helper()
	vals, err := gobspect.New().Stream(bytes.NewReader(data)).Collect()
	require.NoError(t, err)
	require.Len(t, vals, 1)
	return vals[0]
}

// findOpaque returns the first opaque value in v and the name of the
// interface that holds it directly, if any.
func findOpaque(v gobspect.Value, iface string) (gobspect.OpaqueValue, string, bool) {
	switch v := v.(type) {
	case gobspect.OpaqueValue:
		return v, iface, true
	case gobspect.InterfaceValue:
		return findOpaque(v.Value, v.TypeName)
	case gobspect.StructValue:
		for _, f := range v.Fields {
			if ov, name, ok := findOpaque(f.Value, ""); ok {
				return ov, name, true
			}
		}
	case gobspect.MapValue:
		for _, e := range v.Entries {
			if ov, name, ok := findOpaque(e.Key, ""); ok {
				return ov, name, true
			}
			if ov, name, ok := findOpaque(e.Value, ""); ok {
				return ov, name, true
			}
		}
	case gobspect.SliceValue:
		return findOpaqueIn(v.Elems)
	case gobspect.ArrayValue:
		return findOpaqueIn(v.Elems)
	}
	return gobspect.OpaqueValue{}, "", false
}

// findOpaqueIn is findOpaque for the elements of a slice or array.
func findOpaqueIn(elems []gobspect.Value) (gobspect.OpaqueValue, string, bool) {
	for _, e := range elems {
		if ov, name, ok := findOpaque(e, ""); ok {
			return ov, name, true
		}
	}
	return gobspect.OpaqueValue{}, "", false
}

// TestFixturesAreCurrent regenerates the fixtures and requires them to match
// the checked-in files byte for byte: the generator is deterministic, and
// the fixtures are what it writes.
func TestFixturesAreCurrent(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	inChild(t, fixturesEnv+"="+dir)
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, f := range files {
		got, err := os.ReadFile(dir + "/" + f.Name())
		require.NoError(t, err)
		want, err := os.ReadFile("../" + f.Name())
		require.NoError(t, err)
		require.True(t, bytes.Equal(want, got), "%s is stale: run go generate in the repository root", f.Name())
	}
}
