package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bizshuk/pm2/hook"
)

func loadJSONConfig(t *testing.T, body string) (*EcosystemConfig, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ecosystem.config.json")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return Load(path)
}

func TestHooksLoadOnBothKinds(t *testing.T) {
	cfg, err := loadJSONConfig(t, `{"apps":[
	  {"name":"Pm2 Backup - Daily","script":"true","cron":"0 3 * * *","hooks":{"failed":["./page.sh"]}},
	  {"name":"Pm2 ETL - Daily","cron":"0 4 * * *","hooks":{"end":["echo done"]},"subtasks":[{"name":"a","script":"true"}]}
	]}`)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.Apps[0].Hooks[hook.PhaseFailed]; len(got) != 1 || got[0] != "./page.sh" {
		t.Errorf("script task hooks: %v", cfg.Apps[0].Hooks)
	}
	if got := cfg.Workflows[0].Hooks[hook.PhaseEnd]; len(got) != 1 {
		t.Errorf("task with subtasks hooks: %v", cfg.Workflows[0].Hooks)
	}
}

func TestHooksRejectedOnSubtaskAndUnknownPhase(t *testing.T) {
	for name, body := range map[string]string{
		"subtask": `{"apps":[{"name":"Pm2 ETL - Daily","subtasks":[{"name":"a","script":"true","hooks":{"failed":["x"]}}]}]}`,
		"phase":   `{"apps":[{"name":"Pm2 Backup - Daily","script":"true","hooks":{"deleted":["x"]}}]}`,
	} {
		_, err := loadJSONConfig(t, body)
		if err == nil || !strings.Contains(err.Error(), "hooks") {
			t.Errorf("%s: want a hooks error, got %v", name, err)
		}
	}
}
