package ui

// Glyphs and colors of the clack-style components (spinner, progress, prompts, stream).
const (
	glyphBar      = "│"
	glyphActive   = "◆"
	glyphDone     = "◇"
	glyphFail     = "■"
	glyphWarn     = "▲"
	glyphRadioOn  = "●"
	glyphRadioOff = "○"
	glyphEnd      = "└"
	glyphFill     = "━"

	colorActive = "36" // cyan
	colorDone   = "32" // green
	colorFail   = "31" // red, also cancelled
	colorWarn   = "33" // yellow
	colorGutter = "90" // gray
	colorDim    = "2"  // inactive or finished content
)

// frames is the spinner animation; spinFrames is swapped in tests.
var frames = []string{"◒", "◐", "◓", "◑"}

// paint colors text with an SGR code when s gets color (NO_COLOR and TTY decide).
func (s *stream) paint(code, text string) string {
	if s.useColor() {
		return "\x1b[" + code + "m" + text + "\x1b[0m"
	}
	return text
}

// paint colors text for stdout.
func paint(code, text string) string { return out.paint(code, text) }

// Paint colors text with an SGR code (e.g. "32" green, "1" bold) when stdout gets color.
func Paint(code, text string) string { return paint(code, text) }

// ForceColor makes stdout get color, for tests in other packages; the returned func undoes it.
func ForceColor() (restore func()) {
	old := out
	out = &stream{w: old.w, color: true, tty: old.isTerm(), decided: true}
	return func() { out = old }
}
