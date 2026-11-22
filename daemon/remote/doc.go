// Package remote implements persistent TCP socket connections between PM2
// daemons.
//
// Two halves live here:
//   - Listener (server side): accepts TCP connections and multiplexes RPC
//     requests and live log streams onto the local daemon.
//   - Hub / Peer (client side): maintains persistent, auto-reconnecting TCP
//     connections from a local daemon to one or more remote daemons configured
//     under the `servers` list in `~/.config/pm2/settings.json`.
//
// Import boundary: this package never imports daemon. It depends only on
// model and the standard library.
package remote

import (
	"errors"
	"time"

	"github.com/bizshuk/pm2/model"
)

const (
	// DefaultHost is the default bind address when remote control is enabled.
	DefaultHost = "0.0.0.0"

	// DefaultPort is the allocated internal port for pm2-remote in the
	// workspace port registry (8505). Remote listening stays disabled unless
	// explicitly enabled with a non-zero port.
	DefaultPort = 8505

	handshakeTimeout  = 5 * time.Second
	pingInterval      = 15 * time.Second
	pongTimeout       = 45 * time.Second
	defaultRPCTimeout = 30 * time.Second
	initialBackoff    = 1 * time.Second
	maxBackoff        = 30 * time.Second
)

var (
	// ErrUnknownHost is returned when a target host is not registered in the hub.
	ErrUnknownHost = errors.New("unknown remote host")

	// ErrHostDisconnected is returned when a registered remote host is currently offline.
	ErrHostDisconnected = errors.New("remote host disconnected")
)

// LogStream is a live log chunk subscription backed by either the local
// daemon's logstream hub or a remote peer's multiplexed TCP socket.
type LogStream interface {
	Chunks() <-chan model.LogChunk
	TakeDropped() uint64
	Close()
}

// Handler is the local daemon surface invoked by Listener when serving a
// remote peer. Declared here as an interface so daemon/remote never imports
// daemon.
type Handler interface {
	Dispatch(req model.Request) model.Response
	SubscribeLogs(req model.LogSubscribeReq) (LogStream, error)
	Hostname() string
	OnKill()
}
