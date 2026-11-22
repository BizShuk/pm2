package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bizshuk/pm2/process"
)

type multiHostBackend struct {
	*stubBackend
	remotes map[string]*stubBackend
	offline map[string]bool
	hist    HistoryReader
}

func (m *multiHostBackend) ListHosts() []HostSummary {
	out := []HostSummary{{
		Name:         "local",
		Hostname:     "mac-server",
		Local:        true,
		Connected:    true,
		Version:      "1.0.0",
		ProcessCount: len(m.tasks),
	}}
	for name, b := range m.remotes {
		out = append(out, HostSummary{
			Name:         name,
			Hostname:     name,
			Addr:         name + ".local:8505",
			Connected:    !m.offline[name],
			Version:      "1.0.0",
			ProcessCount: len(b.tasks),
		})
	}
	return out
}

func (m *multiHostBackend) ResolveHost(host string) (Backend, HistoryReader, error) {
	b, ok := m.remotes[host]
	if !ok {
		return nil, nil, ErrHostNotFound
	}
	if m.offline[host] {
		return nil, nil, ErrHostOffline
	}
	return b, m.hist, nil
}

func TestWebHostSwitching(t *testing.T) {
	local := &stubBackend{
		status: process.DaemonInfo{PID: 100, Hostname: "mac-server", Version: "1.0.0", ProcessCount: 1},
		tasks:  []process.ProcessInfo{{ID: 1, AppConfig: process.AppConfig{Namespace: "default", Name: "local-app"}, Status: process.StatusOnline}},
	}
	liva := &stubBackend{
		status: process.DaemonInfo{PID: 200, Hostname: "liva", Version: "1.0.0", ProcessCount: 1},
		tasks:  []process.ProcessInfo{{ID: 1, AppConfig: process.AppConfig{Namespace: "Cloud", Name: "liva-app"}, Status: process.StatusOnline}},
	}
	hist := &stubHistory{}
	mb := &multiHostBackend{
		stubBackend: local,
		remotes:     map[string]*stubBackend{"liva": liva, "box2": {}},
		offline:     map[string]bool{"box2": true},
		hist:        hist,
	}

	srv := New(mb, hist, "127.0.0.1", 0)
	h := srv.Handler()

	// 1. /api/hosts lists local + remotes.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/hosts", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/hosts status = %d", rec.Code)
	}
	var hosts []HostSummary
	if err := json.Unmarshal(rec.Body.Bytes(), &hosts); err != nil {
		t.Fatalf("decode hosts: %v", err)
	}
	if len(hosts) != 3 || hosts[0].Name != "local" || !hosts[0].Local {
		t.Fatalf("unexpected hosts: %+v", hosts)
	}

	// 2. Default /api/tasks returns local tasks.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/tasks", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/tasks status = %d", rec.Code)
	}
	var tasks []taskView
	_ = json.Unmarshal(rec.Body.Bytes(), &tasks)
	if len(tasks) != 1 || tasks[0].Name != "local-app" {
		t.Fatalf("expected local-app, got %+v", tasks)
	}

	// 3. /api/tasks?host=liva returns remote liva tasks.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/tasks?host=liva", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/tasks?host=liva status = %d", rec.Code)
	}
	tasks = nil
	_ = json.Unmarshal(rec.Body.Bytes(), &tasks)
	if len(tasks) != 1 || tasks[0].Name != "liva-app" {
		t.Fatalf("expected liva-app, got %+v", tasks)
	}

	// 4. Unknown host returns 404.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/tasks?host=missing", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET /api/tasks?host=missing status = %d, want 404", rec.Code)
	}

	// 5. Offline host returns 503.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/tasks?host=box2", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET /api/tasks?host=box2 status = %d, want 503", rec.Code)
	}
}
