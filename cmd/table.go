package cmd

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/term"
)

var ansiCode = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// width counts a cell's visible runes, skipping color codes.
// shortcut: a wide (CJK, emoji) rune counts as one column, measure display width if such cells appear.
func width(s string) int { return utf8.RuneCountInString(ansiCode.ReplaceAllString(s, "")) }

// renderTable draws a bordered table; a cell may span several lines with "\n".
func renderTable(headers []string, rows [][]string) string {
	widths := make([]int, len(headers))
	for _, r := range append([][]string{headers}, rows...) {
		for i, c := range r {
			for _, l := range strings.Split(c, "\n") {
				widths[i] = max(widths[i], width(l))
			}
		}
	}
	rule := func(l, m, r string) string {
		parts := make([]string, len(widths))
		for i, w := range widths {
			parts[i] = strings.Repeat("─", w+2)
		}
		return l + strings.Join(parts, m) + r
	}
	line := func(cells []string) string {
		lines := make([][]string, len(widths))
		height := 1
		for i := range widths {
			if i < len(cells) {
				lines[i] = strings.Split(cells[i], "\n")
			}
			height = max(height, len(lines[i]))
		}
		var b strings.Builder
		for h := range height {
			if h > 0 {
				b.WriteString("\n")
			}
			for i, w := range widths {
				c := ""
				if h < len(lines[i]) {
					c = lines[i][h]
				}
				b.WriteString("│ " + c + strings.Repeat(" ", w-width(c)) + " ")
			}
			b.WriteString("│")
		}
		return b.String()
	}
	bold := make([]string, len(headers))
	for i, h := range headers {
		bold[i] = "\x1b[1m" + h + "\x1b[m"
	}
	out := []string{rule("╭", "┬", "╮"), line(bold), rule("├", "┼", "┤")}
	for _, r := range rows {
		out = append(out, line(r))
	}
	return strings.Join(append(out, rule("╰", "┴", "╯")), "\n")
}

// statusColors colors a project's status in lodev list: running, or not running.
var statusColors = map[string]string{"running": "32", "stopped": "31", "exited": "31"}

func paintStatus(status string) string {
	if code, ok := statusColors[status]; ok {
		return "\x1b[" + code + "m" + status + "\x1b[m"
	}
	return status
}

// printTable writes the table to w, dropping colors w cannot show (a pipe, NO_COLOR).
func printTable(w io.Writer, headers []string, rows [][]string) {
	s := renderTable(headers, rows)
	if f, ok := w.(*os.File); !ok || !term.IsTerminal(int(f.Fd())) || os.Getenv("NO_COLOR") != "" {
		s = ansiCode.ReplaceAllString(s, "")
	}
	fmt.Fprintln(w, s)
}
