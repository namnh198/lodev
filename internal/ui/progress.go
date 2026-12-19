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
// one "◒  line  ━━━  1.2/4.0 MB  31%" line as r is read, ending in ◇ (or ■ on a read error).
func Progress(w io.Writer, tty bool, line string, total int64, r io.Reader) io.Reader {
	if total <= 0 || !tty {
		fmt.Fprintln(w, line)
		return r
	}
	return &progressReader{s: &stream{w: w, color: colorFor(tty), decided: true}, r: r, line: line, total: total}
}

type progressReader struct {
	s           *stream
	r           io.Reader
	line        string
	total, done int64
	frame       int
	drawn       time.Time
	ended       bool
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
			fmt.Fprintf(p.s.w, "\r\x1b[2K%s  %s  %.1f MB\n", p.s.paint(colorDone, glyphDone), strings.Replace(p.line, "Downloading", "Downloaded", 1), mb)
		} else {
			// The newline lets the caller's error start on its own line.
			fmt.Fprintf(p.s.w, "\r\x1b[2K%s  %s  %.1f/%.1f MB\n", p.s.paint(colorFail, glyphFail), p.line, mb, float64(p.total)/1e6)
		}
	}
	return n, err
}

func (p *progressReader) draw() {
	p.drawn = now()
	pct := min(float64(p.done)/float64(p.total), 1)
	fill := int(pct * barWidth)
	fmt.Fprintf(p.s.w, "\r\x1b[2K%s  %s  %s%s  %.1f/%.1f MB  %d%%", p.s.paint(colorActive, spinFrames[p.frame%len(spinFrames)]), p.line,
		p.s.paint(colorActive, strings.Repeat(glyphFill, fill)), p.s.paint(colorDim, strings.Repeat(glyphFill, barWidth-fill)),
		float64(p.done)/1e6, float64(p.total)/1e6, int(pct*100))
	p.frame++
}
