package daemon

import (
	"strings"
	"testing"

	"github.com/bizshuk/pm2/runhistory"
	"github.com/bizshuk/pm2/workflow"
)

func TestWorkflowFailureNotifiesOnceWithFailedStageLogs(t *testing.T) {
	home := t.TempDir()
	pm := newTestPM(t, home)
	defer pm.KillAll()
	rec := &recordingNotifier{}
	pm.SetNotifier(rec)

	cfg := workflow.Config{Category: "stock", Name: "daily", ContinueOnError: true, Stages: []workflow.Stage{
		{Name: "fetch", Script: "echo fetch-broke; exit 4"},
		{Name: "process", Script: "echo processed"},
	}}
	cfg.Normalize("")
	if _, _, err := pm.RegisterWorkflows([]workflow.Config{cfg}); err != nil {
		t.Fatalf("register: %v", err)
	}
	run, err := pm.RunWorkflow("stock:daily", runhistory.TriggerManual, true)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if run.Status != runhistory.StatusFailed || run.Stages[1].Status != runhistory.StatusSuccess {
		t.Fatalf("want failed run with stage 2 still run, got %s / %s", run.Status, run.Stages[1].Status)
	}

	msgs := rec.snapshot()
	if len(msgs) != 1 {
		t.Fatalf("got %d notifications, want 1", len(msgs))
	}
	for _, want := range []string{"PM2 Workflow Failed", "stock:daily", "fetch", "fetch-broke"} {
		if !strings.Contains(msgs[0], want) {
			t.Errorf("message missing %q:\n%s", want, msgs[0])
		}
	}
	if strings.Contains(msgs[0], "Stage `process`") {
		t.Errorf("successful stage must not be reported:\n%s", msgs[0])
	}
}

func TestSuccessfulWorkflowDoesNotNotify(t *testing.T) {
	pm := newTestPM(t, t.TempDir())
	defer pm.KillAll()
	rec := &recordingNotifier{}
	pm.SetNotifier(rec)

	cfg := workflow.Config{Category: "stock", Name: "ok", Stages: []workflow.Stage{{Name: "a", Script: "true"}}}
	cfg.Normalize("")
	if _, _, err := pm.RegisterWorkflows([]workflow.Config{cfg}); err != nil {
		t.Fatalf("register: %v", err)
	}
	if _, err := pm.RunWorkflow("stock:ok", runhistory.TriggerManual, true); err != nil {
		t.Fatalf("run: %v", err)
	}
	if n := len(rec.snapshot()); n != 0 {
		t.Fatalf("got %d notifications, want 0", n)
	}
}
