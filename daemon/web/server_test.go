package web

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/bizshuk/pm2/process"
	"github.com/bizshuk/pm2/runhistory"
)

// --- stubs -----------------------------------------------------------

type stubBackend struct {
	tasks     []process.ProcessInfo
	status    process.DaemonInfo
	workflows []WorkflowSummary
	active    []RunSummary
}

func (b *stubBackend) ListTasks() []process.ProcessInfo { return b.tasks }
func (b *stubBackend) TaskStatus(taskKey string) string {
	for _, t := range b.tasks {
		ns := t.Namespace
		if ns == "" {
			ns = process.DefaultNamespace
		}
		if ns+":"+t.Name == taskKey {
			return string(t.Status)
		}
	}
	return ""
}
func (b *stubBackend) DaemonStatus() process.DaemonInfo { return b.status }
func (b *stubBackend) ListWorkflows() []WorkflowSummary { return b.workflows }
func (b *stubBackend) ActiveRuns() []RunSummary         { return b.active }

func (b *stubBackend) SubscribeLogs(tasks []string, stream string) LogSubscription {
	return newStubLogSub()
}

type stubLogSub struct {
	ch        chan LogChunk
	closeOnce sync.Once
}

func newStubLogSub() *stubLogSub {
	return &stubLogSub{ch: make(chan LogChunk, 32)}
}

func (s *stubLogSub) Chunks() <-chan LogChunk { return s.ch }
func (s *stubLogSub) TakeDropped() uint64     { return 0 }
func (s *stubLogSub) Close()                  { s.closeOnce.Do(func() { close(s.ch) }) }

type stubHistory struct {
	tasks     []runhistory.TaskRecord
	workflows []runhistory.WorkflowRecord
	run       runhistory.WorkflowRecord
	runFound  bool
	logPath   string
}

func (h *stubHistory) RecentTasks(runhistory.Query) ([]runhistory.TaskRecord, error) {
	return h.tasks, nil
}
func (h *stubHistory) RecentWorkflows(runhistory.Query) ([]runhistory.WorkflowRecord, error) {
	return h.workflows, nil
}
func (h *stubHistory) WorkflowRun(string) (runhistory.WorkflowRecord, bool, error) {
	return h.run, h.runFound, nil
}
func (h *stubHistory) StageLogPath(_, _, _ string) string { return h.logPath }

func newTestServer(b Backend, h HistoryReader) *Server {
	if b == nil {
		b = &stubBackend{}
	}
	if h == nil {
		h = &stubHistory{}
	}
	return New(b, h, DefaultHost, DefaultPort)
}

func do(t *testing.T, s *Server, method, path string, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, path, nil)
	} else {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
	}
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

// --- the one that matters most ---------------------------------------

// TestTasksStableOrder: the registry snapshot is map-ordered, so without
// sorting every poll reshuffled the dashboard's rows.
func TestTasksStableOrder(t *testing.T) {
	task := func(ns, name string, id int) process.ProcessInfo {
		return process.ProcessInfo{AppConfig: process.AppConfig{Namespace: ns, Name: name}, ID: id}
	}
	backend := &stubBackend{tasks: []process.ProcessInfo{
		task("web", "b", 4), task("api", "z", 3), task("web", "a", 2), task("api", "y", 1),
	}}

	var got []taskView
	body := do(t, newTestServer(backend, nil), http.MethodGet, "/api/tasks", "", nil).Body.Bytes()
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	var order []int
	for _, v := range got {
		order = append(order, v.ID)
	}
	if want := []int{1, 3, 2, 4}; !slices.Equal(order, want) {
		t.Errorf("order = %v, want %v (namespace, then id)", order, want)
	}
}

// TestTaskViewOmitsEnv is the most important test in this package.
//
// process.ProcessInfo embeds AppConfig, which carries Env and BaseEnv —
// the latter a snapshot of the user's interactive shell environment.
// Marshalling one on a port reachable from other machines would publish
// every exported token in the operator's shell profile.
func TestTaskViewOmitsEnv(t *testing.T) {
	backend := &stubBackend{tasks: []process.ProcessInfo{{
		AppConfig: process.AppConfig{
			Namespace: "Default",
			Name:      "api",
			Script:    "./bin/api",
			Env:       map[string]string{"DATABASE_PASSWORD": "hunter2"},
			BaseEnv:   []string{"AWS_SECRET_ACCESS_KEY=super-secret-value", "PATH=/usr/bin"},
		},
		ID: 1, PID: 42, Status: process.StatusOnline,
	}}}

	body := do(t, newTestServer(backend, nil), http.MethodGet, "/api/tasks", "", nil).Body.String()

	for _, forbidden := range []string{
		"DATABASE_PASSWORD", "hunter2",
		"AWS_SECRET_ACCESS_KEY", "super-secret-value",
		"base_env", `"env"`,
	} {
		if strings.Contains(body, forbidden) {
			t.Errorf("response leaked %q:\n%s", forbidden, body)
		}
	}
	// It still has to be useful.
	for _, want := range []string{`"name":"api"`, `"pid":42`, `"status":"online"`} {
		if !strings.Contains(body, want) {
			t.Errorf("response missing %q:\n%s", want, body)
		}
	}
}

// --- binding ---------------------------------------------------------

// TestSameOriginGuardBlocksAnotherSite: the bind is LAN-wide, so nothing
// about the address stops a page on another site from POSTing here from
// a visitor's browser. This check is what does.
func TestSameOriginGuardBlocksAnotherSite(t *testing.T) {
	s := newTestServer(nil, nil)

	// Read routes are guarded too: they expose the task table and config.
	read := do(t, s, http.MethodGet, "/api/tasks", "", map[string]string{"Origin": "https://evil.example"})
	if read.Code != http.StatusForbidden {
		t.Errorf("cross-origin GET: want 403, got %d", read.Code)
	}
}

// TestSameOriginGuardIsTransparentToRealClients: curl, CI runners, and
// scripts send no Origin, and the dashboard sends one matching its Host.
// Neither may be inconvenienced by the guard.
func TestSameOriginGuardIsTransparentToRealClients(t *testing.T) {
	s := newTestServer(nil, nil)

	noOrigin := do(t, s, http.MethodGet, "/api/tasks", "", nil)
	if noOrigin.Code != http.StatusOK {
		t.Errorf("a client sending no Origin must be accepted, got %d", noOrigin.Code)
	}

	// httptest.NewRequest puts "example.com" in Host; the dashboard's own
	// Origin always matches whatever host it was reached on, LAN name or IP.
	sameHost := do(t, s, http.MethodGet, "/api/tasks", "", map[string]string{"Origin": "http://example.com"})
	if sameHost.Code != http.StatusOK {
		t.Errorf("the dashboard's own origin must be accepted, got %d", sameHost.Code)
	}
}

// TestDefaultBindIsReachableFromTheLAN pins the product decision: the
// dashboard opens from another machine on the network. There is no
// tunnel and no internet exposure — the LAN is the boundary.
func TestDefaultBindIsReachableFromTheLAN(t *testing.T) {
	s := New(&stubBackend{}, &stubHistory{}, DefaultHost, 0)
	s.port = freePort(t)
	if err := s.Bind(); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	defer s.listener.Close()

	addr, ok := s.listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("want a TCP listener, got %T", s.listener.Addr())
	}
	if !addr.IP.IsUnspecified() {
		t.Errorf("default bind must accept LAN connections, got %s", addr.IP)
	}
}

// TestDefaultPortIsInternalSegment: 85xx declares an admin console, not
// a product surface.
func TestDefaultPortIsInternalSegment(t *testing.T) {
	if DefaultPort < 8500 || DefaultPort > 8599 {
		t.Errorf("admin interfaces belong in 8500-8599, got %d", DefaultPort)
	}
}

// TestWebHostOverrideBindsLoopback pins the escape hatch: a machine that
// wants the dashboard closed off must be able to get there with a flag.
func TestWebHostOverrideBindsLoopback(t *testing.T) {
	s := New(&stubBackend{}, &stubHistory{}, "127.0.0.1", freePort(t))
	if err := s.Bind(); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	defer s.listener.Close()

	addr := s.listener.Addr().(*net.TCPAddr)
	if !addr.IP.IsLoopback() {
		t.Errorf("--web-host 127.0.0.1 must bind loopback, got %s", addr.IP)
	}
}

func TestURLRewritesWildcardForABrowser(t *testing.T) {
	s := New(&stubBackend{}, &stubHistory{}, DefaultHost, freePort(t))
	if err := s.Bind(); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	defer s.listener.Close()

	if !strings.HasPrefix(s.URL(), "http://localhost:") {
		t.Errorf("0.0.0.0 is an address to listen on, not to visit; got %s", s.URL())
	}
}

// --- routing ---------------------------------------------------------

func TestRoutingTable(t *testing.T) {
	s := newTestServer(nil, &stubHistory{runFound: false})

	tests := []struct {
		method, path string
		want         int
	}{
		{http.MethodGet, "/", http.StatusOK},
		{http.MethodGet, "/healthz", http.StatusOK},
		{http.MethodGet, "/api/status", http.StatusOK},
		{http.MethodGet, "/api/tasks", http.StatusOK},
		{http.MethodGet, "/api/tasks/runs", http.StatusOK},
		{http.MethodGet, "/api/workflows", http.StatusOK},
		{http.MethodGet, "/api/workflows/runs", http.StatusOK},
		{http.MethodGet, "/api/workflows/runs/abc", http.StatusNotFound},
		{http.MethodGet, "/nope", http.StatusNotFound},
		{http.MethodPost, "/api/webhooks/x", http.StatusNotFound},
		// No task-mutating route exists, deliberately.
		{http.MethodPost, "/api/tasks", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/tasks/nightly/restart", http.StatusNotFound},
	}
	for _, tt := range tests {
		w := do(t, s, tt.method, tt.path, "", nil)
		if w.Code != tt.want {
			t.Errorf("%s %s: want %d, got %d", tt.method, tt.path, tt.want, w.Code)
		}
	}
}

func TestTasksETagNotModified(t *testing.T) {
	s := newTestServer(&stubBackend{tasks: []process.ProcessInfo{{
		AppConfig: process.AppConfig{Name: "api"}, ID: 1,
	}}}, nil)

	first := do(t, s, http.MethodGet, "/api/tasks", "", nil)
	etag := first.Header().Get("ETag")
	if etag == "" {
		t.Fatal("want an ETag on the polled endpoint")
	}

	second := do(t, s, http.MethodGet, "/api/tasks", "", map[string]string{"If-None-Match": etag})
	if second.Code != http.StatusNotModified {
		t.Errorf("want 304 for unchanged state, got %d", second.Code)
	}
}

func TestIndexServedWithCSP(t *testing.T) {
	w := do(t, newTestServer(nil, nil), http.MethodGet, "/", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	csp := w.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "connect-src 'self'") {
		t.Errorf("connect-src 'self' is what stops the page talking to anyone else; got %q", csp)
	}
	if w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("missing nosniff")
	}
	if !strings.Contains(w.Body.String(), "<title>pm2</title>") {
		t.Error("index does not look like the dashboard")
	}
}

// --- stage log -------------------------------------------------------

// TestStageLogRejectsUnknownStage: the path is built from the journal's
// own record, never from the URL, so a stage name cannot be used to
// walk out of the log directory.
func TestStageLogRejectsUnknownStage(t *testing.T) {
	history := &stubHistory{
		runFound: true,
		run: runhistory.WorkflowRecord{
			RunID: "abc", Workflow: "ci:nightly",
			Stages: []runhistory.StageRecord{{Name: "fetch"}},
		},
	}
	w := do(t, newTestServer(nil, history), http.MethodGet,
		"/api/workflows/runs/abc/logs/..%2f..%2fdump.json", "", nil)
	if w.Code != http.StatusNotFound {
		t.Errorf("want 404 for a stage the run never declared, got %d", w.Code)
	}
}

// --- helpers ---------------------------------------------------------

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}
