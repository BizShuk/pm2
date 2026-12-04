package daemon

import (
	"context"
	"log/slog"
	"runtime/debug"
	"time"

	"github.com/bizshuk/pm2/hook/alertmanager"
	"github.com/bizshuk/pm2/hook/loki"
	"github.com/bizshuk/pm2/hook/metrics"
	"github.com/bizshuk/pm2/hook/shell"
	"github.com/bizshuk/pm2/hook/slack"
	"github.com/bizshuk/pm2/model"
)

// ServiceName is the `service` label pm2 reports under.
const ServiceName = "pm2"

// startHooks registers the built-in handlers that are configured. Each
// is optional: an empty URL leaves that handler out entirely, and a
// daemon with none behaves exactly as before hooks existed.
func (s *Server) startHooks() {
	bus := s.Hooks()
	host := hookHost()

	// User commands need no configuration: a task without `hooks:`
	// simply has nothing to run.
	bus.Register(shell.New(s.ProcessManager))

	// Task alerts reach Slack directly. startNotifier ran first, and its
	// notifier is a no-op until SLACK_* credentials exist.
	bus.Register(slack.New(s.notifier))

	if s.MetricsURL != "" {
		h, err := metrics.New(context.Background(), metrics.Config{
			URL: s.MetricsURL, Service: ServiceName, Host: host,
			Version: model.PM2Version, Commit: vcsRevision(),
		}, s.ProcessManager)
		if err != nil {
			slog.Error("metrics disabled: exporter setup failed", "url", s.MetricsURL, "host", host, "err", err)
		} else {
			bus.SetObserver(h.ObserveHook)
			bus.Register(h)
			s.SetTelemetry(h)
			s.shutdownTelemetry = func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := h.Shutdown(ctx); err != nil {
					slog.Warn("metrics final flush failed", "url", s.MetricsURL, "host", host, "err", err)
				}
			}
			slog.Info("metrics push enabled", "url", s.MetricsURL, "service", ServiceName, "host", host)
		}
	}

	if s.AlertmanagerURL != "" {
		bus.Register(alertmanager.New(s.AlertmanagerURL, ServiceName))
		slog.Info("alertmanager hook enabled", "url", s.AlertmanagerURL, "service", ServiceName, "host", host)
	}

	if s.LokiURL != "" {
		bus.Register(loki.New(s.LokiURL, ServiceName))
		slog.Info("loki hook enabled", "url", s.LokiURL, "service", ServiceName, "host", host)
	}
}

// vcsRevision is the commit the binary was built from, "" when the build
// carried no VCS stamp (go run, go install of a module version).
func vcsRevision() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, s := range info.Settings {
		if s.Key == "vcs.revision" {
			return s.Value
		}
	}
	return ""
}
