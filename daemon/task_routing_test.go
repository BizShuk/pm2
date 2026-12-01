package daemon

import (
	"strings"
	"testing"

	"github.com/bizshuk/pm2/model"
	"github.com/bizshuk/pm2/process"
	"github.com/bizshuk/pm2/workflow"
)

func registerTree(t *testing.T, pm *ProcessManager, ns, name string) {
	t.Helper()
	cfg := workflow.Config{Namespace: ns, Name: name, Stages: []workflow.Stage{
		{Name: "g", Subtasks: []workflow.Stage{{Name: "wait", Script: "sleep 30"}}},
	}}
	cfg.Normalize("")
	if _, _, err := pm.RegisterWorkflows([]workflow.Config{cfg}, false); err != nil {
		t.Fatalf("register: %v", err)
	}
}

func startScript(t *testing.T, pm *ProcessManager, ns, name string) error {
	t.Helper()
	_, err := pm.StartApp(&model.AppStartReq{AppConfig: process.AppConfig{
		Namespace: ns, Name: name, Script: "sleep 30", Instances: 1, MaxRestarts: 1,
	}})
	return err
}

// TestTaskKeysAreUniqueAcrossKinds: a script task and a task with
// subtasks can never share a key, from either side, so a full name
// always addresses one thing.
func TestTaskKeysAreUniqueAcrossKinds(t *testing.T) {
	pm := newTestPM(t, testDir(t))
	registerTree(t, pm, "ci", "build")
	if err := startScript(t, pm, "ci", "build"); err == nil || !strings.Contains(err.Error(), "task with subtasks") {
		t.Errorf("a script task over a tree's key must be refused, got %v", err)
	}
	if err := startScript(t, pm, "ci", "api"); err != nil {
		t.Fatal(err)
	}
	cfg := workflow.Config{Namespace: "ci", Name: "api", Stages: []workflow.Stage{{Name: "a", Script: "true"}}}
	cfg.Normalize("")
	if _, _, err := pm.RegisterWorkflows([]workflow.Config{cfg}, false); err == nil {
		t.Error("a tree over a script task's key must be refused")
	}
}

// TestTaskVerbsRouteByTarget: one set of verbs for every task. A full
// subtask name reaches the engine, a bare name shared by both kinds is
// refused rather than guessed, and `all` covers both kinds.
func TestTaskVerbsRouteByTarget(t *testing.T) {
	pm := newTestPM(t, testDir(t))
	registerTree(t, pm, "ci", "build")
	if err := startScript(t, pm, "dev", "build"); err != nil {
		t.Fatal(err)
	}

	if err := pm.StopByName("build"); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Errorf("a bare name both kinds answer to must be refused, got %v", err)
	}
	run, err := pm.RestartTask("ci:build/g/wait", false, nil)
	if err != nil || run == nil || len(pm.LiveWorkflowRuns()) != 1 {
		t.Fatalf("restart of a subtask must start a run: %v %v", run, err)
	}
	if err := pm.DeleteByName("ci:build/g"); err == nil || !strings.Contains(err.Error(), "cannot be deleted") {
		t.Errorf("deleting a subtask must be refused, got %v", err)
	}

	if err := pm.StopByName("all"); err != nil {
		t.Fatalf("stop all: %v", err)
	}
	if n := len(pm.LiveWorkflowRuns()); n != 0 {
		t.Errorf("stop all must stop runs too, %d still live", n)
	}
	if err := pm.PauseByName("all"); err != nil {
		t.Fatalf("pause all: %v", err)
	}
	if st := pm.ListWorkflows(); len(st) != 1 || !st[0].Paused {
		t.Errorf("pause all must pause tasks with subtasks too, got %+v", st)
	}
	if err := pm.DeleteByName("ci:build"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if len(pm.ListWorkflows()) != 0 {
		t.Error("delete must remove the task with subtasks")
	}
}
