package hook

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type recorder struct {
	mu     sync.Mutex
	events []Event
	err    error
	block  chan struct{}
}

func (r *recorder) Name() string { return "rec" }

func (r *recorder) Handle(_ context.Context, ev Event) error {
	if r.block != nil {
		<-r.block
	}
	r.mu.Lock()
	r.events = append(r.events, ev)
	r.mu.Unlock()
	return r.err
}

func (r *recorder) phases() []Phase {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Phase, 0, len(r.events))
	for _, e := range r.events {
		out = append(out, e.Phase)
	}
	return out
}

func TestBusDeliversInOrderAndDrainsOnClose(t *testing.T) {
	b := NewBus("h")
	r := &recorder{}
	b.Register(r)
	for _, p := range []Phase{PhaseStart, PhaseFailed, PhaseEnd} {
		b.Emit(Event{Phase: p, Task: "Default:a"})
	}
	b.Close(time.Second)
	got := r.phases()
	want := []Phase{PhaseStart, PhaseFailed, PhaseEnd}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	b.Emit(Event{Phase: PhaseStart}) // after Close: dropped, no panic
}

func TestBusReportsOutcomes(t *testing.T) {
	b := NewBus("h")
	var mu sync.Mutex
	outcomes := map[string]int{}
	b.SetObserver(func(_ string, _ Phase, o string) {
		mu.Lock()
		outcomes[o]++
		mu.Unlock()
	})
	b.Register(&recorder{err: errors.New("boom")})
	b.Emit(Event{Phase: PhaseFailed})
	b.Close(time.Second)
	if outcomes[OutcomeFailure] != 1 {
		t.Fatalf("outcomes = %v, want one failure", outcomes)
	}
}

func TestBusDropsWhenQueueFull(t *testing.T) {
	b := NewBus("h")
	var mu sync.Mutex
	dropped := 0
	b.SetObserver(func(_ string, _ Phase, o string) {
		if o == OutcomeDropped {
			mu.Lock()
			dropped++
			mu.Unlock()
		}
	})
	r := &recorder{block: make(chan struct{})}
	b.Register(r)
	// One event is taken by the blocked handler, QueueSize fill the
	// channel, the rest must be dropped without blocking Emit.
	done := make(chan struct{})
	go func() {
		for i := 0; i < QueueSize+10; i++ {
			b.Emit(Event{Phase: PhaseStart})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Emit blocked on a full queue")
	}
	close(r.block)
	b.Close(2 * time.Second)
	mu.Lock()
	defer mu.Unlock()
	if dropped < 9 {
		t.Fatalf("dropped = %d, want at least 9", dropped)
	}
}

func TestNilBusIsInert(t *testing.T) {
	var b *Bus
	b.Emit(Event{Phase: PhaseStart})
	b.Close(time.Millisecond)
}

func TestTopTask(t *testing.T) {
	if got := (Event{Task: "NS:etl/load/a"}).TopTask(); got != "NS:etl" {
		t.Fatalf("TopTask = %q", got)
	}
	if got := (Event{Task: "NS:etl"}).TopTask(); got != "NS:etl" {
		t.Fatalf("TopTask = %q", got)
	}
}
