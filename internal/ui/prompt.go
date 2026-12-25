package ui

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/term"
)

// ErrAborted is returned when the user cancels a prompt (Ctrl+C, Esc, or input closed).
var ErrAborted = errors.New("aborted")

// rawInput switches a terminal in to raw mode and returns how to restore it; ok is false when in is
// not a terminal and the prompt reads lines instead. Swapped in tests.
var rawInput = func(in io.Reader) (restore func(), ok bool) {
	f, isFile := in.(*os.File)
	if !isFile || !term.IsTerminal(int(f.Fd())) {
		return nil, false
	}
	// On Windows MakeRaw also turns on ENABLE_VIRTUAL_TERMINAL_INPUT, so arrows arrive as escape sequences.
	old, err := term.MakeRaw(int(f.Fd()))
	if err != nil {
		return nil, false
	}
	return func() { term.Restore(int(f.Fd()), old) }, true
}

// FakeTerminal makes prompts read keys as from a raw terminal, for tests in other packages; the
// returned func undoes it.
func FakeTerminal() (restore func()) {
	old := rawInput
	rawInput = func(io.Reader) (func(), bool) { return func() {}, true }
	return func() { rawInput = old }
}

// Select asks to pick one of opts, def first selected: ↑/↓ or k/j move, Enter picks.
func Select(in io.Reader, out io.Writer, title string, opts []string, def string) (string, error) {
	restore, ok := rawInput(in)
	if !ok {
		return askLine(in, out, title, def, opts, nil)
	}
	defer restore()
	p := newPrompt(in, out)
	cur := max(slices.Index(opts, def), 0)
	for {
		lines := []string{p.head(colorActive, glyphActive, title)}
		for i, o := range opts {
			mark := glyphRadioOff
			if i == cur {
				mark = p.paint(colorActive, glyphRadioOn)
			} else {
				o = p.paint(colorDim, o)
			}
			lines = append(lines, p.bar()+mark+" "+o)
		}
		p.draw(append(lines, p.paint(colorGutter, glyphEnd)))
		switch k := p.key(); k {
		case "up", "k":
			cur = max(cur-1, 0)
		case "down", "j":
			cur = min(cur+1, len(opts)-1)
		case "enter":
			p.done(true, title, opts[cur])
			return opts[cur], nil
		case "cancel":
			p.done(false, title, "")
			return "", ErrAborted
		}
	}
}

// Text asks for a free answer; Enter on an empty answer keeps def. A value outside opts (when given)
// or rejected by check is shown under the input and asked again.
func Text(in io.Reader, out io.Writer, title, def string, opts []string, check func(string) error) (string, error) {
	restore, ok := rawInput(in)
	if !ok {
		return askLine(in, out, title, def, opts, check)
	}
	defer restore()
	return newPrompt(in, out).text(title, def, func(v string) error { return validate(v, opts, check) }, nil)
}

// Confirm asks Yes/No with def preselected. Without a terminal it reads "[y/N]" (or "[Y/n]" when def
// is true); EOF or a read error declines.
func Confirm(in io.Reader, out io.Writer, title string, def bool) (bool, error) {
	restore, ok := rawInput(in)
	if !ok {
		hint := " [y/N] "
		if def {
			hint = " [Y/n] "
		}
		a, err := readLine(in, out, title+hint)
		return err == nil && (strings.EqualFold(a, "y") || def && a == ""), nil
	}
	defer restore()
	p := newPrompt(in, out)
	yes := def
	for {
		y, n := glyphRadioOff+" Yes", p.paint(colorActive, glyphRadioOn)+" No"
		if yes {
			y, n = p.paint(colorActive, glyphRadioOn)+" Yes", glyphRadioOff+" No"
		}
		p.draw([]string{p.head(colorActive, glyphActive, title), p.bar() + y + " / " + n, p.paint(colorGutter, glyphEnd)})
		switch k := p.key(); k {
		case "left", "right", "up", "down", "h", "l", "k", "j", "\t":
			yes = !yes
		case "y", "Y", "n", "N", "enter":
			if k != "enter" {
				yes = strings.EqualFold(k, "y")
			}
			answer := "No"
			if yes {
				answer = "Yes"
			}
			p.done(true, title, answer)
			return yes, nil
		case "cancel":
			p.done(false, title, "")
			return false, ErrAborted
		}
	}
}

// ConfirmTyped approves only when the answer is exactly word; any other answer declines.
func ConfirmTyped(in io.Reader, out io.Writer, title, word string) (bool, error) {
	restore, ok := rawInput(in)
	if !ok {
		a, _ := readLine(in, out, title+" ")
		return a == word, nil
	}
	defer restore()
	v, err := newPrompt(in, out).text(title, "", nil, func(v string) bool { return v == word })
	return err == nil && v == word, err
}

// validate is the check every Text answer passes: one of opts when given, then check.
func validate(v string, opts []string, check func(string) error) error {
	if len(opts) > 0 && !slices.Contains(opts, v) {
		return fmt.Errorf("must be one of: %s", strings.Join(opts, ", "))
	}
	if check != nil {
		return check(v)
	}
	return nil
}

// askLine prints "title [opts] (def): " and reads one answer; Enter keeps def, a bad answer asks again.
func askLine(in io.Reader, out io.Writer, title, def string, opts []string, check func(string) error) (string, error) {
	prompt := title
	if len(opts) > 0 {
		prompt += " [" + strings.Join(opts, ", ") + "]"
	}
	prompt += " (" + def + "): "
	for {
		v, err := readLine(in, out, prompt)
		if err != nil && v == "" {
			return "", ErrAborted
		}
		if v == "" {
			v = def
		}
		bad := validate(v, opts, check)
		if bad == nil {
			return v, nil
		}
		fmt.Fprintf(out, "  %v\n", bad)
	}
}

// One buffered reader per input: a reader per prompt would buffer past its line and lose the next
// answers of a pipe. shortcut: one slot, so alternating two inputs would drop buffered input; fine
// while lodev prompts read only stdin.
var (
	lineIn  io.Reader
	lineBuf *bufio.Reader
)

// readLine prints prompt and reads one trimmed line; err is EOF or a read error.
func readLine(in io.Reader, out io.Writer, prompt string) (string, error) {
	if in != lineIn {
		lineIn, lineBuf = in, bufio.NewReader(in)
	}
	fmt.Fprint(out, prompt)
	line, err := lineBuf.ReadString('\n')
	return strings.TrimSpace(line), err
}

// prompt draws a live prompt in place and reads keys from a raw terminal.
type prompt struct {
	in    io.Reader
	out   *stream
	pend  []byte
	lines int // terminal rows of the last frame, to move back over it
}

func newPrompt(in io.Reader, out io.Writer) *prompt {
	return &prompt{in: in, out: &stream{w: out}}
}

func (p *prompt) paint(code, text string) string { return p.out.paint(code, text) }
func (p *prompt) bar() string                    { return p.paint(colorGutter, glyphBar) + "  " }
func (p *prompt) head(code, glyph, title string) string {
	return p.paint(code, glyph) + "  " + title
}

// draw replaces the last frame with lines; raw mode needs \r\n, and the cursor stays on the last line.
func (p *prompt) draw(lines []string) {
	var b strings.Builder
	b.WriteString("\r")
	if p.lines > 1 {
		fmt.Fprintf(&b, "\x1b[%dA", p.lines-1)
	}
	b.WriteString("\x1b[J")
	b.WriteString(strings.Join(lines, "\r\n"))
	fmt.Fprint(p.out.w, b.String())
	p.lines = 0
	w := termWidth(p.out.w)
	for _, l := range lines {
		p.lines += rows(l, w)
	}
}

// rows is how many terminal rows line takes at width w (0 = unknown: one): a long title wraps.
func rows(line string, w int) int {
	n, esc := 0, false
	for _, r := range line {
		switch {
		case r == '\x1b':
			esc = true
		case esc:
			esc = r < '@' || r > '~' || r == '[' // an SGR sequence ends at its final letter
		default:
			n++
		}
	}
	if w <= 0 || n <= w {
		return 1
	}
	return (n + w - 1) / w
}

// done collapses the prompt to "◇ title" and the dimmed answer, or "■ title" when not ok.
func (p *prompt) done(ok bool, title, answer string) {
	lines := []string{p.head(colorDone, glyphDone, title)}
	if !ok {
		lines[0] = p.head(colorFail, glyphFail, title)
	}
	if answer != "" {
		lines = append(lines, p.bar()+p.paint(colorDim, answer))
	}
	p.draw(lines)
	fmt.Fprint(p.out.w, "\r\n")
}

// text edits an answer until Enter gives one check accepts; def is the placeholder Enter keeps. An
// accepted answer that approves (when given) turns down ends in ■ instead of ◇.
func (p *prompt) text(title, def string, check func(string) error, approves func(string) bool) (string, error) {
	var buf []rune
	var bad error
	for {
		code, glyph, field, end := colorActive, glyphActive, string(buf), p.paint(colorGutter, glyphEnd)
		if len(buf) == 0 {
			field = p.paint(colorDim, def)
		}
		if p.out.useColor() {
			field += "\x1b[7m \x1b[0m" // a block cursor
		}
		if bad != nil {
			code, glyph, end = colorWarn, glyphWarn, p.paint(colorWarn, glyphEnd+"  "+bad.Error())
		}
		p.draw([]string{p.head(code, glyph, title), p.bar() + field, end})
		switch k := p.key(); k {
		case "enter":
			v := string(buf)
			if v == "" {
				v = def
			}
			if check != nil {
				if bad = check(v); bad != nil {
					continue
				}
			}
			p.done(approves == nil || approves(v), title, v)
			return v, nil
		case "cancel":
			p.done(false, title, "")
			return "", ErrAborted
		case "backspace":
			if len(buf) > 0 {
				buf = buf[:len(buf)-1]
			}
			bad = nil
		default:
			if r, _ := utf8.DecodeRuneInString(k); len(k) == utf8.RuneLen(r) && r >= ' ' && r != utf8.RuneError {
				buf, bad = append(buf, r), nil
			}
		}
	}
}

// key reads the next key: "up", "down", "left", "right", "enter", "backspace", "cancel" (Ctrl+C,
// Esc, or end of input), or the typed character.
func (p *prompt) key() string {
	if len(p.pend) == 0 {
		b := make([]byte, 64)
		n, err := p.in.Read(b)
		if n == 0 && err != nil {
			return "cancel"
		}
		p.pend = b[:n]
	}
	b := p.pend
	take := func(n int, k string) string { p.pend = p.pend[n:]; return k }
	switch {
	case len(b) >= 3 && b[0] == 0x1b && (b[1] == '[' || b[1] == 'O'):
		if k, ok := map[byte]string{'A': "up", 'B': "down", 'C': "right", 'D': "left"}[b[2]]; ok {
			return take(3, k)
		}
		return take(len(b), "") // another sequence: drop it rather than type its bytes
	case b[0] == 0x1b, b[0] == 0x03:
		return take(1, "cancel")
	case b[0] == '\r', b[0] == '\n':
		return take(1, "enter")
	case b[0] == 0x7f, b[0] == '\b':
		return take(1, "backspace")
	}
	_, n := utf8.DecodeRune(b)
	return take(n, string(b[:n]))
}
