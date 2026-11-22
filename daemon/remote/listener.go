package remote

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/bizshuk/pm2/model"
)

// Listener accepts TCP connections from remote PM2 hubs and dispatches
// their multiplexed RPC and log-stream frames onto Handler.
type Listener struct {
	host    string
	port    int
	handler Handler

	ln        net.Listener
	closeOnce sync.Once
	closing   chan struct{}
}

// NewListener creates a Listener bound to host:port.
func NewListener(host string, port int, handler Handler) *Listener {
	if host == "" {
		host = DefaultHost
	}
	return &Listener{
		host:    host,
		port:    port,
		handler: handler,
		closing: make(chan struct{}),
	}
}

// Bind validates configuration and claims the TCP port.
func (l *Listener) Bind() error {
	if l.port < 0 {
		return fmt.Errorf("invalid remote port: %d", l.port)
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(l.host, strconv.Itoa(l.port)))
	if err != nil {
		return fmt.Errorf("bind remote listener: %w", err)
	}
	l.ln = ln
	return nil
}

// Addr returns the bound TCP address, or "" before Bind succeeds.
func (l *Listener) Addr() string {
	if l.ln == nil {
		return ""
	}
	return l.ln.Addr().String()
}

// Serve accepts incoming connections until Close is called.
func (l *Listener) Serve() error {
	if l.ln == nil {
		return errors.New("remote listener not bound")
	}
	for {
		conn, err := l.ln.Accept()
		if err != nil {
			select {
			case <-l.closing:
				return nil
			default:
				return err
			}
		}
		go l.serveConn(conn)
	}
}

// Close stops accepting new connections.
func (l *Listener) Close() error {
	var err error
	l.closeOnce.Do(func() {
		close(l.closing)
		if l.ln != nil {
			err = l.ln.Close()
		}
	})
	return err
}

func (l *Listener) serveConn(conn net.Conn) {
	defer conn.Close()

	fw := newFrameWriter(conn)
	dec := json.NewDecoder(conn)

	// Step 1: Exchange hello metadata within handshakeTimeout.
	_ = conn.SetDeadline(time.Now().Add(handshakeTimeout))
	var hello Frame
	if err := dec.Decode(&hello); err != nil {
		return
	}
	if hello.Type != FrameHello {
		return
	}
	if err := fw.Write(Frame{
		Type:     FrameHelloOK,
		Hostname: l.handler.Hostname(),
		Version:  model.PM2Version,
	}); err != nil {
		return
	}
	// Clear handshake deadline for persistent multiplexed session.
	_ = conn.SetDeadline(time.Time{})
	slog.Info("remote peer connected", "remote", conn.RemoteAddr().String(), "peer_host", hello.Hostname)

	// Track active log subscriptions for this connection so they are cleaned
	// up when the socket closes.
	var subsMu sync.Mutex
	subs := make(map[uint64]LogStream)
	closeAllSubs := func() {
		subsMu.Lock()
		for id, sub := range subs {
			sub.Close()
			delete(subs, id)
		}
		subsMu.Unlock()
	}
	defer closeAllSubs()

	// Step 2: Multiplexed frame read loop.
	for {
		var f Frame
		if err := dec.Decode(&f); err != nil {
			if !errors.Is(err, io.EOF) {
				slog.Debug("remote peer read ended", "remote", conn.RemoteAddr().String(), "err", err)
			}
			return
		}

		switch f.Type {
		case FramePing:
			_ = fw.Write(Frame{Type: FramePong, ID: f.ID})

		case FrameReq:
			if f.Request == nil {
				_ = fw.Write(Frame{
					Type:     FrameResp,
					ID:       f.ID,
					Response: &model.Response{Error: "missing request"},
				})
				continue
			}
			reqCopy := *f.Request
			// Never re-forward through a second hop.
			reqCopy.Target = ""
			reqID := f.ID
			go func() {
				resp := l.handler.Dispatch(reqCopy)
				_ = fw.Write(Frame{Type: FrameResp, ID: reqID, Response: &resp})
				if reqCopy.Command == model.CmdKill {
					l.handler.OnKill()
				}
			}()

		case FrameSubOpen:
			var subReq model.LogSubscribeReq
			if f.SubReq != nil {
				subReq = *f.SubReq
			}
			sub, err := l.handler.SubscribeLogs(subReq)
			if err != nil {
				_ = fw.Write(Frame{Type: FrameSubClose, ID: f.ID, Error: err.Error()})
				continue
			}
			subsMu.Lock()
			if old, exists := subs[f.ID]; exists {
				old.Close()
			}
			subs[f.ID] = sub
			subsMu.Unlock()

			subID := f.ID
			go func() {
				defer func() {
					subsMu.Lock()
					if cur, ok := subs[subID]; ok && cur == sub {
						delete(subs, subID)
					}
					subsMu.Unlock()
					sub.Close()
				}()
				for chunk := range sub.Chunks() {
					c := chunk
					dropped := sub.TakeDropped()
					if err := fw.Write(Frame{
						Type:    FrameSubChunk,
						ID:      subID,
						Chunk:   &c,
						Dropped: dropped,
					}); err != nil {
						return
					}
				}
				_ = fw.Write(Frame{Type: FrameSubClose, ID: subID})
			}()

		case FrameSubClose:
			subsMu.Lock()
			if sub, ok := subs[f.ID]; ok {
				sub.Close()
				delete(subs, f.ID)
			}
			subsMu.Unlock()
		}
	}
}
