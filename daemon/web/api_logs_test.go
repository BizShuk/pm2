package web

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bizshuk/pm2/process"
)

type streamBackend struct {
	stubBackend
	mu   sync.Mutex
	subs []struct {
		tasks  []string
		stream string
		sub    *stubLogSub
	}
}

func (b *streamBackend) SubscribeLogs(tasks []string, stream string) LogSubscription {
	sub := newStubLogSub()
	b.mu.Lock()
	b.subs = append(b.subs, struct {
		tasks  []string
		stream string
		sub    *stubLogSub
	}{tasks: tasks, stream: stream, sub: sub})
	b.mu.Unlock()
	return sub
}

func (b *streamBackend) publish(chunk LogChunk) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, s := range b.subs {
		if s.stream != "" && s.stream != chunk.Stream {
			continue
		}
		if len(s.tasks) > 0 {
			matched := false
			for _, t := range s.tasks {
				if t == chunk.Task {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		select {
		case s.sub.ch <- chunk:
		default:
		}
	}
}

func TestLogStreamSSEUnbufferedRealTime(t *testing.T) {
	t.Parallel()

	backend := &streamBackend{
		stubBackend: stubBackend{
			tasks: []process.ProcessInfo{{
				AppConfig: process.AppConfig{Namespace: "default", Name: "api"},
				ID:        1,
				Status:    process.StatusOnline,
			}},
		},
	}
	srv := New(backend, &stubHistory{}, DefaultHost, DefaultPort)
	srv.streamHeartbeat = 50 * time.Millisecond
	ts := httptest.NewServer(srv.Handler())
	defer func() {
		_ = srv.Close()
		ts.Close()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/tasks/api/logs/stream", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Errorf("Content-Type = %q, want text/event-stream", ct)
	}
	if buf := resp.Header.Get("X-Accel-Buffering"); buf != "no" {
		t.Errorf("X-Accel-Buffering = %q, want no", buf)
	}

	reader := bufio.NewReader(resp.Body)
	readLine := func() string {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("ReadString: %v", err)
		}
		return line
	}

	// Ready frame arrives immediately before any log output.
	if got := readLine(); got != "event: ready\n" {
		t.Fatalf("first SSE line = %q, want event: ready", got)
	}
	_ = readLine() // data: ...
	_ = readLine() // blank line

	// Publish a partial write with no newline; it must flush immediately.
	backend.publish(LogChunk{
		Seq:       1,
		Date:      time.Now(),
		Task:      "default:api",
		Namespace: "default",
		Name:      "api",
		Stream:    "stdout",
		Log:       "partial-without-newline",
	})

	for {
		line := readLine()
		if line == ": heartbeat\n" {
			_ = readLine()
			continue
		}
		if line == "id: 1\n" {
			if ev := readLine(); ev != "event: log\n" {
				t.Fatalf("event line = %q, want event: log", ev)
			}
			dataLine := readLine()
			for _, want := range []string{
				`"task":"default:api"`,
				`"name":"api"`,
				`"status":"online"`,
				`"log":"partial-without-newline"`,
				`"date":"`,
			} {
				if !strings.Contains(dataLine, want) {
					t.Fatalf("SSE data line missing %s: %q", want, dataLine)
				}
			}
			break
		}
	}
}

func TestLogStreamNDJSONAndTextFormats(t *testing.T) {
	t.Parallel()

	backend := &streamBackend{
		stubBackend: stubBackend{
			tasks: []process.ProcessInfo{{
				AppConfig: process.AppConfig{Namespace: "prod", Name: "worker"},
				ID:        2,
				Status:    process.StatusOnline,
			}},
		},
	}
	srv := New(backend, &stubHistory{}, DefaultHost, DefaultPort)
	ts := httptest.NewServer(srv.Handler())
	defer func() {
		_ = srv.Close()
		ts.Close()
	}()

	// NDJSON via Accept header
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/logs/stream?target=prod:worker", nil)
	req.Header.Set("Accept", "application/x-ndjson")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("ndjson Do: %v", err)
	}
	defer resp.Body.Close()

	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/x-ndjson") {
		t.Errorf("Content-Type = %q, want application/x-ndjson", ct)
	}
	sc := bufio.NewScanner(resp.Body)
	if !sc.Scan() {
		t.Fatalf("expected ready NDJSON frame: %v", sc.Err())
	}
	var ready map[string]any
	if err := json.Unmarshal(sc.Bytes(), &ready); err != nil {
		t.Fatalf("decode ready: %v", err)
	}
	if ready["kind"] != "ready" {
		t.Fatalf("ready = %v, want kind=ready", ready)
	}

	backend.publish(LogChunk{
		Seq:       7,
		Date:      time.Now(),
		Task:      "prod:worker",
		Namespace: "prod",
		Name:      "worker",
		Stream:    "stderr",
		Log:       "boom\n",
	})
	if !sc.Scan() {
		t.Fatalf("expected log NDJSON frame: %v", sc.Err())
	}
	var ev map[string]any
	if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
		t.Fatalf("decode log: %v", err)
	}
	if ev["kind"] != "log" || ev["stream"] != "stderr" || ev["log"] != "boom\n" || ev["status"] != "online" || ev["task"] != "prod:worker" || ev["date"] == "" {
		t.Fatalf("unexpected NDJSON event: %v", ev)
	}

	// Plain text format
	ctx2, cancel2 := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel2()
	req2, _ := http.NewRequestWithContext(ctx2, http.MethodGet, ts.URL+"/api/logs/stream?format=text", nil)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("text Do: %v", err)
	}
	defer resp2.Body.Close()

	backend.publish(LogChunk{
		Seq: 8, Date: time.Now(), Task: "prod:worker", Namespace: "prod", Name: "worker", Stream: "stdout", Log: "raw-text\n",
	})
	line, err := bufio.NewReader(resp2.Body).ReadString('\n')
	if err != nil {
		t.Fatalf("read text line: %v", err)
	}
	if line != "raw-text\n" {
		t.Fatalf("text line = %q, want %q", line, "raw-text\n")
	}
}

func TestLogStreamTailReplayAndSnapshot(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	outPath := filepath.Join(dir, "api.log")
	errPath := filepath.Join(dir, "api.err")
	if err := os.WriteFile(outPath, []byte("[2026-11-22 10:00:01] line one\n[2026-11-22 10:00:03] line three\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(errPath, []byte("[2026-11-22 10:00:02] err two\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	backend := &streamBackend{
		stubBackend: stubBackend{
			tasks: []process.ProcessInfo{{
				AppConfig: process.AppConfig{
					Namespace: "default",
					Name:      "api",
					Env:       map[string]string{"SECRET": "must-not-appear"},
					BaseEnv:   []string{"TOKEN=must-not-appear"},
				},
				ID:        1,
				Status:    process.StatusStopped,
				LogFile:   outPath,
				ErrorFile: errPath,
			}},
		},
	}

	// Snapshot endpoint: /api/tasks/api/logs
	srv := New(backend, &stubHistory{}, DefaultHost, DefaultPort)
	w := do(t, srv, http.MethodGet, "/api/tasks/api/logs?tail=2", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("snapshot status = %d: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if strings.Contains(body, "must-not-appear") {
		t.Fatalf("snapshot leaked env: %s", body)
	}
	var snap struct {
		Lines []LogChunk `json:"lines"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &snap); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	if len(snap.Lines) != 2 || snap.Lines[0].Log != "err two\n" || snap.Lines[1].Log != "line three\n" || snap.Lines[0].Status != "stopped" || snap.Lines[0].Date.IsZero() {
		t.Fatalf("snapshot lines = %+v, want last 2 merged lines with status & date", snap.Lines)
	}

	// Stream with tail=1 followed by live chunk
	ts := httptest.NewServer(srv.Handler())
	defer func() {
		_ = srv.Close()
		ts.Close()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/tasks/1/logs/stream?format=ndjson&tail=1", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("stream Do: %v", err)
	}
	defer resp.Body.Close()

	sc := bufio.NewScanner(resp.Body)
	if !sc.Scan() { // ready
		t.Fatalf("missing ready: %v", sc.Err())
	}
	if !sc.Scan() { // tail line
		t.Fatalf("missing tail line: %v", sc.Err())
	}
	if !strings.Contains(sc.Text(), `"log":"line three\n"`) {
		t.Fatalf("expected tailed line three, got %s", sc.Text())
	}

	backend.publish(LogChunk{
		Seq: 10, Date: time.Now(), Task: "default:api", Namespace: "default", Name: "api", Stream: "stdout", Log: "live four\n",
	})
	if !sc.Scan() {
		t.Fatalf("missing live line: %v", sc.Err())
	}
	if !strings.Contains(sc.Text(), `"log":"live four\n"`) {
		t.Fatalf("expected live four, got %s", sc.Text())
	}
}

func TestLogEndpointsValidateParamsAndRejectUnknownTask(t *testing.T) {
	t.Parallel()

	s := newTestServer(&streamBackend{}, nil)

	tests := []struct {
		path string
		want int
	}{
		{"/api/tasks/missing/logs", http.StatusNotFound},
		{"/api/tasks/missing/logs/stream", http.StatusNotFound},
		{"/api/logs/stream?target=missing", http.StatusNotFound},
		{"/api/logs/stream?stream=bogus", http.StatusBadRequest},
		{"/api/logs/stream?format=xml", http.StatusBadRequest},
		{"/api/tasks/..%2f..%2fdump.json/logs", http.StatusNotFound},
	}

	for _, tt := range tests {
		w := do(t, s, http.MethodGet, tt.path, "", nil)
		if w.Code != tt.want {
			t.Errorf("GET %s: want %d, got %d (%s)", tt.path, tt.want, w.Code, w.Body.String())
		}
	}
}

func TestLogStreamClosesOnServerShutdown(t *testing.T) {
	t.Parallel()

	srv := New(&streamBackend{}, &stubHistory{}, "127.0.0.1", freePort(t))
	if err := srv.Bind(); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	go func() { _ = srv.Serve() }()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL()+"/api/logs/stream", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer resp.Body.Close()

	// Read ready frame so we know the handler is inside the select loop.
	if _, err := bufio.NewReader(resp.Body).ReadString('\n'); err != nil {
		t.Fatalf("read ready: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		done <- srv.Close()
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Close() error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Server.Close() blocked on open SSE stream")
	}
}
