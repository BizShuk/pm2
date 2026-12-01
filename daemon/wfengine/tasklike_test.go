package wfengine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bizshuk/pm2/runhistory"
	"github.com/bizshuk/pm2/workflow"
)

// TestRunLogHoldsEveryStageInOrder pins the overall log: one file per
// run with the run's events and every stage's output, each line tagged
// with its stage, and List hands out its path and each stage log's.
func TestRunLogHoldsEveryStageInOrder(t *testing.T) {
	e, home := newTestEngine(t, nil)
	mustRegister(t, e, script("logged",
		stage("first", "echo one"),
		stage("second", "printf 'no newline'")))

	run, err := e.Run("ci:logged", runhistory.TriggerManual, true)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	path := runhistory.NewStore(home).RunLogPath("ci:logged", run.ID)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read run log %s: %v", path, err)
	}
	log := string(data)
	for _, want := range []string{
		"run " + run.ID + " started (trigger manual)",
		"stage first started",
		"[first] one",
		"stage first success",
		"[second] no newline",
		"run " + run.ID + " success",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("run log missing %q:\n%s", want, log)
		}
	}
	if strings.Index(log, "[first] one") > strings.Index(log, "[second] no newline") {
		t.Errorf("stages out of order:\n%s", log)
	}

	st := e.List()[0]
	if st.LogFile != path {
		t.Errorf("Status.LogFile = %q, want %q", st.LogFile, path)
	}
	if want := runhistory.NewStore(home).StageLogPath("ci:logged", run.ID, "first"); st.StageLogs["first"] != want {
		t.Errorf("Status.StageLogs[first] = %q, want %q", st.StageLogs["first"], want)
	}
}

// TestMaxRestartsRetriesAFailedRun: max_restarts is the crash-restart
// loop of a task, applied as a retry — the failed stage runs again, the
// successful one is carried over, and it stops at the limit.
func TestMaxRestartsRetriesAFailedRun(t *testing.T) {
	e, _ := newTestEngine(t, nil)
	e.RestartDelay = 10 * time.Millisecond
	dir := t.TempDir()
	ca, cb := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	cfg := script("flaky", counterStage("a", ca, "true"), counterStage("b", cb, "false"))
	cfg.MaxRestarts = 2
	mustRegister(t, e, cfg)

	if _, err := e.Run("ci:flaky", runhistory.TriggerManual, true); err != nil {
		t.Fatalf("Run: %v", err)
	}
	waitFor(t, func() bool { return runs(t, cb) == 3 && !e.List()[0].Running })
	time.Sleep(50 * time.Millisecond) // a fourth attempt would have started by now

	if got := runs(t, cb); got != 3 {
		t.Errorf("b ran %d times, want 1 + 2 retries", got)
	}
	if got := runs(t, ca); got != 1 {
		t.Errorf("a ran %d times, want 1 — a retry carries successes over", got)
	}
	if got := e.List()[0].Restarts; got != 2 {
		t.Errorf("Restarts = %d, want 2", got)
	}

	// A run that is not an automatic retry starts the count over.
	if _, err := e.Run("ci:flaky", runhistory.TriggerManual, true); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := e.List()[0].Restarts; got > 1 {
		t.Errorf("Restarts = %d after a manual run, want the count restarted", got)
	}
}

// TestMaxRestartsDefaultsToNoRetry: unlike a task, zero means zero.
func TestMaxRestartsDefaultsToNoRetry(t *testing.T) {
	e, _ := newTestEngine(t, nil)
	e.RestartDelay = time.Millisecond
	file := filepath.Join(t.TempDir(), "a")
	mustRegister(t, e, script("once", counterStage("a", file, "false")))

	if _, err := e.Run("ci:once", runhistory.TriggerManual, true); err != nil {
		t.Fatalf("Run: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	if got := runs(t, file); got != 1 {
		t.Errorf("a ran %d times, want 1", got)
	}
}

// TestRestartFireStopsTheRunInFlight is what cron_restart and watch do:
// the run in flight is cancelled and the whole workflow runs again.
func TestRestartFireStopsTheRunInFlight(t *testing.T) {
	e, _ := newTestEngine(t, nil)
	mustRegister(t, e, script("long", stage("wait", "sleep 30")))

	first, err := e.Run("ci:long", runhistory.TriggerManual, false)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	e.restartFire("ci:long", runhistory.TriggerCronRestart)()

	live := e.LiveRuns()
	if len(live) != 1 || live[0].ID == first.ID || live[0].Trigger != runhistory.TriggerCronRestart {
		t.Fatalf("want one new cron_restart run in flight, got %+v", live)
	}
	_ = e.StopRun(live[0].ID)
}

// TestWatchFollowsScriptStageFiles: a workflow watches the files its
// script stages run, as a task watches its script — never a bare
// command, and never CWD, which its own stages write into.
func TestWatchFollowsScriptStageFiles(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "build.sh")
	if err := os.WriteFile(file, []byte("true"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := workflow.Config{Namespace: "ci", Name: "w", CWD: dir, Stages: []workflow.Stage{
		{Name: "a", Script: file},
		{Name: "b", Script: "npm test"},
		{Name: "c", Script: file},
		{Name: "d", Task: "api"},
	}}
	got := watchPaths(cfg)
	if len(got) != 1 || got[0] != file {
		t.Errorf("watchPaths = %v, want [%s]", got, file)
	}
}

// TestOptionalWorkflowRegistersPaused: a new workflow keeps the Paused
// the CLI sent (optional), a known one keeps its own state unless the
// caller asks the policy to decide (--follow-optional).
func TestOptionalWorkflowRegistersPaused(t *testing.T) {
	e, _ := newTestEngine(t, nil)
	cfg := script("opt", stage("a", "true"))
	cfg.Paused = true
	mustRegister(t, e, cfg)
	if !e.List()[0].Paused {
		t.Fatal("a new workflow sent paused must register paused")
	}

	cfg.Paused = false
	mustRegister(t, e, cfg)
	if !e.List()[0].Paused {
		t.Error("re-applying must not resume a paused workflow")
	}

	if _, _, err := e.Register([]workflow.Config{cfg}, true); err != nil {
		t.Fatal(err)
	}
	if e.List()[0].Paused {
		t.Error("applyPaused must take the Paused that was sent")
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met within 5s")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
