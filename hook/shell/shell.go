// Package shell runs the commands an ecosystem file attaches to a task's
// phases (`hooks: { failed: ["./page-me.sh"] }`).
//
// A hook command is spawned the way the task itself is — `bash -c` in
// the task's cwd with its environment — but it is never supervised: it
// does not enter the registry, is never restarted, and is killed with
// its whole process group when it overruns Timeout. It reads the event
// as JSON on stdin; PM2_HOOK_* carry the fields a one-liner needs.
//
// The trust boundary does not move: a hook comes from the same file as
// the script it watches.
package shell

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"syscall"
	"time"

	"github.com/bizshuk/pm2/daemon/executor"
	"github.com/bizshuk/pm2/hook"
)

// Timeout bounds one hook command.
const Timeout = 30 * time.Second

// outputLimit is how much of a command's output is kept for the log.
const outputLimit = 4 << 10

// Target is what a task's hooks run with.
type Target struct {
	Commands []string
	CWD      string
	BaseEnv  []string
	Env      map[string]string
}

// Lookup resolves a top-level task key to its hook commands for phase.
// The daemon implements it from the registry and the subtask engine.
type Lookup interface {
	HookTarget(task string, phase hook.Phase) (Target, bool)
}

// Handler runs user hook commands.
type Handler struct {
	lookup  Lookup
	timeout time.Duration
}

// New returns a handler resolving commands through lookup.
func New(lookup Lookup) *Handler { return &Handler{lookup: lookup, timeout: Timeout} }

// Name implements hook.Handler.
func (h *Handler) Name() string { return "shell" }

// Handle implements hook.Handler: every command of the task's phase runs
// in order. One failing does not stop the next — they are independent
// reactions to the same fact.
func (h *Handler) Handle(ctx context.Context, ev hook.Event) error {
	if ev.Scope == hook.ScopeDaemon || !hook.IsUserPhase(ev.Phase) {
		return nil
	}
	target, ok := h.lookup.HookTarget(ev.TopTask(), ev.Phase)
	if !ok || len(target.Commands) == 0 {
		return nil
	}
	payload, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("encode hook event: %w", err)
	}
	var errs []error
	for _, command := range target.Commands {
		if err := h.run(ctx, command, target, ev, payload); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (h *Handler) run(ctx context.Context, command string, t Target, ev hook.Event, payload []byte) error {
	extra := make(map[string]string, len(t.Env)+6)
	for k, v := range t.Env {
		extra[k] = v
	}
	extra["PM2_HOOK_PHASE"] = string(ev.Phase)
	extra["PM2_HOOK_TASK"] = ev.Task
	extra["PM2_HOOK_SCOPE"] = ev.Scope
	extra["PM2_HOOK_RUN_ID"] = ev.RunID
	extra["PM2_HOOK_STATUS"] = ev.Status
	if ev.ExitCode != nil {
		extra["PM2_HOOK_EXIT_CODE"] = fmt.Sprint(*ev.ExitCode)
	}
	if ev.Phase == hook.PhaseAlert {
		extra["PM2_HOOK_SEVERITY"] = ev.Severity
		extra["PM2_HOOK_TITLE"] = ev.Title
	}

	cmd := executor.BuildCommand(command, nil, t.BaseEnv, extra, t.CWD)
	cmd.Stdin = bytes.NewReader(payload)
	out := &tailBuffer{limit: outputLimit}
	cmd.Stdout, cmd.Stderr = out, out

	started := time.Now()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("hook %s %q: start: %w", ev.Phase, command, err)
	}
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()

	timer := time.NewTimer(h.timeout)
	defer timer.Stop()
	var err error
	select {
	case err = <-waited:
	case <-timer.C:
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-waited
		err = fmt.Errorf("killed after %s", h.timeout)
	case <-ctx.Done():
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-waited
		err = ctx.Err()
	}

	attrs := []any{"phase", ev.Phase, "task", ev.Task, "command", command,
		"duration_ms", time.Since(started).Milliseconds(), "output", strings.TrimSpace(out.String())}
	if err != nil {
		slog.Warn("hook command failed", append(attrs, "err", err)...)
		return fmt.Errorf("hook %s %q: %w", ev.Phase, command, err)
	}
	slog.Info("hook command ran", attrs...)
	return nil
}

// tailBuffer keeps the last limit bytes written to it.
type tailBuffer struct {
	limit int
	buf   []byte
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.buf = append(b.buf, p...)
	if over := len(b.buf) - b.limit; over > 0 {
		b.buf = b.buf[over:]
	}
	return len(p), nil
}

func (b *tailBuffer) String() string { return string(b.buf) }
