package cmd

import (
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"

	"lodev/internal/ui"
)

var sgrCode = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// cellWidth counts a cell's visible runes, skipping color codes.
// shortcut: a wide (CJK, emoji) rune counts as one column, measure display width if such cells appear.
func cellWidth(s string) int { return utf8.RuneCountInString(sgrCode.ReplaceAllString(s, "")) }

// renderTable draws a bordered table; a cell may span several lines with "\n".
func renderTable(headers []string, rows [][]string) string {
	widths := make([]int, len(headers))
	for _, r := range append([][]string{headers}, rows...) {
		for i, c := range r {
			for _, l := range strings.Split(c, "\n") {
				widths[i] = max(widths[i], cellWidth(l))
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
				b.WriteString("│ ")
				b.WriteString(c)
				b.WriteString(strings.Repeat(" ", w-cellWidth(c)+1))
			}
			b.WriteString("│")
		}
		return b.String()
	}
	bold := make([]string, len(headers))
	for i, h := range headers {
		bold[i] = ui.Paint("1", h)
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
		return ui.Paint(code, status)
	}
	return status
}

// printTable writes the table to w (stdout or a test buffer); ui.Paint left colors off a pipe and NO_COLOR.
func printTable(w io.Writer, headers []string, rows [][]string) {
	fmt.Fprintln(w, renderTable(headers, rows))
}
