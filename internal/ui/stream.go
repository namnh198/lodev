package ui

import (
	"bytes"
	"fmt"
	"strings"
	"sync"
	"time"
)

// streamWindow is how many of the latest output lines a running block shows.
const streamWindow = 5

// streamTick is how often a running block redraws its elapsed time; 0 turns the clock off.
var streamTick = time.Second

// Streamed is a titled block that takes a command's output as an io.Writer. On a terminal (debug
// off) it shows the last lines under a ◆ header, then collapses to ◇ or dumps everything after ■;
// otherwise the output goes straight through between the title and the finish line.
type Streamed struct {
	mu           sync.Mutex // Write, End and the clock all redraw the block
	stop, exited chan struct{}
	title        string
	start        time.Time
	live         bool
	full         bytes.Buffer // live: all output, for the failure dump
	partial      string       // live: the line not yet ended
	window       []string
	lastNL       bool // plain: the last byte written ended a line
	lastCR       bool // live: the last byte written was \r, so a leading \n ends no new line
	ended        bool
}

// Stream starts a block titled title.
func Stream(title string) *Streamed {
	s := &Streamed{title: title, start: now(), live: err.isTerm() && !debug, lastNL: true}
	if !s.live {
		fmt.Fprintln(err.w, title)
		return s
	}
	fmt.Fprint(err.w, "\r\x1b[2K"+s.header(title))
	if streamTick > 0 {
		s.stop, s.exited = make(chan struct{}), make(chan struct{})
		go s.tick()
	}
	return s
}

// header is the ◆ line with text, cut to the terminal width.
func (s *Streamed) header(text string) string {
	head := fit(glyphActive+"  "+text, termWidth(err.w))
	return err.paint(colorActive, glyphActive) + head[len(glyphActive):] + "\n"
}

// tick redraws the header with the elapsed time until End stops it; the cursor ends back under the window.
func (s *Streamed) tick() {
	defer close(s.exited)
	t := time.NewTicker(streamTick)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
			s.mu.Lock()
			down := ""
			if n := len(s.window); n > 0 {
				down = fmt.Sprintf("\x1b[%dB", n)
			}
			elapsed := now().Sub(s.start).Round(time.Second)
			fmt.Fprintf(err.w, "\x1b[%dA\r\x1b[2K%s%s", len(s.window)+1, s.header(fmt.Sprintf("%s [%s]", s.title, elapsed)), down)
			s.mu.Unlock()
		}
	}
}

// Write takes output, on stderr like ui.Note; exec.Cmd writes from one goroutine when Stdout and
// Stderr are the same writer.
func (s *Streamed) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.live {
		if len(p) > 0 {
			s.lastNL = p[len(p)-1] == '\n'
		}
		return err.w.Write(p)
	}
	if len(p) == 0 {
		return 0, nil
	}
	s.full.Write(p)
	data := string(p)
	if s.lastCR {
		data = strings.TrimPrefix(data, "\n") // the second half of a \r\n split across writes
	}
	s.lastCR = p[len(p)-1] == '\r'
	// A bare \r (a progress line redrawn in place) ends a line too, so each state shows.
	data = strings.ReplaceAll(strings.ReplaceAll(s.partial+data, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(data, "\n")
	s.partial = lines[len(lines)-1]
	prev, added := len(s.window), 0
	for _, l := range lines[:len(lines)-1] {
		if l != "" { // a blank line would only waste a row of the small window
			s.window, added = append(s.window, l), added+1
		}
	}
	if added == 0 {
		return len(p), nil
	}
	s.window = s.window[max(len(s.window)-streamWindow, 0):]
	var b strings.Builder
	if prev > 0 {
		fmt.Fprintf(&b, "\x1b[%dA", prev)
	}
	w := max(termWidth(err.w)-3, 0) // the gutter takes 3 columns
	for _, l := range s.window {
		fmt.Fprintf(&b, "\r\x1b[2K%s  %s\n", err.paint(colorGutter, glyphBar), err.paint(colorDim, fit(l, w)))
	}
	fmt.Fprint(err.w, b.String())
	return len(p), nil
}

// End finishes the block: ◇ title [elapsed] when err is nil, else ■ title [elapsed] and, on a
// terminal, the whole output. On a terminal a success keeps the kept lines under the title.
func (s *Streamed) End(failure error, kept ...string) {
	s.mu.Lock()
	ended := s.ended
	s.ended = true
	s.mu.Unlock()
	if ended { // a deferred End after an explicit one
		return
	}
	if s.stop != nil {
		close(s.stop)
		<-s.exited // the clock takes the lock, so wait for it unlocked
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	code, icon := colorDone, glyphDone
	if failure != nil {
		code, icon = colorFail, glyphFail
	}
	elapsed := now().Sub(s.start).Round(time.Second)
	if !s.live {
		if !s.lastNL {
			fmt.Fprintln(err.w)
		}
		fmt.Fprintf(err.w, "%s %s [%s]\n", err.paint(code, icon), s.title, elapsed)
		return
	}
	line := fmt.Sprintf("%s  %s [%s]", err.paint(code, icon), s.title, elapsed)
	fmt.Fprintf(err.w, "\x1b[%dA\r\x1b[2K%s\n\x1b[J", len(s.window)+1, line)
	if failure == nil {
		w := max(termWidth(err.w)-3, 0) // the gutter takes 3 columns
		for _, k := range kept {
			// Like a healthy line: the state (the last word) is green too.
			full := " " + k
			cut, at := fit(full, w-1), strings.LastIndexByte(full, ' ')+1
			if len(cut) > at {
				cut = cut[:at] + err.paint(colorDone, cut[at:])
			}
			fmt.Fprintf(err.w, "%s  %s\n", err.paint(colorGutter, glyphBar), err.paint(colorDone, glyphDone)+cut)
		}
	}
	if failure != nil && s.full.Len() > 0 {
		err.w.Write(s.full.Bytes())
		if !bytes.HasSuffix(s.full.Bytes(), []byte("\n")) {
			fmt.Fprintln(err.w)
		}
	}
}
