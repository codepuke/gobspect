package decompress_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/ulikunitz/xz/lzma"

	"github.com/codepuke/gobspect/decompress"
)

// LZMA2 dictionary size codes, as an xz block header stores them: code n
// declares (2 | n&1) << (n/2 + 11) bytes, and 40 declares 4 GiB - 1.
const (
	dictCode64MiB = 28
	dictCode96MiB = 29
	dictCode4GiB  = 40
)

// xzWithDictCode compresses each chunk as an xz stream of its own, patches
// the stream's block header to declare the dictionary size code, and returns
// the streams concatenated. It writes what a hostile or careless encoder
// could: the content needs no more than a tiny dictionary, whatever the
// header claims.
func xzWithDictCode(t testing.TB, code byte, chunks ...[]byte) []byte {
	t.Helper()
	var out []byte
	for _, chunk := range chunks {
		stream := xzBytes(t, chunk)
		patchXzDictCode(t, stream, code)
		out = append(out, stream...)
	}
	return out
}

// patchXzDictCode rewrites, in place, the dictionary size code of the
// LZMA2 filter in the first block header of the xz stream, and recomputes
// the header's CRC32.
func patchXzDictCode(t testing.TB, stream []byte, code byte) {
	t.Helper()
	const streamHeaderLen = 12
	require.Greater(t, len(stream), streamHeaderLen+1)
	start := streamHeaderLen
	size := (int(stream[start]) + 1) * 4
	hdr := stream[start : start+size]

	vli := func(i int) int { // skips a multibyte integer, returning the next index
		for hdr[i]&0x80 != 0 {
			i++
		}
		return i + 1
	}
	flags := hdr[1]
	i := 2
	if flags&0x40 != 0 { // compressed size present
		i = vli(i)
	}
	if flags&0x80 != 0 { // uncompressed size present
		i = vli(i)
	}
	require.Equal(t, byte(0x21), hdr[i], "the first filter must be LZMA2")
	require.Equal(t, byte(0x01), hdr[i+1], "LZMA2 has one property byte")
	hdr[i+2] = code
	binary.LittleEndian.PutUint32(hdr[size-4:], crc32.ChecksumIEEE(hdr[:size-4]))
}

// allocatedBy returns the bytes the process allocated while f ran. The
// tests that use it must not run in parallel.
func allocatedBy(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// readAll decompresses data, returning the content and the first error.
func readAll(data []byte) ([]byte, error) {
	r, err := decompress.Reader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(r)
}

// TestReaderXzDictionaryOverCapRefused verifies that an xz block declaring a
// dictionary larger than the 64 MiB cap is refused before any of it is
// allocated, however little content the block holds, with an error that
// says how to read the file anyway.
func TestReaderXzDictionaryOverCapRefused(t *testing.T) {
	tests := []struct {
		name    string
		code    byte
		wantErr string
	}{
		{
			name: "4 GiB", code: dictCode4GiB,
			wantErr: "xz: block needs a 4294967295-byte dictionary, over the 64 MiB limit; decompress with xz -d first",
		},
		{
			name: "96 MiB, just over the cap", code: dictCode96MiB,
			wantErr: "xz: block needs a 100663296-byte dictionary, over the 64 MiB limit; decompress with xz -d first",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := xzWithDictCode(t, tt.code, []byte("x"))
			var err error
			allocated := allocatedBy(func() { _, err = readAll(data) })

			require.Error(t, err)
			assert.Equal(t, tt.wantErr, err.Error(), "the error says what to do, in the file's terms")
			_, ok := errors.AsType[*lzma.ErrDictSize](err)
			assert.True(t, ok, "the error must still wrap *lzma.ErrDictSize, got %T", err)
			assert.Less(t, allocated, uint64(1<<20), "refusing the block must not allocate its dictionary")
		})
	}
}

// TestReaderXzDictionaryAtCap verifies that blocks declaring the largest
// dictionary any xz preset uses, 64 MiB, decode, and cost only what their
// content needs: the dictionary grows with the data, not with the header.
func TestReaderXzDictionaryAtCap(t *testing.T) {
	chunks := make([][]byte, 10)
	var want []byte
	for i := range chunks {
		chunks[i] = []byte{'a' + byte(i)}
		want = append(want, chunks[i]...)
	}
	data := xzWithDictCode(t, dictCode64MiB, chunks...)

	var got []byte
	var err error
	allocated := allocatedBy(func() { got, err = readAll(data) })

	require.NoError(t, err)
	assert.Equal(t, want, got)
	assert.Less(t, allocated, uint64(4<<20), "ten tiny blocks must not each allocate a 64 MiB dictionary")
}
