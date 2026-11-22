package remote

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/bizshuk/pm2/model"
)

type stubHandler struct {
	hostname string
	killed   bool
	mu       sync.Mutex
	subCh    chan model.LogChunk
}

func (h *stubHandler) Hostname() string { return h.hostname }

func (h *stubHandler) OnKill() {
	h.mu.Lock()
	h.killed = true
	h.mu.Unlock()
}

func (h *stubHandler) Dispatch(req model.Request) model.Response {
	switch req.Command {
	case model.CmdPing:
		return model.Response{OK: true}
	case model.CmdList:
		payload, _ := json.Marshal([]string{"app-a", "app-b"})
		return model.Response{OK: true, Payload: payload}
	case model.CmdStop:
		return model.Response{OK: true, Payload: json.RawMessage(`"` + req.Name + `"`)}
	default:
		return model.Response{Error: "unsupported: " + string(req.Command)}
	}
}

func (h *stubHandler) SubscribeLogs(_ model.LogSubscribeReq) (LogStream, error) {
	ch := make(chan model.LogChunk, 8)
	h.mu.Lock()
	h.subCh = ch
	h.mu.Unlock()
	return &stubLogStream{ch: ch}, nil
}

type stubLogStream struct {
	ch        chan model.LogChunk
	closeOnce sync.Once
}

func (s *stubLogStream) Chunks() <-chan model.LogChunk { return s.ch }
func (s *stubLogStream) TakeDropped() uint64           { return 0 }
func (s *stubLogStream) Close()                        { s.closeOnce.Do(func() { close(s.ch) }) }

func TestServerConfigAPIKeyResolutionFromDotEnv(t *testing.T) {
	home := t.TempDir()
	envContent := "# remote credentials\nPM2_API_KEY_LIVA=\"secret-from-dotenv\"\n"
	if err := os.WriteFile(filepath.Join(home, ".env"), []byte(envContent), 0o600); err != nil {
		t.Fatalf("write .env: %v", err)
	}

	dotEnv, err := LoadDotEnv(home)
	if err != nil {
		t.Fatalf("LoadDotEnv: %v", err)
	}
	cfg := ServerConfig{Name: "liva", Host: "liva.local", Port: 8505, APIKey: "PM2_API_KEY_LIVA"}
	if got := cfg.ResolveAPIKey(dotEnv); got != "secret-from-dotenv" {
		t.Fatalf("ResolveAPIKey = %q, want %q", got, "secret-from-dotenv")
	}
	cfgDefault := ServerConfig{Name: "liva", Host: "liva.local"}
	if got := cfgDefault.ResolveAPIKey(dotEnv); got != "secret-from-dotenv" {
		t.Fatalf("ResolveAPIKey(default) = %q, want %q", got, "secret-from-dotenv")
	}
	if got := DefaultAPIKeyEnv("mac-server"); got != "PM2_API_KEY_MAC_SERVER" {
		t.Fatalf("DefaultAPIKeyEnv(mac-server) = %q, want PM2_API_KEY_MAC_SERVER", got)
	}
}

func TestHubConnectDirectSettingsPersistenceRPCAndLogStream(t *testing.T) {
	handler := &stubHandler{hostname: "liva"}
	ln := NewListener("127.0.0.1", 0, handler)
	if err := ln.Bind(); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	defer ln.Close()
	go func() { _ = ln.Serve() }()

	host, portStr, err := net.SplitHostPort(ln.Addr())
	if err != nil {
		t.Fatalf("SplitHostPort: %v", err)
	}
	port, _ := strconv.Atoi(portStr)

	home := t.TempDir()
	// Pre-populate settings.json with an unrelated key to verify it is preserved.
	if err := os.WriteFile(filepath.Join(home, "settings.json"), []byte(`{"web_port": 8502}`), 0o644); err != nil {
		t.Fatalf("seed settings.json: %v", err)
	}

	hub := NewHub(home)
	defer hub.Close()

	// Reserved alias "local" must be rejected.
	if _, err := hub.Connect(host, port, "local", ""); err == nil {
		t.Fatal("expected reserved alias 'local' to be rejected")
	}

	// Direct connect without API key succeeds and auto-fills PM2_API_KEY_<NAME>.
	info, err := hub.Connect(host, port, "", "")
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if info.Name != "liva" || info.Hostname != "liva" || !info.Connected {
		t.Fatalf("unexpected info: %+v", info)
	}

	// Verify settings.json keeps web_port and stores servers with env var name (not secret).
	raw, err := os.ReadFile(filepath.Join(home, "settings.json"))
	if err != nil {
		t.Fatalf("read settings.json: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal settings.json: %v", err)
	}
	if doc["web_port"] != float64(8502) {
		t.Fatalf("expected web_port to be preserved, got %v", doc["web_port"])
	}
	servers, err := loadServerConfigs(home)
	if err != nil || len(servers) != 1 {
		t.Fatalf("loadServerConfigs = %+v, err=%v", servers, err)
	}
	if servers[0].Name != "liva" || servers[0].Host != host || servers[0].Port != port || servers[0].APIKey != "PM2_API_KEY_LIVA" {
		t.Fatalf("unexpected saved server config: %+v", servers[0])
	}

	// Concurrent RPC forwarding over the single persistent socket.
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := hub.Forward("liva", model.Request{Command: model.CmdList})
			if err != nil || !resp.OK {
				t.Errorf("Forward CmdList failed: resp=%+v err=%v", resp, err)
			}
		}()
	}
	wg.Wait()

	// Unknown host returns ErrUnknownHost.
	if _, err := hub.Forward("ghost", model.Request{Command: model.CmdPing}); !errors.Is(err, ErrUnknownHost) {
		t.Fatalf("expected ErrUnknownHost, got %v", err)
	}

	// Live log stream over the same persistent socket.
	sub, err := hub.SubscribeLogs("liva", model.LogSubscribeReq{Tasks: []string{"default:api"}})
	if err != nil {
		t.Fatalf("SubscribeLogs: %v", err)
	}
	defer sub.Close()

	deadline := time.Now().Add(2 * time.Second)
	for {
		handler.mu.Lock()
		ch := handler.subCh
		handler.mu.Unlock()
		if ch != nil {
			ch <- model.LogChunk{Task: "default:api", Name: "api", Stream: "stdout", Log: "hello from liva\n"}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for server subscription")
		}
		time.Sleep(10 * time.Millisecond)
	}

	select {
	case chunk := <-sub.Chunks():
		if chunk.Log != "hello from liva\n" || chunk.Task != "default:api" {
			t.Fatalf("unexpected chunk: %+v", chunk)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for log chunk")
	}

	// Disconnect removes host from hub and settings.json.
	if err := hub.Disconnect("liva"); err != nil {
		t.Fatalf("Disconnect: %v", err)
	}
	if len(hub.List()) != 0 {
		t.Fatalf("expected empty remote list after disconnect, got %+v", hub.List())
	}
	servers, _ = loadServerConfigs(home)
	if len(servers) != 0 {
		t.Fatalf("expected empty servers in settings.json, got %+v", servers)
	}
}
