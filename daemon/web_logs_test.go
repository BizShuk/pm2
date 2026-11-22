package daemon

import (
	"bufio"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bizshuk/pm2/daemon/web"
	"github.com/bizshuk/pm2/model"
	"github.com/bizshuk/pm2/process"
)

func TestDaemonStreamsLiveServiceLogsOverHTTP(t *testing.T) {
	dir := t.TempDir()
	pm := NewProcessManager(dir)
	defer pm.KillAll()

	ws := web.New(webBackend{pm: pm}, pm.history, "127.0.0.1", freeTCPPort(t))
	if err := ws.Bind(); err != nil {
		t.Fatalf("web.Bind: %v", err)
	}
	defer ws.Close()
	go func() { _ = ws.Serve() }()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet,
		ws.URL()+"/api/logs/stream?format=ndjson", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		t.Fatalf("GET stream: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	sc := bufio.NewScanner(resp.Body)
	if !sc.Scan() {
		t.Fatalf("missing ready frame: %v", sc.Err())
	}

	req := &model.AppStartReq{AppConfig: process.AppConfig{
		Namespace:  "default",
		Name:       "live-svc",
		Script:     `printf 'chunk-no-nl'; sleep 0.1; printf 'chunk-err\n' >&2; sleep 0.15`,
		ConfigFile: filepath.Join(dir, "ecosystem.config.js"),
		CWD:        dir,
		BaseEnv:    os.Environ(),
	}}
	if _, err := pm.StartApp(req); err != nil {
		t.Fatalf("StartApp: %v", err)
	}

	var sawStdout, sawStderr bool
	for !(sawStdout && sawStderr) && sc.Scan() {
		line := sc.Text()
		if strings.Contains(line, `"stream":"stdout"`) &&
			strings.Contains(line, `"log":"chunk-no-nl"`) &&
			strings.Contains(line, `"task":"default:live-svc"`) &&
			strings.Contains(line, `"status":"online"`) &&
			strings.Contains(line, `"date":"`) {
			sawStdout = true
		}
		if strings.Contains(line, `"stream":"stderr"`) &&
			strings.Contains(line, `"log":"chunk-err\n"`) {
			sawStderr = true
		}
	}
	if !sawStdout || !sawStderr {
		t.Fatalf("did not receive both live chunks with metadata (stdout=%v stderr=%v), err=%v", sawStdout, sawStderr, sc.Err())
	}
}
