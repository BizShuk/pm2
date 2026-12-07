// Package shellenv answers "what environment would the user's terminal
// give this command?" at the moment a task is launched.
//
// The daemon is usually started by launchd or systemd with a minimal
// environment, while tasks need the PATH and credentials the user
// exports in a shell profile. Asking the login shell each time keeps
// those values in memory only: nothing has to be written to dump.json or
// sent over the socket, and a rotated credential is picked up by the
// next launch. Stdlib only.
package shellenv

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	// cacheTTL lets a resurrect of many tasks share one shell, while a
	// restart after editing a profile still sees the edit.
	cacheTTL = 10 * time.Second
	// shellTimeout bounds a profile that hangs.
	shellTimeout = 10 * time.Second
	// marker separates whatever a profile prints from the variables.
	marker = "__PM2_SHELL_ENV__"
)

// Source resolves and briefly caches the user's shell environment.
type Source struct {
	shell string

	mu   sync.Mutex
	env  []string
	asOf time.Time
}

// New returns a Source asking $SHELL, or /bin/bash when it is unset.
func New() *Source {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/bash"
	}
	return &Source{shell: shell}
}

// Environ returns the user's shell environment as KEY=value entries. A
// shell that fails leaves the last good answer in use, or the daemon's
// own environment when there is none: a broken profile must not stop
// tasks from launching.
func (s *Source) Environ() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.env != nil && time.Since(s.asOf) < cacheTTL {
		return s.env
	}
	env, err := read(s.shell)
	if err != nil {
		slog.Warn("read login shell environment failed",
			"shell", s.shell, "timeout", shellTimeout, "reusing_last", s.env != nil, "err", err)
		env = s.env
		if env == nil {
			env = os.Environ()
		}
	}
	s.env, s.asOf = env, time.Now()
	return env
}

// read runs the shell as an interactive login shell: profiles commonly
// return early when the shell is not interactive, before their exports.
func read(shell string) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), shellTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, shell, "-l", "-i", "-c", "printf '%s\\0' "+marker+"; /usr/bin/env -0")
	// Its own session: an interactive shell sharing the daemon's terminal
	// would be stopped by the kernel when it tries to take it over.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	// A process the profile left in the background may hold stdout open.
	cmd.WaitDelay = time.Second

	out, err := cmd.Output()
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		return nil, fmt.Errorf("run %s: %w", shell, err)
	}
	_, vars, found := bytes.Cut(out, []byte(marker+"\x00"))
	if !found {
		return nil, fmt.Errorf("run %s: no environment in output", shell)
	}
	var env []string
	for kv := range strings.SplitSeq(string(vars), "\x00") {
		if strings.Contains(kv, "=") {
			env = append(env, kv)
		}
	}
	if len(env) == 0 {
		return nil, fmt.Errorf("run %s: empty environment", shell)
	}
	return env[:len(env):len(env)], nil
}
