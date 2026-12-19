package ui

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

// readProgress reads r through a live Progress of total bytes, one draw per read, color off.
func readProgress(t *testing.T, total int64, r io.Reader) (string, error) {
	t.Helper()
	t.Setenv("NO_COLOR", "1")
	clock := time.Unix(0, 0)
	old := now
	now = func() time.Time { clock = clock.Add(time.Second); return clock }
	t.Cleanup(func() { now = old })
	var out bytes.Buffer
	_, err := io.ReadAll(Progress(&out, true, "Downloading x", total, iotest.OneByteReader(r)))
	return out.String(), err
}

func TestProgressLive(t *testing.T) {
	got, err := readProgress(t, 4, strings.NewReader("abcd"))
	if err != nil {
		t.Fatal(err)
	}
	half := "\r\x1b[2K◐  Downloading x  " + strings.Repeat("━", 30) + "  0.0/0.0 MB  50%"
	if !strings.Contains(got, half) {
		t.Errorf("no live line %q in %q", half, got)
	}
	if want := "\r\x1b[2K◇  Downloaded x  0.0 MB\n"; !strings.HasSuffix(got, want) || strings.Count(got, "\n") != 1 {
		t.Errorf("got %q, want it to end with %q", got, want)
	}
}

func TestProgressLiveColor(t *testing.T) {
	clock := time.Unix(0, 0)
	old := now
	now = func() time.Time { clock = clock.Add(time.Second); return clock }
	t.Cleanup(func() { now = old })
	t.Setenv("NO_COLOR", "")
	var out bytes.Buffer
	io.ReadAll(Progress(&out, true, "Downloading x", 4, iotest.OneByteReader(strings.NewReader("abcd"))))
	got := out.String()
	bar := "\x1b[36m" + strings.Repeat("━", 15) + "\x1b[0m\x1b[2m" + strings.Repeat("━", 15) + "\x1b[0m"
	if !strings.Contains(got, bar) {
		t.Errorf("no cyan/dim half bar in %q", got)
	}
	if !strings.HasSuffix(got, "\x1b[32m◇\x1b[0m  Downloaded x  0.0 MB\n") {
		t.Errorf("no green done line in %q", got)
	}
}

// A download that fails partway ends with a ■ line, so the error starts on its own line.
func TestProgressFailedRead(t *testing.T) {
	got, err := readProgress(t, 10, io.MultiReader(strings.NewReader("abc"), iotest.ErrReader(errors.New("reset"))))
	if err == nil {
		t.Fatal("want the read error")
	}
	if want := "\r\x1b[2K■  Downloading x  0.0/0.0 MB\n"; !strings.HasSuffix(got, want) || strings.Count(got, "\n") != 1 {
		t.Errorf("got %q, want it to end with %q", got, want)
	}
}

func TestProgressPlain(t *testing.T) {
	for _, c := range []struct {
		tty   bool
		total int64
	}{{false, 4}, {true, -1}} {
		var out bytes.Buffer
		io.ReadAll(Progress(&out, c.tty, "Downloading x", c.total, strings.NewReader("abcd")))
		if got := out.String(); got != "Downloading x\n" {
			t.Errorf("tty=%v total=%d: got %q", c.tty, c.total, got)
		}
	}
}
