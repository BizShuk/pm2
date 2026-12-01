package shell

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bizshuk/pm2/hook"
)

type lookup map[string]Target

func (l lookup) HookTarget(task string, _ hook.Phase) (Target, bool) {
	t, ok := l[task]
	return t, ok
}

func TestHookReadsEventOnStdinAndEnv(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "event.json")
	env := filepath.Join(dir, "env.txt")
	h := New(lookup{"Default:job": {
		Commands: []string{`cat > ` + out, `echo "$PM2_HOOK_PHASE $PM2_HOOK_TASK $PM2_HOOK_EXIT_CODE $MY_VAR" > ` + env},
		CWD:      dir,
		BaseEnv:  os.Environ(),
		Env:      map[string]string{"MY_VAR": "from-task-env"},
	}})
	code := 3
	ev := hook.Event{Phase: hook.PhaseFailed, Scope: hook.ScopeSubtask, Task: "Default:job/load", ExitCode: &code}
	if err := h.Handle(context.Background(), ev); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var got hook.Event
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("stdin is not the event JSON: %v (%s)", err, data)
	}
	if got.Task != "Default:job/load" || got.ExitCode == nil || *got.ExitCode != 3 {
		t.Errorf("event on stdin: %+v", got)
	}
	line, _ := os.ReadFile(env)
	if strings.TrimSpace(string(line)) != "failed Default:job/load 3 from-task-env" {
		t.Errorf("env: %q", line)
	}
}

func TestHookTimeoutKillsTheCommand(t *testing.T) {
	h := New(lookup{"Default:job": {Commands: []string{"sleep 30"}, BaseEnv: os.Environ()}})
	h.timeout = 200 * time.Millisecond
	start := time.Now()
	err := h.Handle(context.Background(), hook.Event{Phase: hook.PhaseEnd, Scope: hook.ScopeTask, Task: "Default:job"})
	if err == nil || !strings.Contains(err.Error(), "killed") {
		t.Fatalf("want a kill error, got %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("timeout did not kill the command")
	}
}

func TestOperatorAndDaemonPhasesNeverRunCommands(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran")
	h := New(lookup{"Default:job": {Commands: []string{"touch " + marker}, BaseEnv: os.Environ()}})
	for _, ev := range []hook.Event{
		{Phase: hook.PhaseDeleted, Scope: hook.ScopeTask, Task: "Default:job"},
		{Phase: hook.PhaseDaemonStop, Scope: hook.ScopeDaemon},
	} {
		if err := h.Handle(context.Background(), ev); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a non-user phase ran a command")
	}
}
