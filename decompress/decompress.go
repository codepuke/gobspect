// Package decompress transparently decompresses a stream by sniffing its
// leading magic bytes. It exists so every gobspect frontend — the gq command,
// MCP servers, library consumers — recognizes the same compression formats
// the same way: by content, never by file extension.
//
// Recognized formats: gzip, zstd, xz, bzip2, and zip. Anything else passes
// through unchanged, so wrapping an uncompressed gob stream is harmless.
//
// A gzip or bzip2 file may hold several members, which are read as one
// stream, and may end in zero bytes, the padding a tape or block device
// adds, which read as the end of the stream, as GNU gzip and bzip2 read
// them. Any other data after the last member is an error.
//
// An xz block declares the dictionary its decoder needs, and that size is a
// ceiling: the decoder's buffer grows with the content, not with the header.
// Reader refuses a block that declares more than 64 MiB, the dictionary of
// xz -9 and so of every preset, with an error that names the size and wraps
// the decoder's *lzma.ErrDictSize. To read a file made with a larger custom
// dictionary, decompress it with xz -d first.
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
	"slices"

	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
	"github.com/ulikunitz/xz/lzma"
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
		gz.Multistream(false)
		return readCloser{r: &gzipMembers{z: gz, br: br}, closers: []io.Closer{gz}}, nil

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
		return io.NopCloser(xzReader{xr}), nil

	case bytes.HasPrefix(head, magicBzip2):
		src := &lastBytes{br: br}
		return io.NopCloser(&bzip2Streams{r: bzip2.NewReader(src), src: src}), nil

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

// xzReader rewords the decoder's refusal of a block whose dictionary is over
// maxXzDict, for someone holding the file rather than configuring a decoder.
type xzReader struct{ r io.Reader }

func (x xzReader) Read(p []byte) (int, error) {
	n, err := x.r.Read(p)
	if e, ok := errors.AsType[*lzma.ErrDictSize](err); ok {
		err = dictSizeError{e}
	}
	return n, err
}

// dictSizeError reports an xz block that needs a dictionary over maxXzDict.
type dictSizeError struct{ err *lzma.ErrDictSize }

func (e dictSizeError) Error() string {
	return fmt.Sprintf("xz: block needs a %d-byte dictionary, over the %d MiB limit; decompress with xz -d first",
		e.err.HeaderDictSize, maxXzDict>>20)
}

func (e dictSizeError) Unwrap() error { return e.err }

// gzipMembers reads a gzip file member by member. After each member comes
// another member, zero padding up to the end, or an error.
type gzipMembers struct {
	z   *gzip.Reader // in single-member mode, positioned in a member of br
	br  *bufio.Reader
	err error // sticky: io.EOF at the end, or the error that ended the read
}

func (g *gzipMembers) Read(p []byte) (int, error) {
	for g.err == nil {
		n, err := g.z.Read(p)
		switch {
		case err == io.EOF && n == 0:
			g.err = g.nextMember()
		case err == io.EOF:
			return n, nil // the member's end returns 0, io.EOF on the next call
		default:
			return n, err
		}
	}
	return 0, g.err
}

// nextMember starts the member that follows the one just read, or returns
// io.EOF if only zero bytes remain.
func (g *gzipMembers) nextMember() error {
	if head, _ := g.br.Peek(len(magicGzip)); !bytes.Equal(head, magicGzip) {
		if err := zeroTail(g.br); !errors.Is(err, errTrailingData) {
			return err
		}
		return errors.New("gzip: trailing data after the last member is neither a member nor zero padding")
	}
	if err := g.z.Reset(g.br); err != nil {
		return fmt.Errorf("opening gzip member: %w", err)
	}
	g.z.Multistream(false)
	return nil
}

// bzip2Streams ends a bzip2 file at zero padding. compress/bzip2 reads
// concatenated streams itself and expects EOF or the next stream's magic
// after each; it reads two bytes to check, and fails at any others with
// errContinuation. When those two bytes and everything after them are zero,
// the file is padded, and the read ends cleanly.
type bzip2Streams struct {
	r   io.Reader // compress/bzip2, reading from src
	src *lastBytes
	err error // sticky: compress/bzip2 must not read on past a stream's end
}

// errContinuation is the error compress/bzip2 returns when the bytes after
// a stream are neither EOF nor another stream's magic.
const errContinuation = bzip2.StructuralError("bad magic value in continuation file")

func (b *bzip2Streams) Read(p []byte) (int, error) {
	if b.err != nil {
		return 0, b.err
	}
	n, err := b.r.Read(p)
	if err == nil {
		return n, nil
	}
	if se, ok := errors.AsType[bzip2.StructuralError](err); ok && se == errContinuation &&
		b.src.last == [2]byte{} && zeroTail(b.src.br) == io.EOF {
		err = io.EOF
	}
	b.err = err
	return n, err
}

// lastBytes is a byte reader that remembers the last two bytes read.
// compress/bzip2 reads only through ReadByte when its source has one.
type lastBytes struct {
	br   *bufio.Reader
	last [2]byte
}

func (l *lastBytes) ReadByte() (byte, error) {
	c, err := l.br.ReadByte()
	if err == nil {
		l.last = [2]byte{l.last[1], c}
	}
	return c, err
}

func (l *lastBytes) Read(p []byte) (int, error) {
	n, err := l.br.Read(p)
	switch {
	case n >= 2:
		l.last = [2]byte(p[n-2 : n])
	case n == 1:
		l.last = [2]byte{l.last[1], p[0]}
	}
	return n, err
}

// errTrailingData is returned by zeroTail for a byte other than zero.
var errTrailingData = errors.New("trailing data")

// zeroTail reads r to its end. It returns io.EOF if every byte is zero,
// errTrailingData at the first byte that is not, and any read error.
func zeroTail(r io.Reader) error {
	var buf [4096]byte
	for {
		n, err := r.Read(buf[:])
		if slices.ContainsFunc(buf[:n], func(c byte) bool { return c != 0 }) {
			return errTrailingData
		}
		if err != nil {
			return err
		}
	}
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
