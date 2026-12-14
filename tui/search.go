package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/bizshuk/pm2/process"
	"github.com/bizshuk/pm2/workflow"
)

// handleSearchKey owns the keyboard while `/` search is open.
// Letters go into the query — `q` must not quit — and the list narrows
// on each one. Enter leaves the prompt and keeps the filter. Esc
// drops it. ctrl+c still quits, because that is how you leave the TUI
// from any mode.
func (m Model) handleSearchKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c":
		return m, tea.Quit
	case "esc":
		return m.clearSearch()
	case "enter":
		m.searching = false
		return m, nil
	case "backspace", "ctrl+h":
		r := []rune(m.query)
		if len(r) > 0 {
			m.query = string(r[:len(r)-1])
		}
		return m, m.requery()
	}
	if msg.Type == tea.KeyRunes {
		m.query += string(msg.Runes)
		return m, m.requery()
	}
	return m, nil
}

// clearSearch exits the prompt and shows the namespace's full list again.
func (m Model) clearSearch() (tea.Model, tea.Cmd) {
	m.searching = false
	m.query = ""
	return m, m.requery()
}

// requery reapplies the namespace and the query, then puts the cursor
// back on the same task when it is still in the list.
func (m *Model) requery() tea.Cmd {
	subject := m.selectedSubject()
	m.applyNamespaceFilter()
	m.sortProcs()
	m.selectSubject(subject)
	m.clampStage()
	return m.followCursor()
}

// matchQuery reports whether name contains query as a subsequence,
// ignoring case. An empty query matches everything. "ah" matches
// "alpha" and does not match "alpine".
func matchQuery(query, name string) bool {
	q := []rune(strings.ToLower(query))
	if len(q) == 0 {
		return true
	}
	i := 0
	for _, r := range strings.ToLower(name) {
		if r == q[i] {
			i++
			if i == len(q) {
				return true
			}
		}
	}
	return false
}

func filterProcs(procs []process.ProcessInfo, query string) []process.ProcessInfo {
	out := make([]process.ProcessInfo, 0, len(procs))
	for _, p := range procs {
		if matchQuery(query, p.Name) {
			out = append(out, p)
		}
	}
	return out
}

func filterFlows(flows []workflow.Status, query string) []workflow.Status {
	out := make([]workflow.Status, 0, len(flows))
	for _, wf := range flows {
		if matchQuery(query, wf.Name) {
			out = append(out, wf)
		}
	}
	return out
}
