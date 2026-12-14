package tui

import "github.com/bizshuk/pm2/tui/views"

// visibleRows is the task list after folded projects collapse to one row.
func (m Model) visibleRows() []views.Row {
	return views.VisibleRows(m.procs, m.flows, m.folded)
}

// toggleFold collapses the project under the cursor, or opens it when
// that project is already a summary row.
func (m *Model) toggleFold() {
	row, ok := views.RowAt(m.visibleRows(), m.selected)
	if !ok || row.Count < 2 {
		return
	}
	if row.Folded {
		m.unfoldCurrent()
		return
	}
	m.foldCurrent()
}

// foldCurrent collapses the project under the cursor when it has more
// than one task. The cursor lands on that project's summary row.
func (m *Model) foldCurrent() {
	rows := m.visibleRows()
	row, ok := views.RowAt(rows, m.selected)
	if !ok || row.Count < 2 || row.Folded {
		return
	}
	if m.folded == nil {
		m.folded = map[string]bool{}
	}
	m.folded[row.Key] = true
	for _, summary := range m.visibleRows() {
		if summary.Key == row.Key {
			m.selected = summary.Full
			break
		}
	}
	m.stageFocus = false
}

// unfoldCurrent opens the project under the cursor. A row that is
// already open stays as it is.
func (m *Model) unfoldCurrent() {
	row, ok := views.RowAt(m.visibleRows(), m.selected)
	if !ok || !row.Folded {
		return
	}
	delete(m.folded, row.Key)
	m.stageFocus = false
}

// snapVisible moves the cursor onto a drawn row. A refresh can leave it
// on a member hidden inside a folded project.
func (m *Model) snapVisible() {
	rows := m.visibleRows()
	if len(rows) == 0 {
		m.selected = 0
		return
	}
	if _, ok := views.RowAt(rows, m.selected); ok {
		return
	}
	best := rows[0].Full
	for _, row := range rows {
		if row.Full <= m.selected {
			best = row.Full
		}
	}
	m.selected = best
	m.stageFocus = false
}
