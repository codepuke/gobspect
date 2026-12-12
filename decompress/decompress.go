// Package decompress transparently decompresses a stream by sniffing its
// leading magic bytes. It exists so every gobspect frontend — the gq command,
// MCP servers, library consumers — recognizes the same compression formats
// the same way: by content, never by file extension.
//
// Recognized formats: gzip, zstd, xz, bzip2, and zip. Anything else passes
// through unchanged, so wrapping an uncompressed gob stream is harmless.
//
// An xz block declares the dictionary its decoder needs, and that size is a
// ceiling: the decoder's buffer grows with the content, not with the header.
// Reader refuses a block that declares more than 64 MiB, the dictionary of
// xz -9 and so of every preset, with an error naming both sizes. To read a
// file made with a larger custom dictionary, decompress it with xz -d first.
//
// The format set is fixed deliberately. A registration hook would be unusable
// from prebuilt binaries like gq, and a library consumer needing an exotic
// format can wrap their own decompressor around the reader before handing it
// to gobspect.
package decompress

import (
	"archive/zip"
	"bufio"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"errors"
	"fmt"
	"io"

	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
)

// Magic byte prefixes for the recognized formats.
var (
	magicGzip     = []byte{0x1f, 0x8b}
	magicZstd     = []byte{0x28, 0xb5, 0x2f, 0xfd}
	magicXz       = []byte{0xfd, '7', 'z', 'X', 'Z', 0x00}
	magicBzip2    = []byte("BZh")
	magicZip      = []byte("PK\x03\x04")
	magicZipEmpty = []byte("PK\x05\x06") // empty archive: recognized to reject clearly
)

// maxMagicLen is the longest prefix any recognized format needs (xz, 6 bytes).
const maxMagicLen = 6

// maxXzDict is the largest dictionary an xz block may declare: 64 MiB, the
// dictionary of xz -9, which covers every preset. The decoder's buffer
// starts small and doubles as content arrives, up to the declared size, so
// a block costs memory in proportion to what it produces, at most about 1.5
// times this cap during the last doubling.
const maxXzDict = 64 << 20

// DefaultMaxZipSize is the default cap on how many bytes of a zip archive
// [Reader] buffers in memory: 1 GiB. See [WithMaxZipSize].
const DefaultMaxZipSize int64 = 1 << 30

// ErrZipTooLarge is wrapped into the error [Reader] returns when a zip
// archive that must be buffered is larger than the [WithMaxZipSize] cap.
var ErrZipTooLarge = errors.New("zip archive exceeds the buffering limit")

// Option configures [Reader].
type Option func(*config)

type config struct {
	maxZipSize int64
}

// WithMaxZipSize caps how many bytes of a zip archive Reader buffers in
// memory; a larger archive fails with an error matching [ErrZipTooLarge]
// instead of exhausting memory. The default is [DefaultMaxZipSize]; n <= 0
// removes the cap. The cap only matters when the archive has to be buffered
// (see [Reader]); it bounds the compressed archive, not the decompressed
// stream, which gobspect.WithReadLimit bounds.
func WithMaxZipSize(n int64) Option {
	return func(c *config) { c.maxZipSize = n }
}

// Reader sniffs r's leading magic bytes and returns a reader over the
// decompressed content. Unrecognized content — including input shorter than
// the magics — passes through unchanged. Detection is content-based only: a
// gzipped stream is decompressed no matter what any filename said, and a
// misleading extension cannot cause a wrong codec. A single compression layer
// is removed; nested layers (a gzipped zip, say) are not recursed into.
//
// A zip archive must contain exactly one file entry, which becomes the
// stream. archive/zip needs random access, because the archive directory
// lives at the end. When r is an [io.ReaderAt] and [io.Seeker] that can
// report its position, such as a regular *os.File, the archive is read in
// place from r's current offset to its end. Otherwise, as with a pipe on
// stdin, the archive is buffered in memory, up to the [WithMaxZipSize] cap.
// For the decompressed side, use gobspect.WithReadLimit.
//
// Close releases decompressor resources. It does not close r: the caller
// owns the underlying reader's lifetime, consistent with Inspector.Stream.
func Reader(r io.Reader, opts ...Option) (io.ReadCloser, error) {
	cfg := config{maxZipSize: DefaultMaxZipSize}
	for _, o := range opts {
		o(&cfg)
	}

	// Note where a seekable source starts before sniffing consumes it, so a
	// zip archive can be read in place instead of buffered.
	start := int64(-1)
	if sk, ok := r.(io.Seeker); ok {
		if pos, err := sk.Seek(0, io.SeekCurrent); err == nil {
			start = pos
		}
	}

	br := bufio.NewReader(r)
	// A short peek is not an error: input smaller than the longest magic is
	// by definition unrecognized and passes through. Read errors surface on
	// the first downstream Read with the decoder's own context.
	head, _ := br.Peek(maxMagicLen)

	switch {
	case bytes.HasPrefix(head, magicGzip):
		gz, err := gzip.NewReader(br)
		if err != nil {
			return nil, fmt.Errorf("opening gzip stream: %w", err)
		}
		return readCloser{r: gz, closers: []io.Closer{gz}}, nil

	case bytes.HasPrefix(head, magicZstd):
		zr, err := zstd.NewReader(br)
		if err != nil {
			return nil, fmt.Errorf("opening zstd stream: %w", err)
		}
		return readCloser{r: zr, closers: []io.Closer{zstdCloser{zr}}}, nil

	case bytes.HasPrefix(head, magicXz):
		xr, err := xz.ReaderConfig{DictCap: maxXzDict}.NewReader(br)
		if err != nil {
			return nil, fmt.Errorf("opening xz stream: %w", err)
		}
		return io.NopCloser(xr), nil

	case bytes.HasPrefix(head, magicBzip2):
		return io.NopCloser(bzip2.NewReader(br)), nil

	case bytes.HasPrefix(head, magicZip), bytes.HasPrefix(head, magicZipEmpty):
		if ra, ok := r.(io.ReaderAt); ok && start >= 0 {
			if end, err := r.(io.Seeker).Seek(0, io.SeekEnd); err == nil {
				return zipEntry(ra, start, end-start)
			}
		}
		return bufferedZipEntry(br, cfg.maxZipSize)

	default:
		return io.NopCloser(br), nil
	}
}

// bufferedZipEntry buffers at most maxSize bytes of the archive (no cap when
// maxSize <= 0) and returns a reader over its single file entry.
func bufferedZipEntry(r io.Reader, maxSize int64) (io.ReadCloser, error) {
	if maxSize > 0 {
		r = io.LimitReader(r, maxSize+1) // one extra byte detects overflow
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("reading zip archive: %w", err)
	}
	if maxSize > 0 && int64(len(data)) > maxSize {
		return nil, fmt.Errorf("%w of %d bytes", ErrZipTooLarge, maxSize)
	}
	return zipEntry(bytes.NewReader(data), 0, int64(len(data)))
}

// zipEntry returns a reader over the single file entry of the size-byte
// archive that starts at offset off in ra.
func zipEntry(ra io.ReaderAt, off, size int64) (io.ReadCloser, error) {
	zr, err := zip.NewReader(io.NewSectionReader(ra, off, size), size)
	if err != nil {
		return nil, fmt.Errorf("opening zip archive: %w", err)
	}
	var entries []*zip.File
	for _, e := range zr.File {
		if !e.FileInfo().IsDir() {
			entries = append(entries, e)
		}
	}
	if len(entries) != 1 {
		return nil, fmt.Errorf("zip archive must contain exactly one file, got %d", len(entries))
	}
	rc, err := entries[0].Open()
	if err != nil {
		return nil, fmt.Errorf("opening zip entry %q: %w", entries[0].Name, err)
	}
	return rc, nil
}

// readCloser pairs a reader with the closers that release its decompressor
// state. The underlying source reader is deliberately absent from closers.
type readCloser struct {
	r       io.Reader
	closers []io.Closer
}

func (c readCloser) Read(p []byte) (int, error) { return c.r.Read(p) }

func (c readCloser) Close() error {
	var first error
	for _, cl := range c.closers {
		if err := cl.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// zstdCloser adapts *zstd.Decoder, whose Close returns nothing, to io.Closer.
type zstdCloser struct{ d *zstd.Decoder }

func (z zstdCloser) Close() error { z.d.Close(); return nil }
