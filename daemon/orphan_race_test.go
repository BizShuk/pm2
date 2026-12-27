package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/bizshuk/pm2/model"
	"github.com/bizshuk/pm2/process"
)

func readRecordedPIDs(t *testing.T, pidFile string) []int {
	t.Helper()
	data, err := os.ReadFile(pidFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatalf("read pid file %s: %v", pidFile, err)
	}
	var pids []int
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSpace(line))
		if err != nil {
			t.Fatalf("parse pid %q: %v", line, err)
		}
		pids = append(pids, pid)
	}
	return pids
}

func waitPIDsDead(t *testing.T, pids []int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		var alive []int
		for _, pid := range pids {
			err := syscall.Kill(pid, 0)
			if err == nil || !errors.Is(err, syscall.ESRCH) {
				alive = append(alive, pid)
			}
		}
		if len(alive) == 0 {
			return
		}
		if time.Now().After(deadline) {
			for _, pid := range alive {
				_ = syscall.Kill(-pid, syscall.SIGKILL)
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
			t.Fatalf("orphan PIDs still alive after %v: %v", timeout, alive)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func writePIDTrackerScript(t *testing.T, dir, pidFile string, exitCode int) string {
	t.Helper()
	script := filepath.Join(dir, "track.sh")
	body := "#!/bin/sh\necho $$ >> " + strconv.Quote(pidFile) + "\n"
	if exitCode >= 0 {
		body += "exit " + strconv.Itoa(exitCode) + "\n"
	} else {
		body += "exec sleep 60\n"
	}
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("write script: %v", err)
	}
	return script
}

// TestRestartPausedTaskDoesNotLeakProcess verifies that restarting a paused
// task (where restartProcesses sets CronTriggered: true) does not fork a
// child process that escapes the registry.
func TestRestartPausedTaskDoesNotLeakProcess(t *testing.T) {
	dir := testDir(t)
	s := NewServer(dir)
	pidFile := filepath.Join(dir, "pids.txt")
	script := writePIDTrackerScript(t, dir, pidFile, -1)

	req := &model.AppStartReq{
		AppConfig: process.AppConfig{
			Namespace: "Default",
			Name:      "paused-restart",
			Script:    script,
		},
	}
	if _, err := s.StartApp(req); err != nil {
		t.Fatalf("StartApp: %v", err)
	}
	if err := s.PauseByName("Default:paused-restart"); err != nil {
		t.Fatalf("PauseByName: %v", err)
	}
	before := len(readRecordedPIDs(t, pidFile))

	if err := s.RestartByName("Default:paused-restart"); err != nil {
		t.Fatalf("RestartByName: %v", err)
	}
	time.Sleep(100 * time.Millisecond)

	info, ok := s.reg.SnapshotOne("Default:paused-restart")
	if !ok {
		t.Fatalf("task missing from registry")
	}
	if info.Status != process.StatusPaused {
		t.Fatalf("status=%s, want paused", info.Status)
	}
	if info.PID != 0 {
		t.Fatalf("pid=%d, want 0", info.PID)
	}
	pids := readRecordedPIDs(t, pidFile)
	if len(pids) != before {
		waitPIDsDead(t, pids, 2*time.Second)
		t.Fatalf("restarting paused task spawned extra PID(s): before=%d after=%d pids=%v", before, len(pids), pids)
	}
	waitPIDsDead(t, pids, 2*time.Second)
}

// TestConcurrentRestartResumePauseLeavesNoOrphans verifies that overlapping
// restart, resume, and pause calls are serialized per task so no child process
// is overwritten in the registry before being stopped.
func TestConcurrentRestartResumePauseLeavesNoOrphans(t *testing.T) {
	dir := testDir(t)
	s := NewServer(dir)
	pidFile := filepath.Join(dir, "pids.txt")
	script := writePIDTrackerScript(t, dir, pidFile, -1)

	req := &model.AppStartReq{
		AppConfig: process.AppConfig{
			Namespace: "Default",
			Name:      "concurrent-lifecycle",
			Script:    script,
		},
	}
	if _, err := s.StartApp(req); err != nil {
		t.Fatalf("StartApp: %v", err)
	}

	var wg sync.WaitGroup
	ops := []func(){
		func() { _ = s.RestartByName("Default:concurrent-lifecycle") },
		func() { _ = s.ResumeByName("Default:concurrent-lifecycle") },
		func() { _ = s.PauseByName("Default:concurrent-lifecycle") },
	}
	for range 5 {
		for _, op := range ops {
			wg.Add(1)
			go func(fn func()) {
				defer wg.Done()
				fn()
			}(op)
		}
	}
	wg.Wait()

	if err := s.PauseByName("Default:concurrent-lifecycle"); err != nil {
		t.Fatalf("final PauseByName: %v", err)
	}

	info, ok := s.reg.SnapshotOne("Default:concurrent-lifecycle")
	if !ok {
		t.Fatalf("task missing from registry")
	}
	if info.Status != process.StatusPaused {
		t.Fatalf("status=%s, want paused", info.Status)
	}
	if info.PID != 0 {
		t.Fatalf("pid=%d, want 0", info.PID)
	}
	pids := readRecordedPIDs(t, pidFile)
	waitPIDsDead(t, pids, 2*time.Second)
}

// TestAutoRestartPausedTaskDoesNotSpawnOrphan verifies that pausing a task
// during its auto-restart backoff window cancels the pending relaunch.
func TestAutoRestartPausedTaskDoesNotSpawnOrphan(t *testing.T) {
	dir := testDir(t)
	s := NewServer(dir)
	s.RestartDelay = 120 * time.Millisecond

	pidFile := filepath.Join(dir, "pids.txt")
	script := writePIDTrackerScript(t, dir, pidFile, 1)

	req := &model.AppStartReq{
		AppConfig: process.AppConfig{
			Namespace:   "Default",
			Name:        "autorestart-pause",
			Script:      script,
			MaxRestarts: 2,
		},
	}
	if _, err := s.StartApp(req); err != nil {
		t.Fatalf("StartApp: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for {
		info, _ := s.reg.SnapshotOne("Default:autorestart-pause")
		if info.Status == process.StatusLaunching {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("task never entered launching state, got %s", info.Status)
		}
		time.Sleep(10 * time.Millisecond)
	}

	if err := s.PauseByName("Default:autorestart-pause"); err != nil {
		t.Fatalf("PauseByName: %v", err)
	}
	before := len(readRecordedPIDs(t, pidFile))

	time.Sleep(250 * time.Millisecond)

	info, _ := s.reg.SnapshotOne("Default:autorestart-pause")
	if info.Status != process.StatusPaused {
		t.Fatalf("status=%s, want paused", info.Status)
	}
	if info.PID != 0 {
		t.Fatalf("pid=%d, want 0", info.PID)
	}
	pids := readRecordedPIDs(t, pidFile)
	if len(pids) != before {
		t.Fatalf("auto-restart spawned PID after pause: before=%d after=%d pids=%v", before, len(pids), pids)
	}
}
