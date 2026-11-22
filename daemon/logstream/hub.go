// Package logstream provides an in-memory, unbuffered publish-subscribe hub
// for live stdout and stderr output from managed daemon services.
//
// Writes from a child process's stdout/stderr pipe pass through TapWriter,
// which forwards every byte chunk to matching subscribers immediately without
// waiting for a newline or polling files on disk. Publishing never blocks on
// slow consumers; saturated subscriber queues drop chunks and record the count.
package logstream

import (
	"io"
	"sync"
	"sync/atomic"
	"time"
)

// Stream identifies which standard stream produced a log chunk.
type Stream string

const (
	StreamStdout Stream = "stdout"
	StreamStderr Stream = "stderr"
)

// defaultBufSize bounds each subscriber's buffered chunk channel.
const defaultBufSize = 256

// Chunk is one unbuffered output write observed from a managed service.
type Chunk struct {
	Seq       uint64
	Time      time.Time
	Task      string // canonical "namespace:name"
	Namespace string
	Name      string
	Stream    Stream
	Data      string
}

// Filter selects which chunks a subscriber receives.
// An empty Tasks map matches all tasks; an empty Stream matches both streams.
type Filter struct {
	Tasks  map[string]struct{}
	Stream Stream
}

func (f Filter) matches(c Chunk) bool {
	if f.Stream != "" && c.Stream != f.Stream {
		return false
	}
	if len(f.Tasks) > 0 {
		if _, ok := f.Tasks[c.Task]; !ok {
			return false
		}
	}
	return true
}

type subscriber struct {
	id      uint64
	filter  Filter
	ch      chan Chunk
	dropped atomic.Uint64
}

// Subscription represents an active live log consumer.
type Subscription struct {
	C       <-chan Chunk
	sub     *subscriber
	closeFn func()
	once    sync.Once
}

// TakeDropped returns and resets the number of chunks dropped since the last
// call because this subscriber's channel was full.
func (s *Subscription) TakeDropped() uint64 {
	return s.sub.dropped.Swap(0)
}

// Close unsubscribes and closes the underlying channel. Safe to call multiple times.
func (s *Subscription) Close() {
	s.once.Do(s.closeFn)
}

// Hub fans out live log chunks from managed services to active subscribers.
type Hub struct {
	mu     sync.RWMutex
	subs   map[uint64]*subscriber
	nextID uint64
	seq    atomic.Uint64
	now    func() time.Time
}

// NewHub returns an initialized log streaming Hub.
func NewHub() *Hub {
	return &Hub{
		subs: make(map[uint64]*subscriber),
		now:  time.Now,
	}
}

// TaskKey returns the canonical "namespace:name" identifier used in Chunk.Task
// and Filter.Tasks.
func TaskKey(namespace, name string) string {
	if namespace == "" {
		namespace = "default"
	}
	return namespace + ":" + name
}

// Subscribe registers a new subscriber matching filter. If bufSize <= 0,
// defaultBufSize is used. Callers must call Close() when finished.
func (h *Hub) Subscribe(filter Filter, bufSize int) *Subscription {
	if bufSize <= 0 {
		bufSize = defaultBufSize
	}

	ch := make(chan Chunk, bufSize)
	sub := &subscriber{
		filter: filter,
		ch:     ch,
	}

	h.mu.Lock()
	h.nextID++
	sub.id = h.nextID
	h.subs[sub.id] = sub
	h.mu.Unlock()

	return &Subscription{
		C:   ch,
		sub: sub,
		closeFn: func() {
			// Delete under the write lock before closing ch so concurrent
			// Publish (under RLock) can never send on a closed channel.
			h.mu.Lock()
			_, exists := h.subs[sub.id]
			delete(h.subs, sub.id)
			h.mu.Unlock()
			if exists {
				close(ch)
			}
		},
	}
}

// Publish immediately forwards p to all matching subscribers without blocking.
func (h *Hub) Publish(namespace, name string, stream Stream, p []byte) {
	if len(p) == 0 {
		return
	}

	h.mu.RLock()
	if len(h.subs) == 0 {
		h.mu.RUnlock()
		return
	}

	chunk := Chunk{
		Seq:       h.seq.Add(1),
		Time:      h.now(),
		Task:      TaskKey(namespace, name),
		Namespace: namespace,
		Name:      name,
		Stream:    stream,
		Data:      string(p),
	}

	for _, sub := range h.subs {
		if !sub.filter.matches(chunk) {
			continue
		}
		select {
		case sub.ch <- chunk:
		default:
			sub.dropped.Add(1)
		}
	}
	h.mu.RUnlock()
}

// TapWriter wraps dst so every successful write is also published immediately
// to the hub without buffering.
func (h *Hub) TapWriter(namespace, name string, stream Stream, dst io.WriteCloser) io.WriteCloser {
	if h == nil {
		return dst
	}
	return &tapWriteCloser{
		hub:       h,
		namespace: namespace,
		name:      name,
		stream:    stream,
		dst:       dst,
	}
}

type tapWriteCloser struct {
	hub       *Hub
	namespace string
	name      string
	stream    Stream
	dst       io.WriteCloser
}

func (w *tapWriteCloser) Write(p []byte) (int, error) {
	n, err := w.dst.Write(p)
	if n > 0 {
		w.hub.Publish(w.namespace, w.name, w.stream, p[:n])
	}
	return n, err
}

func (w *tapWriteCloser) Close() error {
	return w.dst.Close()
}
