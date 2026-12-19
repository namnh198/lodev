package ui

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

var now = time.Now

const barWidth = 30

// Progress prints line to w when the total is unknown or w is not a terminal; otherwise it redraws
// one "◒  line  ━━━  1.2/4.0 MB  31%" line as r is read, ending in "◇  done  4.0 MB" (or ■ and line
// on a read error).
func Progress(w io.Writer, tty bool, line, done string, total int64, r io.Reader) io.Reader {
	if total <= 0 || !tty {
		fmt.Fprintln(w, line)
		return r
	}
	return &progressReader{s: &stream{w: w, color: colorFor(tty), decided: true}, r: r, line: line, doneLine: done, total: total}
}

type progressReader struct {
	s              *stream
	r              io.Reader
	line, doneLine string
	total, done    int64
	frame          int
	drawn          time.Time
	ended          bool
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.done += int64(n)
	switch {
	case err == nil && now().Sub(p.drawn) >= 100*time.Millisecond:
		p.draw()
	case err != nil && !p.ended:
		p.ended = true
		mb := float64(p.done) / 1e6
		if errors.Is(err, io.EOF) {
			fmt.Fprintf(p.s.w, "\r\x1b[2K%s  %s  %.1f MB\n", p.s.paint(colorDone, glyphDone), p.doneLine, mb)
		} else {
			// The newline lets the caller's error start on its own line.
			fmt.Fprintf(p.s.w, "\r\x1b[2K%s  %s  %.1f/%.1f MB\n", p.s.paint(colorFail, glyphFail), p.line, mb, float64(p.total)/1e6)
		}
	}
	return n, err
}

// draw redraws the live line within the writer's width: a wrapped line would leave a copy per redraw.
func (p *progressReader) draw() {
	p.drawn = now()
	pct := min(float64(p.done)/float64(p.total), 1)
	fill := int(pct * barWidth)
	label, tail := p.line, fmt.Sprintf("  %.1f/%.1f MB  %d%%", float64(p.done)/1e6, float64(p.total)/1e6, int(pct*100))
	bar := "  " + p.s.paint(colorActive, strings.Repeat(glyphFill, fill)) + p.s.paint(colorDim, strings.Repeat(glyphFill, barWidth-fill))
	if w := termWidth(p.s.w); w > 0 {
		room := w - 1 - 3 - len(tail) // the last column stays free; the icon takes 3
		if n := room - 2 - barWidth; n >= 1 {
			label = cut(label, n)
		} else {
			label, bar = cut(label, room), "" // too narrow for the bar
		}
	}
	fmt.Fprintf(p.s.w, "\r\x1b[2K%s  %s%s%s", p.s.paint(colorActive, spinFrames[p.frame%len(spinFrames)]), label, bar, tail)
	p.frame++
}

// cut keeps the first n runes of s (none when n < 1).
func cut(s string, n int) string {
	if n < 1 {
		return ""
	}
	return fit(s, n+1)
}
