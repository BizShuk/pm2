// Package hooktest provides a Handler that records every event, for
// tests that pin which phases a lifecycle emits and in what order.
package hooktest

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/bizshuk/pm2/hook"
)

// Recorder keeps every event it is handed.
type Recorder struct {
	mu     sync.Mutex
	events []hook.Event
}

// Name implements hook.Handler.
func (r *Recorder) Name() string { return "recorder" }

// Handle implements hook.Handler.
func (r *Recorder) Handle(_ context.Context, ev hook.Event) error {
	r.mu.Lock()
	r.events = append(r.events, ev)
	r.mu.Unlock()
	return nil
}

// For returns the events of one task, in emit order.
func (r *Recorder) For(task string) []hook.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []hook.Event
	for _, ev := range r.events {
		if ev.Task == task {
			out = append(out, ev)
		}
	}
	return out
}

// Phases lists the phases of one task's events.
func (r *Recorder) Phases(task string) []hook.Phase {
	var out []hook.Phase
	for _, ev := range r.For(task) {
		out = append(out, ev.Phase)
	}
	return out
}

// WaitFor blocks until task has emitted phase, or fails the test.
func (r *Recorder) WaitFor(t *testing.T, task string, phase hook.Phase) hook.Event {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, ev := range r.For(task) {
			if ev.Phase == phase {
				return ev
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("task %s never emitted %s; got %v", task, phase, r.Phases(task))
	return hook.Event{}
}
