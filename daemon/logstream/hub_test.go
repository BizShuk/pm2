package logstream

import (
	"bytes"
	"sync"
	"testing"
	"time"
)

type nopWriteCloser struct {
	bytes.Buffer
}

func (n *nopWriteCloser) Close() error { return nil }

func TestHubPublishesUnbufferedPartialWrites(t *testing.T) {
	t.Parallel()

	hub := NewHub()
	sub := hub.Subscribe(Filter{}, 8)
	defer sub.Close()

	var dst nopWriteCloser
	w := hub.TapWriter("default", "api", StreamStdout, &dst)

	// Partial write without trailing newline must arrive immediately.
	if _, err := w.Write([]byte("loading...")); err != nil {
		t.Fatalf("Write() error = %v", err)
	}

	select {
	case got := <-sub.C:
		if got.Task != "default:api" || got.Stream != StreamStdout || got.Data != "loading..." {
			t.Fatalf("unexpected chunk: %+v", got)
		}
		if got.Seq == 0 {
			t.Error("expected non-zero sequence")
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for unbuffered partial write")
	}

	if _, err := w.Write([]byte(" done\n")); err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	select {
	case got := <-sub.C:
		if got.Data != " done\n" {
			t.Fatalf("Data = %q, want %q", got.Data, " done\n")
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for second chunk")
	}
}

func TestHubFiltersByTaskAndStream(t *testing.T) {
	t.Parallel()

	hub := NewHub()
	sub := hub.Subscribe(Filter{
		Tasks:  map[string]struct{}{"prod:worker": {}},
		Stream: StreamStderr,
	}, 8)
	defer sub.Close()

	hub.Publish("default", "api", StreamStderr, []byte("ignore task\n"))
	hub.Publish("prod", "worker", StreamStdout, []byte("ignore stdout\n"))
	hub.Publish("prod", "worker", StreamStderr, []byte("keep stderr\n"))

	select {
	case got := <-sub.C:
		if got.Data != "keep stderr\n" || got.Task != "prod:worker" || got.Stream != StreamStderr {
			t.Fatalf("unexpected chunk: %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for filtered chunk")
	}

	select {
	case extra := <-sub.C:
		t.Fatalf("received unexpected filtered chunk: %+v", extra)
	default:
	}
}

func TestHubDropsSlowConsumerWithoutBlocking(t *testing.T) {
	t.Parallel()

	hub := NewHub()
	sub := hub.Subscribe(Filter{}, 2)
	defer sub.Close()

	for i := 0; i < 10; i++ {
		hub.Publish("default", "noisy", StreamStdout, []byte("line\n"))
	}

	if got := sub.TakeDropped(); got != 8 {
		t.Fatalf("TakeDropped() = %d, want 8", got)
	}
	if got := sub.TakeDropped(); got != 0 {
		t.Fatalf("second TakeDropped() = %d, want 0", got)
	}
}

func TestHubConcurrentPublishAndClose(t *testing.T) {
	t.Parallel()

	hub := NewHub()
	var wg sync.WaitGroup

	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				hub.Publish("default", "svc", StreamStdout, []byte("tick\n"))
			}
		}()
	}

	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				sub := hub.Subscribe(Filter{}, 4)
				sub.Close()
				sub.Close() // idempotent
			}
		}()
	}

	wg.Wait()
}
