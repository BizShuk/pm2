package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bizshuk/pm2/alert"
	"github.com/bizshuk/pm2/daemon/network"
	"github.com/bizshuk/pm2/hook"
	"github.com/bizshuk/pm2/hook/hooktest"
	"github.com/bizshuk/pm2/model"
	"github.com/bizshuk/pm2/process"
)

// TestTaskRaisesAlertThroughItsOwnIdentity is the whole path: the daemon
// hands a spawned task its identity ($PM2_TASK, $PM2_SOCKET), the task
// dials that socket with package alert, and the alert reaches the hook
// bus attributed to the task's current run — while the run itself
// carries on, because an alert is not an outcome.
func TestTaskRaisesAlertThroughItsOwnIdentity(t *testing.T) {
	// A short root: t.TempDir() on macOS overflows the 104-byte
	// sun_path limit for a unix socket.
	home, err := os.MkdirTemp("/tmp", "p2a")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })

	pm := newTestPM(t, home)
	rec := &hooktest.Recorder{}
	pm.Hooks().Register(rec)

	ln, err := network.Bind(process.SocketPath(home))
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() { _ = network.Serve(ln, pm) }()

	identity := filepath.Join(home, "identity")
	req := &model.AppStartReq{AppConfig: process.AppConfig{
		Name:   "watcher",
		Script: `printf '%s\n%s\n' "$PM2_TASK" "$PM2_SOCKET" > ` + identity + `; sleep 30`,
	}}
	if _, err := pm.StartApp(req); err != nil {
		t.Fatalf("StartApp: %v", err)
	}

	var lines []string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		b, _ := os.ReadFile(identity)
		if lines = strings.Split(strings.TrimSpace(string(b)), "\n"); len(lines) == 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	key := cronKey(process.DefaultNamespace, "watcher")
	if len(lines) != 2 || lines[0] != key || lines[1] != process.SocketPath(home) {
		t.Fatalf("task identity: want [%s %s], got %q", key, process.SocketPath(home), lines)
	}

	t.Setenv(alert.EnvTask, lines[0])
	t.Setenv(alert.EnvRunID, "")
	if err := alert.SendTo(context.Background(), lines[1], alert.Alert{
		Severity: alert.Critical, Message: "queue depth 9000\nconsumer stalled since 03:00",
	}); err != nil {
		t.Fatalf("SendTo: %v", err)
	}

	ev := rec.WaitFor(t, key, hook.PhaseAlert)
	mp, _ := pm.reg.Get(key)
	if ev.Kind != hook.KindScript || ev.Scope != hook.ScopeTask || ev.RunID != mp.runID {
		t.Errorf("attribution: kind %q scope %q run %q (want script/task/%s)", ev.Kind, ev.Scope, ev.RunID, mp.runID)
	}
	if ev.Severity != "critical" || ev.Title != "queue depth 9000" || !strings.Contains(ev.Message, "stalled") {
		t.Errorf("content: severity %q title %q message %q", ev.Severity, ev.Title, ev.Message)
	}
	if info, _ := pm.reg.SnapshotOne(key); info.Status != process.StatusOnline {
		t.Errorf("an alert must not change the run: status %q", info.Status)
	}
}

// TestRaiseAlertAttribution: a subtask's full name is a subtask alert; a
// name the daemon does not hold is still forwarded, with no kind — a
// service pm2 does not supervise may raise one too.
func TestRaiseAlertAttribution(t *testing.T) {
	pm := newTestPM(t, t.TempDir())
	rec := &hooktest.Recorder{}
	pm.Hooks().Register(rec)

	if err := pm.RaiseAlert(alert.Alert{Task: "ops:deploy/migrate", RunID: "20261204T010203-abc", Message: "slow"}); err != nil {
		t.Fatal(err)
	}
	if err := pm.RaiseAlert(alert.Alert{Task: "billing-api", Severity: alert.Info, Message: "rotated keys"}); err != nil {
		t.Fatal(err)
	}

	sub := rec.WaitFor(t, "ops:deploy/migrate", hook.PhaseAlert)
	if sub.Scope != hook.ScopeSubtask || sub.Kind != hook.KindSubtasks || sub.RunID != "20261204T010203-abc" || sub.Severity != "warning" {
		t.Errorf("subtask alert: %+v", sub)
	}
	ext := rec.WaitFor(t, "billing-api", hook.PhaseAlert)
	if ext.Kind != "" || ext.Scope != hook.ScopeTask || ext.Severity != "info" {
		t.Errorf("external alert: %+v", ext)
	}

	if err := pm.RaiseAlert(alert.Alert{Task: "x", Message: "  "}); err == nil {
		t.Error("an empty message must be refused")
	}
}
