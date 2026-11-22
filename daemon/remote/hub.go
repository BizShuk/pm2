package remote

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/bizshuk/pm2/model"
)

// Hub manages all remote PM2 daemon connections for a local daemon, backed by
// the `servers` array in `<homeDir>/settings.json`.
type Hub struct {
	homeDir string

	mu    sync.RWMutex
	peers map[string]*Peer
}

// NewHub returns an initialised Hub backed by homeDir/settings.json.
func NewHub(homeDir string) *Hub {
	return &Hub{
		homeDir: homeDir,
		peers:   make(map[string]*Peer),
	}
}

// LoadAndStart restores remote servers from settings.json and starts
// background connections for each of them.
func (h *Hub) LoadAndStart() {
	servers, err := loadServerConfigs(h.homeDir)
	if err != nil {
		slog.Warn("load remote servers from settings.json failed", "err", err)
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, cfg := range servers {
		name := cfg.EffectiveName()
		if name == "" || strings.EqualFold(name, model.LocalHostName) || cfg.Addr() == "" {
			continue
		}
		p := newPeer(name, cfg)
		h.peers[name] = p
		p.startReconnectLoop()
	}
}

// Connect dials a remote daemon directly by host and port, registers it under
// alias (or the remote daemon's hostname if alias is empty), updates `servers`
// in settings.json, and keeps the socket alive in the background.
func (h *Hub) Connect(host string, port int, alias string, apiKeyEnv string) (model.RemoteHostInfo, error) {
	host = strings.TrimSpace(host)
	alias = strings.TrimSpace(alias)
	apiKeyEnv = strings.TrimSpace(apiKeyEnv)
	if host == "" {
		return model.RemoteHostInfo{}, errors.New("remote host is required")
	}
	if strings.EqualFold(alias, model.LocalHostName) {
		return model.RemoteHostInfo{}, fmt.Errorf("%q is reserved for the local daemon", model.LocalHostName)
	}

	// Split host:port if the caller supplied both in host.
	if hPart, pPart, err := net.SplitHostPort(host); err == nil {
		host = hPart
		if port <= 0 {
			if parsed, convErr := strconv.Atoi(pPart); convErr == nil && parsed > 0 {
				port = parsed
			}
		}
	}
	if port <= 0 {
		port = DefaultPort
	}

	cfg := ServerConfig{
		Host:   host,
		Port:   port,
		APIKey: apiKeyEnv,
	}

	sess, hostname, version, err := dialAndHello(cfg.Addr())
	if err != nil {
		return model.RemoteHostInfo{}, err
	}

	name := alias
	if name == "" {
		name = strings.TrimSpace(hostname)
	}
	if name == "" {
		name = host
	}
	if strings.EqualFold(name, model.LocalHostName) {
		sess.close()
		return model.RemoteHostInfo{}, fmt.Errorf("remote hostname %q conflicts with reserved name; pass --name <alias>", name)
	}
	cfg.Name = name
	if cfg.APIKey == "" {
		cfg.APIKey = DefaultAPIKeyEnv(name)
	}

	p := newPeer(name, cfg)
	p.attachInitialSession(sess, hostname, version)

	h.mu.Lock()
	if old, exists := h.peers[name]; exists {
		old.Close()
	}
	h.peers[name] = p
	servers := h.serverConfigsLocked()
	h.mu.Unlock()

	if err := saveServerConfigs(h.homeDir, servers); err != nil {
		slog.Warn("persist remote servers to settings.json failed", "err", err)
	}
	return p.Status(), nil
}

// Disconnect closes the connection to name and removes it from settings.json.
func (h *Hub) Disconnect(name string) error {
	name = strings.TrimSpace(name)
	if name == "" || strings.EqualFold(name, model.LocalHostName) {
		return fmt.Errorf("cannot disconnect %q", name)
	}

	h.mu.Lock()
	p, ok := h.peers[name]
	if !ok {
		h.mu.Unlock()
		return fmt.Errorf("%w: %s", ErrUnknownHost, name)
	}
	delete(h.peers, name)
	servers := h.serverConfigsLocked()
	h.mu.Unlock()

	p.Close()
	if err := saveServerConfigs(h.homeDir, servers); err != nil {
		slog.Warn("persist remote servers to settings.json failed", "err", err)
	}
	return nil
}

// List returns the status of every configured remote peer sorted by name.
func (h *Hub) List() []model.RemoteHostInfo {
	h.mu.RLock()
	out := make([]model.RemoteHostInfo, 0, len(h.peers))
	for _, p := range h.peers {
		out = append(out, p.Status())
	}
	h.mu.RUnlock()

	slices.SortFunc(out, func(a, b model.RemoteHostInfo) int {
		return cmp.Compare(a.Name, b.Name)
	})
	return out
}

// Has reports whether a remote host with name is registered.
func (h *Hub) Has(name string) bool {
	h.mu.RLock()
	_, ok := h.peers[name]
	h.mu.RUnlock()
	return ok
}

// Forward sends req to the named remote daemon over its persistent socket.
func (h *Hub) Forward(target string, req model.Request) (model.Response, error) {
	h.mu.RLock()
	p, ok := h.peers[target]
	h.mu.RUnlock()
	if !ok {
		return model.Response{}, fmt.Errorf("%w: %s", ErrUnknownHost, target)
	}

	// Long-running blocking workflow runs must not be cut short by a 30s timeout.
	ctx := context.Background()
	var cancel context.CancelFunc
	if req.Command != model.CmdWorkflowRun || req.Workflow == nil || !req.Workflow.Wait {
		ctx, cancel = context.WithTimeout(ctx, defaultRPCTimeout)
		defer cancel()
	}
	return p.Send(ctx, req)
}

// SubscribeLogs opens a live log stream from the named remote daemon.
func (h *Hub) SubscribeLogs(target string, req model.LogSubscribeReq) (LogStream, error) {
	h.mu.RLock()
	p, ok := h.peers[target]
	h.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnknownHost, target)
	}
	return p.SubscribeLogs(req)
}

// Close shuts down every peer connection.
func (h *Hub) Close() {
	h.mu.Lock()
	peers := make([]*Peer, 0, len(h.peers))
	for _, p := range h.peers {
		peers = append(peers, p)
	}
	h.peers = make(map[string]*Peer)
	h.mu.Unlock()

	for _, p := range peers {
		p.Close()
	}
}

func (h *Hub) serverConfigsLocked() []ServerConfig {
	out := make([]ServerConfig, 0, len(h.peers))
	for _, p := range h.peers {
		out = append(out, p.config)
	}
	slices.SortFunc(out, func(a, b ServerConfig) int {
		return cmp.Compare(a.EffectiveName(), b.EffectiveName())
	})
	return out
}
