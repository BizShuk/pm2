// Package loki pushes every failed run, and every alert a task raised
// about itself, to Loki as one log line each, so a dashboard can list
// them across hosts — host, task, time, and the content — without
// reaching into any machine's ~/.config/pm2/tasks/logs.
//
// Only failures and alerts are pushed, on separate `event` streams so
// the two panels never mix. The task's own output stays in its log
// files; shipping it whole would turn Loki into a second copy of every
// log on every host, which is what the paused sre-logs plan is for.
package loki

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/bizshuk/pm2/hook"
)

// Event labels: the `event` stream a line is pushed on.
const (
	Event      = "task_failed"
	EventAlert = "task_alert"
)

// Handler posts to Loki's push API.
type Handler struct {
	url     string
	service string
	client  *http.Client
}

// New returns a handler posting to baseURL (e.g.
// "https://loki.local:3100"). service is the `service` stream label.
func New(baseURL, service string) *Handler {
	return &Handler{
		url:     strings.TrimRight(baseURL, "/") + "/loki/api/v1/push",
		service: service,
		client:  &http.Client{Timeout: 10 * time.Second},
	}
}

// Name implements hook.Handler.
func (h *Handler) Name() string { return "loki" }

// line is the JSON body of one failure. The stream labels stay few and
// bounded (service, host, event); task is a field, so a new task never
// creates a new stream.
type line struct {
	Level    string  `json:"level"`
	Msg      string  `json:"msg"`
	Task     string  `json:"task"`
	Kind     string  `json:"kind,omitempty"`
	RunID    string  `json:"run_id,omitempty"`
	Trigger  string  `json:"trigger,omitempty"`
	Reason   string  `json:"reason,omitempty"`
	ExitCode *int    `json:"exit_code"`
	Signal   string  `json:"signal,omitempty"`
	Error    string  `json:"error,omitempty"`
	Duration float64 `json:"duration_seconds,omitempty"`
	Log      string  `json:"log"`
}

type stream struct {
	Stream map[string]string `json:"stream"`
	Values [][2]string       `json:"values"`
}

type push struct {
	Streams []stream `json:"streams"`
}

// alertLine is the JSON body of one alert.
type alertLine struct {
	Level    string `json:"level"`
	Msg      string `json:"msg"`
	Task     string `json:"task"`
	Kind     string `json:"kind,omitempty"`
	RunID    string `json:"run_id,omitempty"`
	Severity string `json:"severity"`
	Title    string `json:"title"`
	Message  string `json:"message"`
}

// Handle implements hook.Handler: a failed task or subtask, or an alert,
// becomes one line. Every other phase is ignored.
func (h *Handler) Handle(ctx context.Context, ev hook.Event) error {
	if ev.Scope != hook.ScopeTask && ev.Scope != hook.ScopeSubtask {
		return nil
	}
	switch ev.Phase {
	case hook.PhaseFailed:
		return h.failed(ctx, ev)
	case hook.PhaseAlert:
		return h.alert(ctx, ev)
	}
	return nil
}

func (h *Handler) alert(ctx context.Context, ev hook.Event) error {
	// INFO / WARN only, never ERROR, for the reason failed() gives: a
	// critical alert already pages through Alertmanager and Slack.
	level := "WARN"
	if ev.Severity == "info" {
		level = "INFO"
	}
	body, err := json.Marshal(alertLine{
		Level: level, Msg: "task alert",
		Task: ev.Task, Kind: ev.Kind, RunID: ev.RunID,
		Severity: ev.Severity, Title: ev.Title, Message: ev.Message,
	})
	if err != nil {
		return fmt.Errorf("encode loki alert line: %w", err)
	}
	return h.push(ctx, ev, EventAlert, body)
}

func (h *Handler) failed(ctx context.Context, ev hook.Event) error {
	// WARN, not ERROR: the failure already pages through PM2TaskFailed;
	// an ERROR here would page a second time once ErrorLogSpike is live.
	body, err := json.Marshal(line{
		Level: "WARN", Msg: "task failed",
		Task: ev.Task, Kind: ev.Kind, RunID: ev.RunID, Trigger: ev.Trigger,
		Reason: ev.Reason, ExitCode: ev.ExitCode, Signal: ev.Signal, Error: ev.Error,
		Duration: ev.Duration, Log: strings.Join(ev.LogTail, "\n"),
	})
	if err != nil {
		return fmt.Errorf("encode loki line: %w", err)
	}
	return h.push(ctx, ev, Event, body)
}

func (h *Handler) push(ctx context.Context, ev hook.Event, event string, body []byte) error {
	ts := ev.Time
	if ts.IsZero() {
		ts = time.Now()
	}
	return h.post(ctx, push{Streams: []stream{{
		Stream: map[string]string{"service": h.service, "host": ev.Host, "event": event},
		Values: [][2]string{{strconv.FormatInt(ts.UnixNano(), 10), string(body)}},
	}}})
}

func (h *Handler) post(ctx context.Context, p push) error {
	body, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("encode loki push: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build loki request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := h.client.Do(req)
	if err != nil {
		return fmt.Errorf("post loki %s: %w", h.url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("loki %s returned status %d", h.url, resp.StatusCode)
	}
	return nil
}
