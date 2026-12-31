package daemon

import (
	"context"
	"log/slog"
	"os"
	"runtime/debug"
	"time"
)

// defaultAutoSaveInterval is how long after daemon start, and between
// later ticks, the registry is written to dump.json. Task operations
// already save immediately; this tick is the backstop.
const defaultAutoSaveInterval = time.Hour

// autoSaveInterval reads PM2_AUTO_SAVE_INTERVAL. An empty, unparseable,
// or non-positive value stays at one hour. time.NewTicker panics on a
// non-positive duration, which would crash the daemon at startup.
func autoSaveInterval() time.Duration {
	raw := os.Getenv("PM2_AUTO_SAVE_INTERVAL")
	if raw == "" {
		return defaultAutoSaveInterval
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		slog.Error("invalid PM2_AUTO_SAVE_INTERVAL", "interval", raw, "err", err)
		return defaultAutoSaveInterval
	}
	return d
}

// runAutoSave calls save on every interval until ctx is cancelled.
// Cancellation is selected alongside the ticker, so shutdown does not
// wait for the next hour. A panic inside save is logged and the same
// goroutine continues; the loop does not start a replacement.
func runAutoSave(ctx context.Context, interval time.Duration, save func()) {
	if interval <= 0 {
		interval = defaultAutoSaveInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			func() {
				defer func() {
					if r := recover(); r != nil {
						slog.Error("auto-save panicked",
							"panic", r,
							"stack", string(debug.Stack()))
					}
				}()
				save()
			}()
		}
	}
}

// startAutoSaveLoop runs runAutoSave on one goroutine. stop cancels that
// loop and blocks until the goroutine has returned, including a save that
// was already in flight. A panic that escapes the per-save recover still
// ends this goroutine (and stop still returns); it is not restarted.
func startAutoSaveLoop(ctx context.Context, interval time.Duration, save func()) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() {
			if r := recover(); r != nil {
				slog.Error("auto-save loop crashed",
					"panic", r,
					"stack", string(debug.Stack()))
			}
		}()
		runAutoSave(ctx, interval, save)
	}()
	return func() {
		cancel()
		<-done
	}
}

// startHourlyAutoSave starts the backstop save and returns the function
// Listen defers so the goroutine is gone before Listen returns.
func (s *Server) startHourlyAutoSave() (stop func()) {
	interval := autoSaveInterval()
	slog.Info("auto-save enabled", "interval", interval, "firstRunIn", interval)
	stop = startAutoSaveLoop(context.Background(), interval, s.periodicSave)
	s.stopAutoSave = stop
	return stop
}

func (s *Server) periodicSave() {
	if err := s.Save(); err != nil {
		slog.Error("auto-save failed", "err", err)
		return
	}
	slog.Info("auto-save: processes persisted successfully")
}
