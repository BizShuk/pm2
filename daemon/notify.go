package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bizshuk/gosdk/v2/notify"
	"github.com/bizshuk/pm2/daemon/executor"
	"github.com/bizshuk/pm2/daemon/remote"
	"github.com/bizshuk/pm2/process"
)

const (
	failureLogTailLines = 10
	maxNotifyLineRunes  = 500
	notifyTimeout       = 10 * time.Second
)

// SlackConfig holds credentials for task failure Slack notifications.
// When BotToken and ChannelID are present, notifications are sent via
// gosdk/notify.SlackNotifier (chat.postMessage); otherwise WebhookURL
// is used as a fallback if configured.
type SlackConfig struct {
	BotToken   string
	ChannelID  string
	WebhookURL string
}

// Configured reports whether Slack notifications have either a bot token +
// channel ID pair or an incoming webhook URL.
func (c SlackConfig) Configured() bool {
	return (c.BotToken != "" && c.ChannelID != "") || c.WebhookURL != ""
}

// SetNotifier attaches a task-failure notifier to the ProcessManager.
func (pm *ProcessManager) SetNotifier(n notify.Notifier) {
	pm.notifier = n
}

// startNotifier installs the Slack notifier on the Server's ProcessManager
// unless a caller (or test) has already attached one.
func (s *Server) startNotifier() {
	if s.notifier != nil {
		return
	}
	s.SetNotifier(newDynamicSlackNotifier(s.homeDir, s.Slack))
}

// NewSlackNotifier builds a notify.Notifier for the given SlackConfig.
// When neither bot token + channel ID nor webhook URL is set, the returned
// notifier is a no-op.
func NewSlackNotifier(cfg SlackConfig) notify.Notifier {
	if cfg.BotToken != "" && cfg.ChannelID != "" {
		return notify.NewSlackNotifier(cfg.BotToken, cfg.ChannelID)
	}
	if cfg.WebhookURL != "" {
		return newSlackWebhookNotifier(cfg.WebhookURL)
	}
	return notify.NewSlackNotifier("", "")
}

// dynamicSlackNotifier resolves Slack credentials from <homeDir>/.env on
// each failure (falling back to the daemon startup SlackConfig and OS env)
// so shifting SLACK_CHANNEL_ID or tokens in ~/.config/pm2/.env takes effect
// immediately.
type dynamicSlackNotifier struct {
	homeDir  string
	fallback SlackConfig
}

func newDynamicSlackNotifier(homeDir string, fallback SlackConfig) *dynamicSlackNotifier {
	return &dynamicSlackNotifier{
		homeDir:  homeDir,
		fallback: fallback,
	}
}

func (n *dynamicSlackNotifier) resolveConfig() SlackConfig {
	dotEnv, _ := remote.LoadDotEnv(n.homeDir)
	pick := func(envKey, fallback string) string {
		if v := strings.TrimSpace(dotEnv[envKey]); v != "" {
			return v
		}
		if v := strings.TrimSpace(fallback); v != "" {
			return v
		}
		return strings.TrimSpace(os.Getenv(envKey))
	}
	return SlackConfig{
		BotToken:   pick("SLACK_BOT_TOKEN", n.fallback.BotToken),
		ChannelID:  pick("SLACK_CHANNEL_ID", n.fallback.ChannelID),
		WebhookURL: pick("SLACK_WEBHOOK_URL", n.fallback.WebhookURL),
	}
}

func (n *dynamicSlackNotifier) Notify(ctx context.Context, summary string) error {
	cfg := n.resolveConfig()
	if !cfg.Configured() {
		return nil
	}
	return NewSlackNotifier(cfg).Notify(ctx, summary)
}

// slackWebhookNotifier posts task failure summaries to a Slack Incoming Webhook URL.
type slackWebhookNotifier struct {
	webhookURL string
	client     *http.Client
}

func newSlackWebhookNotifier(webhookURL string) *slackWebhookNotifier {
	return &slackWebhookNotifier{
		webhookURL: strings.TrimSpace(webhookURL),
		client: &http.Client{
			Timeout: notifyTimeout,
			Transport: &http.Transport{
				MaxIdleConns:        4,
				MaxIdleConnsPerHost: 2,
				MaxConnsPerHost:     4,
				IdleConnTimeout:     30 * time.Second,
			},
		},
	}
}

func (w *slackWebhookNotifier) Notify(ctx context.Context, summary string) error {
	if w.webhookURL == "" {
		return nil
	}
	body, err := json.Marshal(struct {
		Text string `json:"text"`
	}{Text: summary})
	if err != nil {
		return fmt.Errorf("marshal slack webhook payload: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.webhookURL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create slack webhook request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := w.client.Do(req)
	if err != nil {
		return fmt.Errorf("post slack webhook: %w", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("slack webhook returned status %d", resp.StatusCode)
	}
	return nil
}

// buildTaskFailureMessage constructs the Slack failure alert containing host,
// task identity, exit reason, last 10 stdout log lines, and last 10 stderr
// error log lines.
func (pm *ProcessManager) buildTaskFailureMessage(info process.ProcessInfo, trigger string, exit executor.ExitInfo) string {
	ns := info.Namespace
	if ns == "" {
		ns = process.DefaultNamespace
	}
	taskKey := cronKey(ns, info.Name)
	logFile := info.LogFile
	if logFile == "" && pm.homeDir != "" {
		logFile = process.TaskLogPath(pm.homeDir, info.Name)
	}
	errFile := info.ErrorFile
	if errFile == "" && pm.homeDir != "" {
		errFile = process.TaskErrPath(pm.homeDir, info.Name)
	}

	stdoutLines := readLogTailLines(logFile, failureLogTailLines)
	stderrLines := readLogTailLines(errFile, failureLogTailLines)

	return formatTaskFailureMessage(
		localHostname(),
		taskKey,
		describeExitFailure(exit),
		trigger,
		stdoutLines,
		stderrLines,
	)
}

func (pm *ProcessManager) notifyLaunchFailure(namespace, name, trigger string, cause error) {
	if pm.notifier == nil {
		return
	}
	ns := namespace
	if ns == "" {
		ns = process.DefaultNamespace
	}
	taskKey := cronKey(ns, name)
	reason := "launch failed"
	if cause != nil {
		reason = "launch failed: " + cause.Error()
	}
	var stdoutLines, stderrLines []string
	if pm.homeDir != "" {
		stdoutLines = readLogTailLines(process.TaskLogPath(pm.homeDir, name), failureLogTailLines)
		stderrLines = readLogTailLines(process.TaskErrPath(pm.homeDir, name), failureLogTailLines)
	}
	msg := formatTaskFailureMessage(localHostname(), taskKey, reason, trigger, stdoutLines, stderrLines)
	pm.sendNotification(taskKey, msg)
}

func (pm *ProcessManager) sendNotification(taskKey, msg string) {
	if pm.notifier == nil || msg == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), notifyTimeout)
	defer cancel()
	if err := pm.notifier.Notify(ctx, msg); err != nil {
		slog.Error("task failure notification failed", "task", taskKey, "err", err)
	}
}

func describeExitFailure(exit executor.ExitInfo) string {
	switch {
	case exit.Signal != "":
		return fmt.Sprintf("terminated by signal %s (code %d)", exit.Signal, exit.Code)
	case exit.Known:
		return fmt.Sprintf("exited with code %d", exit.Code)
	case exit.Err != nil:
		return exit.Err.Error()
	default:
		return "failed"
	}
}

func formatTaskFailureMessage(host, taskKey, reason, trigger string, stdoutLines, stderrLines []string) string {
	var b strings.Builder
	b.WriteString(":x: *PM2 Task Failed*\n")
	fmt.Fprintf(&b, "• *Host:* `%s`\n", sanitizeInlineCode(host))
	fmt.Fprintf(&b, "• *Task:* `%s`\n", sanitizeInlineCode(taskKey))
	if trigger != "" {
		fmt.Fprintf(&b, "• *Reason:* `%s` (trigger: `%s`)\n", sanitizeInlineCode(reason), sanitizeInlineCode(trigger))
	} else {
		fmt.Fprintf(&b, "• *Reason:* `%s`\n", sanitizeInlineCode(reason))
	}
	fmt.Fprintf(&b, "*Last %d Logs (stdout):*\n```\n%s\n```\n", failureLogTailLines, formatLogBlock(stdoutLines))
	fmt.Fprintf(&b, "*Last %d Error Logs (stderr):*\n```\n%s\n```", failureLogTailLines, formatLogBlock(stderrLines))
	return b.String()
}

func sanitizeInlineCode(s string) string {
	s = strings.ReplaceAll(s, "`", "'")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return s
}

func formatLogBlock(lines []string) string {
	if len(lines) == 0 {
		return "(none)"
	}
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		cleaned := strings.ReplaceAll(line, "```", "` ` `")
		if utf8.RuneCountInString(cleaned) > maxNotifyLineRunes {
			runes := []rune(cleaned)
			cleaned = string(runes[:maxNotifyLineRunes]) + "..."
		}
		out = append(out, cleaned)
	}
	return strings.Join(out, "\n")
}

// readLogTailLines reads up to the last limit logical lines from path,
// stripping logfile.Writer's trailing literal `\n` marker so lines render
// cleanly in human-facing notifications.
func readLogTailLines(path string, limit int) []string {
	if path == "" || limit <= 0 {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	stat, err := f.Stat()
	if err != nil || stat.Size() == 0 {
		return nil
	}

	offset := max(int64(0), stat.Size()-maxTailReadBytes)
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return nil
		}
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxTailReadBytes))
	if err != nil || len(raw) == 0 {
		return nil
	}

	if offset > 0 {
		if idx := bytes.IndexByte(raw, '\n'); idx >= 0 {
			raw = raw[idx+1:]
		} else {
			return nil
		}
	}

	trimmed := strings.TrimRight(string(raw), "\r\n")
	if trimmed == "" {
		return nil
	}
	rawLines := strings.Split(trimmed, "\n")
	lines := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		line = strings.TrimSuffix(line, "\r")
		line = strings.TrimSuffix(line, `\n`)
		if line == "" {
			continue
		}
		lines = append(lines, line)
	}
	if len(lines) > limit {
		lines = lines[len(lines)-limit:]
	}
	return lines
}
