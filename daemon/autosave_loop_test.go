package daemon

import (
	"context"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

func TestAutoSaveIntervalDefaultsToOneHour(t *testing.T) {
	t.Setenv("PM2_AUTO_SAVE_INTERVAL", "")
	if got := autoSaveInterval(); got != time.Hour {
		t.Fatalf("autoSaveInterval() = %s, want 1h", got)
	}
}

func TestAutoSaveIntervalKeepsPositiveOverride(t *testing.T) {
	t.Setenv("PM2_AUTO_SAVE_INTERVAL", "2h")
	if got := autoSaveInterval(); got != 2*time.Hour {
		t.Fatalf("autoSaveInterval() = %s, want 2h", got)
	}
}

func TestAutoSaveIntervalRejectsInvalid(t *testing.T) {
	for _, raw := range []string{"nope", "0s", "-1m"} {
		t.Run(raw, func(t *testing.T) {
			t.Setenv("PM2_AUTO_SAVE_INTERVAL", raw)
			if got := autoSaveInterval(); got != time.Hour {
				t.Fatalf("autoSaveInterval(%q) = %s, want 1h", raw, got)
			}
		})
	}
}

// Cancel must unblock the loop immediately. Waiting for the next hourly
// tick would pin the goroutine, and a shutdown that joins it, for an hour.
func TestRunAutoSaveExitsOnCancelWithoutWaitingForNextTick(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		runAutoSave(ctx, time.Hour, func() {
			t.Error("save ran before the first hour")
		})
	}()

	cancel()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("auto-save goroutine still running 1s after cancel")
	}
}

// A panic inside one save must not crash the daemon and must not leave
// a second loop behind. The same goroutine keeps the hourly schedule,
// and cancel still reaps it.
func TestRunAutoSaveSurvivesSavePanicAndStopsCleanly(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var calls atomic.Int32
	before := runtime.NumGoroutine()

	done := make(chan struct{})
	go func() {
		defer close(done)
		runAutoSave(ctx, 15*time.Millisecond, func() {
			if calls.Add(1) == 1 {
				panic("save crashed")
			}
		})
	}()

	deadline := time.Now().Add(time.Second)
	for calls.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if calls.Load() < 2 {
		t.Fatalf("saves after a panicked save = %d, want at least 2", calls.Load())
	}

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("auto-save goroutine leaked after cancel")
	}

	waitForGoroutines(t, before)
}

// stop() is what daemon shutdown joins. It has to return after a save
// panic and after a save that is still in flight, without spawning a
// replacement goroutine.
func TestStopAutoSaveJoinsInFlightSave(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	before := runtime.NumGoroutine()

	stop := startAutoSaveLoop(context.Background(), 10*time.Millisecond, func() {
		n := calls.Add(1)
		if n == 1 {
			close(started)
			<-release
			panic("save crashed")
		}
	})

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("first save did not start")
	}

	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		stop()
	}()

	select {
	case <-stopped:
		t.Fatal("stop returned while the save was still running")
	case <-time.After(50 * time.Millisecond):
	}

	close(release)

	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("stop did not return after the in-flight save finished")
	}

	waitForGoroutines(t, before)
}

// KillAll is the last user-facing exit before the RPC handler calls
// os.Exit. os.Exit skips Listen's defer, so KillAll itself has to join
// the hourly goroutine or that exit path never waits for it.
func TestKillAllJoinsAutoSaveBeforeReturning(t *testing.T) {
	home := testDir(t)
	pm := newTestPM(t, home)

	release := make(chan struct{})
	pm.stopAutoSave = func() { <-release }

	done := make(chan struct{})
	go func() {
		defer close(done)
		pm.KillAll()
	}()

	select {
	case <-done:
		t.Fatal("KillAll returned before the auto-save goroutine joined")
	case <-time.After(50 * time.Millisecond):
	}

	close(release)

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("KillAll did not return after the auto-save goroutine joined")
	}
}

func waitForGoroutines(t *testing.T, before int) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		runtime.Gosched()
		time.Sleep(5 * time.Millisecond)
	}
	if got := runtime.NumGoroutine(); got > before {
		t.Fatalf("goroutines = %d, started at %d", got, before)
	}
}
