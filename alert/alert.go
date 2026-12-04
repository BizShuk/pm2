// Package alert is how a running task speaks to pm2 on its own behalf:
// "the upstream API answered 429 all night", "the disk is 95% full" —
// something worth a person's attention that is not a failed run.
//
// A task calls Send; the daemon turns the alert into a hook.Event with
// phase "alert", and every configured handler forwards it — Slack
// directly, Alertmanager, Loki (the Grafana panel), metrics, and the
// task's own `hooks: { alert: ... }` commands.
//
// The package is the client half and the wire contract, and imports
// nothing outside the standard library, so any Go service can depend on
// it without pulling in the daemon. Bash uses `pm2 alert`; Node.js uses
// alert/node. All three speak the same newline-delimited JSON over the
// daemon's Unix socket.
package alert

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Environment variables the daemon sets on every task and subtask it
// spawns. A client reads them, so a task never has to know its own name
// or where the daemon listens.
const (
	// EnvTask is the task's full key: "namespace:name", and for a
	// subtask "namespace:task/sub".
	EnvTask = "PM2_TASK"
	// EnvRunID is the run a subtask belongs to. A script task's run is
	// resolved by the daemon at receipt instead.
	EnvRunID = "PM2_RUN_ID"
	// EnvSocket is the daemon's Unix socket.
	EnvSocket = "PM2_SOCKET"
)

// Command is the RPC command an alert travels under; model.CmdAlert
// carries the same string (pinned by a test on the daemon side).
const Command = "alert"

// Severity grades an alert. Alertmanager routes on it; Slack shows it.
type Severity string

const (
	Info     Severity = "info"
	Warning  Severity = "warning"
	Critical Severity = "critical"
)

// Limits. A Slack message and an Alertmanager annotation both have room
// for a paragraph, not a log file — the task's log is where output goes.
const (
	MaxTitleRunes   = 200
	MaxMessageBytes = 4096
	MaxTaskBytes    = 256
)

// Alert is one notification and the JSON payload on the wire.
type Alert struct {
	// Task defaults to $PM2_TASK. A process pm2 does not manage may name
	// itself; the daemon forwards it all the same.
	Task     string   `json:"task"`
	Severity Severity `json:"severity,omitempty"`
	// Title is the one-line summary; empty means the message's first line.
	Title   string `json:"title,omitempty"`
	Message string `json:"message"`
	// RunID defaults to $PM2_RUN_ID.
	RunID string `json:"run_id,omitempty"`
}

// ParseSeverity accepts the three severities, case-insensitively, and
// "" as Warning.
func ParseSeverity(s string) (Severity, error) {
	switch Severity(strings.ToLower(strings.TrimSpace(s))) {
	case "":
		return Warning, nil
	case Info:
		return Info, nil
	case Warning:
		return Warning, nil
	case Critical:
		return Critical, nil
	}
	return "", fmt.Errorf("unknown severity %q (want info, warning or critical)", s)
}

// Normalize returns the alert the daemon forwards: severity defaulted,
// title derived and capped, message trimmed and capped. It rejects an
// alert with no task or no message — an empty page helps nobody.
func (a Alert) Normalize() (Alert, error) {
	a.Task = strings.TrimSpace(a.Task)
	if a.Task == "" {
		return Alert{}, fmt.Errorf("alert has no task (set $%s or name one)", EnvTask)
	}
	if len(a.Task) > MaxTaskBytes || strings.ContainsAny(a.Task, "\n\r") {
		return Alert{}, errors.New("alert task name is not a single short line")
	}
	sev, err := ParseSeverity(string(a.Severity))
	if err != nil {
		return Alert{}, err
	}
	a.Severity = sev

	a.Message = truncateBytes(strings.TrimSpace(a.Message), MaxMessageBytes)
	if a.Message == "" {
		return Alert{}, errors.New("alert message is empty")
	}
	title := strings.TrimSpace(a.Title)
	if title == "" {
		title, _, _ = strings.Cut(a.Message, "\n")
	}
	title = strings.Join(strings.Fields(title), " ")
	a.Title = truncateRunes(title, MaxTitleRunes)
	a.RunID = strings.TrimSpace(a.RunID)
	return a, nil
}

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}

// truncateBytes cuts at a rune boundary so the result stays valid UTF-8.
func truncateBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n - len("…")
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// Environ is the identity the daemon hands a spawned task, as KEY=VALUE
// pairs to append last to its environment — a later duplicate wins in
// os/exec, so an identity inherited through the applying shell never
// shadows the real one.
func Environ(task, runID, socket string) []string {
	env := []string{EnvTask + "=" + task, EnvSocket + "=" + socket}
	if runID != "" {
		env = append(env, EnvRunID+"="+runID)
	}
	return env
}
