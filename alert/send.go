package alert

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"
)

// DefaultTimeout bounds one Send when ctx carries no deadline. The daemon
// answers before forwarding anything, so this is a local round trip.
const DefaultTimeout = 5 * time.Second

type request struct {
	Command string `json:"command"`
	Payload Alert  `json:"payload"`
}

type response struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// SocketPath is $PM2_SOCKET, else ~/.config/pm2/run/pm2.sock.
func SocketPath() (string, error) {
	if p := os.Getenv(EnvSocket); p != "" {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locate pm2 socket: %w", err)
	}
	return filepath.Join(home, ".config", "pm2", "run", "pm2.sock"), nil
}

// Send delivers a to the local daemon. Task and RunID default to the
// identity the daemon gave this process. It returns once the daemon has
// accepted the alert; forwarding happens after, and its failures are
// the daemon's to log, not the caller's to handle.
func Send(ctx context.Context, a Alert) error {
	socket, err := SocketPath()
	if err != nil {
		return err
	}
	return SendTo(ctx, socket, a)
}

// SendTo is Send against an explicit socket path.
func SendTo(ctx context.Context, socket string, a Alert) error {
	if a.Task == "" {
		a.Task = os.Getenv(EnvTask)
	}
	if a.RunID == "" {
		a.RunID = os.Getenv(EnvRunID)
	}
	a, err := a.Normalize()
	if err != nil {
		return err
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, DefaultTimeout)
		defer cancel()
	}

	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", socket)
	if err != nil {
		return fmt.Errorf("pm2 daemon not reachable at %s: %w", socket, err)
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}

	body, err := json.Marshal(request{Command: Command, Payload: a})
	if err != nil {
		return fmt.Errorf("encode alert: %w", err)
	}
	if _, err := conn.Write(append(body, '\n')); err != nil {
		return fmt.Errorf("send alert: %w", err)
	}
	var resp response
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		return fmt.Errorf("read alert response: %w", err)
	}
	if !resp.OK {
		if resp.Error == "" {
			return errors.New("pm2 daemon rejected the alert")
		}
		return fmt.Errorf("pm2 daemon rejected the alert: %s", resp.Error)
	}
	return nil
}
