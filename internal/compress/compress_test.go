package compress

import (
	"bytes"
	"io"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	const dump = "CREATE TABLE t (id int);\nINSERT INTO t VALUES (1);\n"
	for _, format := range []string{"", "gz", "zst"} {
		var buf bytes.Buffer
		w, err := Writer(&buf, format)
		if err != nil {
			t.Fatalf("%q: %v", format, err)
		}
		io.WriteString(w, dump)
		if err := w.Close(); err != nil {
			t.Fatalf("%q close: %v", format, err)
		}
		if magic := map[string][]byte{"": []byte("CREATE"), "gz": gzipMagic, "zst": zstdMagic}[format]; !bytes.HasPrefix(buf.Bytes(), magic) {
			t.Errorf("%q: starts with % x", format, buf.Bytes()[:4])
		}
		r, err := Reader(&buf)
		if err != nil {
			t.Fatalf("%q: %v", format, err)
		}
		got, err := io.ReadAll(r)
		r.Close()
		if err != nil || string(got) != dump {
			t.Errorf("%q: got %q, %v", format, got, err)
		}
	}
}

func TestWriterUnknownFormat(t *testing.T) {
	if _, err := Writer(io.Discard, "bz2"); err == nil || err.Error() != `compression "bz2" is not supported: use gz or zst` {
		t.Errorf("err = %v", err)
	}
}

// A dump cut short (a disk that filled up) must fail reading, not end quietly.
func TestReaderTruncatedZstd(t *testing.T) {
	var buf bytes.Buffer
	w, _ := Writer(&buf, "zst")
	io.WriteString(w, string(bytes.Repeat([]byte("INSERT INTO t VALUES (1);\n"), 5000)))
	w.Close()
	r, err := Reader(bytes.NewReader(buf.Bytes()[:buf.Len()/2]))
	if err == nil {
		_, err = io.ReadAll(r)
	}
	if err == nil {
		t.Error("a truncated zstd stream read without an error")
	}
}

func TestReaderShortPlainInput(t *testing.T) {
	r, err := Reader(bytes.NewReader([]byte("x")))
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := io.ReadAll(r); string(got) != "x" {
		t.Errorf("got %q", got)
	}
}
