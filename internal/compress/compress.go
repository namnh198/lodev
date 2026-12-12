// Package compress reads gzip, zstd or plain streams, told apart by their magic bytes, and
// writes gzip or zstd: the formats of database dumps and snapshots.
package compress

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"

	"github.com/klauspost/compress/zstd"
)

// Formats are the compressions Writer makes, by the file extension they get.
var Formats = []string{"gz", "zst"}

var (
	gzipMagic = []byte{0x1f, 0x8b}
	zstdMagic = []byte{0x28, 0xb5, 0x2f, 0xfd}
)

// Reader decompresses r when it starts like gzip or zstd; anything else is read as it is.
func Reader(r io.Reader) (io.ReadCloser, error) {
	br := bufio.NewReader(r)
	magic, _ := br.Peek(len(zstdMagic))
	switch {
	case bytes.HasPrefix(magic, gzipMagic):
		return ReaderOf(br, "gz")
	case bytes.Equal(magic, zstdMagic):
		return ReaderOf(br, "zst")
	}
	return io.NopCloser(br), nil
}

// ReaderOf reads r as format ("gz" or "zst") only: a file named compressed must not pass as plain text.
func ReaderOf(r io.Reader, format string) (io.ReadCloser, error) {
	switch format {
	case "gz":
		return gzip.NewReader(r)
	case "zst":
		zr, err := zstd.NewReader(r, zstd.WithDecoderMaxMemory(1<<62)) // the default stops at 64 GiB; gzip has no limit
		if err != nil {
			return nil, err
		}
		return zr.IOReadCloser(), nil
	}
	return nil, fmt.Errorf("compression %q is not supported: use gz or zst", format)
}

// Writer compresses what is written to w as format: "gz", "zst", or "" for none. Close
// flushes it and leaves w open.
func Writer(w io.Writer, format string) (io.WriteCloser, error) {
	switch format {
	case "":
		return nopWriteCloser{w}, nil
	case "gz":
		return gzip.NewWriter(w), nil
	case "zst":
		return zstd.NewWriter(w)
	}
	return nil, fmt.Errorf("compression %q is not supported: use gz or zst", format)
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }
