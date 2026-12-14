package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/bizshuk/pm2/process"
	"github.com/bizshuk/pm2/workflow"
)

func searchModel(names ...string) Model {
	m := New("sock", true)
	procs := make([]process.ProcessInfo, len(names))
	for i, name := range names {
		procs[i] = process.ProcessInfo{AppConfig: process.AppConfig{Name: name}, ID: i + 1}
	}
	next, _ := m.Update(refreshMsg{procs: procs})
	return next.(Model)
}

func send(m Model, msg tea.Msg) Model {
	next, _ := m.Update(msg)
	return next.(Model)
}

func runeKey(r rune) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}
}

func namesOf(m Model) []string {
	out := make([]string, 0, m.rowCount())
	for _, p := range m.procs {
		out = append(out, p.Name)
	}
	for _, wf := range m.flows {
		out = append(out, wf.Name)
	}
	return out
}

func TestSlashStartsSearchWithoutFiringKeys(t *testing.T) {
	m := searchModel("alpha", "beta")
	m = send(m, runeKey('/'))
	if !m.searching {
		t.Fatal("typing / should start search")
	}
	before := m.selected
	m = send(m, runeKey('q'))
	m = send(m, runeKey('j'))
	if !m.searching || m.query != "qj" {
		t.Fatalf("letters while searching should type, searching=%v query=%q", m.searching, m.query)
	}
	if m.selected != before {
		t.Fatalf("j while searching moved the cursor from %d to %d", before, m.selected)
	}
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if cmd == nil {
		t.Fatal("ctrl+c while searching should still quit")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatalf("ctrl+c should quit, got %T", cmd())
	}
}

func TestSearchFiltersBySubsequenceAsTyped(t *testing.T) {
	m := searchModel("alpha", "alpine", "beta")
	m = send(m, runeKey('/'))
	m = send(m, runeKey('a'))
	m = send(m, runeKey('h'))
	got := namesOf(m)
	if strings.Join(got, ",") != "alpha" {
		t.Fatalf("query ah should keep alpha (a…h), got %v", got)
	}
	if !m.searching {
		t.Fatal("the list filters while the prompt is still open")
	}
}

func TestSearchIsCaseInsensitive(t *testing.T) {
	m := searchModel("Alpha")
	m = send(m, runeKey('/'))
	m = send(m, runeKey('A'))
	m = send(m, runeKey('L'))
	if namesOf(m)[0] != "Alpha" || len(m.procs) != 1 {
		t.Fatalf("AL should match Alpha, got %v", namesOf(m))
	}
}

func TestEnterKeepsFilterAndEscClears(t *testing.T) {
	m := searchModel("alpha", "alpine", "beta")
	for _, r := range []rune{'/', 'a', 'l'} {
		m = send(m, runeKey(r))
	}
	m = send(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.searching {
		t.Fatal("enter should leave the prompt")
	}
	if m.query != "al" || len(m.procs) != 2 {
		t.Fatalf("enter should keep the filter, query=%q rows=%v", m.query, namesOf(m))
	}
	m = send(m, tea.KeyMsg{Type: tea.KeyDown})
	if m.selected != 1 {
		t.Fatalf("navigation works again after enter, selected=%d", m.selected)
	}
	kept := stripANSI(m.View())
	if !strings.Contains(kept, "/al") {
		t.Fatalf("a kept filter should stay visible, got %q", kept)
	}
	if !strings.Contains(kept, "All") {
		t.Fatalf("enter should give the namespace bar back, got %q", kept)
	}

	m = send(m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.searching || m.query != "" {
		t.Fatalf("esc should clear the search, searching=%v query=%q", m.searching, m.query)
	}
	if len(m.procs) != 3 {
		t.Fatalf("esc should restore every row, got %v", namesOf(m))
	}
}

func TestEscWhileTypingClearsTheSearch(t *testing.T) {
	m := searchModel("alpha", "beta")
	m = send(m, runeKey('/'))
	m = send(m, runeKey('a'))
	m = send(m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.searching || m.query != "" || len(m.procs) != 2 {
		t.Fatalf("esc exits search, searching=%v query=%q rows=%v", m.searching, m.query, namesOf(m))
	}
}

func TestBackspaceEditsTheQuery(t *testing.T) {
	m := searchModel("alpha", "beta")
	for _, r := range []rune{'/', 'a', 'l', 'x'} {
		m = send(m, runeKey(r))
	}
	m = send(m, tea.KeyMsg{Type: tea.KeyBackspace})
	if m.query != "al" || len(m.procs) != 1 || m.procs[0].Name != "alpha" {
		t.Fatalf("backspace should drop the last rune, query=%q rows=%v", m.query, namesOf(m))
	}
}

func TestSearchAlsoMatchesWorkflowNames(t *testing.T) {
	m := searchModel("worker")
	m.allWorkflows = []workflow.Status{{Config: workflow.Config{Name: "nightly-build"}}}
	m.recomputeNamespaces()
	m.applyNamespaceFilter()
	m = send(m, runeKey('/'))
	m = send(m, runeKey('n'))
	m = send(m, runeKey('b'))
	got := namesOf(m)
	if strings.Join(got, ",") != "nightly-build" {
		t.Fatalf("nb should match the workflow name, got %v", got)
	}
}

func TestSearchSurvivesRefresh(t *testing.T) {
	m := searchModel("alpha", "beta")
	for _, r := range []rune{'/', 'a', 'h'} {
		m = send(m, runeKey(r))
	}
	m = send(m, tea.KeyMsg{Type: tea.KeyEnter})
	next, _ := m.Update(refreshMsg{procs: []process.ProcessInfo{
		{AppConfig: process.AppConfig{Name: "beta"}, ID: 2},
		{AppConfig: process.AppConfig{Name: "alpha"}, ID: 1},
		{AppConfig: process.AppConfig{Name: "gamma"}, ID: 3},
	}})
	m = next.(Model)
	if m.query != "ah" || len(m.procs) != 1 || m.procs[0].Name != "alpha" {
		t.Fatalf("refresh should keep the filter, query=%q rows=%v", m.query, namesOf(m))
	}
}

func TestSearchPromptReplacesTheNamespaceBar(t *testing.T) {
	m := searchModel("alpha")
	m = send(m, runeKey('/'))
	m = send(m, runeKey('a'))
	out := m.View()
	if !strings.Contains(out, "/a") {
		t.Fatalf("the banner should show the query, got %q", out)
	}
	if strings.Contains(stripANSI(out), "All") {
		t.Fatalf("search should replace the namespace bar, got %q", stripANSI(out))
	}
}

func stripANSI(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			i += 2
			for i < len(s) && s[i] != 'm' {
				i++
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
