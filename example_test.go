package gobspect_test

// Runnable examples for the gobspect API. Each example hosts one snippet
// region consumed by the documentation site.

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"fmt"
	"log"
	"time"

	gobspect "github.com/codepuke/gobspect"
)

// Example_streamValues demonstrates the core decoding loop: stream a gob
// payload and print each decoded value.
func Example_streamValues() {
	// snippet:start stream-values
	// Encode two values the usual way.
	type User struct {
		Name string
		Age  int
	}
	var buf bytes.Buffer
	enc := gob.NewEncoder(&buf)
	enc.Encode(User{Name: "alice", Age: 30})
	enc.Encode(User{Name: "bob", Age: 25})

	// Decode the stream without the original type.
	ins := gobspect.New()
	for v, err := range ins.Stream(&buf).Values() {
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(gobspect.Format(v))
	}
	// snippet:end

	// Output:
	// User{
	//   Name: "alice"
	//   Age: 30
	// }
	// User{
	//   Name: "bob"
	//   Age: 25
	// }
}

// Example_streamTypes demonstrates reading the type definitions collected
// while decoding a stream.
func Example_streamTypes() {
	// snippet:start stream-types
	type Point struct {
		X, Y int
	}
	var buf bytes.Buffer
	gob.NewEncoder(&buf).Encode(Point{X: 1, Y: 2})

	ins := gobspect.New()
	s := ins.Stream(&buf)
	if _, err := s.Collect(); err != nil {
		log.Fatal(err)
	}

	// s.Types() now holds every type definition the stream declared.
	for _, ti := range s.Types() {
		fmt.Printf("%s (%s)\n", ti.Name, ti.Kind)
		for _, f := range ti.Fields {
			fmt.Printf("  field %s\n", f.Name)
		}
	}
	// snippet:end

	// Output:
	// Point (struct)
	//   field X
	//   field Y
}

// Example_schemaExtract demonstrates extracting a Go-like schema from a
// stream without keeping the decoded values.
func Example_schemaExtract() {
	// snippet:start schema-extract
	type Customer struct {
		Name string
	}
	type Order struct {
		ID       int
		Customer Customer
		Tags     []string
	}
	var buf bytes.Buffer
	gob.NewEncoder(&buf).Encode(Order{
		ID:       7,
		Customer: Customer{Name: "alice"},
		Tags:     []string{"rush"},
	})

	ins := gobspect.New()
	schema, err := ins.Stream(&buf).Schema()
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(schema.String())
	// snippet:end

	// Output:
	// type Customer struct {
	//   Name  string
	// }
	//
	// type Order struct {
	//   ID        int
	//   Customer  Customer
	//   Tags      []string
	// }
}

// Example_formatOptions demonstrates adjusting Format output with options.
func Example_formatOptions() {
	// snippet:start format-options
	type Blob struct {
		Name string
		Data []byte
	}
	var buf bytes.Buffer
	gob.NewEncoder(&buf).Encode(Blob{Name: "img", Data: []byte{0xde, 0xad, 0xbe, 0xef}})

	ins := gobspect.New()
	values, err := ins.Stream(&buf).Collect()
	if err != nil {
		log.Fatal(err)
	}
	v := values[0]

	// Default rendering.
	fmt.Println(gobspect.Format(v))

	// Wider indentation and base64-encoded byte slices.
	fmt.Println(gobspect.Format(v,
		gobspect.WithIndent("    "),
		gobspect.WithBytesFormat(gobspect.BytesBase64),
	))

	// Go-literal byte rendering.
	fmt.Println(gobspect.Format(v, gobspect.WithBytesFormat(gobspect.BytesLiteral)))
	// snippet:end

	// Output:
	// Blob{
	//   Name: "img"
	//   Data: deadbeef
	// }
	// Blob{
	//     Name: "img"
	//     Data: 3q2+7w==
	// }
	// Blob{
	//   Name: "img"
	//   Data: []byte{0xde, 0xad, 0xbe, 0xef}
	// }
}

// Example_redactOutput demonstrates hiding sensitive fields in formatted
// output by field name and by type name.
func Example_redactOutput() {
	// snippet:start redact-output
	type Login struct {
		Username string
		Password string
	}
	var buf bytes.Buffer
	gob.NewEncoder(&buf).Encode(Login{Username: "alice", Password: "hunter2"})

	ins := gobspect.New()
	values, err := ins.Stream(&buf).Collect()
	if err != nil {
		log.Fatal(err)
	}

	// Redact by field or map-key name.
	fmt.Println(gobspect.Format(values[0],
		gobspect.WithRedactKeys(gobspect.RedactConfig{Keys: []string{"Password"}}),
	))

	// Redact every value of a named type.
	fmt.Println(gobspect.Format(values[0],
		gobspect.WithRedactTypes(gobspect.RedactTypesConfig{Types: []string{"Login"}, TextLength: 3}),
	))
	// snippet:end

	// Output:
	// Login{
	//   Username: "alice"
	//   Password: *********
	// }
	// ***
}

// Example_toJSON demonstrates converting a decoded value to JSON.
func Example_toJSON() {
	// snippet:start to-json
	type Point struct {
		X, Y int
	}
	var buf bytes.Buffer
	gob.NewEncoder(&buf).Encode(Point{X: 3, Y: 7})

	ins := gobspect.New()
	values, err := ins.Stream(&buf).Collect()
	if err != nil {
		log.Fatal(err)
	}

	// Type IDs are scoped to the stream that produced the value; zero the
	// ID here so the JSON is reproducible.
	sv := values[0].(gobspect.StructValue)
	sv.GobTypeID = 0

	b, err := gobspect.ToJSONIndent(sv, "", "  ")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(string(b))
	// snippet:end

	// Output:
	// {
	//   "fields": [
	//     {
	//       "name": "X",
	//       "value": {
	//         "kind": "int",
	//         "v": 3
	//       }
	//     },
	//     {
	//       "name": "Y",
	//       "value": {
	//         "kind": "int",
	//         "v": 7
	//       }
	//     }
	//   ],
	//   "kind": "struct",
	//   "typeId": 0,
	//   "typeName": "Point"
	// }
}

// sessionToken is a GobEncoder type whose blob gobspect cannot decode on its
// own; Example_registerDecoder registers a custom decoder for it.
type sessionToken struct{ payload []byte }

func (t sessionToken) GobEncode() ([]byte, error) { return t.payload, nil }
func (t *sessionToken) GobDecode(b []byte) error {
	t.payload = append([]byte(nil), b...)
	return nil
}

// Example_registerDecoder demonstrates registering a custom decoder for an
// opaque GobEncoder type.
func Example_registerDecoder() {
	// snippet:start register-decoder
	// sessionToken implements GobEncoder; wrap it in an interface field so
	// the name it is registered under travels on the wire.
	type Envelope struct{ Token any }
	gob.RegisterName("myapp.sessionToken", sessionToken{})

	var buf bytes.Buffer
	gob.NewEncoder(&buf).Encode(Envelope{Token: sessionToken{payload: []byte("tok-12345")}})

	// Register the decoder under the gob.Register name. A decoder should
	// reject bytes it does not recognize, so they fall through to the next.
	ins := gobspect.New(gobspect.WithDecoder("myapp.sessionToken",
		func(info gobspect.OpaqueInfo, data []byte) (any, error) {
			if !bytes.HasPrefix(data, []byte("tok-")) {
				return nil, fmt.Errorf("%s: not a session token", info.InterfaceName)
			}
			return "session:" + string(data), nil
		}))

	values, err := ins.Stream(&buf).Collect()
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(gobspect.Format(values[0]))
	// snippet:end

	// Output:
	// Envelope{
	//   Token: (myapp.sessionToken) session:tok-12345
	// }
}

// authToken is a GobEncoder type that Example_decoderFunc decodes: "sess",
// a creation time in Unix seconds, big-endian, and a 12-byte ID.
type authToken struct{ raw []byte }

func (t authToken) GobEncode() ([]byte, error) { return t.raw, nil }
func (t *authToken) GobDecode(b []byte) error {
	t.raw = append([]byte(nil), b...)
	return nil
}

// Example_decoderFunc demonstrates a decoder that validates its input and
// is registered both by name and for unnamed blobs.
func Example_decoderFunc() {
	gob.RegisterName("myapp/auth.Session", authToken{})
	raw := append([]byte("sess"), binary.BigEndian.AppendUint64(nil, 1717243200)...)
	raw = append(raw, "0123456789ab"...)

	// A pointer field arrives unnamed; an interface value carries the name
	// it was registered under.
	type Login struct {
		Token *authToken
		Extra any
	}
	var buf bytes.Buffer
	gob.NewEncoder(&buf).Encode(Login{Token: &authToken{raw}, Extra: authToken{raw}})

	// snippet:start decoder-func
	// decodeSession accepts only the 24-byte blobs a session encodes to, so
	// anything else falls through to the next decoder.
	decodeSession := func(info gobspect.OpaqueInfo, raw []byte) (any, error) {
		if len(raw) != 24 || !bytes.HasPrefix(raw, []byte("sess")) {
			return nil, fmt.Errorf("not a session: %d bytes", len(raw))
		}
		created := time.Unix(int64(binary.BigEndian.Uint64(raw[4:12])), 0).UTC()
		return fmt.Sprintf("session %x created %s", raw[12:], created.Format(time.RFC3339)), nil
	}

	ins := gobspect.New(
		// By name: the gob.Register name of an interface value, or a bare wire name.
		gobspect.WithDecoder("myapp/auth.Session", decodeSession),
		// For blobs gob sends unnamed, such as pointers.
		gobspect.WithUnnamedDecoder(decodeSession),
	)
	// snippet:end

	values, err := ins.Stream(&buf).Collect()
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(gobspect.Format(values[0]))

	// Output:
	// Login{
	//   Token: session 303132333435363738396162 created 2024-06-01T12:00:00Z
	//   Extra: (myapp/auth.Session) session 303132333435363738396162 created 2024-06-01T12:00:00Z
	// }
}
