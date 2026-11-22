package remote

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bizshuk/pm2/model"
)

// peerSession holds the active TCP connection and its in-flight multiplexed
// requests and log subscriptions.
type peerSession struct {
	conn net.Conn
	fw   *frameWriter

	mu      sync.Mutex
	pending map[uint64]chan model.Response
	subs    map[uint64]*remoteLogSub
	closed  bool
}

func newPeerSession(conn net.Conn) *peerSession {
	return &peerSession{
		conn:    conn,
		fw:      newFrameWriter(conn),
		pending: make(map[uint64]chan model.Response),
		subs:    make(map[uint64]*remoteLogSub),
	}
}

func (s *peerSession) close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	for id, ch := range s.pending {
		close(ch)
		delete(s.pending, id)
	}
	for id, sub := range s.subs {
		sub.closeLocal()
		delete(s.subs, id)
	}
	s.mu.Unlock()
	_ = s.conn.Close()
}

type remoteLogSub struct {
	id        uint64
	session   *peerSession
	ch        chan model.LogChunk
	dropped   atomic.Uint64
	closeOnce sync.Once
}

func (r *remoteLogSub) Chunks() <-chan model.LogChunk { return r.ch }
func (r *remoteLogSub) TakeDropped() uint64           { return r.dropped.Swap(0) }

func (r *remoteLogSub) closeLocal() {
	r.closeOnce.Do(func() {
		close(r.ch)
	})
}

func (r *remoteLogSub) Close() {
	r.session.mu.Lock()
	delete(r.session.subs, r.id)
	closed := r.session.closed
	r.session.mu.Unlock()
	if !closed {
		_ = r.session.fw.Write(Frame{Type: FrameSubClose, ID: r.id})
	}
	r.closeLocal()
}

// Peer manages a persistent, auto-reconnecting TCP socket to one remote daemon.
type Peer struct {
	name   string
	config ServerConfig
	addr   string

	nextID atomic.Uint64

	mu          sync.RWMutex
	session     *peerSession
	hostname    string
	version     string
	connected   bool
	connectedAt time.Time
	lastError   string

	stopOnce sync.Once
	stopCh   chan struct{}
}

func newPeer(name string, cfg ServerConfig) *Peer {
	return &Peer{
		name:   name,
		config: cfg,
		addr:   cfg.Addr(),
		stopCh: make(chan struct{}),
	}
}

func dialAndHello(addr string) (*peerSession, string, string, error) {
	conn, err := net.DialTimeout("tcp", addr, handshakeTimeout)
	if err != nil {
		return nil, "", "", fmt.Errorf("dial %s: %w", addr, err)
	}
	_ = conn.SetDeadline(time.Now().Add(handshakeTimeout))

	localHost, _ := os.Hostname()
	fw := newFrameWriter(conn)
	if err := fw.Write(Frame{
		Type:     FrameHello,
		Hostname: localHost,
		Version:  model.PM2Version,
	}); err != nil {
		conn.Close()
		return nil, "", "", fmt.Errorf("send hello: %w", err)
	}

	var reply Frame
	dec := json.NewDecoder(conn)
	if err := dec.Decode(&reply); err != nil {
		conn.Close()
		return nil, "", "", fmt.Errorf("read hello reply: %w", err)
	}
	if reply.Type != FrameHelloOK {
		conn.Close()
		return nil, "", "", fmt.Errorf("unexpected handshake reply: %s", reply.Type)
	}
	_ = conn.SetDeadline(time.Time{})
	return newPeerSession(conn), reply.Hostname, reply.Version, nil
}

// attachInitialSession installs an already-connected session and starts the
// background read/keepalive/reconnect loop.
func (p *Peer) attachInitialSession(sess *peerSession, hostname, version string) {
	p.mu.Lock()
	p.session = sess
	p.hostname = hostname
	p.version = version
	p.connected = true
	p.connectedAt = time.Now()
	p.lastError = ""
	p.mu.Unlock()

	go p.runLoop(sess)
}

// startReconnectLoop dials in the background with exponential backoff. Used
// when loading saved peers on daemon startup.
func (p *Peer) startReconnectLoop() {
	go p.runLoop(nil)
}

func (p *Peer) runLoop(initial *peerSession) {
	sess := initial
	backoff := initialBackoff

	for {
		if sess == nil {
			select {
			case <-p.stopCh:
				return
			default:
			}
			s, host, ver, err := dialAndHello(p.addr)
			if err != nil {
				p.mu.Lock()
				p.connected = false
				p.lastError = err.Error()
				p.mu.Unlock()

				select {
				case <-p.stopCh:
					return
				case <-time.After(backoff):
					backoff = min(backoff*2, maxBackoff)
					continue
				}
			}
			p.mu.Lock()
			p.session = s
			if host != "" {
				p.hostname = host
			}
			p.version = ver
			p.connected = true
			p.connectedAt = time.Now()
			p.lastError = ""
			p.mu.Unlock()

			sess = s
			backoff = initialBackoff
			slog.Info("remote peer connected", "name", p.name, "addr", p.addr, "hostname", host)
		}

		readErr := p.readSession(sess)
		sess.close()

		p.mu.Lock()
		if p.session == sess {
			p.session = nil
		}
		p.connected = false
		if readErr != nil {
			p.lastError = readErr.Error()
		}
		p.mu.Unlock()

		sess = nil

		select {
		case <-p.stopCh:
			return
		case <-time.After(backoff):
			backoff = min(backoff*2, maxBackoff)
		}
	}
}

func (p *Peer) readSession(sess *peerSession) error {
	done := make(chan struct{})
	defer close(done)

	// Heartbeat goroutine.
	go func() {
		ticker := time.NewTicker(pingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-p.stopCh:
				sess.close()
				return
			case <-ticker.C:
				if err := sess.fw.Write(Frame{Type: FramePing, ID: p.nextID.Add(1)}); err != nil {
					sess.close()
					return
				}
			}
		}
	}()

	dec := json.NewDecoder(sess.conn)
	for {
		_ = sess.conn.SetReadDeadline(time.Now().Add(pongTimeout))
		var f Frame
		if err := dec.Decode(&f); err != nil {
			return err
		}

		switch f.Type {
		case FramePong:
			// Read deadline already refreshed by receiving this frame.

		case FrameResp:
			sess.mu.Lock()
			ch, ok := sess.pending[f.ID]
			if ok {
				delete(sess.pending, f.ID)
			}
			sess.mu.Unlock()
			if ok && f.Response != nil {
				ch <- *f.Response
			} else if ok {
				ch <- model.Response{Error: "empty response from remote daemon"}
			}

		case FrameSubChunk:
			if f.Chunk == nil {
				continue
			}
			sess.mu.Lock()
			sub, ok := sess.subs[f.ID]
			sess.mu.Unlock()
			if !ok {
				continue
			}
			if f.Dropped > 0 {
				sub.dropped.Add(f.Dropped)
			}
			select {
			case sub.ch <- *f.Chunk:
			default:
				sub.dropped.Add(1)
			}

		case FrameSubClose:
			sess.mu.Lock()
			sub, ok := sess.subs[f.ID]
			if ok {
				delete(sess.subs, f.ID)
			}
			sess.mu.Unlock()
			if ok {
				sub.closeLocal()
			}
		}
	}
}

// Send dispatches one RPC request over the persistent TCP socket.
func (p *Peer) Send(ctx context.Context, req model.Request) (model.Response, error) {
	p.mu.RLock()
	sess := p.session
	connected := p.connected
	p.mu.RUnlock()

	if !connected || sess == nil {
		return model.Response{}, fmt.Errorf("%w: %s", ErrHostDisconnected, p.name)
	}

	id := p.nextID.Add(1)
	ch := make(chan model.Response, 1)

	sess.mu.Lock()
	if sess.closed {
		sess.mu.Unlock()
		return model.Response{}, fmt.Errorf("%w: %s", ErrHostDisconnected, p.name)
	}
	sess.pending[id] = ch
	sess.mu.Unlock()

	reqCopy := req
	reqCopy.Target = ""
	if err := sess.fw.Write(Frame{Type: FrameReq, ID: id, Request: &reqCopy}); err != nil {
		sess.mu.Lock()
		delete(sess.pending, id)
		sess.mu.Unlock()
		return model.Response{}, fmt.Errorf("write remote request: %w", err)
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			return model.Response{}, fmt.Errorf("%w: %s", ErrHostDisconnected, p.name)
		}
		return resp, nil
	case <-ctx.Done():
		sess.mu.Lock()
		delete(sess.pending, id)
		sess.mu.Unlock()
		return model.Response{}, ctx.Err()
	}
}

// SubscribeLogs opens a live log stream over the persistent TCP socket.
func (p *Peer) SubscribeLogs(req model.LogSubscribeReq) (LogStream, error) {
	p.mu.RLock()
	sess := p.session
	connected := p.connected
	p.mu.RUnlock()

	if !connected || sess == nil {
		return nil, fmt.Errorf("%w: %s", ErrHostDisconnected, p.name)
	}

	id := p.nextID.Add(1)
	sub := &remoteLogSub{
		id:      id,
		session: sess,
		ch:      make(chan model.LogChunk, 256),
	}

	sess.mu.Lock()
	if sess.closed {
		sess.mu.Unlock()
		return nil, fmt.Errorf("%w: %s", ErrHostDisconnected, p.name)
	}
	sess.subs[id] = sub
	sess.mu.Unlock()

	reqCopy := req
	if err := sess.fw.Write(Frame{Type: FrameSubOpen, ID: id, SubReq: &reqCopy}); err != nil {
		sess.mu.Lock()
		delete(sess.subs, id)
		sess.mu.Unlock()
		sub.closeLocal()
		return nil, fmt.Errorf("open remote log stream: %w", err)
	}

	return sub, nil
}

// Status returns a snapshot of this peer's connection state.
func (p *Peer) Status() model.RemoteHostInfo {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return model.RemoteHostInfo{
		Name:        p.name,
		Hostname:    p.hostname,
		Addr:        p.addr,
		Connected:   p.connected,
		Version:     p.version,
		LastError:   p.lastError,
		ConnectedAt: p.connectedAt,
	}
}

// Close shuts down the peer and stops reconnect attempts.
func (p *Peer) Close() {
	p.stopOnce.Do(func() {
		close(p.stopCh)
	})
	p.mu.Lock()
	sess := p.session
	p.session = nil
	p.connected = false
	p.mu.Unlock()
	if sess != nil {
		sess.close()
	}
}
