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

// TestStageSeesItsAncestry: a stage process inherits the run's chain,
// which is what a `pm2 workflow run` inside its script sends back.
func TestStageSeesItsAncestry(t *testing.T) {
	e, _ := newTestEngine(t, nil)
	out := filepath.Join(t.TempDir(), "chain")
	mustRegister(t, e,
		script("parent", workflow.Stage{Name: "call", Workflow: "ci:child"}),
		script("child", stage("dump", `printf '%s' "$`+workflow.ChainEnv+`" > `+out)))

	if run, err := e.Run("ci:parent", runhistory.TriggerManual, true); err != nil || run.Status != runhistory.StatusSuccess {
		t.Fatalf("Run: %v %+v", err, run)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(data); got != `["ci:parent","ci:child"]` {
		t.Errorf("stage chain = %s", got)
	}
}

// TestShellTriggeredCycleIsRefused: a request carrying a chain that
// already holds the workflow is the loop single flight cannot see — a
// stage that fire-and-forgets its ancestor, which has finished by the
// time the call lands. Every run-starting verb refuses it, and a
// refused restart stops nothing.
func TestShellTriggeredCycleIsRefused(t *testing.T) {
	e, _ := newTestEngine(t, nil)
	mustRegister(t, e, script("a", stage("s", "sleep 30")))
	chain := []string{"ci:a", "ci:b"}

	if _, err := e.Run("ci:a", runhistory.TriggerManual, true, chain...); !errors.Is(err, workflow.ErrCycle) ||
		!strings.Contains(err.Error(), "ci:a -> ci:b -> ci:a") {
		t.Errorf("Run: want a cycle naming the loop, got %v", err)
	}
	if _, err := e.Retry("ci:a", true, chain...); !errors.Is(err, workflow.ErrCycle) {
		t.Errorf("Retry: want a cycle, got %v", err)
	}
	if _, err := e.RestartStage("ci:a", "s", true, chain...); !errors.Is(err, workflow.ErrCycle) {
		t.Errorf("RestartStage: want a cycle, got %v", err)
	}

	live, err := e.Run("ci:a", runhistory.TriggerManual, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Restart("ci:a", false, chain...); !errors.Is(err, workflow.ErrCycle) {
		t.Errorf("Restart: want a cycle, got %v", err)
	}
	if runs := e.LiveRuns(); len(runs) != 1 || runs[0].ID != live.ID {
		t.Errorf("a refused restart must leave the run in flight alone, got %+v", runs)
	}
	_ = e.StopRun(live.ID)

	// A chain that does not contain the workflow starts it, deeper.
	run, err := e.Run("ci:a", runhistory.TriggerManual, false, "ci:other")
	if err != nil {
		t.Fatalf("an unrelated chain must not block: %v", err)
	}
	if run.Depth != 1 {
		t.Errorf("depth = %d, want 1", run.Depth)
	}
	_ = e.StopRun(run.ID)
}
