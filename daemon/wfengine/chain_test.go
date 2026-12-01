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

// TestSubtaskSeesItsAncestry: a subtask process inherits the run's
// chain, which is what a `pm2 task restart` inside its script sends back.
func TestSubtaskSeesItsAncestry(t *testing.T) {
	e, _ := newTestEngine(t, nil)
	out := filepath.Join(t.TempDir(), "chain")
	mustRegister(t, e, script("parent",
		workflow.Stage{Name: "g", Subtasks: []workflow.Stage{
			stage("dump", `printf '%s' "$`+workflow.ChainEnv+`" > `+out),
		}}))

	if run, err := e.Run("ci:parent", runhistory.TriggerManual, true, "ci:caller"); err != nil || run.Status != runhistory.StatusSuccess {
		t.Fatalf("Run: %v %+v", err, run)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(data); got != `["ci:caller","ci:parent"]` {
		t.Errorf("subtask chain = %s", got)
	}
}

// TestShellTriggeredCycleIsRefused: a request carrying a chain that
// already holds the task is the loop single flight cannot see — a
// subtask that fire-and-forgets a restart of its own task, or of a task
// that restarts this one back. Restart refuses it on the task and on
// every subtask, and a refused restart stops nothing.
func TestShellTriggeredCycleIsRefused(t *testing.T) {
	e, _ := newTestEngine(t, nil)
	mustRegister(t, e, script("a", stage("s", "sleep 30")))
	chain := []string{"ci:a", "ci:b"}

	if _, err := e.Run("ci:a", runhistory.TriggerManual, true, chain...); !errors.Is(err, workflow.ErrCycle) ||
		!strings.Contains(err.Error(), "ci:a -> ci:b -> ci:a") {
		t.Errorf("Run: want a cycle naming the loop, got %v", err)
	}
	if _, err := e.Restart("ci:a/s", true, chain...); !errors.Is(err, workflow.ErrCycle) {
		t.Errorf("Restart on a subtask: want a cycle, got %v", err)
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
	_ = e.Stop("ci:a")

	if _, err := e.Run("ci:a", runhistory.TriggerManual, false, "ci:other"); err != nil {
		t.Fatalf("an unrelated chain must not block: %v", err)
	}
	_ = e.Stop("ci:a")
}
