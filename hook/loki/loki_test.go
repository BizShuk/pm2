package loki

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/bizshuk/pm2/hook"
)

type fakeLoki struct {
	mu     sync.Mutex
	pushes []push
}

func (f *fakeLoki) server(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/loki/api/v1/push" || r.Method != http.MethodPost {
			http.Error(w, "bad path", http.StatusNotFound)
			return
		}
		var p push
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.pushes = append(f.pushes, p)
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestFailedPushesOneLine(t *testing.T) {
	f := &fakeLoki{}
	h := New(f.server(t).URL+"/", "pm2")
	at := time.Date(2026, 12, 2, 3, 4, 5, 0, time.UTC)
	code := 2
	err := h.Handle(context.Background(), hook.Event{
		Phase: hook.PhaseFailed, Scope: hook.ScopeSubtask, Task: "Default:Backup - Daily/load",
		Host: "liva", Reason: hook.ReasonExit, ExitCode: &code, RunID: "20261202T030405-abc123",
		LogTail: []string{"step 1", "boom"}, Time: at,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.pushes) != 1 || len(f.pushes[0].Streams) != 1 {
		t.Fatalf("want one stream, got %+v", f.pushes)
	}
	s := f.pushes[0].Streams[0]
	want := map[string]string{"service": "pm2", "host": "liva", "event": Event}
	if len(s.Stream) != len(want) {
		t.Fatalf("labels %v: task must stay out of the stream labels", s.Stream)
	}
	for k, v := range want {
		if s.Stream[k] != v {
			t.Errorf("label %s = %q, want %q", k, s.Stream[k], v)
		}
	}
	if s.Values[0][0] != strconv.FormatInt(at.UnixNano(), 10) {
		t.Errorf("timestamp %s: must be the failure's time, not the push's", s.Values[0][0])
	}
	var l line
	if err := json.Unmarshal([]byte(s.Values[0][1]), &l); err != nil {
		t.Fatal(err)
	}
	if l.Task != "Default:Backup - Daily/load" || l.Log != "step 1\nboom" || l.ExitCode == nil || *l.ExitCode != 2 || l.Level != "WARN" {
		t.Errorf("line: %+v", l)
	}
}

func TestIgnoresEverythingButFailedRuns(t *testing.T) {
	f := &fakeLoki{}
	h := New(f.server(t).URL, "pm2")
	for _, ev := range []hook.Event{
		{Phase: hook.PhaseSuccess, Scope: hook.ScopeTask, Task: "Default:x"},
		{Phase: hook.PhaseEnd, Scope: hook.ScopeTask, Task: "Default:x", Status: hook.StatusFailure},
		{Phase: hook.PhaseFailed, Scope: hook.ScopeDaemon},
	} {
		if err := h.Handle(context.Background(), ev); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.pushes) != 0 {
		t.Fatalf("want no pushes, got %d", len(f.pushes))
	}
}

func TestNon2xxIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()
	err := New(srv.URL, "pm2").Handle(context.Background(), hook.Event{Phase: hook.PhaseFailed, Scope: hook.ScopeTask, Task: "Default:x", Time: time.Now()})
	if err == nil {
		t.Fatal("want error on 400")
	}
}

// TestAlertPushesOnItsOwnStream: an alert is not a failure, so it goes
// to event=task_alert, where the failed-runs panel never sees it.
func TestAlertPushesOnItsOwnStream(t *testing.T) {
	f := &fakeLoki{}
	h := New(f.server(t).URL, "pm2")
	err := h.Handle(context.Background(), hook.Event{
		Phase: hook.PhaseAlert, Scope: hook.ScopeTask, Task: "Default:Sync", Host: "liva",
		Severity: "critical", Title: "upstream down", Message: "503 x 10", Time: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.pushes) != 1 {
		t.Fatalf("pushes: %+v", f.pushes)
	}
	s := f.pushes[0].Streams[0]
	if s.Stream["event"] != EventAlert {
		t.Errorf("event label: %q", s.Stream["event"])
	}
	var l alertLine
	if err := json.Unmarshal([]byte(s.Values[0][1]), &l); err != nil {
		t.Fatal(err)
	}
	if l.Task != "Default:Sync" || l.Severity != "critical" || l.Title != "upstream down" || l.Message != "503 x 10" || l.Level != "WARN" {
		t.Errorf("line: %+v", l)
	}
}
