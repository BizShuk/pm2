package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/bizshuk/pm2/model"
	"github.com/bizshuk/pm2/process"
	"github.com/bizshuk/pm2/runhistory"
	"github.com/bizshuk/pm2/workflow"
)

func workflowModel(t *testing.T) Model {
	t.Helper()
	m := New("sock", true)
	m.allProcs = []process.ProcessInfo{
		{AppConfig: process.AppConfig{Name: "a", Namespace: "ci"}, ID: 1, LogFile: "/logs/a.log"},
		{AppConfig: process.AppConfig{Name: "b", Namespace: "dev"}, ID: 2, LogFile: "/logs/b.log"},
	}
	m.allWorkflows = []workflow.Status{
		{Config: workflow.Config{Namespace: "ci", Name: "build",
			Stages: []workflow.Stage{{Name: "compile"}, {Name: "test"}}},
			RunID: "r1", LogFile: "/wf/build.r1.log",
			StageLogs: map[string]string{"compile": "/wf/build.r1.compile.log"}},
		{Config: workflow.Config{Namespace: "ci", Name: "deploy"}},
	}
	m.recomputeNamespaces()
	m.applyNamespaceFilter()
	return m
}

// toNamespace moves the chip cursor onto ns.
func toNamespace(t *testing.T, m Model, ns string) Model {
	t.Helper()
	for i, n := range m.namespaces {
		if n == ns {
			m.nsCursor = i
			m.applyNamespaceFilter()
			return m
		}
	}
	t.Fatalf("setup: no namespace %q in %v", ns, m.namespaces)
	return m
}

func press(t *testing.T, m Model, msg tea.KeyMsg) Model {
	t.Helper()
	next, _ := m.Update(msg)
	return next.(Model)
}

var (
	keyDown  = tea.KeyMsg{Type: tea.KeyDown}
	keyUp    = tea.KeyMsg{Type: tea.KeyUp}
	keyEnter = tea.KeyMsg{Type: tea.KeyEnter}
	keyEsc   = tea.KeyMsg{Type: tea.KeyEsc}
)

// TestWorkflowsShareTheirNamespaceWithTasks pins the merge itself: a
// workflow's namespace is a chip like any task's, and its rows follow
// the processes of that namespace — there is no separate workflow tab.
func TestWorkflowsShareTheirNamespaceWithTasks(t *testing.T) {
	m := workflowModel(t)
	want := []string{"All", "ci", "dev"}
	if strings.Join(m.namespaces, ",") != strings.Join(want, ",") {
		t.Fatalf("namespaces = %v, want %v", m.namespaces, want)
	}
	m = toNamespace(t, m, "ci")
	if len(m.procs) != 1 || len(m.flows) != 2 || m.rowCount() != 3 {
		t.Fatalf("ci: procs=%d flows=%d, want 1 and 2", len(m.procs), len(m.flows))
	}
	m = toNamespace(t, m, "dev")
	if len(m.flows) != 0 {
		t.Errorf("dev lists %d workflows of another namespace", len(m.flows))
	}
}

// TestOneCursorWalksProcessesThenWorkflows: down from the last process
// lands on the first workflow, and the log tail follows — the run log
// of a workflow, a process's own log otherwise.
func TestOneCursorWalksProcessesThenWorkflows(t *testing.T) {
	m := toNamespace(t, workflowModel(t), "ci")
	if p, ok := m.selectedProc(); !ok || p.Name != "a" {
		t.Fatalf("start: want process a selected")
	}
	m = press(t, m, keyDown)
	wf, ok := m.selectedFlow()
	if !ok || wf.Name != "build" {
		t.Fatalf("down: want workflow build, got %+v ok=%v", wf, ok)
	}
	if m.logPath != "/wf/build.r1.log" {
		t.Errorf("log tail = %q, want the run log", m.logPath)
	}
	m = press(t, m, keyUp)
	if m.logPath != "/logs/a.log" {
		t.Errorf("log tail = %q, want the process log", m.logPath)
	}
}

// TestStageLayerShowsTheStageLog: Enter on a workflow walks its stages,
// and the tail becomes the selected stage's log in the same run; Esc
// returns to the run log. A stage with no log in that run has no tail.
func TestStageLayerShowsTheStageLog(t *testing.T) {
	m := toNamespace(t, workflowModel(t), "ci")
	m = press(t, m, keyDown)
	m = press(t, m, keyEnter)
	if !m.stageFocus || m.logPath != "/wf/build.r1.compile.log" {
		t.Fatalf("enter: stageFocus=%v log=%q, want the compile stage log", m.stageFocus, m.logPath)
	}
	m = press(t, m, keyDown)
	if m.stageSelected != 1 || m.logPath != "" {
		t.Errorf("stage test: selected=%d log=%q, want no log in this run", m.stageSelected, m.logPath)
	}
	for range 5 {
		m = press(t, m, keyDown)
	}
	if m.stageSelected != 1 {
		t.Errorf("stage cursor = %d, want clamped to 1", m.stageSelected)
	}
	m = press(t, m, keyEsc)
	if m.stageFocus || m.logPath != "/wf/build.r1.log" {
		t.Errorf("esc: stageFocus=%v log=%q, want back on the run log", m.stageFocus, m.logPath)
	}
}

// TestWorkflowTabKeysAddressTheWorkflow pins the workflow tab's verbs:
// every one targets the selected workflow by key through a workflow
// RPC — never a task command, which would address a process.
func TestWorkflowTabKeysAddressTheWorkflow(t *testing.T) {
	wf := workflow.Status{Config: workflow.Config{Namespace: "ci", Name: "nightly"}}
	paused := wf
	paused.Paused = true
	tests := []struct {
		key  string
		wf   workflow.Status
		want model.CommandType
	}{
		{"r", wf, model.CmdWorkflowRestart},
		{"t", wf, model.CmdWorkflowRetry},
		{"p", wf, model.CmdWorkflowPause},
		{"p", paused, model.CmdWorkflowResume},
		{"d", wf, model.CmdWorkflowDelete},
	}
	for _, tt := range tests {
		req, ok := workflowAction(tt.key, tt.wf, "")
		if !ok || req.Command != tt.want || req.Workflow == nil || req.Workflow.Ref != "ci:nightly" {
			t.Errorf("key %q (paused=%v): got %+v ok=%v, want %s on ci:nightly", tt.key, tt.wf.Paused, req, ok, tt.want)
		}
	}
	if _, ok := workflowAction("s", wf, ""); ok {
		t.Error("an unbound key must send nothing")
	}
}

// TestStageLayerKeysAddressTheStage: inside the stage layer, r and p
// name the stage, p toggles on the stage's own paused flag, retry stays
// run-wide, and delete does nothing — a stage lives in the file.
func TestStageLayerKeysAddressTheStage(t *testing.T) {
	wf := workflow.Status{Config: workflow.Config{Namespace: "ci", Name: "nightly", Paused: true,
		Stages: []workflow.Stage{{Name: "build"}, {Name: "ship", Paused: true}}}}

	req, ok := workflowAction("r", wf, "build")
	if !ok || req.Command != model.CmdWorkflowRestart || req.Workflow.Stage != "build" {
		t.Errorf("r: got %+v", req)
	}
	if req, _ := workflowAction("p", wf, "build"); req.Command != model.CmdWorkflowPause || req.Workflow.Stage != "build" {
		t.Errorf("p on an active stage of a paused workflow must pause the stage, got %+v", req)
	}
	if req, _ := workflowAction("p", wf, "ship"); req.Command != model.CmdWorkflowResume {
		t.Errorf("p on a paused stage must resume it, got %s", req.Command)
	}
	if req, _ := workflowAction("t", wf, "build"); req.Command != model.CmdWorkflowRetry || req.Workflow.Stage != "" {
		t.Errorf("t must stay run-wide, got %+v", req)
	}
	if _, ok := workflowAction("d", wf, "build"); ok {
		t.Error("d must do nothing in the stage layer")
	}
}

// TestCursorFollowsTheWorkflowAcrossRefresh: a refresh that adds a
// process above it must not move the cursor off the workflow, nor out
// of its stage layer.
func TestCursorFollowsTheWorkflowAcrossRefresh(t *testing.T) {
	m := toNamespace(t, workflowModel(t), "ci")
	m = press(t, m, keyDown)
	m = press(t, m, keyEnter)

	procs := append([]process.ProcessInfo{
		{AppConfig: process.AppConfig{Name: "0-first", Namespace: "ci"}, ID: 9},
	}, m.allProcs...)
	updated, _ := m.applyRefresh(refreshMsg{procs: procs, workflows: m.allWorkflows})
	m = updated.(Model)

	if wf, ok := m.selectedFlow(); !ok || wf.Name != "build" || !m.stageFocus {
		t.Errorf("cursor left the workflow: selected=%d stageFocus=%v", m.selected, m.stageFocus)
	}
}

// TestWorkflowSelectionClampsOnShrink covers a workflow being deleted
// while its row is selected.
func TestWorkflowSelectionClampsOnShrink(t *testing.T) {
	m := toNamespace(t, workflowModel(t), "ci")
	m.selected = 2 // deploy

	updated, _ := m.applyRefresh(refreshMsg{
		procs: m.allProcs,
		workflows: []workflow.Status{
			{
				Config:     workflow.Config{Namespace: "ci", Name: "build"},
				LastStatus: runhistory.StatusSuccess,
				LastRunAt:  time.Now(),
			},
		},
	})
	m = updated.(Model)

	if m.selected != 1 || m.stageFocus {
		t.Errorf("selected = %d, want clamped to the last row 1", m.selected)
	}
}

// TestWorkflowRowRendersInTheNamespace renders the whole monitor with a
// workflow selected: its row in the task list, its stages on the right.
func TestWorkflowRowRendersInTheNamespace(t *testing.T) {
	m := toNamespace(t, workflowModel(t), "ci")
	m = press(t, m, keyDown)
	m.width, m.height = 120, 40

	out := m.View()
	for _, want := range []string{"TASKS", "build", "deploy", "never run", "WORKFLOW — BUILD", "STAGES", "compile"} {
		if !strings.Contains(out, want) {
			t.Errorf("rendered monitor missing %q:\n%s", want, out)
		}
	}
}
