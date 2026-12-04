package alertmanager

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bizshuk/pm2/hook"
)

type fakeAM struct {
	mu     sync.Mutex
	alerts []alert
}

func (f *fakeAM) server(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v2/alerts" || r.Method != http.MethodPost {
			http.Error(w, "bad path", http.StatusNotFound)
			return
		}
		var got []alert
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.alerts = append(f.alerts, got...)
		f.mu.Unlock()
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestFailedFiresAndSuccessResolves(t *testing.T) {
	am := &fakeAM{}
	h := New(am.server(t).URL, "pm2")
	now := time.Now()
	code := 2
	ctx := context.Background()

	// A success before any failure resolves nothing: no request.
	if err := h.Handle(ctx, hook.Event{Phase: hook.PhaseSuccess, Scope: hook.ScopeTask, Task: "Default:job", Host: "liva", Time: now}); err != nil {
		t.Fatal(err)
	}
	if err := h.Handle(ctx, hook.Event{
		Phase: hook.PhaseFailed, Scope: hook.ScopeTask, Task: "Default:job", Host: "liva",
		Reason: hook.ReasonExit, ExitCode: &code, LogTail: []string{"boom"}, Time: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.Handle(ctx, hook.Event{Phase: hook.PhaseSuccess, Scope: hook.ScopeTask, Task: "Default:job", Host: "liva", Time: now.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}

	if len(am.alerts) != 2 {
		t.Fatalf("want fire + resolve, got %d posts", len(am.alerts))
	}
	fire, resolve := am.alerts[0], am.alerts[1]
	for _, k := range []string{"alertname", "service", "host", "task", "severity"} {
		if fire.Labels[k] == "" || fire.Labels[k] != resolve.Labels[k] {
			t.Errorf("label %s: fire %q resolve %q — resolve must match the fired labels", k, fire.Labels[k], resolve.Labels[k])
		}
	}
	if fire.Labels["alertname"] != AlertName || fire.Labels["service"] != "pm2" {
		t.Errorf("labels: %v", fire.Labels)
	}
	if !strings.Contains(fire.Annotations["description"], "exit code: 2") || !strings.Contains(fire.Annotations["description"], "boom") {
		t.Errorf("description: %q", fire.Annotations["description"])
	}
	if !fire.EndsAt.After(fire.StartsAt) || resolve.EndsAt.After(now.Add(time.Minute)) {
		t.Errorf("fire must expire later, resolve must end now: %v / %v", fire.EndsAt, resolve.EndsAt)
	}
}

func TestIgnoresDaemonAndOperatorPhases(t *testing.T) {
	am := &fakeAM{}
	h := New(am.server(t).URL, "pm2")
	for _, ev := range []hook.Event{
		{Phase: hook.PhaseDaemonStop, Scope: hook.ScopeDaemon},
		{Phase: hook.PhasePaused, Scope: hook.ScopeTask, Task: "Default:x"},
		{Phase: hook.PhaseEnd, Scope: hook.ScopeTask, Task: "Default:x", Status: hook.StatusFailure},
	} {
		if err := h.Handle(context.Background(), ev); err != nil {
			t.Fatal(err)
		}
	}
	if len(am.alerts) != 0 {
		t.Fatalf("want no posts, got %d", len(am.alerts))
	}
}

func TestNon2xxIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	h := New(srv.URL, "pm2")
	err := h.Handle(context.Background(), hook.Event{Phase: hook.PhaseFailed, Scope: hook.ScopeTask, Task: "Default:x", Time: time.Now()})
	if err == nil {
		t.Fatal("want error on 502")
	}
}

func TestDashboardURLIsEncoded(t *testing.T) {
	h := New("http://x", "pm2")
	a := h.annotations(hook.Event{Task: "Default:Backup - Daily/load", Host: "liva"})
	if got := a["dashboard_url"]; got != DefaultDashboard+"?var-host=liva&var-task=Default%3ABackup+-+Daily" {
		t.Fatalf("dashboard_url: %q", got)
	}
}

func TestPauseResolvesTaskAndSubtaskAlerts(t *testing.T) {
	am := &fakeAM{}
	h := New(am.server(t).URL, "pm2")
	ctx := context.Background()
	now := time.Now()
	for _, task := range []string{"Default:job", "Default:job/step", "Default:other"} {
		if err := h.Handle(ctx, hook.Event{Phase: hook.PhaseFailed, Scope: hook.ScopeTask, Task: task, Host: "liva", Time: now}); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.Handle(ctx, hook.Event{Phase: hook.PhasePaused, Scope: hook.ScopeTask, Task: "Default:job", Host: "liva", Time: now}); err != nil {
		t.Fatal(err)
	}
	resolved := map[string]bool{}
	for _, a := range am.alerts[3:] {
		if !a.EndsAt.Equal(a.StartsAt) {
			t.Errorf("post after pause must be a resolve: %+v", a)
		}
		resolved[a.Labels["task"]] = true
	}
	if len(resolved) != 2 || !resolved["Default:job"] || !resolved["Default:job/step"] {
		t.Fatalf("want job and job/step resolved, got %v", resolved)
	}
}

// TestRaisedAlertCarriesSeverityAndExpires: the task's own severity is
// the label Alertmanager routes on, the title keeps two different
// alerts apart, and nothing but time resolves it.
func TestRaisedAlertCarriesSeverityAndExpires(t *testing.T) {
	f := &fakeAM{}
	h := New(f.server(t).URL, "pm2")
	at := time.Date(2026, 12, 4, 1, 0, 0, 0, time.UTC)
	err := h.Handle(context.Background(), hook.Event{
		Phase: hook.PhaseAlert, Scope: hook.ScopeSubtask, Task: "Default:ETL/load", Host: "liva",
		Severity: "critical", Title: "rows dropped", Message: "12 rows rejected", Time: at,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.alerts) != 1 {
		t.Fatalf("alerts: %+v", f.alerts)
	}
	a := f.alerts[0]
	if a.Labels["alertname"] != TaskAlertName || a.Labels["severity"] != "critical" || a.Labels["title"] != "rows dropped" || a.Labels["task"] != "Default:ETL/load" {
		t.Errorf("labels: %v", a.Labels)
	}
	if a.Annotations["description"] != "12 rows rejected" || !a.EndsAt.Equal(at.Add(TaskAlertTTL)) {
		t.Errorf("annotations %v endsAt %v", a.Annotations, a.EndsAt)
	}
	// A later success must not try to resolve it: only failures are tracked.
	_ = h.Handle(context.Background(), hook.Event{Phase: hook.PhaseSuccess, Scope: hook.ScopeSubtask, Task: "Default:ETL/load", Host: "liva", Time: at})
	if len(f.alerts) != 1 {
		t.Errorf("success touched a raised alert: %+v", f.alerts)
	}
}
