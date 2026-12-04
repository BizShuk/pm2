package alert

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestNormalize(t *testing.T) {
	a, err := Alert{Task: " default:job ", Message: "  first line\nsecond  "}.Normalize()
	if err != nil {
		t.Fatal(err)
	}
	if a.Task != "default:job" || a.Severity != Warning || a.Title != "first line" || a.Message != "first line\nsecond" {
		t.Errorf("normalized: %+v", a)
	}

	for name, in := range map[string]Alert{
		"no task":    {Message: "m"},
		"no message": {Task: "t", Message: " \n "},
		"bad sev":    {Task: "t", Message: "m", Severity: "loud"},
		"multi-line": {Task: "t\nx", Message: "m"},
	} {
		if _, err := in.Normalize(); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestNormalizeCapsSizesOnRuneBoundaries(t *testing.T) {
	a, err := Alert{Task: "t", Title: strings.Repeat("警", 300), Message: strings.Repeat("報", 3000)}.Normalize()
	if err != nil {
		t.Fatal(err)
	}
	if n := utf8.RuneCountInString(a.Title); n != MaxTitleRunes {
		t.Errorf("title runes: %d", n)
	}
	if len(a.Message) > MaxMessageBytes || !utf8.ValidString(a.Message) {
		t.Errorf("message: %d bytes, valid %v", len(a.Message), utf8.ValidString(a.Message))
	}
}

// TestSendToFillsIdentityFromEnv pins the wire contract the Node.js and
// bash clients mirror: one JSON line {command, payload}, one line back.
func TestSendToFillsIdentityFromEnv(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "p2s")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	got := make(chan map[string]any, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		var req map[string]any
		_ = json.NewDecoder(c).Decode(&req)
		got <- req
		_, _ = c.Write([]byte(`{"ok":false,"error":"nope"}` + "\n"))
	}()

	t.Setenv(EnvTask, "ns:task/sub")
	t.Setenv(EnvRunID, "run-9")
	err = SendTo(context.Background(), sock, Alert{Severity: Critical, Message: "m"})
	if err == nil || !strings.Contains(err.Error(), "nope") {
		t.Errorf("a rejection must surface the daemon's reason, got %v", err)
	}
	req := <-got
	payload, _ := req["payload"].(map[string]any)
	if req["command"] != Command || payload["task"] != "ns:task/sub" || payload["run_id"] != "run-9" || payload["severity"] != "critical" {
		t.Errorf("wire request: %v", req)
	}
}

func TestEnviron(t *testing.T) {
	got := Environ("ns:t", "", "/s")
	if strings.Join(got, ",") != "PM2_TASK=ns:t,PM2_SOCKET=/s" {
		t.Errorf("without run: %v", got)
	}
	if got := Environ("ns:t/s", "r", "/s"); got[len(got)-1] != "PM2_RUN_ID=r" {
		t.Errorf("with run: %v", got)
	}
}
