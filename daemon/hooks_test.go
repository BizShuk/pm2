package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/bizshuk/pm2/hook"
	"github.com/bizshuk/pm2/hook/hooktest"
	"github.com/bizshuk/pm2/hook/shell"
	"github.com/bizshuk/pm2/model"
	"github.com/bizshuk/pm2/process"
)

// TestHookPhasesOfAFailingCronRun pins the order a failed cron run
// reports itself in: failed carries the exit code, end follows it, and a
// task with no restarts left ends errored.
func TestHookPhasesOfAFailingCronRun(t *testing.T) {
	pm := newTestPM(t, t.TempDir())
	rec := &hooktest.Recorder{}
	pm.Hooks().Register(rec)

	req := &model.AppStartReq{AppConfig: process.AppConfig{
		Name: "nightly", Script: "echo boom; exit 3", Cron: "@every 1h", MaxRestarts: 0,
	}}
	if _, err := pm.StartApp(req); err != nil {
		t.Fatalf("StartApp: %v", err)
	}
	pm.triggerCron(process.DefaultNamespace, "nightly", req)

	key := cronKey(process.DefaultNamespace, "nightly")
	rec.WaitFor(t, key, hook.PhaseErrored)

	want := []hook.Phase{hook.PhaseRegistered, hook.PhaseStart, hook.PhaseFailed, hook.PhaseEnd, hook.PhaseErrored}
	if got := rec.Phases(key); !reflect.DeepEqual(got, want) {
		t.Fatalf("phases: want %v, got %v", want, got)
	}
	failed := rec.For(key)[2]
	if failed.ExitCode == nil || *failed.ExitCode != 3 || failed.Reason != hook.ReasonExit {
		t.Errorf("failed: want exit 3 / reason exit, got %v / %q", failed.ExitCode, failed.Reason)
	}
	if failed.Trigger != "cron" || failed.Cron != "@every 1h" || failed.Host == "" {
		t.Errorf("failed: trigger %q cron %q host %q", failed.Trigger, failed.Cron, failed.Host)
	}
	if end := rec.For(key)[3]; end.Status != hook.StatusFailure {
		t.Errorf("end status: want %q, got %q", hook.StatusFailure, end.Status)
	}
}

// TestHookSkippedWhileRunning: a fire landing on a run in flight emits
// skipped, and no second start.
func TestHookSkippedWhileRunning(t *testing.T) {
	pm := newTestPM(t, t.TempDir())
	rec := &hooktest.Recorder{}
	pm.Hooks().Register(rec)

	req := &model.AppStartReq{AppConfig: process.AppConfig{
		Name: "slow", Script: "sleep 2", Cron: "@every 1h",
	}}
	if _, err := pm.StartApp(req); err != nil {
		t.Fatalf("StartApp: %v", err)
	}
	pm.triggerCron(process.DefaultNamespace, "slow", req)
	key := cronKey(process.DefaultNamespace, "slow")
	rec.WaitFor(t, key, hook.PhaseStart)
	pm.triggerCron(process.DefaultNamespace, "slow", req)

	skip := rec.WaitFor(t, key, hook.PhaseSkipped)
	if skip.Status != hook.StatusSkipped {
		t.Errorf("skipped status: %q", skip.Status)
	}
	starts := 0
	for _, p := range rec.Phases(key) {
		if p == hook.PhaseStart {
			starts++
		}
	}
	if starts != 1 {
		t.Errorf("starts: want 1, got %d (%v)", starts, rec.Phases(key))
	}
}

// TestHookStopIsCancelledNotFailed: a deliberate stop ends the run
// cancelled and emits no failed — an operator stopping a task is not an
// incident.
func TestHookStopIsCancelledNotFailed(t *testing.T) {
	pm := newTestPM(t, t.TempDir())
	rec := &hooktest.Recorder{}
	pm.Hooks().Register(rec)

	if _, err := pm.StartApp(&model.AppStartReq{AppConfig: process.AppConfig{
		Name: "svc", Script: "sleep 30", MaxRestarts: 3,
	}}); err != nil {
		t.Fatalf("StartApp: %v", err)
	}
	key := cronKey(process.DefaultNamespace, "svc")
	rec.WaitFor(t, key, hook.PhaseStart)
	if err := pm.StopByName("svc"); err != nil {
		t.Fatalf("StopByName: %v", err)
	}
	end := rec.WaitFor(t, key, hook.PhaseEnd)
	if end.Status != hook.StatusCancelled {
		t.Errorf("end status: want %q, got %q", hook.StatusCancelled, end.Status)
	}
	time.Sleep(50 * time.Millisecond)
	for _, p := range rec.Phases(key) {
		if p == hook.PhaseFailed || p == hook.PhaseRestarting {
			t.Errorf("a stop must not emit %s: %v", p, rec.Phases(key))
		}
	}
}

// TestShellHookRunsOnFailure is the end-to-end path a user sees: a task
// declares hooks.failed in its config, it fails, and the command runs
// with the event on stdin — in the task's own cwd.
func TestShellHookRunsOnFailure(t *testing.T) {
	home := t.TempDir()
	pm := newTestPM(t, home)
	pm.Hooks().Register(shell.New(pm))

	out := filepath.Join(home, "hook.json")
	req := &model.AppStartReq{AppConfig: process.AppConfig{
		Name: "job", Script: "exit 2", Cron: "@every 1h", CWD: home,
		BaseEnv: os.Environ(),
		Hooks:   hook.Commands{hook.PhaseFailed: {"cat > hook.json"}},
	}}
	if _, err := pm.StartApp(req); err != nil {
		t.Fatalf("StartApp: %v", err)
	}
	pm.triggerCron(process.DefaultNamespace, "job", req)

	deadline := time.Now().Add(5 * time.Second)
	var data []byte
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(out); err == nil && len(b) > 0 {
			data = b
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	var ev hook.Event
	if err := json.Unmarshal(data, &ev); err != nil {
		t.Fatalf("hook output is not an event: %v (%q)", err, data)
	}
	if ev.Phase != hook.PhaseFailed || ev.ExitCode == nil || *ev.ExitCode != 2 {
		t.Errorf("event: phase %s exit %v", ev.Phase, ev.ExitCode)
	}
}

// TestHooksSurviveSaveAndResurrect: hooks are configuration, so a daemon
// restart must not silently drop them.
func TestHooksSurviveSaveAndResurrect(t *testing.T) {
	home := t.TempDir()
	pm := newTestPM(t, home)
	if _, err := pm.StartApp(&model.AppStartReq{AppConfig: process.AppConfig{
		Name: "job", Script: "true", Cron: "@every 1h",
		Hooks: hook.Commands{hook.PhaseSuccess: {"echo ok"}},
	}}); err != nil {
		t.Fatalf("StartApp: %v", err)
	}
	if err := pm.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	pm.KillAll()

	pm2 := newTestPM(t, home)
	if err := pm2.Resurrect(); err != nil {
		t.Fatalf("Resurrect: %v", err)
	}
	target, ok := pm2.HookTarget(cronKey(process.DefaultNamespace, "job"), hook.PhaseSuccess)
	if !ok || len(target.Commands) != 1 || target.Commands[0] != "echo ok" {
		t.Fatalf("hooks lost across resurrect: %+v %v", target, ok)
	}
}
