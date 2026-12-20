package ui

import (
	"errors"
	"fmt"
	"io"
	"regexp"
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

// Stream output goes to stderr, so a command's stdout (lodev exec > file) stays its own.
func TestStreamPlainPassesOutputThrough(t *testing.T) {
	so, o := setup(t, false, false)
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
	if so.Len() != 0 {
		t.Fatalf("stdout %q", so.String())
	}
}

func TestStreamPlainWhenDebug(t *testing.T) {
	_, o := setup(t, false, false)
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
	_, o := setup(t, false, false)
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
	_, o := setup(t, false, false)
	setTTY(true)
	old := termWidth
	termWidth = func(io.Writer) int { return 10 }
	t.Cleanup(func() { termWidth = old })
	s := Stream("compose up the long project")
	if !strings.HasPrefix(o.String(), "\r\x1b[2K◆  compos\n") {
		t.Errorf("header not cut to 10 columns: %q", o.String())
	}
	fmt.Fprint(s, "abcdefghijkl\r\n")
	if !strings.HasSuffix(o.String(), "\r\x1b[2K│  abcdef\n") {
		t.Errorf("line not cut to 10 columns: %q", o.String())
	}
}

// A progress line redrawn with a bare \r shows each state in the window; a \r\n split across
// writes is one line end.
func TestStreamLiveBareCarriageReturnEndsLine(t *testing.T) {
	_, o := setup(t, false, false)
	setTTY(true)
	s := Stream("pull")
	fmt.Fprint(s, "\r10%\r")
	if !strings.HasSuffix(o.String(), "\r\x1b[2K│  10%\n") {
		t.Errorf("10%% not shown: %q", o.String())
	}
	fmt.Fprint(s, "20%\r")
	fmt.Fprint(s, "\ndone\n")
	want := "\r\x1b[2K│  10%\n\r\x1b[2K│  20%\n\r\x1b[2K│  done\n"
	if !strings.HasSuffix(o.String(), want) {
		t.Errorf("got %q, want suffix %q", o.String(), want)
	}
}

func TestStreamLiveColor(t *testing.T) {
	_, o := setup(t, false, true)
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

// A finished block keeps the lines its caller names, such as the containers compose down removed.
func TestStreamLiveKeepsNamedLinesOnSuccess(t *testing.T) {
	_, o := setup(t, false, false)
	setTTY(true)
	clock(t)
	s := Stream("compose down")
	fmt.Fprint(s, "Container a Removed\n")
	s.End(nil, "a removed", "b removed")
	if want := "◇  compose down [12s]\n\x1b[J│  ◇ a removed\n│  ◇ b removed\n"; !strings.HasSuffix(o.String(), want) {
		t.Errorf("got %q, want suffix %q", o.String(), want)
	}
}

// A kept line colors its icon and last word (the state) green, like a healthy line.
func TestStreamKeptLineColorsState(t *testing.T) {
	_, o := setup(t, false, true)
	setTTY(true)
	clock(t)
	s := Stream("compose up")
	s.End(nil, "lodev-shop-web started")
	if want := "\x1b[32m◇\x1b[0m lodev-shop-web \x1b[32mstarted\x1b[0m\n"; !strings.HasSuffix(o.String(), want) {
		t.Errorf("got %q, want suffix %q", o.String(), want)
	}
}

// Plain output already holds every line, so the kept ones are not repeated.
func TestStreamPlainDoesNotRepeatKeptLines(t *testing.T) {
	_, o := setup(t, false, false)
	clock(t)
	s := Stream("compose down")
	fmt.Fprint(s, "Container a Removed\n")
	s.End(nil, "a removed")
	if got, want := o.String(), "compose down\nContainer a Removed\n◇ compose down [12s]\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// A running block redraws its header with the elapsed time, so a command that prints nothing still shows it runs.
func TestStreamLiveHeaderShowsElapsed(t *testing.T) {
	_, o := setup(t, false, false)
	setTTY(true)
	clock(t)
	streamTick = time.Millisecond
	s := Stream("dump shop (mysql)")
	t.Cleanup(func() { s.End(nil) }) // stops the clock before setup's cleanup resets what it reads
	fmt.Fprint(s, "a\nb\n")
	redraw := regexp.MustCompile(`\x1b\[3A\r\x1b\[2K◆  dump shop \(mysql\) \[\d+s\]\n\x1b\[2B`)
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(time.Millisecond) {
		s.mu.Lock()
		ok := redraw.MatchString(o.String())
		s.mu.Unlock()
		if ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no elapsed header redraw in %q", o.String())
		}
	}
	s.End(nil)
	if got := o.String(); !regexp.MustCompile(`◇  dump shop \(mysql\) \[\d+s\]\n\x1b\[J$`).MatchString(got) {
		t.Errorf("block not finished: %q", got)
	}
}

// A second End (a deferred one after an early return) does nothing instead of panicking on the stopped clock.
func TestStreamEndTwiceFinishesOnce(t *testing.T) {
	_, o := setup(t, false, false)
	setTTY(true)
	clock(t)
	streamTick = time.Hour
	s := Stream("up")
	s.End(nil)
	s.End(errors.New("late"))
	if n := strings.Count(o.String(), "up ["); n != 1 {
		t.Errorf("%d finish lines in %q, want 1", n, o.String())
	}
}
