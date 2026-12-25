package ui

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"
)

// Swapped in tests.
var (
	spinFrames = frames
	// newTicker is the clock that redraws a live block.
	newTicker = func(d time.Duration) (ticks <-chan time.Time, stop func()) {
		t := time.NewTicker(d)
		return t.C, t.Stop
	}
	// termWidth is w's width when it is a terminal, else 0.
	termWidth = func(w io.Writer) int {
		f, ok := w.(*os.File)
		if !ok {
			return 0
		}
		cols, _, err := term.GetSize(int(f.Fd()))
		if err != nil {
			return 0
		}
		return cols
	}
)

const spinEvery = 80 * time.Millisecond

const (
	waiting = iota
	done
	failed
)

// Lines shows a titled block on stdout with one status line per label: spinning while waiting, then
// ◇ or ■ with a colored status. The title is ◆ while a line waits, ◇ when all are done, ■ if one
// failed. On a terminal (debug off) the block is redrawn in place; otherwise each change is a new line.
type Lines struct {
	mu            sync.Mutex
	title         string
	labels, msgs  []string
	statuses      []string
	state         []int
	frame         int
	live, stopped bool
	stop, exited  chan struct{}
}

// Spin prints the title and the waiting lines and, on a terminal, starts animating them.
func Spin(title string, labels ...string) *Lines {
	l := &Lines{title: title, labels: labels, msgs: make([]string, len(labels)), statuses: make([]string, len(labels)), state: make([]int, len(labels)),
		live: len(labels) > 0 && out.isTerm() && !debug} // debug lines on stderr would break the redraw
	if !l.live {
		fmt.Fprintln(out.w, title)
		for _, s := range labels {
			fmt.Fprintln(out.w, s)
		}
		return l
	}
	l.stop, l.exited = make(chan struct{}), make(chan struct{})
	l.draw(false)
	go l.tick(newTicker(spinEvery))
	return l
}

func (l *Lines) tick(ticks <-chan time.Time, stop func()) {
	defer close(l.exited)
	defer stop()
	for {
		select {
		case <-l.stop:
			return
		case <-ticks:
			l.mu.Lock()
			l.frame++
			l.draw(true)
			l.mu.Unlock()
		}
	}
}

// draw writes the block; again first moves the cursor up over the previous one.
func (l *Lines) draw(again bool) {
	var b strings.Builder
	if again {
		fmt.Fprintf(&b, "\x1b[%dA", len(l.labels)+1)
	}
	w := 0
	if l.live {
		w = termWidth(out.w)
	}
	code, icon := colorActive, glyphActive
	if !slices.Contains(l.state, waiting) {
		code, icon = colorDone, glyphDone
	}
	if slices.Contains(l.state, failed) {
		code, icon = colorFail, glyphFail
	}
	title := fit(icon+"  "+l.title, w)
	fmt.Fprintf(&b, "\r\x1b[2K%s%s\n", paint(code, icon), title[len(icon):])
	for i := range l.labels {
		// The gutter takes 3 columns of the width.
		fmt.Fprintf(&b, "\r\x1b[2K%s  %s\n", paint(colorGutter, glyphBar), l.line(i, max(w-3, 0)))
	}
	fmt.Fprint(out.w, b.String())
}

// line is line i cut to width w (0 = no limit), so it never wraps and breaks the cursor-up redraw.
func (l *Lines) line(i, w int) string {
	code, icon, text, status := colorActive, spinFrames[l.frame%len(spinFrames)], l.labels[i], ""
	switch l.state[i] {
	case done:
		code, icon, text, status = colorDone, glyphDone, l.msgs[i], l.statuses[i]
	case failed:
		code, icon, text, status = colorFail, glyphFail, l.msgs[i], l.statuses[i]
	}
	// Only the icon and the status word are colored, like docker compose.
	full := icon + " " + text
	if status != "" {
		full += " " + status
	}
	cut, at := fit(full, w), len(full)-len(status)
	if status == "" || len(cut) <= at {
		return paint(code, icon) + cut[len(icon):]
	}
	return paint(code, icon) + cut[len(icon):at] + paint(code, cut[at:])
}

// fit keeps s within w-1 columns (the last column is left free); every rune here is one column wide.
func fit(s string, w int) string {
	if r := []rune(s); w > 1 && len(r) > w-1 {
		return string(r[:w-1])
	}
	return s
}

// Done turns line i into "◇ msg status"; Fail into "■ msg status", the status word colored like the
// icon. Calls after Stop, or on a finished line, are ignored.
func (l *Lines) Done(i int, msg, status string) { l.finish(i, done, msg, status) }
func (l *Lines) Fail(i int, msg, status string) { l.finish(i, failed, msg, status) }

func (l *Lines) finish(i, st int, msg, status string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stopped || l.state[i] != waiting {
		return
	}
	l.state[i], l.msgs[i], l.statuses[i] = st, msg, status
	if !l.live {
		fmt.Fprintln(out.w, l.line(i, 0))
	}
}

// Stop ends the animation with a last redraw; calling it again does nothing.
func (l *Lines) Stop() {
	l.mu.Lock()
	if l.stopped {
		l.mu.Unlock()
		return
	}
	l.stopped = true
	l.mu.Unlock()
	if !l.live {
		return
	}
	close(l.stop)
	<-l.exited // the ticker takes the lock, so wait for it unlocked
	l.mu.Lock()
	l.draw(true)
	l.mu.Unlock()
}
