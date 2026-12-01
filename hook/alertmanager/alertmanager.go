// Package alertmanager turns a failed run into an Alertmanager alert, so
// a task failure reaches Slack through the same route — grouping,
// silences, one message format — as every Grafana-managed rule.
//
// A rule can only see what a metric says over time; this handler sees
// the run itself, so its alert fires on the first failure and carries
// the last lines of the task's log.
package alertmanager

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/bizshuk/pm2/hook"
)

// AlertName is the alertname every task failure carries.
const AlertName = "PM2TaskFailed"

// Expiry is how long an unresolved alert stays firing. A task that never
// succeeds again would otherwise fire forever after it was deleted.
const Expiry = 24 * time.Hour

// DefaultDashboard is the page an alert links to.
const DefaultDashboard = "https://grafana.shuks.dev/d/pm2-overview"

// Handler posts to Alertmanager's v2 API.
type Handler struct {
	url       string
	dashboard string
	service   string
	client    *http.Client

	mu     sync.Mutex
	firing map[string]bool // label fingerprint -> sent and not yet resolved
}

// New returns a handler posting to baseURL (e.g.
// "https://alertmanager.local:9093"). service is the `service` label.
func New(baseURL, service string) *Handler {
	return &Handler{
		url:       strings.TrimRight(baseURL, "/") + "/api/v2/alerts",
		dashboard: DefaultDashboard,
		service:   service,
		client:    &http.Client{Timeout: 10 * time.Second},
		firing:    map[string]bool{},
	}
}

// Name implements hook.Handler.
func (h *Handler) Name() string { return "alertmanager" }

type alert struct {
	Labels      map[string]string `json:"labels"`
	Annotations map[string]string `json:"annotations,omitempty"`
	StartsAt    time.Time         `json:"startsAt"`
	EndsAt      time.Time         `json:"endsAt"`
}

// Handle implements hook.Handler: failed fires, success resolves an
// alert this handler fired. Every other phase is ignored.
func (h *Handler) Handle(ctx context.Context, ev hook.Event) error {
	if ev.Scope != hook.ScopeTask && ev.Scope != hook.ScopeSubtask {
		return nil
	}
	labels := map[string]string{
		"alertname": AlertName,
		"service":   h.service,
		"host":      ev.Host,
		"task":      ev.Task,
		"severity":  "warning",
	}
	fp := ev.Host + "\x00" + ev.Task

	switch ev.Phase {
	case hook.PhaseFailed:
		a := alert{
			Labels:      labels,
			Annotations: h.annotations(ev),
			StartsAt:    ev.Time,
			EndsAt:      ev.Time.Add(Expiry),
		}
		if err := h.post(ctx, a); err != nil {
			return err
		}
		h.mu.Lock()
		h.firing[fp] = true
		h.mu.Unlock()
		return nil
	case hook.PhaseSuccess:
		h.mu.Lock()
		wasFiring := h.firing[fp]
		h.mu.Unlock()
		if !wasFiring {
			return nil
		}
		if err := h.post(ctx, alert{Labels: labels, StartsAt: ev.Time, EndsAt: ev.Time}); err != nil {
			return err
		}
		h.mu.Lock()
		delete(h.firing, fp)
		h.mu.Unlock()
		return nil
	default:
		return nil
	}
}

func (h *Handler) annotations(ev hook.Event) map[string]string {
	code := "unknown"
	if ev.ExitCode != nil {
		code = fmt.Sprint(*ev.ExitCode)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "reason: %s, exit code: %s", ev.Reason, code)
	if ev.Signal != "" {
		fmt.Fprintf(&b, ", signal: %s", ev.Signal)
	}
	if ev.Duration > 0 {
		fmt.Fprintf(&b, ", duration: %.1fs", ev.Duration)
	}
	if ev.Trigger != "" {
		fmt.Fprintf(&b, ", trigger: %s", ev.Trigger)
	}
	if ev.RunID != "" {
		fmt.Fprintf(&b, ", run: %s", ev.RunID)
	}
	if ev.Error != "" {
		fmt.Fprintf(&b, "\nerror: %s", ev.Error)
	}
	if len(ev.LogTail) > 0 {
		fmt.Fprintf(&b, "\n```\n%s\n```", strings.ReplaceAll(strings.Join(ev.LogTail, "\n"), "```", "` ` `"))
	}
	return map[string]string{
		"summary":       fmt.Sprintf("%s @%s failed (%s)", ev.Task, ev.Host, ev.Reason),
		"description":   b.String(),
		"dashboard_url": h.dashboard + "?" + url.Values{"var-host": {ev.Host}, "var-task": {ev.TopTask()}}.Encode(),
	}
}

func (h *Handler) post(ctx context.Context, a alert) error {
	body, err := json.Marshal([]alert{a})
	if err != nil {
		return fmt.Errorf("encode alert: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build alertmanager request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := h.client.Do(req)
	if err != nil {
		return fmt.Errorf("post alertmanager %s: %w", h.url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("alertmanager %s returned status %d", h.url, resp.StatusCode)
	}
	return nil
}
