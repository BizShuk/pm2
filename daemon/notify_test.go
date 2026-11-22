package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bizshuk/pm2/model"
	"github.com/bizshuk/pm2/process"
)

type recordingNotifier struct {
	mu       sync.Mutex
	messages []string
	err      error
}

func (r *recordingNotifier) Notify(_ context.Context, summary string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.messages = append(r.messages, summary)
	return r.err
}

func (r *recordingNotifier) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.messages...)
}

func TestTaskFailureSendsNotificationWithHostTaskAndLast10Logs(t *testing.T) {
	home := t.TempDir()
	pm := newTestPM(t, home)
	defer pm.KillAll()

	rec := &recordingNotifier{}
	pm.SetNotifier(rec)

	script := `
for i in $(seq -w 1 14); do
	echo "stdout-line-$i"
done
for j in $(seq -w 1 12); do
	echo "stderr-line-$j" >&2
done
exit 7
`
	if _, err := pm.StartApp(&model.AppStartReq{AppConfig: process.AppConfig{
		Namespace:   "Service",
		Name:        "sync-worker",
		Script:      script,
		MaxRestarts: 0,
	}}); err != nil {
		t.Fatalf("StartApp: %v", err)
	}

	waitForStatus(t, pm, "Service:sync-worker", process.StatusErrored)
	if !pm.WaitForExits(exitDrainTimeout) {
		t.Fatal("WaitForExits timed out")
	}

	msgs := rec.snapshot()
	if len(msgs) != 1 {
		t.Fatalf("got %d notifications, want 1", len(msgs))
	}
	msg := msgs[0]

	wantHost := localHostname()
	for _, want := range []string{
		"*Host:* `" + wantHost + "`",
		"*Task:* `Service:sync-worker`",
		"exited with code 7",
		"*Last 10 Logs (stdout):*",
		"*Last 10 Error Logs (stderr):*",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("notification missing %q:\n%s", want, msg)
		}
	}

	// Only the last 10 stdout lines (05..14) must appear; earlier lines (01..04) must be omitted.
	for i := 1; i <= 4; i++ {
		early := fmt.Sprintf("stdout-line-%02d", i)
		if strings.Contains(msg, early) {
			t.Errorf("notification should omit old stdout line %q:\n%s", early, msg)
		}
	}
	for i := 5; i <= 14; i++ {
		recent := fmt.Sprintf("stdout-line-%02d", i)
		if !strings.Contains(msg, recent) {
			t.Errorf("notification missing recent stdout line %q:\n%s", recent, msg)
		}
	}

	// Only the last 10 stderr lines (03..12) must appear; earlier lines (01..02) must be omitted.
	for j := 1; j <= 2; j++ {
		early := fmt.Sprintf("stderr-line-%02d", j)
		if strings.Contains(msg, early) {
			t.Errorf("notification should omit old stderr line %q:\n%s", early, msg)
		}
	}
	for j := 3; j <= 12; j++ {
		recent := fmt.Sprintf("stderr-line-%02d", j)
		if !strings.Contains(msg, recent) {
			t.Errorf("notification missing recent stderr line %q:\n%s", recent, msg)
		}
	}
}

func TestSuccessfulAndDeliberatelyStoppedTasksDoNotNotify(t *testing.T) {
	home := t.TempDir()
	pm := newTestPM(t, home)
	defer pm.KillAll()

	rec := &recordingNotifier{}
	pm.SetNotifier(rec)

	// 1. Clean exit (code 0) must not notify.
	if _, err := pm.StartApp(&model.AppStartReq{AppConfig: process.AppConfig{
		Name: "clean-task", Script: "echo ok", MaxRestarts: 0,
	}}); err != nil {
		t.Fatalf("StartApp clean-task: %v", err)
	}
	waitForStatus(t, pm, "default:clean-task", process.StatusStopped)

	// 2. Deliberately stopped long-running task (killed by SIGTERM via StopByName) must not notify.
	if _, err := pm.StartApp(&model.AppStartReq{AppConfig: process.AppConfig{
		Name: "sleeper", Script: "sleep 30", MaxRestarts: 0,
	}}); err != nil {
		t.Fatalf("StartApp sleeper: %v", err)
	}
	if err := pm.StopByName("sleeper"); err != nil {
		t.Fatalf("StopByName sleeper: %v", err)
	}
	if !pm.WaitForExits(exitDrainTimeout) {
		t.Fatal("WaitForExits timed out")
	}

	if msgs := rec.snapshot(); len(msgs) != 0 {
		t.Fatalf("expected 0 notifications for clean/stopped tasks, got %d: %v", len(msgs), msgs)
	}
}

func TestCronTaskFailureNotifies(t *testing.T) {
	home := t.TempDir()
	pm := newTestPM(t, home)
	defer pm.KillAll()

	rec := &recordingNotifier{}
	pm.SetNotifier(rec)

	req := &model.AppStartReq{AppConfig: process.AppConfig{
		Namespace:   "autop",
		Name:        "nightly-job",
		Script:      "echo 'cron starting'; echo 'cron boom' >&2; exit 2",
		Cron:        "@every 1h",
		MaxRestarts: 0,
	}}
	if _, err := pm.StartApp(req); err != nil {
		t.Fatalf("StartApp: %v", err)
	}

	pm.triggerCron("autop", "nightly-job", req)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if len(rec.snapshot()) >= 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !pm.WaitForExits(exitDrainTimeout) {
		t.Fatal("WaitForExits timed out")
	}

	msgs := rec.snapshot()
	if len(msgs) != 1 {
		t.Fatalf("got %d notifications, want 1", len(msgs))
	}
	for _, want := range []string{
		"*Task:* `autop:nightly-job`",
		"exited with code 2",
		"trigger: `cron`",
		"cron starting",
		"cron boom",
	} {
		if !strings.Contains(msgs[0], want) {
			t.Errorf("cron notification missing %q:\n%s", want, msgs[0])
		}
	}
}

func TestNotifierErrorDoesNotBreakTaskLifecycle(t *testing.T) {
	home := t.TempDir()
	pm := newTestPM(t, home)
	defer pm.KillAll()

	rec := &recordingNotifier{err: errors.New("slack rate limited")}
	pm.SetNotifier(rec)

	if _, err := pm.StartApp(&model.AppStartReq{AppConfig: process.AppConfig{
		Name: "broken", Script: "exit 1", MaxRestarts: 0,
	}}); err != nil {
		t.Fatalf("StartApp: %v", err)
	}
	waitForStatus(t, pm, "default:broken", process.StatusErrored)
	if !pm.WaitForExits(exitDrainTimeout) {
		t.Fatal("WaitForExits timed out")
	}
	if len(rec.snapshot()) != 1 {
		t.Fatalf("notifier was not called")
	}
}

func TestDynamicSlackNotifierUsesDotEnvAndWebhookFallback(t *testing.T) {
	var (
		mu       sync.Mutex
		received []string
	)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Text string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		mu.Lock()
		received = append(received, payload.Text)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer ts.Close()

	home := t.TempDir()
	envData := fmt.Sprintf("SLACK_BOT_TOKEN=\nSLACK_CHANNEL_ID=\nSLACK_WEBHOOK_URL=%s\n", ts.URL)
	if err := os.WriteFile(filepath.Join(home, ".env"), []byte(envData), 0o600); err != nil {
		t.Fatalf("write .env: %v", err)
	}

	// Ensure ambient shell env vars don't shadow the webhook fallback in this test.
	t.Setenv("SLACK_BOT_TOKEN", "")
	t.Setenv("SLACK_CHANNEL_ID", "")
	t.Setenv("SLACK_WEBHOOK_URL", "")

	n := newDynamicSlackNotifier(home, SlackConfig{})
	if err := n.Notify(context.Background(), "webhook failure alert"); err != nil {
		t.Fatalf("Notify: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(received) != 1 || received[0] != "webhook failure alert" {
		t.Fatalf("webhook received %v, want [\"webhook failure alert\"]", received)
	}
}

func TestSlackTaskFailureIntegration(t *testing.T) {
	if os.Getenv("PM2_TEST_SLACK_LIVE") != "1" {
		t.Skip("set PM2_TEST_SLACK_LIVE=1 to send a live task failure notification to Slack")
	}
	if os.Getenv("SLACK_BOT_TOKEN") == "" && os.Getenv("SLACK_WEBHOOK_URL") == "" {
		t.Skip("neither SLACK_BOT_TOKEN nor SLACK_WEBHOOK_URL is set")
	}

	home := t.TempDir()
	pm := newTestPM(t, home)
	defer pm.KillAll()

	pm.SetNotifier(newDynamicSlackNotifier(home, SlackConfig{
		BotToken:   os.Getenv("SLACK_BOT_TOKEN"),
		ChannelID:  os.Getenv("SLACK_CHANNEL_ID"),
		WebhookURL: os.Getenv("SLACK_WEBHOOK_URL"),
	}))

	script := `
for i in $(seq 1 12); do
	echo "step $i: processing batch item"
done
echo "error: database connection timeout after 5s" >&2
echo "fatal: worker exited abnormally" >&2
exit 1
`
	if _, err := pm.StartApp(&model.AppStartReq{AppConfig: process.AppConfig{
		Namespace:   "test",
		Name:        "slack-alert-verify",
		Script:      script,
		MaxRestarts: 0,
	}}); err != nil {
		t.Fatalf("StartApp: %v", err)
	}

	waitForStatus(t, pm, "test:slack-alert-verify", process.StatusErrored)
	if !pm.WaitForExits(exitDrainTimeout) {
		t.Fatal("WaitForExits timed out")
	}
}

