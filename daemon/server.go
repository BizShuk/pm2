package daemon

import (
	"errors"
	"log/slog"
	"os"
	"strings"
	"time"

	_ "github.com/bizshuk/gosdk/v2/log" // initialize gosdk slog default handler

	"github.com/bizshuk/pm2/daemon/network"
	"github.com/bizshuk/pm2/daemon/remote"
	"github.com/bizshuk/pm2/daemon/shellenv"
	"github.com/bizshuk/pm2/daemon/web"
)

// ErrAlreadyRunning reports that another daemon already answers on the
// socket. Re-exported from network so CLI callers can react to the
// singleton guard without importing the daemon's network internals.
var ErrAlreadyRunning = network.ErrDaemonAlreadyRunning

// Server is the PM2 daemon — a thin wrapper around ProcessManager that
// owns the Unix socket lifecycle and background goroutines (auto-save,
// auto-resurrect). All process management logic lives in ProcessManager;
// Server only coordinates the daemon's start-up and shut-down.
type Server struct {
	*ProcessManager

	// WebHost and WebPort configure the HTTP dashboard. The defaults
	// publish on every interface without authentication; see
	// daemon/web's package doc for what that means. WebPort 0 disables
	// the server entirely.
	WebHost string
	WebPort int

	// RemoteHost and RemotePort configure the remote-control TCP listener.
	// Disabled when RemotePort <= 0.
	RemoteHost string
	RemotePort int

	// Slack configures task failure notifications sent to a Slack channel.
	Slack SlackConfig

	// MetricsURL is the OTLP HTTP metrics endpoint; empty disables the
	// metrics push. AlertmanagerURL is Alertmanager's base URL; empty
	// disables the task-failure alert. LokiURL is Loki's base URL; empty
	// disables the failed-run log line.
	MetricsURL      string
	AlertmanagerURL string
	LokiURL         string

	web    webState
	remote remoteState
}

// NewServer returns a new Server initialised with a ProcessManager for
// the given home directory. The daemon is not listening yet — call
// Listen() to bind the socket and start accepting RPC requests.
func NewServer(homeDir string) *Server {
	pm := NewProcessManager(homeDir)
	srv := &Server{
		ProcessManager: pm,
		WebHost:        web.DefaultHost,
		WebPort:        web.DefaultPort,
		RemoteHost:     remote.DefaultHost,
		RemotePort:     0,
	}
	pm.webStatus = &srv.web
	pm.remoteStatus = &srv.remote
	return srv
}

// Listen starts the Unix socket server. It claims the socket, takes
// ownership of the daemon log, wires up the metrics collector,
// auto-resurrect, and auto-save background goroutines, then delegates
// to network.Serve which blocks until the socket is closed or the
// daemon exits.
//
// Claiming the socket comes first, and nothing else happens until it
// succeeds. A second daemon losing that race must leave the incumbent's
// state directory exactly as it found it — no rotated log, no
// resurrect replay, no auto-save tick.
func (s *Server) Listen(socketPath string) error {
	ln, err := network.Bind(socketPath)
	if err != nil {
		return err
	}
	defer ln.Close()

	defer installLogOrWarn(s.homeDir)()
	slog.Info("daemon listening", "socketPath", socketPath)

	s.SetEnviron(shellenv.New().Environ)
	s.StartMetricsCollector()
	s.pruneHistory()
	s.startNotifier()
	s.startHooks()
	s.startWorkflows()
	s.startRemote()
	s.startWeb()

	go s.startAutoResurrect()
	go s.startAutoSave()

	return network.Serve(ln, s.ProcessManager)
}

func (s *Server) startAutoResurrect() {
	if err := s.Resurrect(); err != nil {
		if errors.Is(err, os.ErrNotExist) || strings.Contains(err.Error(), "no such file or directory") {
			slog.Info("auto-resurrect: no saved processes found (dump.json does not exist)")
		} else {
			slog.Error("auto-resurrect failed", "err", err)
		}
	} else {
		slog.Info("auto-resurrect completed successfully")
	}
	s.emitDaemonStart()
}

func (s *Server) startAutoSave() {
	intervalStr := os.Getenv("PM2_AUTO_SAVE_INTERVAL")
	interval := 10 * time.Minute
	if intervalStr != "" {
		if d, err := time.ParseDuration(intervalStr); err == nil {
			interval = d
		} else {
			slog.Error("invalid PM2_AUTO_SAVE_INTERVAL", "interval", intervalStr, "err", err)
		}
	}

	slog.Info("auto-save enabled", "interval", interval, "firstRunIn", interval)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for range ticker.C {
		if err := s.Save(); err != nil {
			slog.Error("auto-save failed", "err", err)
		} else {
			slog.Info("auto-save: processes persisted successfully")
		}
	}
}
