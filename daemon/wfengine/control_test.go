package wfengine

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bizshuk/pm2/runhistory"
	"github.com/bizshuk/pm2/workflow"
)

// counterStage appends one line to file every time it runs, then runs sh.
func counterStage(name, file, sh string) workflow.Stage {
	return stage(name, "echo x >> "+file+"; "+sh)
}

func runs(t *testing.T, file string) int {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		return 0
	}
	return strings.Count(string(data), "x")
}

// TestRetryRunsOnlyWhatDidNotSucceed: a, then b fails (toggle file),
// then c never started. Retry carries a over, runs b and c.
func TestRetryRunsOnlyWhatDidNotSucceed(t *testing.T) {
	e, _ := newTestEngine(t, nil)
	dir := t.TempDir()
	ca, cb, cc, gate := filepath.Join(dir, "a"), filepath.Join(dir, "b"), filepath.Join(dir, "c"), filepath.Join(dir, "gate")
	mustRegister(t, e, script("flaky",
		counterStage("a", ca, "true"),
		counterStage("b", cb, "test -f "+gate),
		counterStage("c", cc, "true")))

	first, _ := e.Run("ci:flaky", runhistory.TriggerManual, true)
	if first.Status != runhistory.StatusFailed {
		t.Fatalf("first run: want failed, got %s", first.Status)
	}
	if err := os.WriteFile(gate, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	retry, err := e.Retry("ci:flaky", true)
	if err != nil {
		t.Fatalf("Retry: %v", err)
	}
	if retry.Status != runhistory.StatusSuccess || retry.BasedOn != first.ID || retry.Trigger != runhistory.TriggerRetry {
		t.Errorf("retry: got %s based_on=%s trigger=%s (%s)", retry.Status, retry.BasedOn, retry.Trigger, retry.Error)
	}
	if runs(t, ca) != 1 || runs(t, cb) != 2 || runs(t, cc) != 1 {
		t.Errorf("executions a/b/c = %d/%d/%d, want 1/2/1", runs(t, ca), runs(t, cb), runs(t, cc))
	}
	if retry.Stages[0].CarriedFrom != first.ID {
		t.Errorf("a must be carried from %s, got %q", first.ID, retry.Stages[0].CarriedFrom)
	}

	if _, err := e.Retry("ci:flaky", true); !errors.Is(err, ErrNothingToRetry) {
		t.Errorf("retry after success: want ErrNothingToRetry, got %v", err)
	}
}

// TestRestartStageRunsItsDownstreamOnly: a -> b -> c plus an independent
// root d. Restarting b re-runs b and c; a and d are carried over.
func TestRestartStageRunsItsDownstreamOnly(t *testing.T) {
	e, _ := newTestEngine(t, nil)
	dir := t.TempDir()
	f := func(n string) string { return filepath.Join(dir, n) }
	mustRegister(t, e, script("chain",
		counterStage("a", f("a"), "true"),
		counterStage("b", f("b"), "true"),
		counterStage("c", f("c"), "true"),
		dependsOn(counterStage("d", f("d"), "true"))))

	if run, _ := e.Run("ci:chain", runhistory.TriggerManual, true); run.Status != runhistory.StatusSuccess {
		t.Fatalf("first run: %s (%s)", run.Status, run.Error)
	}
	run, err := e.RestartStage("ci:chain", "b", true)
	if err != nil {
		t.Fatalf("RestartStage: %v", err)
	}
	if run.Status != runhistory.StatusSuccess {
		t.Fatalf("restart: %s (%s)", run.Status, run.Error)
	}
	got := []int{runs(t, f("a")), runs(t, f("b")), runs(t, f("c")), runs(t, f("d"))}
	if got[0] != 1 || got[1] != 2 || got[2] != 2 || got[3] != 1 {
		t.Errorf("executions a/b/c/d = %v, want [1 2 2 1]", got)
	}
}

// TestRestartWholeWorkflowRunsEverything: restart is not retry.
func TestRestartWholeWorkflowRunsEverything(t *testing.T) {
	e, _ := newTestEngine(t, nil)
	file := filepath.Join(t.TempDir(), "a")
	mustRegister(t, e, script("all", counterStage("a", file, "true")))
	e.Run("ci:all", runhistory.TriggerManual, true)
	run, err := e.Restart("ci:all", true)
	if err != nil || run.Trigger != runhistory.TriggerRestart {
		t.Fatalf("Restart: %v / %s", err, run.Trigger)
	}
	if runs(t, file) != 2 {
		t.Errorf("a ran %d times, want 2", runs(t, file))
	}
}

// TestPausedStageStaysPendingAndBlocksDownstream: a paused stage is not
// run, not skipped — its dependents wait too.
func TestPausedStageStaysPendingAndBlocksDownstream(t *testing.T) {
	e, _ := newTestEngine(t, nil)
	dir := t.TempDir()
	mustRegister(t, e, script("hold",
		counterStage("a", filepath.Join(dir, "a"), "true"),
		counterStage("b", filepath.Join(dir, "b"), "true"),
		counterStage("c", filepath.Join(dir, "c"), "true")))
	if err := e.PauseStage("ci:hold", "b"); err != nil {
		t.Fatal(err)
	}
	run, _ := e.Run("ci:hold", runhistory.TriggerManual, true)
	if run.Stages[1].Status != runhistory.StatusPending || run.Stages[2].Status != runhistory.StatusPending {
		t.Errorf("b/c: want pending/pending, got %s/%s", run.Stages[1].Status, run.Stages[2].Status)
	}
	if !strings.Contains(run.Error, "b (paused)") {
		t.Errorf("run error must say b is paused, got %q", run.Error)
	}
	if _, err := e.RestartStage("ci:hold", "b", true); err == nil {
		t.Error("restarting a paused stage must be refused")
	}

	if err := e.ResumeStage("ci:hold", "b"); err != nil {
		t.Fatal(err)
	}
	if run, _ := e.Run("ci:hold", runhistory.TriggerManual, true); run.Status != runhistory.StatusSuccess {
		t.Errorf("after resume: want success, got %s (%s)", run.Status, run.Error)
	}
}

// TestPauseSurvivesReapply: re-applying the file must not undo a pause,
// of the workflow or of a stage — the same rule as `pm2 task pause`.
func TestPauseSurvivesReapply(t *testing.T) {
	e, _ := newTestEngine(t, nil)
	cfg := script("sched", stage("a", "true"), stage("b", "true"))
	cfg.Cron = "0 3 * * *"
	mustRegister(t, e, cfg)
	if err := e.Pause("ci:sched"); err != nil {
		t.Fatal(err)
	}
	if err := e.PauseStage("ci:sched", "b"); err != nil {
		t.Fatal(err)
	}
	again := script("sched", stage("a", "true"), stage("b", "true"))
	again.Cron = "0 3 * * *"
	mustRegister(t, e, again)

	got := e.List()[0]
	if !got.Paused || !got.Stages[1].Paused || got.Stages[0].Paused {
		t.Errorf("after re-apply: workflow paused=%v, stages=%v/%v", got.Paused, got.Stages[0].Paused, got.Stages[1].Paused)
	}
	if e.scheduler.EntryCount() != 0 {
		t.Error("a paused workflow must have no schedule entry")
	}
	if err := e.Resume("ci:sched"); err != nil {
		t.Fatal(err)
	}
	if e.scheduler.EntryCount() != 1 {
		t.Error("resume must re-arm the schedule")
	}
}
