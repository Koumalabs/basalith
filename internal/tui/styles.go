package tui

import (
	"strings"

	"charm.land/lipgloss/v2"
)

// Colors of the mockup. Nothing depends on them: the symbols (✓ ✗ ⠼ ○)
// are enough without color.
const (
	colorOK      = "#3ecf8e"
	colorFailed  = "#e5484d"
	colorRunning = "#f5a524"
	colorDim     = "#a1a1a1"
)

// styles groups the styles of the interface. The zero value applies nothing: it is
// the rendering of the tests (.golden files, without any ANSI sequence).
type styles struct {
	ok, failed, running, dim, bold lipgloss.Style
}

// newStyles: false color (NO_COLOR) gives the zero value: no ANSI sequence.
func newStyles(color bool) styles {
	if !color {
		return styles{}
	}
	s := styles{bold: lipgloss.NewStyle().Bold(true)}
	s.ok = lipgloss.NewStyle().Foreground(lipgloss.Color(colorOK))
	s.failed = lipgloss.NewStyle().Foreground(lipgloss.Color(colorFailed))
	s.running = lipgloss.NewStyle().Foreground(lipgloss.Color(colorRunning))
	s.dim = lipgloss.NewStyle().Foreground(lipgloss.Color(colorDim))
	return s
}

// width is the displayed width of a text (ANSI sequences ignored).
func width(s string) int { return lipgloss.Width(s) }

// padTo pads s with spaces up to column col (at least one
// space if s already goes past it).
func padTo(s string, col int) string {
	n := col - width(s)
	if n < 1 {
		n = 1
	}
	return s + strings.Repeat(" ", n)
}

// wrap breaks text at spaces to fit in w columns: the first line
// starts with first, the following ones with rest (hanging indent). A word longer
// than the line stays whole.
func wrap(text string, w int, first, rest string) []string {
	var lines []string
	prefix := first
	line := ""
	for _, word := range strings.Fields(text) {
		switch {
		case line == "":
			line = word
		case width(prefix)+width(line)+1+width(word) <= w:
			line += " " + word
		default:
			lines = append(lines, prefix+line)
			prefix, line = rest, word
		}
	}
	return append(lines, prefix+line)
}

// truncate shortens s to w columns. It first cuts before a separator
// ("·", ",", ":", "("), to keep a readable label, otherwise it
// truncates with "…".
func truncate(s string, w int) string {
	if width(s) <= w {
		return s
	}
	best := ""
	for _, sep := range []string{" · ", ", ", ": ", " ("} {
		for i := strings.LastIndex(s, sep); i > 0; i = strings.LastIndex(s[:i], sep) {
			if head := s[:i]; width(head) <= w {
				if width(head) > width(best) {
					best = head
				}
				break
			}
		}
	}
	if best != "" {
		return best
	}
	return cut(s, w)
}

// cut truncates s to w columns, with "…" if it is cut.
func cut(s string, w int) string {
	if width(s) <= w {
		return s
	}
	r := []rune(s)
	for len(r) > 0 && width(string(r))+1 > w {
		r = r[:len(r)-1]
	}
	return string(r) + "…"
}
