package gobspect_test

// Tests that hold README.md's code samples to the current API where no
// runnable Example in example_test.go already covers them.

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"fmt"
	"testing"
	"time"

	gobspect "github.com/codepuke/gobspect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// --- Register a custom opaque decoder ---------------------------------------

// snippet:start gobencoder-type
type customToken struct{ payload []byte }

func (c customToken) GobEncode() ([]byte, error) { return c.payload, nil }
func (c *customToken) GobDecode(b []byte) error {
	c.payload = append([]byte(nil), b...)
	return nil
}

// snippet:end

// Wrap in a struct with an interface field so the type name is transmitted.
type tokenHolder struct{ Token any }

func init() { gob.RegisterName("myapp/auth.SessionToken", customToken{}) }

// TestREADME_CustomOpaqueDecoder runs the decoder from README.md's "Register
// a custom opaque decoder" section, registered under the gob.Register name
// the value travels with.
func TestREADME_CustomOpaqueDecoder(t *testing.T) {
	created := time.Date(2024, 3, 14, 15, 9, 26, 0, time.UTC)
	raw := binary.BigEndian.AppendUint64(nil, uint64(created.Unix()))
	raw = append(raw, 0xca, 0xfe)
	var buf bytes.Buffer
	require.NoError(t, gob.NewEncoder(&buf).Encode(tokenHolder{Token: customToken{payload: raw}}))

	ins := gobspect.New(gobspect.WithDecoder("myapp/auth.SessionToken",
		func(info gobspect.OpaqueInfo, raw []byte) (any, error) {
			if len(raw) < 8 {
				return nil, errors.New("session token too short")
			}
			created := time.Unix(int64(binary.BigEndian.Uint64(raw[:8])), 0).UTC()
			return fmt.Sprintf("token %x created %s", raw[8:], created.Format(time.RFC3339)), nil
		}))

	values, err := ins.Stream(&buf).Collect()
	require.NoError(t, err)
	require.Len(t, values, 1)

	token := gobspect.Unwrap(values[0].(gobspect.StructValue).Fields[0].Value).(gobspect.OpaqueValue)
	assert.Equal(t, "token cafe created 2024-03-14T15:09:26Z", token.Decoded)
	assert.Equal(t, "myapp/auth.SessionToken", token.DecodedBy)
	assert.Contains(t, gobspect.Format(values[0]), "token cafe created 2024-03-14T15:09:26Z")
}
