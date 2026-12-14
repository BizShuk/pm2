package process

import "testing"

func TestValidateTaskName(t *testing.T) {
	valid := []string{
		"Pm2 Classify Photo - Daily",
		"Classify Photo - Daily",
		"LLM Proxy - Always",
		"Unit Tests - On Demand",
		"3DSimulator Build - Hourly",
		"Sync Cache - 5h",
		"Health Check - 10m",
		"Infra Heartbeat - 30s",
		"Local Cleanup - 2d",
		"Weekly Report - 1w",
	}
	invalid := []string{
		"api",
		"Heartbeat - 30s",
		"Cleanup - 2d",
		"ocr_agent Classify Photo - Daily",
		"Pm2 Classify photo - Daily",
		"Pm2 Classify Photo - Yearly",
		"Pm2 Classify Photo-Daily",
		"Local Sync Cache - 0m",
		"Local Sync Cache - 5x",
		"Local Sync Cache - -5m",
	}
	for _, n := range valid {
		if err := ValidateTaskName(n); err != nil {
			t.Errorf("ValidateTaskName(%q) = %v, want nil", n, err)
		}
	}
	for _, n := range invalid {
		if ValidateTaskName(n) == nil {
			t.Errorf("ValidateTaskName(%q) = nil, want error", n)
		}
	}
}

func TestFormatTaskName(t *testing.T) {
	cases := []struct {
		project string
		purpose string
		app     AppConfig
		want    string
	}{
		{"pm2", "daily sync", AppConfig{Cron: "0 6 * * *"}, "Pm2 Daily Sync - Daily"},
		{"local", "clean-cache", AppConfig{Cron: "0 10 * * 5"}, "Local Clean Cache - Weekly"},
		{"infra", "poll", AppConfig{Cron: "*/5 * * * *"}, "Infra Poll - Hourly"},
		{"infra", "refresh", AppConfig{Cron: "37 0 1 * *"}, "Infra Refresh - Monthly"},
		{"service", "proxy", AppConfig{}, "Service Proxy - Always"},
		{"agent", "planner", AppConfig{Optional: true}, "Agent Planner - On Demand"},
	}
	for _, c := range cases {
		if got := FormatTaskName(c.project, c.purpose, c.app); got != c.want {
			t.Errorf("FormatTaskName(%q, %q) = %q, want %q", c.project, c.purpose, got, c.want)
		}
	}
}
