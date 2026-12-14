package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/bizshuk/pm2/process"
	"github.com/bizshuk/pm2/tui/views"
)

func projectList() Model {
	m := New("sock", true)
	m.SortBy = SortByName
	m.procs = []process.ProcessInfo{
		{AppConfig: process.AppConfig{Name: "Pm2 Backup - Daily", Namespace: "Infra"}, ID: 1},
		{AppConfig: process.AppConfig{Name: "Pm2 Classify Photo - Daily", Namespace: "Infra"}, ID: 2},
		{AppConfig: process.AppConfig{Name: "Voice Transcribe - Hourly", Namespace: "Infra"}, ID: 3},
	}
	return m
}

func TestFoldHidesSameProject(t *testing.T) {
	m := projectList()
	m.selected = 1
	res, _ := m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = res.(Model)
	rows := m.visibleRows()
	if len(rows) != 2 {
		t.Fatalf("visible rows = %d, want 2 (Pm2 summary + Voice)", len(rows))
	}
	if !rows[0].Folded || rows[0].Project != "Pm2" || rows[0].Count != 2 {
		t.Fatalf("summary = %+v", rows[0])
	}
	if m.selected != 0 {
		t.Fatalf("cursor = %d, want the Pm2 summary", m.selected)
	}
	out := views.RenderLeftPane(views.ViewContext{
		Procs: m.procs, Selected: m.selected, Folded: m.folded,
	}, 40, 8)
	if strings.Contains(out, "Classify") || !strings.Contains(out, "Voice") {
		t.Fatalf("folded pane:\n%s", out)
	}

	res, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = res.(Model)
	if len(m.visibleRows()) != 3 {
		t.Fatalf("unfolded rows = %d, want 3", len(m.visibleRows()))
	}
}

func TestSingleTaskDoesNotFold(t *testing.T) {
	m := projectList()
	m.selected = 2
	res, _ := m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = res.(Model)
	if len(m.visibleRows()) != 3 || m.selected != 2 {
		t.Fatalf("a lone project folded: rows=%d selected=%d", len(m.visibleRows()), m.selected)
	}
}

func TestCursorSkipsFoldedMembers(t *testing.T) {
	m := projectList()
	m.selected = 0
	m.foldCurrent()
	m.selected = 0
	_ = m.moveCursor(+1)
	if m.selected != 2 {
		t.Fatalf("down from a folded project landed on %d, want Voice", m.selected)
	}
}
