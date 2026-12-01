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

// TestRestartingTheFailedSubtaskIsTheRetry: a, then b fails, then c
// never started. Restarting b runs b and c; a is carried over. There is
// no separate retry verb.
func TestRestartingTheFailedSubtaskIsTheRetry(t *testing.T) {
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
	run, err := e.Restart("ci:flaky/b", true)
	if err != nil {
		t.Fatalf("Restart: %v", err)
	}
	if run.Status != runhistory.StatusSuccess || run.BasedOn != first.ID || run.ID == first.ID {
		t.Errorf("restart: got %s based_on=%s id=%s (%s)", run.Status, run.BasedOn, run.ID, run.Error)
	}
	if runs(t, ca) != 1 || runs(t, cb) != 2 || runs(t, cc) != 1 {
		t.Errorf("executions a/b/c = %d/%d/%d, want 1/2/1", runs(t, ca), runs(t, cb), runs(t, cc))
	}
	if run.Stages[0].CarriedFrom != first.ID {
		t.Errorf("a must be carried from %s, got %q", first.ID, run.Stages[0].CarriedFrom)
	}
}

// TestRestartSubtaskResetsItsWholeDownstream: a -> b -> c plus an
// independent root d. Restarting b re-runs b and c even though c
// succeeded; a and d are carried over.
func TestRestartSubtaskResetsItsWholeDownstream(t *testing.T) {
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
	run, err := e.Restart("ci:chain/b", true)
	if err != nil || run.Status != runhistory.StatusSuccess {
		t.Fatalf("Restart: %v %s (%s)", err, run.Status, run.Error)
	}
	got := []int{runs(t, f("a")), runs(t, f("b")), runs(t, f("c")), runs(t, f("d"))}
	if got[0] != 1 || got[1] != 2 || got[2] != 2 || got[3] != 1 {
		t.Errorf("executions a/b/c/d = %v, want [1 2 2 1]", got)
	}
}

// TestRestartSubtaskStopsTheRunInFlight: restarting a subtask while its
// run is in flight stops that run (journaled cancelled) and starts a new
// one with a new ID, seeded from it.
func TestRestartSubtaskStopsTheRunInFlight(t *testing.T) {
	e, home := newTestEngine(t, nil)
	dir := t.TempDir()
	mustRegister(t, e, script("busy",
		counterStage("a", filepath.Join(dir, "a"), "true"),
		stage("b", "sleep 30")))

	first, err := e.Run("ci:busy", runhistory.TriggerManual, false)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		live := e.LiveRuns()
		return len(live) == 1 && live[0].Stages[1].PID != 0
	})
	second, err := e.Restart("ci:busy/b", false)
	if err != nil {
		t.Fatalf("Restart: %v", err)
	}
	defer e.Stop("ci:busy")
	if second.ID == first.ID || second.BasedOn != first.ID {
		t.Errorf("want a new run based on %s, got id=%s based_on=%s", first.ID, second.ID, second.BasedOn)
	}
	rec, ok, _ := runhistory.NewStore(home).WorkflowRun(first.ID)
	if !ok || rec.Status != runhistory.StatusCancelled {
		t.Errorf("the stopped run must be journaled cancelled, got %+v", rec)
	}
	if second.Stages[0].CarriedFrom != first.ID {
		t.Errorf("a succeeded in the stopped run and must be carried, got %+v", second.Stages[0])
	}
}

// TestGroupRunsItsSubtreeByDependencies: a group starts when its own
// dependencies allow, and its dependents wait for its whole subtree.
func TestGroupRunsItsSubtreeByDependencies(t *testing.T) {
	e, _ := newTestEngine(t, nil)
	order := filepath.Join(t.TempDir(), "order")
	rec := func(name string) workflow.Stage { return stage(name, "echo "+name+" >> "+order) }
	mustRegister(t, e, script("tree",
		rec("fetch"),
		workflow.Stage{Name: "test", Subtasks: []workflow.Stage{
			rec("unit"), rec("report"),
		}},
		rec("ship")))

	run, err := e.Run("ci:tree", runhistory.TriggerManual, true)
	if err != nil || run.Status != runhistory.StatusSuccess {
		t.Fatalf("Run: %v %s (%s)", err, run.Status, run.Error)
	}
	data, _ := os.ReadFile(order)
	if got := strings.Fields(string(data)); strings.Join(got, ",") != "fetch,unit,report,ship" {
		t.Errorf("order = %v", got)
	}
	if run.Stages[1].Name != "test/unit" || run.Stages[2].Name != "test/report" {
		t.Errorf("subtasks are named by full path, got %q %q", run.Stages[1].Name, run.Stages[2].Name)
	}
}

// TestPausedOnlyRunIsFailed: a run is a success only when every subtask
// is; one left pending because it is paused makes the run failed.
func TestPausedOnlyRunIsFailed(t *testing.T) {
	e, _ := newTestEngine(t, nil)
	dir := t.TempDir()
	mustRegister(t, e, script("hold",
		counterStage("a", filepath.Join(dir, "a"), "true"),
		counterStage("b", filepath.Join(dir, "b"), "true"),
		counterStage("c", filepath.Join(dir, "c"), "true")))
	if err := e.Pause("ci:hold/b"); err != nil {
		t.Fatal(err)
	}
	run, _ := e.Run("ci:hold", runhistory.TriggerManual, true)
	if run.Status != runhistory.StatusFailed {
		t.Errorf("paused-only run: want failed, got %s", run.Status)
	}
	if run.Stages[1].Status != runhistory.StatusPending || run.Stages[2].Status != runhistory.StatusPending {
		t.Errorf("b/c: want pending/pending, got %s/%s", run.Stages[1].Status, run.Stages[2].Status)
	}
	if !strings.Contains(run.Error, "b (paused)") {
		t.Errorf("run error must say b is paused, got %q", run.Error)
	}
	if _, err := e.Restart("ci:hold/b", true); err == nil {
		t.Error("restarting a paused subtask must be refused")
	}
	if err := e.Resume("ci:hold/b"); err != nil {
		t.Fatal(err)
	}
	if run, _ := e.Run("ci:hold", runhistory.TriggerManual, true); run.Status != runhistory.StatusSuccess {
		t.Errorf("after resume: want success, got %s (%s)", run.Status, run.Error)
	}
}

// TestPauseSubtaskHoldsTheRunInFlight: pause is read live, so pausing a
// pending subtask of the run in flight keeps it from starting, and
// resuming it lets the same run continue.
func TestPauseSubtaskHoldsTheRunInFlight(t *testing.T) {
	e, _ := newTestEngine(t, nil)
	dir := t.TempDir()
	gate := filepath.Join(dir, "gate")
	mustRegister(t, e, script("live",
		stage("wait", "while [ ! -f "+gate+" ]; do sleep 0.05; done"),
		dependsOn(stage("side", "sleep 1"), "wait"),
		dependsOn(counterStage("after", filepath.Join(dir, "after"), "true"), "wait")))

	run, err := e.Run("ci:live", runhistory.TriggerManual, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Pause("ci:live/after"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gate, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		live := e.LiveRuns()
		return len(live) == 1 && live[0].Stages[1].Status == runhistory.StatusRunning
	})
	if err := e.Resume("ci:live/after"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(e.LiveRuns()) == 0 })
	if runs(t, filepath.Join(dir, "after")) != 1 {
		t.Errorf("a resumed subtask must run in the same run %s", run.ID)
	}
}

// TestDeleteStopsTheRunAndRefusesASubtask: delete on the task stops its
// run first; a subtask cannot be deleted at all.
func TestDeleteStopsTheRunAndRefusesASubtask(t *testing.T) {
	e, home := newTestEngine(t, nil)
	mustRegister(t, e, script("gone", stage("wait", "sleep 30")))
	run, err := e.Run("ci:gone", runhistory.TriggerManual, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Delete("ci:gone/wait"); err == nil || !strings.Contains(err.Error(), "cannot be deleted") {
		t.Errorf("deleting a subtask: want a refusal, got %v", err)
	}
	start := time.Now()
	if err := e.Delete("ci:gone"); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 8*time.Second || len(e.LiveRuns()) != 0 {
		t.Error("delete must stop the run in flight")
	}
	if rec, ok, _ := runhistory.NewStore(home).WorkflowRun(run.ID); !ok || rec.Status != runhistory.StatusCancelled {
		t.Errorf("the run delete stopped must be journaled cancelled, got %+v", rec)
	}
}

// TestCloseJournalsTheRunsItEnds: a shutdown cancels the runs in flight
// and waits for their summaries, so a subtask line never sits in the
// journal without its run.
func TestCloseJournalsTheRunsItEnds(t *testing.T) {
	home := t.TempDir()
	e := New(home, fakeTasks{}, runhistory.NewStore(home))
	mustRegister(t, e, script("long", stage("quick", "true"), stage("wait", "sleep 30")))
	run, err := e.Run("ci:long", runhistory.TriggerManual, false)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		live := e.LiveRuns()
		return len(live) == 1 && live[0].Stages[1].PID != 0
	})
	e.Close()
	rec, ok, _ := runhistory.NewStore(home).WorkflowRun(run.ID)
	if !ok || rec.Status != runhistory.StatusCancelled || len(rec.Stages) != 2 ||
		rec.Stages[0].Status != runhistory.StatusSuccess {
		t.Errorf("want a cancelled run with both subtasks journaled, got %+v", rec)
	}
}

// TestKeyTakenByScriptTaskIsRefused: task keys are unique across both
// kinds, so a full name always addresses one thing.
func TestKeyTakenByScriptTaskIsRefused(t *testing.T) {
	e, _ := newTestEngine(t, fakeTasks{"ci:api": true})
	if _, _, err := e.Register([]workflow.Config{script("api", stage("a", "true"))}, false); err == nil {
		t.Error("registering over a script task's key must be refused")
	}
}

// TestPauseSurvivesReapply: re-applying the file must not undo a pause,
// of the task or of a subtask at any depth.
func TestPauseSurvivesReapply(t *testing.T) {
	e, _ := newTestEngine(t, nil)
	build := func() workflow.Config {
		cfg := script("sched", stage("a", "true"),
			workflow.Stage{Name: "g", Subtasks: []workflow.Stage{stage("b", "true")}})
		cfg.Cron = "0 3 * * *"
		return cfg
	}
	mustRegister(t, e, build())
	if err := e.Pause("ci:sched"); err != nil {
		t.Fatal(err)
	}
	if err := e.Pause("ci:sched/g/b"); err != nil {
		t.Fatal(err)
	}
	mustRegister(t, e, build())

	got := e.List()[0]
	if !got.Paused || !got.Stages[1].Subtasks[0].Paused || got.Stages[0].Paused {
		t.Errorf("after re-apply: paused=%v stages=%+v", got.Paused, got.Stages)
	}
	if e.scheduler.EntryCount() != 0 {
		t.Error("a paused task must have no schedule entry")
	}
	if err := e.Resume("ci:sched"); err != nil {
		t.Fatal(err)
	}
	if e.scheduler.EntryCount() != 1 {
		t.Error("resume must re-arm the schedule")
	}
}
