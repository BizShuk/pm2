package views

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bizshuk/pm2/process"
	"github.com/bizshuk/pm2/runhistory"
	"github.com/bizshuk/pm2/workflow"
)

func sampleWorkflows() []workflow.Status {
	return []workflow.Status{
		{
			Config: workflow.Config{
				Namespace: "ci",
				Name:      "build",
				Cron:      "0 3 * * *",
				Timeout:   "30m",
				Stages: []workflow.Stage{
					{Name: "unit", Script: "npm", Args: []string{"test"}},
					{Name: "deploy", Subtasks: []workflow.Stage{
						{Name: "bounce", Script: "./bounce.sh", DependsOn: []string{}},
						{Name: "publish", Script: "./publish.sh", DependsOn: []string{}},
					}},
				},
			},
			LastStatus: runhistory.StatusSuccess,
			LastRunAt:  time.Now().Add(-2 * time.Hour),
		},
		{
			Config:     workflow.Config{Namespace: workflow.DefaultNamespace, Name: "nightly"},
			Running:    true,
			RunID:      "20260828T030012-a1b2c3",
			LastStatus: runhistory.StatusFailed,
		},
	}
}

// TestLeftPaneListsWorkflowsAfterProcesses pins the merge: a workflow
// is a larger task, so it is a row of its namespace beside the
// processes, marked ◆ and carrying its state where a process carries
// its uptime — a workflow is idle between triggers, so uptime would
// read "—" forever.
func TestLeftPaneListsWorkflowsAfterProcesses(t *testing.T) {
	ctx := ViewContext{
		Procs:     []process.ProcessInfo{{AppConfig: process.AppConfig{Name: "api"}, ID: 1}},
		Workflows: sampleWorkflows(),
	}
	out := RenderLeftPane(ctx, 40, 20)

	for _, want := range []string{"api", "build", "success", "nightly", "running", workflowGlyph} {
		if !strings.Contains(out, want) {
			t.Errorf("left pane missing %q:\n%s", want, out)
		}
	}
	if strings.Index(out, "api") > strings.Index(out, "build") {
		t.Errorf("workflows must follow the processes:\n%s", out)
	}
	if strings.Contains(out, "ci:build") {
		t.Errorf("a row shows the bare name; the namespace is the chip:\n%s", out)
	}
}

// TestLeftPaneScrollsToTheSelection: a namespace's processes and
// workflows together can outgrow the pane, and the selected row must
// stay on screen.
func TestLeftPaneScrollsToTheSelection(t *testing.T) {
	var procs []process.ProcessInfo
	for i := range 10 {
		procs = append(procs, process.ProcessInfo{AppConfig: process.AppConfig{Name: fmt.Sprintf("proc-%02d", i)}, ID: i})
	}
	ctx := ViewContext{Procs: procs, Workflows: sampleWorkflows(), Selected: 11}
	out := RenderLeftPane(ctx, 40, 5)
	if !strings.Contains(out, "nightly") {
		t.Errorf("the selected last row is scrolled off:\n%s", out)
	}
	if strings.Contains(out, "proc-00") {
		t.Errorf("the pane did not scroll:\n%s", out)
	}
}

// TestRightPaneShowsWorkflowDetailAndRunLog: a workflow row swaps the
// process fields for its stages, and the tail under them is the run's
// own log until a stage is selected.
func TestRightPaneShowsWorkflowDetailAndRunLog(t *testing.T) {
	wf := sampleWorkflows()[1]
	wf.Stages = []workflow.Stage{{Name: "fetch", Script: "true"}}
	wf.LogFile = "/state/workflows/logs/default-nightly.run.log"
	ctx := ViewContext{Workflows: []workflow.Status{wf}, Logs: []string{"[fetch] hello"}}

	out := RenderRightPane(ctx, 80, 50)
	for _, want := range []string{"TASK — NIGHTLY", "SUBTASKS", "fetch", "RUN " + strings.ToUpper(wf.RunID), "[fetch] hello"} {
		if !strings.Contains(out, want) {
			t.Errorf("right pane missing %q:\n%s", want, out)
		}
	}

	ctx.StageFocus = true
	out = RenderRightPane(ctx, 80, 50)
	if !strings.Contains(out, "NIGHTLY › FETCH") {
		t.Errorf("stage layer should title the tail with the stage:\n%s", out)
	}
}

// TestWorkflowLogTitleExplainsAMissingLog: "no log entries" would be a
// lie for a workflow that never ran, or a stage a retry carried over.
func TestWorkflowLogTitleExplainsAMissingLog(t *testing.T) {
	never := workflow.Status{Config: workflow.Config{Name: "w", Stages: []workflow.Stage{{Name: "a"}}}}
	if _, empty := workflowLogTitle(never, false, 0); empty != "(never run)" {
		t.Errorf("never-run workflow: %q", empty)
	}
	ran := never
	ran.RunID = "20260101T000000-abcdef"
	if _, empty := workflowLogTitle(ran, true, 0); !strings.Contains(empty, "did not execute") {
		t.Errorf("stage without a log in the run: %q", empty)
	}
}

// TestWorkflowDetailListsSubtasksInOrder is the pane's whole purpose: a
// task's identity is the subtasks it runs, every depth listed by full
// name with the dependencies the run sees.
func TestWorkflowDetailListsSubtasksInOrder(t *testing.T) {
	out := RenderWorkflowDetail(sampleWorkflows()[0], 90, false, 0)

	for _, want := range []string{"1.", "unit", "npm test", "2.", "deploy/bounce", "3.", "deploy/publish", "← [unit]"} {
		if !strings.Contains(out, want) {
			t.Errorf("task detail missing %q:\n%s", want, out)
		}
	}
	if i, j := strings.Index(out, "unit"), strings.Index(out, "deploy/bounce"); i > j {
		t.Errorf("subtasks rendered out of order:\n%s", out)
	}
}

// TestWorkflowDetailNamesTheTriggerWhenUnscheduled documents the state
// the user asked the tab to show: a workflow with no cron is waiting to
// be triggered, not misconfigured.
func TestWorkflowDetailNamesTheTriggerWhenUnscheduled(t *testing.T) {
	out := RenderWorkflowDetail(sampleWorkflows()[1], 70, false, 0)
	if !strings.Contains(out, "on trigger") {
		t.Errorf("unscheduled workflow should say it waits for a trigger:\n%s", out)
	}
	if !strings.Contains(out, "20260828T030012-a1b2c3") {
		t.Errorf("a running workflow should show its run id:\n%s", out)
	}
}

// TestWorkflowFooterListsWorkflowActions keeps the legend in step with
// the keys a workflow row binds, and drops the task-only sort.
func TestWorkflowFooterListsWorkflowActions(t *testing.T) {
	out := RenderFooter(ViewContext{Width: 160, SortBy: "name", Workflows: sampleWorkflows()})
	for _, want := range []string{"subtasks", "restart", "pause/resume", "delete", "navigate"} {
		if !strings.Contains(out, want) {
			t.Errorf("workflow footer missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "sort") || strings.Contains(out, "retry") {
		t.Errorf("task-with-subtasks footer advertises sort or retry:\n%s", out)
	}
}

// TestHeaderCountsBothKinds: the namespace lists processes and
// workflows, and the title bar counts each.
func TestHeaderCountsBothKinds(t *testing.T) {
	ctx := ViewContext{
		Width:     120,
		Updated:   time.Now(),
		Procs:     []process.ProcessInfo{{ID: 1}},
		Workflows: sampleWorkflows(),
	}
	out := RenderHeader(ctx)
	if !strings.Contains(out, "1 processes · 2 workflows") {
		t.Errorf("header should count processes and workflows:\n%s", out)
	}
}
