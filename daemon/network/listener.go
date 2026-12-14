package network

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
)

// lockFile is the singleton lock beside the socket. Holding it, not
// answering on the socket, is what makes a daemon the incumbent.
const lockFile = "daemon.lock"

// ErrDaemonAlreadyRunning is returned by Bind when another daemon
// already holds the singleton lock for socketPath. Callers use errors.Is to tell this
// apart from a genuine bind failure.
var ErrDaemonAlreadyRunning = errors.New("daemon already running")

// Bind claims socketPath for this daemon and returns the bound
// listener.
//
// The daemon is a singleton per state directory, enforced by an
// exclusive flock on daemon.lock beside the socket, held for the
// listener's lifetime. The kernel releases it when the process dies,
// so a crash leaves no stale claim, and taking it is atomic, so two
// daemons starting at once cannot both win.
//
// The lock replaced a ping probe on the socket. A daemon that had
// bound but not yet started serving — or one that was wedged — gave
// no answer, so a second daemon removed its socket as stale and bound
// its own: two daemons running their own cron schedules, auto-restarts
// and dump.json writes against one state directory. With the lock
// held, any socket file left on the path can only be a crash leftover
// and is removed without asking.
//
// Binding is separate from serving so the caller can act on the
// outcome before committing to run: a refused start must not create
// log files, spawn background goroutines, or touch any state the
// incumbent daemon owns.
//
// If the listen call itself fails (e.g. permission denied), the
// original error is wrapped with %w so callers can errors.Is it.
func Bind(socketPath string) (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(socketPath), 0o700); err != nil {
		return nil, fmt.Errorf("create socket dir: %w", err)
	}
	lock, err := acquireLock(filepath.Join(filepath.Dir(socketPath), lockFile))
	if err != nil {
		return nil, err
	}
	if err := os.Remove(socketPath); err != nil && !os.IsNotExist(err) {
		_ = lock.Close()
		return nil, fmt.Errorf("remove stale socket: %w", err)
	}
	ln, err := net.Listen("unix", socketPath)
	if err != nil {
		_ = lock.Close()
		return nil, fmt.Errorf("listen: %w", err)
	}
	return &lockedListener{Listener: ln, lock: lock}, nil
}

// acquireLock takes the non-blocking exclusive flock on path. A lock
// someone else holds is ErrDaemonAlreadyRunning; anything else is a
// genuine failure.
func acquireLock(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open lock: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("%w (lock held: %s)", ErrDaemonAlreadyRunning, path)
		}
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	return f, nil
}

// lockedListener ties the singleton lock's lifetime to the listener:
// closing one releases the other.
type lockedListener struct {
	net.Listener
	lock *os.File
}

func (l *lockedListener) Close() error {
	err := l.Listener.Close()
	_ = l.lock.Close()
	return err
}

// Serve runs the accept loop until ln returns an error (typically
// when the socket file is removed or the host shuts down). Each
// accepted connection is handed off to Handle on a new goroutine.
//
// Serve does NOT run background daemons (auto-resurrect, auto-save,
// metrics ticker). Those are owned by Manager / Server — the network
// layer's only job is to dispatch incoming connections.
func Serve(ln net.Listener, m Manager) error {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return err
		}
		go Handle(conn, m)
	}
}
