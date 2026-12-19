package ui

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// setTTY makes stdout and stderr count as terminals, as setup's buffers never are.
func setTTY(on bool) { out.decide(); out.tty = on; err.decide(); err.tty = on }

func TestSpinPlain(t *testing.T) {
	o, _ := setup(t, false, false)
	l := Spin("Shared services", "waiting a healthy", "waiting b healthy")
	l.Fail(1, "b", "unhealthy")
	l.Done(0, "a", "healthy")
	l.Stop()
	l.Stop()
	l.Done(0, "late", "healthy")
	if got, want := o.String(), "Shared services\nwaiting a healthy\nwaiting b healthy\n■ b unhealthy\n◇ a healthy\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestSpinPlainWhenDebug(t *testing.T) {
	o, _ := setup(t, false, false)
	setTTY(true)
	SetDebug(true)
	l := Spin("Project shop", "waiting a healthy")
	l.Done(0, "a", "healthy")
	l.Stop()
	if got, want := o.String(), "Project shop\nwaiting a healthy\n◇ a healthy\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func spinLive(t *testing.T, color, fail bool) string {
	t.Helper()
	o, _ := setup(t, color, false)
	setTTY(true)
	old := spinEvery
	spinEvery = time.Millisecond
	t.Cleanup(func() { spinEvery = old })
	l := Spin("Shared services", "w a", "w b")
	time.Sleep(20 * time.Millisecond)
	l.Done(0, "a", "ok")
	if fail {
		l.Fail(1, "b", "bad")
	} else {
		l.Done(1, "b", "ok")
	}
	l.Stop()
	return o.String()
}

func TestSpinLive(t *testing.T) {
	got := spinLive(t, false, true)
	i := strings.LastIndex(got, "\x1b[3A")
	if i < 0 {
		t.Fatalf("no cursor-up redraw over title and lines in %q", got)
	}
	if !strings.Contains(got, "\r\x1b[2K◆  Shared services\n\r\x1b[2K│  ◐ w a\n") {
		t.Errorf("no active title and spinning frame in %q", got)
	}
	if last, want := got[i:], "\x1b[3A\r\x1b[2K■  Shared services\n\r\x1b[2K│  ◇ a ok\n\r\x1b[2K│  ■ b bad\n"; last != want {
		t.Errorf("final block %q, want %q", last, want)
	}
}

func TestSpinLiveAllDone(t *testing.T) {
	got := spinLive(t, false, false)
	if !strings.HasSuffix(got, "\r\x1b[2K◇  Shared services\n\r\x1b[2K│  ◇ a ok\n\r\x1b[2K│  ◇ b ok\n") {
		t.Errorf("final block %q", got)
	}
}

func TestSpinLiveColor(t *testing.T) {
	got := spinLive(t, true, true)
	for _, want := range []string{
		"\x1b[36m◆\x1b[0m  Shared services\n",
		"\x1b[90m│\x1b[0m  \x1b[36m◒\x1b[0m w a\n",
		"\x1b[90m│\x1b[0m  \x1b[32m◇\x1b[0m a \x1b[32mok\x1b[0m\n",
		"\x1b[90m│\x1b[0m  \x1b[31m■\x1b[0m b \x1b[31mbad\x1b[0m\n",
		"\x1b[31m■\x1b[0m  Shared services\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
}

func TestSpinConcurrent(t *testing.T) {
	setup(t, false, false)
	setTTY(true)
	old := spinEvery
	spinEvery = time.Millisecond
	t.Cleanup(func() { spinEvery = old })
	labels := make([]string, 20)
	for i := range labels {
		labels[i] = fmt.Sprint("w ", i)
	}
	l := Spin("t", labels...)
	var wg sync.WaitGroup
	for i := range labels {
		wg.Go(func() { time.Sleep(time.Millisecond); l.Done(i, "x", "ok") })
	}
	wg.Wait()
	l.Stop()
}

// TestSpinLiveFitsWidth: a line wider than the terminal would wrap and break the cursor-up redraw.
func TestSpinLiveFitsWidth(t *testing.T) {
	o, _ := setup(t, false, false)
	setTTY(true)
	oldW, oldE := termWidth, spinEvery
	termWidth, spinEvery = func(io.Writer) int { return 10 }, time.Millisecond
	t.Cleanup(func() { termWidth, spinEvery = oldW, oldE })
	l := Spin("Project a-very-long-project", "waiting lodev-a-very-long-project-web healthy")
	time.Sleep(5 * time.Millisecond)
	l.Done(0, "lodev-a-very-long-project-web", "healthy")
	l.Stop()
	for _, line := range strings.Split(o.String(), "\n") {
		line = strings.NewReplacer("\x1b[2A", "", "\r\x1b[2K", "").Replace(line)
		if n := len([]rune(line)); n > 9 {
			t.Errorf("line %q is %d columns, terminal is 10", line, n)
		}
	}
}
