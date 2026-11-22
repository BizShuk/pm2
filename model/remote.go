package model

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// LocalHostName is the reserved name that always addresses the local daemon.
const LocalHostName = "local"

// IsLocalTarget reports whether target addresses the local daemon.
func IsLocalTarget(target string) bool {
	return target == "" || target == LocalHostName
}

// RemoteConnectReq is the payload for CmdRemoteConnect.
// APIKey is an optional environment variable name (resolved from ~/.config/pm2/.env).
type RemoteConnectReq struct {
	Host   string `json:"host"`
	Port   int    `json:"port,omitempty"`
	Name   string `json:"name,omitempty"`
	APIKey string `json:"api_key,omitempty"`
}

// RemoteDisconnectReq is the payload for CmdRemoteDisconnect.
type RemoteDisconnectReq struct {
	Name string `json:"name"`
}

// RemoteHostInfo describes one daemon reachable through the local hub
// (either "local" itself or a configured remote peer). API keys are never
// included in this view.
type RemoteHostInfo struct {
	Name         string    `json:"name"`
	Hostname     string    `json:"hostname,omitempty"`
	Addr         string    `json:"addr,omitempty"`
	Local        bool      `json:"local,omitempty"`
	Connected    bool      `json:"connected"`
	Version      string    `json:"version,omitempty"`
	ProcessCount int       `json:"process_count"`
	LastError    string    `json:"last_error,omitempty"`
	ConnectedAt  time.Time `json:"connected_at,omitzero"`
}

// HistoryQueryReq is the payload for CmdTaskRuns and CmdWorkflowRuns.
type HistoryQueryReq struct {
	Name   string `json:"name,omitempty"`
	Status string `json:"status,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

// TaskLogsReq is the payload for CmdTaskLogs.
type TaskLogsReq struct {
	Target string `json:"target"`
	Stream string `json:"stream,omitempty"`
	Tail   int    `json:"tail,omitempty"`
}

// StageLogReq is the payload for CmdWorkflowStageLog.
type StageLogReq struct {
	RunID string `json:"run_id"`
	Stage string `json:"stage"`
	Tail  int    `json:"tail,omitempty"`
}

// LogSubscribeReq is the payload for CmdLogSubscribe.
type LogSubscribeReq struct {
	Tasks  []string `json:"tasks,omitempty"`
	Stream string   `json:"stream,omitempty"`
}

// LogChunk is one live or tailed log chunk transported over RPC or remote
// peer sockets. Its JSON shape mirrors daemon/web.LogChunk.
type LogChunk struct {
	Seq       uint64    `json:"seq,omitempty"`
	Date      time.Time `json:"date"`
	Task      string    `json:"task"`
	Namespace string    `json:"namespace"`
	Name      string    `json:"name"`
	Status    string    `json:"status"`
	Stream    string    `json:"stream"`
	Log       string    `json:"log"`
}

// StreamLogs opens a streaming CmdLogSubscribe connection to socketPath
// (targeting local or a remote host) and delivers chunks until ctx is
// cancelled or the daemon closes the stream.
func StreamLogs(
	ctx context.Context,
	socketPath string,
	target string,
	subReq LogSubscribeReq,
) (<-chan LogChunk, <-chan error, error) {
	conn, err := Dial(socketPath)
	if err != nil {
		return nil, nil, err
	}

	payload, err := json.Marshal(subReq)
	if err != nil {
		conn.Close()
		return nil, nil, err
	}
	req := Request{
		Command: CmdLogSubscribe,
		Target:  target,
		Payload: payload,
	}
	if err := WriteJSON(conn, req); err != nil {
		conn.Close()
		return nil, nil, fmt.Errorf("send log subscribe: %w", err)
	}

	// Read initial acknowledgement Response before streaming chunks.
	var ack Response
	if err := ReadJSON(conn, &ack); err != nil {
		conn.Close()
		return nil, nil, fmt.Errorf("read log subscribe ack: %w", err)
	}
	if !ack.OK {
		conn.Close()
		return nil, nil, fmt.Errorf("daemon: %s", ack.Error)
	}

	chunks := make(chan LogChunk, 64)
	errs := make(chan error, 1)

	go func() {
		<-ctx.Done()
		_ = conn.Close()
	}()

	go func() {
		defer close(chunks)
		defer close(errs)
		defer conn.Close()

		dec := json.NewDecoder(conn)
		for {
			var chunk LogChunk
			if err := dec.Decode(&chunk); err != nil {
				if ctx.Err() == nil {
					errs <- err
				}
				return
			}
			select {
			case chunks <- chunk:
			case <-ctx.Done():
				return
			}
		}
	}()

	return chunks, errs, nil
}
