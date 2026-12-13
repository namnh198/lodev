package ui

import (
	"fmt"
	"io"
	"time"

	"charm.land/bubbles/v2/progress"
)

var now = time.Now

// Progress prints line to w and, when tty and total is known, a progress bar redrawn in place
// as r is read.
func Progress(w io.Writer, tty bool, line string, total int64, r io.Reader) io.Reader {
	fmt.Fprintln(w, line)
	if total <= 0 || !tty {
		return r
	}
	return &progressReader{w: w, r: r, total: total, bar: progress.New(progress.WithDefaultBlend(), progress.WithWidth(30))}
}

type progressReader struct {
	w           io.Writer
	r           io.Reader
	total, done int64
	bar         progress.Model
	drawn       time.Time
	ended       bool
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.done += int64(n)
	if err != nil {
		if !p.ended {
			p.ended = true
			p.draw()
			fmt.Fprintln(p.w) // also on a failed read, so the error starts on its own line
		}
	} else if now().Sub(p.drawn) >= 100*time.Millisecond {
		p.draw()
	}
	return n, err
}

func (p *progressReader) draw() {
	p.drawn = now()
	pct := min(float64(p.done)/float64(p.total), 1)
	fmt.Fprintf(p.w, "\r%s  %.1f/%.1f MB", p.bar.ViewAs(pct), float64(p.done)/1e6, float64(p.total)/1e6)
}
