// Package slack posts every alert a task raised straight to Slack, with
// no Alertmanager in between — pm2 calling Slack itself, through the
// same notifier (and the same SLACK_* credentials) the task-failure
// message uses.
//
// Only alerts. A failed run already reaches Slack through the daemon's
// failure notifier; routing it here too would post it twice.
package slack

import (
	"context"
	"fmt"
	"strings"

	"github.com/bizshuk/gosdk/v2/notify"
	"github.com/bizshuk/pm2/hook"
)

// Handler forwards PhaseAlert to a notifier.
type Handler struct {
	n notify.Notifier
}

// New returns a handler posting through n. A notifier with no
// credentials is a no-op, so the handler is safe to register always.
func New(n notify.Notifier) *Handler { return &Handler{n: n} }

// Name implements hook.Handler.
func (h *Handler) Name() string { return "slack" }

// Handle implements hook.Handler.
func (h *Handler) Handle(ctx context.Context, ev hook.Event) error {
	if ev.Phase != hook.PhaseAlert || h.n == nil {
		return nil
	}
	return h.n.Notify(ctx, Format(ev))
}

// Format renders one alert as Slack mrkdwn.
func Format(ev hook.Event) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s *PM2 Task Alert* `%s`\n", emoji(ev.Severity), inline(ev.Severity))
	fmt.Fprintf(&b, "• *Host:* `%s`\n", inline(ev.Host))
	fmt.Fprintf(&b, "• *Task:* `%s`\n", inline(ev.Task))
	if ev.RunID != "" {
		fmt.Fprintf(&b, "• *Run:* `%s`\n", inline(ev.RunID))
	}
	fmt.Fprintf(&b, "*%s*\n", strings.ReplaceAll(ev.Title, "*", ""))
	if ev.Message != ev.Title {
		fmt.Fprintf(&b, "```\n%s\n```", strings.ReplaceAll(ev.Message, "```", "` ` `"))
	}
	return strings.TrimRight(b.String(), "\n")
}

func emoji(severity string) string {
	switch severity {
	case "critical":
		return ":rotating_light:"
	case "info":
		return ":information_source:"
	}
	return ":warning:"
}

func inline(s string) string {
	return strings.NewReplacer("`", "'", "\n", " ", "\r", " ").Replace(s)
}
