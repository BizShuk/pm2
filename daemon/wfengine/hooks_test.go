package wfengine

import (
	"reflect"
	"testing"

	"github.com/bizshuk/pm2/hook"
	"github.com/bizshuk/pm2/hook/hooktest"
	"github.com/bizshuk/pm2/runhistory"
)

// TestHookPhasesOfARunWithSubtasks pins the event shape of a run: the
// task starts, each subtask starts and ends under its full name, and the
// task ends after its last subtask. The failing subtask carries its exit
// code and log tail.
func TestHookPhasesOfARunWithSubtasks(t *testing.T) {
	e, _ := newTestEngine(t, nil)
	bus := hook.NewBus("h")
	rec := &hooktest.Recorder{}
	bus.Register(rec)
	e.SetHooks(bus)
	mustRegister(t, e, script("etl", stage("a", "true"), stage("b", "echo nope; exit 4")))

	if _, err := e.Run("ci:etl", runhistory.TriggerManual, true); err != nil {
		t.Fatalf("Run: %v", err)
	}
	rec.WaitFor(t, "ci:etl", hook.PhaseEnd)

	cases := map[string][]hook.Phase{
		"ci:etl":   {hook.PhaseStart, hook.PhaseFailed, hook.PhaseEnd},
		"ci:etl/a": {hook.PhaseStart, hook.PhaseSuccess, hook.PhaseEnd},
		"ci:etl/b": {hook.PhaseStart, hook.PhaseFailed, hook.PhaseEnd},
	}
	for task, want := range cases {
		if got := rec.Phases(task); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: want %v, got %v", task, want, got)
		}
	}
	b := rec.For("ci:etl/b")[1]
	if b.Scope != hook.ScopeSubtask || b.ExitCode == nil || *b.ExitCode != 4 {
		t.Errorf("subtask failed event: scope %q exit %v", b.Scope, b.ExitCode)
	}
	if len(b.LogTail) == 0 {
		t.Errorf("subtask failed event carries no log tail")
	}
	if end := rec.For("ci:etl")[2]; end.Status != hook.StatusFailure || end.RunID == "" {
		t.Errorf("run end: status %q run %q", end.Status, end.RunID)
	}
}
