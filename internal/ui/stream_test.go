package ui

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// clock makes the stream's start and finish 12s apart.
func clock(t *testing.T) {
	t.Helper()
	old, at := now, time.Unix(0, 0)
	t.Cleanup(func() { now = old })
	now = func() time.Time { at = at.Add(12 * time.Second); return at }
}

func TestStreamPlainPassesOutputThrough(t *testing.T) {
	o, _ := setup(t, false, false)
	clock(t)
	s := Stream("compose up")
	fmt.Fprint(s, "a\nb")
	if got := o.String(); got != "compose up\na\nb" {
		t.Fatalf("output not passed through as written: %q", got)
	}
	s.End(errors.New("exit status 1"))
	if got, want := o.String(), "compose up\na\nb\n■ compose up [12s]\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestStreamPlainWhenDebug(t *testing.T) {
	o, _ := setup(t, false, false)
	setTTY(true)
	SetDebug(true)
	clock(t)
	s := Stream("hook post-start: a.sh")
	fmt.Fprint(s, "x\n")
	s.End(nil)
	if got, want := o.String(), "hook post-start: a.sh\nx\n◇ hook post-start: a.sh [12s]\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func streamLive(t *testing.T, lines int, end error) string {
	t.Helper()
	o, _ := setup(t, false, false)
	setTTY(true)
	clock(t)
	s := Stream("compose up")
	for i := 1; i <= lines; i++ {
		fmt.Fprintf(s, "line %d\n", i)
	}
	s.End(end)
	return o.String()
}

func TestStreamLiveShowsLastFiveLines(t *testing.T) {
	got := streamLive(t, 7, nil)
	if !strings.HasPrefix(got, "\r\x1b[2K◆  compose up\n\r\x1b[2K│  line 1\n") {
		t.Errorf("no active header and first line in %q", got)
	}
	i := strings.LastIndex(got, "\x1b[5A")
	if i < 0 {
		t.Fatalf("no redraw over a full window in %q", got)
	}
	want := "\x1b[5A\r\x1b[2K│  line 3\n\r\x1b[2K│  line 4\n\r\x1b[2K│  line 5\n\r\x1b[2K│  line 6\n\r\x1b[2K│  line 7\n"
	if last := got[i:strings.LastIndex(got, "\x1b[6A")]; last != want {
		t.Errorf("last window %q, want %q", last, want)
	}
}

func TestStreamLiveCollapsesOnSuccess(t *testing.T) {
	got := streamLive(t, 7, nil)
	if !strings.HasSuffix(got, "\x1b[6A\r\x1b[2K◇  compose up [12s]\n\x1b[J") {
		t.Errorf("block not collapsed: %q", got)
	}
}

func TestStreamLiveDumpsFullOutputOnFailure(t *testing.T) {
	got := streamLive(t, 7, errors.New("exit status 1"))
	want := "\x1b[6A\r\x1b[2K■  compose up [12s]\n\x1b[J" +
		"line 1\nline 2\nline 3\nline 4\nline 5\nline 6\nline 7\n"
	if !strings.HasSuffix(got, want) {
		t.Errorf("got %q, want suffix %q", got, want)
	}
}

func TestStreamLiveCutsLinesToWidth(t *testing.T) {
	o, _ := setup(t, false, false)
	setTTY(true)
	old := termWidth
	termWidth = func() int { return 10 }
	t.Cleanup(func() { termWidth = old })
	s := Stream("compose up")
	fmt.Fprint(s, "abcdefghijkl\r\n")
	if !strings.HasSuffix(o.String(), "\r\x1b[2K│  abcdef\n") {
		t.Errorf("line not cut to 10 columns: %q", o.String())
	}
}

func TestStreamLiveColor(t *testing.T) {
	o, _ := setup(t, true, false)
	setTTY(true)
	clock(t)
	s := Stream("up")
	fmt.Fprint(s, "x\n")
	s.End(nil)
	for _, want := range []string{"\x1b[36m◆\x1b[0m  up", "\x1b[90m│\x1b[0m  \x1b[2mx\x1b[0m", "\x1b[32m◇\x1b[0m  up [12s]"} {
		if !strings.Contains(o.String(), want) {
			t.Errorf("no %q in %q", want, o.String())
		}
	}
}
