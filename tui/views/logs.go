package views

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/bizshuk/pm2/tui/theme"
)

// noLogEntries is what an empty task log says.
const noLogEntries = "(no log entries)"

// RenderLogs renders the tail of the selected row's log inside the
// right panel. The logs slice is whatever the controller has stored —
// nil means "still loading", an empty slice means there is nothing to
// show, which empty explains.
func RenderLogs(name string, logs []string, empty string, w, h int) string {
	hdr := secHeader(fmt.Sprintf("logs — %s", name), w)
	blank := strings.Repeat(" ", w)

	var rows []string
	if logs == nil {
		rows = append(rows, lipgloss.NewStyle().Width(w).Padding(0, 1).Foreground(theme.Muted).Render("loading..."))
	} else {
		for _, l := range logs {
			rows = append(rows, lipgloss.NewStyle().Width(w).Padding(0, 1).Foreground(theme.Muted).Render(Crop(l, w-3)))
		}
		if len(rows) == 0 {
			rows = append(rows, lipgloss.NewStyle().Width(w).Padding(0, 1).Foreground(theme.Muted).Render(empty))
		}
	}
	for len(rows) < h {
		rows = append(rows, blank)
	}
	visible := rows
	if len(visible) > h {
		visible = visible[len(visible)-h:]
	}
	return hdr + "\n" + strings.Join(visible, "\n")
}
