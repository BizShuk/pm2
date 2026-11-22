package daemon

import (
	"cmp"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bizshuk/pm2/daemon/logstream"
	"github.com/bizshuk/pm2/daemon/network"
	"github.com/bizshuk/pm2/daemon/remote"
	"github.com/bizshuk/pm2/model"
	"github.com/bizshuk/pm2/process"
	"github.com/bizshuk/pm2/runhistory"
)

// remoteState records where the remote TCP listener is bound, or why it is not.
type remoteState struct {
	mu   sync.RWMutex
	addr string
	err  string
}

func (s *remoteState) set(addr, errMsg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.addr, s.err = addr, errMsg
}

func (s *remoteState) read() (string, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.addr, s.err
}

func localHostname() string {
	h, err := os.Hostname()
	if err != nil || strings.TrimSpace(h) == "" {
		return model.LocalHostName
	}
	return strings.TrimSpace(h)
}

// startRemote restores persisted remote server connections from settings.json
// and, when RemotePort > 0, binds the remote-control TCP listener.
func (s *Server) startRemote() {
	if s.remoteHub != nil {
		s.remoteHub.LoadAndStart()
	}

	if s.RemotePort <= 0 {
		return
	}

	ln := remote.NewListener(s.RemoteHost, s.RemotePort, remoteHandler{pm: s.ProcessManager})
	if err := ln.Bind(); err != nil {
		slog.Error("remote listener unavailable; daemon continues without it",
			"host", s.RemoteHost, "port", s.RemotePort, "err", err)
		s.remote.set("", err.Error())
		return
	}
	s.remote.set(ln.Addr(), "")
	slog.Info("remote control listener ready", "addr", ln.Addr())

	go func() {
		if err := ln.Serve(); err != nil {
			slog.Error("remote listener stopped", "err", err)
			s.remote.set("", err.Error())
		}
	}()
}

// remoteHandler adapts *ProcessManager to remote.Handler.
type remoteHandler struct {
	pm *ProcessManager
}

func (h remoteHandler) Dispatch(req model.Request) model.Response {
	return network.Dispatch(req, h.pm)
}

func (h remoteHandler) SubscribeLogs(req model.LogSubscribeReq) (remote.LogStream, error) {
	return h.pm.subscribeLocalLogs(req), nil
}

func (h remoteHandler) Hostname() string { return localHostname() }

func (h remoteHandler) OnKill() {
	go func() {
		time.Sleep(150 * time.Millisecond)
		slog.Info("daemon shutting down via remote kill command")
		os.Exit(0)
	}()
}

// ---------------------------------------------------------------------------
// network.RemoteCapable implementation on *ProcessManager
// ---------------------------------------------------------------------------

func (pm *ProcessManager) Forward(target string, req model.Request) (model.Response, error) {
	if pm.remoteHub == nil {
		return model.Response{}, fmt.Errorf("%w: %s", remote.ErrUnknownHost, target)
	}
	return pm.remoteHub.Forward(target, req)
}

func (pm *ProcessManager) ConnectRemote(req model.RemoteConnectReq) (model.RemoteHostInfo, error) {
	if pm.remoteHub == nil {
		pm.remoteHub = remote.NewHub(pm.homeDir)
	}
	return pm.remoteHub.Connect(req.Host, req.Port, req.Name, req.APIKey)
}

func (pm *ProcessManager) DisconnectRemote(name string) error {
	if pm.remoteHub == nil {
		return fmt.Errorf("%w: %s", remote.ErrUnknownHost, name)
	}
	return pm.remoteHub.Disconnect(name)
}

func (pm *ProcessManager) ListRemotes() []model.RemoteHostInfo {
	if pm.remoteHub == nil {
		return nil
	}
	return pm.remoteHub.List()
}

func (pm *ProcessManager) RecentTasks(q model.HistoryQueryReq) ([]runhistory.TaskRecord, error) {
	records, err := pm.history.RecentTasks(runhistory.Query{
		Name:   q.Name,
		Status: runhistory.Status(q.Status),
		Limit:  q.Limit,
	})
	if err != nil {
		return nil, err
	}
	if records == nil {
		records = []runhistory.TaskRecord{}
	}
	return records, nil
}

func (pm *ProcessManager) RecentWorkflows(q model.HistoryQueryReq) ([]runhistory.WorkflowRecord, error) {
	records, err := pm.history.RecentWorkflows(runhistory.Query{
		Name:   q.Name,
		Status: runhistory.Status(q.Status),
		Limit:  q.Limit,
	})
	if err != nil {
		return nil, err
	}
	if records == nil {
		records = []runhistory.WorkflowRecord{}
	}
	return records, nil
}

func (pm *ProcessManager) WorkflowRunInfo(id string) (runhistory.WorkflowRecord, bool, error) {
	return pm.history.WorkflowRun(id)
}

func (pm *ProcessManager) WorkflowStageLog(req model.StageLogReq) (string, error) {
	rec, ok, err := pm.history.WorkflowRun(req.RunID)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("no finished run with id %q", req.RunID)
	}
	var known bool
	for _, st := range rec.Stages {
		if st.Name == req.Stage {
			known = true
			break
		}
	}
	if !known {
		return "", fmt.Errorf("run %q has no stage %q", req.RunID, req.Stage)
	}
	tail := req.Tail
	if tail <= 0 {
		tail = 500
	}
	data, err := readFileTailLines(pm.history.StageLogPath(rec.Workflow, rec.RunID, req.Stage), min(tail, 5000))
	if err != nil {
		return "", fmt.Errorf("stage log unavailable: %w", err)
	}
	return string(data), nil
}

func (pm *ProcessManager) TaskLogs(req model.TaskLogsReq) ([]model.LogChunk, error) {
	target := req.Target
	if target == "" {
		target = "all"
	}
	matched := pm.findProcesses(target)
	if len(matched) == 0 && target != "all" {
		return nil, processNotFoundError(target)
	}
	tail := req.Tail
	if tail <= 0 {
		tail = 200
	}
	tail = min(tail, 5000)

	var chunks []model.LogChunk
	for _, mp := range matched {
		info := mp.Info
		ns := info.Namespace
		if ns == "" {
			ns = process.DefaultNamespace
		}
		key := ns + ":" + info.Name
		status := string(info.Status)

		if (req.Stream == "" || req.Stream == "stdout") && info.LogFile != "" {
			chunks = append(chunks, readTaskFileChunks(info.LogFile, key, ns, info.Name, status, "stdout", tail)...)
		}
		if (req.Stream == "" || req.Stream == "stderr") && info.ErrorFile != "" {
			chunks = append(chunks, readTaskFileChunks(info.ErrorFile, key, ns, info.Name, status, "stderr", tail)...)
		}
	}
	slices.SortStableFunc(chunks, func(a, b model.LogChunk) int {
		return cmp.Compare(a.Date.UnixNano(), b.Date.UnixNano())
	})
	if len(chunks) > tail {
		chunks = chunks[len(chunks)-tail:]
	}
	if chunks == nil {
		chunks = []model.LogChunk{}
	}
	return chunks, nil
}

func (pm *ProcessManager) SubscribeLogs(target string, req model.LogSubscribeReq) (network.LogStream, error) {
	if !model.IsLocalTarget(target) {
		if pm.remoteHub == nil {
			return nil, fmt.Errorf("%w: %s", remote.ErrUnknownHost, target)
		}
		return pm.remoteHub.SubscribeLogs(target, req)
	}
	return pm.subscribeLocalLogs(req), nil
}

func (pm *ProcessManager) subscribeLocalLogs(req model.LogSubscribeReq) *localLogStream {
	var taskSet map[string]struct{}
	if len(req.Tasks) > 0 {
		taskSet = make(map[string]struct{}, len(req.Tasks))
		for _, t := range req.Tasks {
			taskSet[t] = struct{}{}
		}
	}
	sub := pm.logs.Subscribe(logstream.Filter{
		Tasks:  taskSet,
		Stream: logstream.Stream(req.Stream),
	}, 0)
	out := make(chan model.LogChunk, 256)
	go func() {
		defer close(out)
		for chunk := range sub.C {
			out <- model.LogChunk{
				Seq:       chunk.Seq,
				Date:      chunk.Time,
				Task:      chunk.Task,
				Namespace: chunk.Namespace,
				Name:      chunk.Name,
				Status:    pm.TaskStatus(chunk.Task),
				Stream:    string(chunk.Stream),
				Log:       chunk.Data,
			}
		}
	}()
	return &localLogStream{sub: sub, ch: out}
}

type localLogStream struct {
	sub *logstream.Subscription
	ch  chan model.LogChunk
}

func (s *localLogStream) Chunks() <-chan model.LogChunk { return s.ch }
func (s *localLogStream) TakeDropped() uint64           { return s.sub.TakeDropped() }
func (s *localLogStream) Close()                        { s.sub.Close() }

const (
	maxTailReadBytes   = 4 << 20
	logTimestampLayout = "2006-01-02 15:04:05"
)

func readFileTailLines(path string, n int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, maxTailReadBytes))
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return []byte(strings.Join(lines, "\n") + "\n"), nil
}

func readTaskFileChunks(path, taskKey, ns, name, status, stream string, tail int) []model.LogChunk {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	stat, err := f.Stat()
	if err != nil || stat.Size() == 0 {
		return nil
	}
	if stat.Size() > maxTailReadBytes {
		_, _ = f.Seek(stat.Size()-maxTailReadBytes, io.SeekStart)
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxTailReadBytes))
	if err != nil || len(raw) == 0 {
		return nil
	}
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	if len(lines) > tail {
		lines = lines[len(lines)-tail:]
	}
	out := make([]model.LogChunk, 0, len(lines))
	for _, line := range lines {
		if line == "" {
			continue
		}
		ts, text := parseLogLine(line)
		out = append(out, model.LogChunk{
			Date:      ts,
			Task:      taskKey,
			Namespace: ns,
			Name:      name,
			Status:    status,
			Stream:    stream,
			Log:       text + "\n",
		})
	}
	return out
}

func parseLogLine(line string) (time.Time, string) {
	if len(line) >= 22 && line[0] == '[' && line[20] == ']' && line[21] == ' ' {
		if t, err := time.ParseInLocation(logTimestampLayout, line[1:20], time.Local); err == nil {
			return t, line[22:]
		}
	}
	return time.Time{}, line
}

var _ network.RemoteCapable = (*ProcessManager)(nil)
