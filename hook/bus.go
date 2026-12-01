package hook

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
)

// QueueSize bounds each handler's backlog. A handler that falls this far
// behind is broken or blocked; dropping keeps the daemon's memory flat.
const QueueSize = 256

// HandlerTimeout bounds one Handle call. A handler needing a shorter one
// (or a longer one, like a shell command) sets its own deadline inside.
const HandlerTimeout = 60 * time.Second

// Outcome values reported to the Observer.
const (
	OutcomeSuccess = "success"
	OutcomeFailure = "failure"
	OutcomeTimeout = "timeout"
	OutcomeDropped = "dropped"
)

// Handler consumes events. Handle runs on the handler's own goroutine,
// one event at a time, in Emit order. It must not call back into the
// daemon's registry.
type Handler interface {
	Name() string
	Handle(ctx context.Context, ev Event) error
}

// Observer is told the outcome of every delivery. Metrics install one;
// it must be cheap and must not Emit.
type Observer func(handler string, phase Phase, outcome string)

type subscription struct {
	h    Handler
	ch   chan Event
	done chan struct{}
}

// Bus fans events out to handlers. The zero value is not usable; a nil
// *Bus is, and drops everything — the shape every daemon unit test that
// does not care about hooks runs with.
type Bus struct {
	host    string
	mu      sync.RWMutex
	subs    []*subscription
	observe Observer
	closed  bool
}

// NewBus returns an empty bus that stamps host on every event.
func NewBus(host string) *Bus { return &Bus{host: host} }

// SetObserver installs the delivery observer. Call it before the first
// Emit.
func (b *Bus) SetObserver(o Observer) {
	b.mu.Lock()
	b.observe = o
	b.mu.Unlock()
}

// Register starts delivering to h.
func (b *Bus) Register(h Handler) {
	s := &subscription{h: h, ch: make(chan Event, QueueSize), done: make(chan struct{})}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.subs = append(b.subs, s)
	b.mu.Unlock()
	go b.run(s)
}

func (b *Bus) report(handler string, phase Phase, outcome string) {
	b.mu.RLock()
	o := b.observe
	b.mu.RUnlock()
	if o != nil {
		o(handler, phase, outcome)
	}
}

func (b *Bus) run(s *subscription) {
	defer close(s.done)
	for ev := range s.ch {
		b.deliver(s.h, ev)
	}
}

func (b *Bus) deliver(h Handler, ev Event) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("hook handler panicked", "handler", h.Name(), "phase", ev.Phase, "task", ev.Task, "panic", r)
			b.report(h.Name(), ev.Phase, OutcomeFailure)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), HandlerTimeout)
	defer cancel()
	err := h.Handle(ctx, ev)
	switch {
	case err == nil:
		b.report(h.Name(), ev.Phase, OutcomeSuccess)
	case errors.Is(err, context.DeadlineExceeded):
		slog.Warn("hook handler timed out", "handler", h.Name(), "phase", ev.Phase, "task", ev.Task, "err", err)
		b.report(h.Name(), ev.Phase, OutcomeTimeout)
	default:
		slog.Warn("hook handler failed", "handler", h.Name(), "phase", ev.Phase, "task", ev.Task, "err", err)
		b.report(h.Name(), ev.Phase, OutcomeFailure)
	}
}

// Emit queues ev for every handler and returns at once. Call it outside
// any registry lock.
func (b *Bus) Emit(ev Event) {
	if b == nil {
		return
	}
	if ev.Time.IsZero() {
		ev.Time = time.Now()
	}
	if ev.Host == "" {
		ev.Host = b.host
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.closed {
		return
	}
	for _, s := range b.subs {
		select {
		case s.ch <- ev:
		default:
			slog.Warn("hook queue full, event dropped", "handler", s.h.Name(), "phase", ev.Phase, "task", ev.Task)
			if b.observe != nil {
				b.observe(s.h.Name(), ev.Phase, OutcomeDropped)
			}
		}
	}
}

// Close stops accepting events and waits up to grace for queued ones to
// be delivered. A wedged handler delays shutdown; it never prevents it.
func (b *Bus) Close(grace time.Duration) {
	if b == nil {
		return
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	subs := b.subs
	for _, s := range subs {
		close(s.ch)
	}
	b.mu.Unlock()

	deadline := time.After(grace)
	for _, s := range subs {
		select {
		case <-s.done:
		case <-deadline:
			return
		}
	}
}
