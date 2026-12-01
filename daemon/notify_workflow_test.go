package daemon

import (
	"strings"
	"testing"

	"github.com/bizshuk/pm2/runhistory"
	"github.com/bizshuk/pm2/workflow"
)

// TestEachFailedStageNotifiesLikeATask: a stage is a task run, so each
// failed stage sends its own task-failure message with the workflow,
// run, and stage as metadata — two failures, two messages.
func TestEachFailedStageNotifiesLikeATask(t *testing.T) {
	home := t.TempDir()
	pm := newTestPM(t, home)
	defer pm.KillAll()
	rec := &recordingNotifier{}
	pm.SetNotifier(rec)

	cfg := workflow.Config{Namespace: "stock", Name: "daily", Stages: []workflow.Stage{
		{Name: "fetch", Script: "echo fetch-broke; exit 4", DependsOn: []string{}},
		{Name: "rank", Script: "echo rank-broke >&2; exit 5", DependsOn: []string{}},
		{Name: "process", Script: "echo processed", DependsOn: []string{"fetch", "rank"}, ContinueOnError: []string{"fetch", "rank"}},
	}}
	cfg.Normalize("")
	if _, _, err := pm.RegisterWorkflows([]workflow.Config{cfg}, false); err != nil {
		t.Fatalf("register: %v", err)
	}
	run, err := pm.RunWorkflow("stock:daily", runhistory.TriggerManual, true, nil)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if run.Status != runhistory.StatusFailed || run.Stages[2].Status != runhistory.StatusSuccess {
		t.Fatalf("want failed run with process still run, got %s / %s", run.Status, run.Stages[2].Status)
	}

	msgs := rec.snapshot()
	if len(msgs) != 2 {
		t.Fatalf("got %d notifications, want one per failed stage (2):\n%s", len(msgs), strings.Join(msgs, "\n---\n"))
	}
	all := strings.Join(msgs, "\n---\n")
	for _, want := range []string{
		"PM2 Task Failed", "stock:daily/fetch", "stock:daily/rank", run.ID,
		"exited with code 4", "exited with code 5", "fetch-broke", "rank-broke", "trigger: `manual`",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("messages missing %q:\n%s", want, all)
		}
	}
	if strings.Contains(all, "stock:daily/process") {
		t.Errorf("a successful stage must not be reported:\n%s", all)
	}
}

func TestSuccessfulWorkflowDoesNotNotify(t *testing.T) {
	pm := newTestPM(t, t.TempDir())
	defer pm.KillAll()
	rec := &recordingNotifier{}
	pm.SetNotifier(rec)

	cfg := workflow.Config{Namespace: "stock", Name: "ok", Stages: []workflow.Stage{{Name: "a", Script: "true"}}}
	cfg.Normalize("")
	if _, _, err := pm.RegisterWorkflows([]workflow.Config{cfg}, false); err != nil {
		t.Fatalf("register: %v", err)
	}
	if _, err := pm.RunWorkflow("stock:ok", runhistory.TriggerManual, true, nil); err != nil {
		t.Fatalf("run: %v", err)
	}
	if n := len(rec.snapshot()); n != 0 {
		t.Fatalf("got %d notifications, want 0", n)
	}
}
