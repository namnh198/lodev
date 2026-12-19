package ui

import (
	"bytes"
	"fmt"
	"strings"
	"time"
)

// streamWindow is how many of the latest output lines a running block shows.
const streamWindow = 5

// Streamed is a titled block that takes a command's output as an io.Writer. On a terminal (debug
// off) it shows the last lines under a ◆ header, then collapses to ◇ or dumps everything after ■;
// otherwise the output goes straight through between the title and the finish line.
type Streamed struct {
	title   string
	start   time.Time
	live    bool
	full    bytes.Buffer // live: all output, for the failure dump
	partial string       // live: the line not yet ended
	window  []string
	lastNL  bool // plain: the last byte written ended a line
}

// Stream starts a block titled title.
func Stream(title string) *Streamed {
	s := &Streamed{title: title, start: now(), live: out.isTerm() && !debug, lastNL: true}
	if s.live {
		fmt.Fprintf(out.w, "\r\x1b[2K%s  %s\n", paint(colorActive, glyphActive), title)
	} else {
		fmt.Fprintln(out.w, title)
	}
	return s
}

// Write takes output; exec.Cmd writes from one goroutine when Stdout and Stderr are the same writer.
func (s *Streamed) Write(p []byte) (int, error) {
	if !s.live {
		if len(p) > 0 {
			s.lastNL = p[len(p)-1] == '\n'
		}
		return out.w.Write(p)
	}
	s.full.Write(p)
	lines := strings.Split(s.partial+string(p), "\n")
	s.partial = lines[len(lines)-1]
	if len(lines) == 1 {
		return len(p), nil
	}
	prev := len(s.window)
	for _, l := range lines[:len(lines)-1] {
		l = strings.TrimRight(l, "\r")
		if i := strings.LastIndex(l, "\r"); i >= 0 { // a progress line redrawn with \r: keep its last state
			l = l[i+1:]
		}
		s.window = append(s.window, l)
	}
	s.window = s.window[max(len(s.window)-streamWindow, 0):]
	var b strings.Builder
	if prev > 0 {
		fmt.Fprintf(&b, "\x1b[%dA", prev)
	}
	w := max(termWidth()-3, 0) // the gutter takes 3 columns
	for _, l := range s.window {
		fmt.Fprintf(&b, "\r\x1b[2K%s  %s\n", paint(colorGutter, glyphBar), paint(colorDim, fit(l, w)))
	}
	fmt.Fprint(out.w, b.String())
	return len(p), nil
}

// End finishes the block: ◇ title [elapsed] when err is nil, else ■ title [elapsed] and, on a
// terminal, the whole output.
func (s *Streamed) End(err error) {
	code, icon := colorDone, glyphDone
	if err != nil {
		code, icon = colorFail, glyphFail
	}
	elapsed := now().Sub(s.start).Round(time.Second)
	if !s.live {
		if !s.lastNL {
			fmt.Fprintln(out.w)
		}
		fmt.Fprintf(out.w, "%s %s [%s]\n", paint(code, icon), s.title, elapsed)
		return
	}
	line := fmt.Sprintf("%s  %s [%s]", paint(code, icon), s.title, elapsed)
	fmt.Fprintf(out.w, "\x1b[%dA\r\x1b[2K%s\n\x1b[J", len(s.window)+1, line)
	if err != nil && s.full.Len() > 0 {
		out.w.Write(s.full.Bytes())
		if !bytes.HasSuffix(s.full.Bytes(), []byte("\n")) {
			fmt.Fprintln(out.w)
		}
	}
}
