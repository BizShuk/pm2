package web

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bizshuk/pm2/process"
)

const (
	defaultStreamHeartbeat = 15 * time.Second
	maxLogSubscribers      = 32
	maxTaskLogTail         = 5000
	defaultTaskLogTail     = 200
	maxTailReadBytes       = 4 << 20
	logTimestampLayout     = "2006-01-02 15:04:05"
)

type streamFormat string

const (
	formatSSE    streamFormat = "sse"
	formatNDJSON streamFormat = "ndjson"
	formatText   streamFormat = "text"
)

func (s *Server) streamHeartbeatInterval() time.Duration {
	if s.streamHeartbeat > 0 {
		return s.streamHeartbeat
	}
	return defaultStreamHeartbeat
}

// handleLogStream streams live, unbuffered stdout/stderr chunks from managed
// services over SSE, NDJSON, or plain text.
func (s *Server) handleLogStream(w http.ResponseWriter, r *http.Request) {
	b, _, ok := s.resolveHost(w, r)
	if !ok {
		return
	}

	target := r.PathValue("target")
	if target == "" {
		target = r.URL.Query().Get("target")
		if target == "" {
			target = r.URL.Query().Get("task")
		}
	}

	stream, err := parseStreamParam(r.URL.Query().Get("stream"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	format, err := parseStreamFormat(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	tail := parseTailParam(r.URL.Query().Get("tail"), 0)

	matched, taskKeys, found := resolveLogTargets(b.ListTasks(), target)
	if !found {
		writeErr(w, http.StatusNotFound, "unknown task: "+target)
		return
	}

	if s.activeStreams.Add(1) > maxLogSubscribers {
		s.activeStreams.Add(-1)
		writeErr(w, http.StatusServiceUnavailable, "too many active log streams")
		return
	}
	defer s.activeStreams.Add(-1)

	// Subscribe before reading any on-disk tail so lines written while
	// reading the file are never missed.
	sub := b.SubscribeLogs(taskKeys, stream)
	defer sub.Close()

	var tailChunks []LogChunk
	if tail > 0 {
		if rlr, isRemote := b.(TaskLogTailReader); isRemote {
			tailChunks, _ = rlr.ReadTaskLogs(target, stream, tail)
		} else {
			tailChunks = readTaskTailChunks(matched, stream, tail)
		}
	}

	rc := http.NewResponseController(w)
	// Clear the server-wide WriteTimeout so long-lived streams are not
	// severed after 30 seconds.
	_ = rc.SetWriteDeadline(time.Time{})

	switch format {
	case formatSSE:
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	case formatNDJSON:
		w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	case formatText:
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	}
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)

	if err := writeReadyFrame(w, format, taskKeys); err != nil {
		return
	}
	for _, chunk := range tailChunks {
		if err := writeChunkFrame(w, format, chunk); err != nil {
			return
		}
	}
	if err := rc.Flush(); err != nil {
		return
	}

	heartbeat := time.NewTicker(s.streamHeartbeatInterval())
	defer heartbeat.Stop()

	chunks := sub.Chunks()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.closing:
			return
		case chunk, ok := <-chunks:
			if !ok {
				return
			}
			if chunk.Status == "" {
				chunk.Status = b.TaskStatus(chunk.Task)
			}
			if dropped := sub.TakeDropped(); dropped > 0 {
				if err := writeDroppedFrame(w, format, dropped); err != nil {
					return
				}
			}
			if err := writeChunkFrame(w, format, chunk); err != nil {
				return
			}
			// Flush immediately when idle; coalesce only chunks already queued.
			if len(chunks) == 0 {
				if err := rc.Flush(); err != nil {
					return
				}
			}
		case <-heartbeat.C:
			if err := writeHeartbeatFrame(w, format); err != nil {
				return
			}
			if err := rc.Flush(); err != nil {
				return
			}
		}
	}
}

// handleTaskLogs returns the recent lines from a task's stdout/stderr log files.
func (s *Server) handleTaskLogs(w http.ResponseWriter, r *http.Request) {
	b, _, ok := s.resolveHost(w, r)
	if !ok {
		return
	}

	target := r.PathValue("target")
	stream, err := parseStreamParam(r.URL.Query().Get("stream"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	matched, _, found := resolveLogTargets(b.ListTasks(), target)
	if !found {
		writeErr(w, http.StatusNotFound, "unknown task: "+target)
		return
	}

	tail := parseTailParam(r.URL.Query().Get("tail"), defaultTaskLogTail)
	var chunks []LogChunk
	if rlr, isRemote := b.(TaskLogTailReader); isRemote {
		chunks, err = rlr.ReadTaskLogs(target, stream, tail)
		if err != nil {
			writeErr(w, http.StatusBadGateway, "read remote task logs: "+err.Error())
			return
		}
	} else {
		chunks = readTaskTailChunks(matched, stream, tail)
	}
	if chunks == nil {
		chunks = []LogChunk{}
	}

	if r.URL.Query().Get("format") == "text" ||
		(r.URL.Query().Get("format") == "" && strings.Contains(r.Header.Get("Accept"), "text/plain")) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		for _, c := range chunks {
			_, _ = io.WriteString(w, c.Log)
		}
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"target": target,
		"stream": streamLabel(stream),
		"lines":  chunks,
	})
}

func streamLabel(stream string) string {
	if stream == "" {
		return "all"
	}
	return stream
}

func parseStreamParam(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "all":
		return "", nil
	case "stdout":
		return "stdout", nil
	case "stderr":
		return "stderr", nil
	default:
		return "", fmt.Errorf("invalid stream %q: must be all, stdout, or stderr", raw)
	}
}

func parseStreamFormat(r *http.Request) (streamFormat, error) {
	raw := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	switch raw {
	case "sse":
		return formatSSE, nil
	case "ndjson":
		return formatNDJSON, nil
	case "text":
		return formatText, nil
	case "":
		accept := r.Header.Get("Accept")
		switch {
		case strings.Contains(accept, "application/x-ndjson"):
			return formatNDJSON, nil
		case strings.Contains(accept, "text/plain") && !strings.Contains(accept, "text/event-stream"):
			return formatText, nil
		default:
			return formatSSE, nil
		}
	default:
		return "", fmt.Errorf("invalid format %q: must be sse, ndjson, or text", raw)
	}
}

func parseTailParam(raw string, fallback int) int {
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return fallback
	}
	return min(n, maxTaskLogTail)
}

// resolveLogTargets resolves target against registered tasks using the same
// 4-tier matching order as `pm2 logs` and ProcessRegistry.FindByTarget.
//
// When target is "" or "all", taskKeys is nil so subscriptions match all
// current and future tasks. Otherwise found is false if no task matches.
func resolveLogTargets(tasks []process.ProcessInfo, target string) (matched []process.ProcessInfo, taskKeys []string, found bool) {
	if target == "" || target == "all" {
		return tasks, nil, true
	}

	nsOf := func(p process.ProcessInfo) string {
		if p.Namespace == "" {
			return process.DefaultNamespace
		}
		return p.Namespace
	}
	keyOf := func(p process.ProcessInfo) string {
		return nsOf(p) + ":" + p.Name
	}

	// 0. Exact "namespace:name" key match.
	for _, p := range tasks {
		if keyOf(p) == target {
			return []process.ProcessInfo{p}, []string{keyOf(p)}, true
		}
	}

	// 1. Numeric ID match.
	if id, err := strconv.Atoi(target); err == nil {
		for _, p := range tasks {
			if p.ID == id {
				return []process.ProcessInfo{p}, []string{keyOf(p)}, true
			}
		}
	}

	// 2. Plain name match across namespaces.
	for _, p := range tasks {
		if p.Name == target {
			matched = append(matched, p)
			taskKeys = append(taskKeys, keyOf(p))
		}
	}
	if len(matched) > 0 {
		return matched, taskKeys, true
	}

	// 3. Namespace match.
	for _, p := range tasks {
		if nsOf(p) == target {
			matched = append(matched, p)
			taskKeys = append(taskKeys, keyOf(p))
		}
	}
	if len(matched) > 0 {
		return matched, taskKeys, true
	}

	return nil, nil, false
}

func readTaskTailChunks(tasks []process.ProcessInfo, streamFilter string, limit int) []LogChunk {
	if limit <= 0 {
		return nil
	}
	var all []LogChunk
	for _, t := range tasks {
		ns := t.Namespace
		if ns == "" {
			ns = process.DefaultNamespace
		}
		taskKey := ns + ":" + t.Name
		status := string(t.Status)
		if (streamFilter == "" || streamFilter == "stdout") && t.LogFile != "" {
			all = append(all, readTailChunksFromFile(t.LogFile, taskKey, ns, t.Name, status, "stdout", limit)...)
		}
		if (streamFilter == "" || streamFilter == "stderr") && t.ErrorFile != "" {
			all = append(all, readTailChunksFromFile(t.ErrorFile, taskKey, ns, t.Name, status, "stderr", limit)...)
		}
	}
	if len(all) == 0 {
		return nil
	}
	slices.SortStableFunc(all, func(a, b LogChunk) int {
		return cmp.Compare(a.Date.UnixNano(), b.Date.UnixNano())
	})
	if len(all) > limit {
		all = all[len(all)-limit:]
	}
	return all
}

func readTailChunksFromFile(path, taskKey, ns, name, status, stream string, limit int) []LogChunk {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || info.Size() == 0 {
		return nil
	}

	offset := max(int64(0), info.Size()-maxTailReadBytes)
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return nil
		}
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxTailReadBytes))
	if err != nil || len(raw) == 0 {
		return nil
	}

	// If we seeked mid-line, drop the truncated leading fragment.
	if offset > 0 {
		if idx := bytes.IndexByte(raw, '\n'); idx >= 0 {
			raw = raw[idx+1:]
		} else {
			return nil
		}
	}

	trimmed := strings.TrimRight(string(raw), "\n")
	if trimmed == "" {
		return nil
	}
	lines := strings.Split(trimmed, "\n")
	if len(lines) > limit {
		lines = lines[len(lines)-limit:]
	}

	fallbackTime := info.ModTime()
	out := make([]LogChunk, 0, len(lines))
	for _, line := range lines {
		ts, msg := parseTimestampedLine(line, fallbackTime)
		out = append(out, LogChunk{
			Date:      ts,
			Task:      taskKey,
			Namespace: ns,
			Name:      name,
			Status:    status,
			Stream:    stream,
			Log:       msg + "\n",
		})
	}
	return out
}

func parseTimestampedLine(line string, fallback time.Time) (time.Time, string) {
	const prefixLen = len("[2006-01-02 15:04:05] ")
	if len(line) >= prefixLen && line[0] == '[' && line[20:22] == "] " {
		if parsed, err := time.ParseInLocation(logTimestampLayout, line[1:20], time.Local); err == nil {
			return parsed, strings.TrimSuffix(line[prefixLen:], "\r")
		}
	}
	return fallback, line
}

func writeReadyFrame(w io.Writer, format streamFormat, tasks []string) error {
	switch format {
	case formatSSE:
		payload, _ := json.Marshal(struct {
			Kind  string   `json:"kind"`
			Tasks []string `json:"tasks,omitempty"`
		}{Kind: "ready", Tasks: tasks})
		_, err := fmt.Fprintf(w, "event: ready\ndata: %s\n\n", payload)
		return err
	case formatNDJSON:
		payload, _ := json.Marshal(struct {
			Kind  string   `json:"kind"`
			Tasks []string `json:"tasks,omitempty"`
		}{Kind: "ready", Tasks: tasks})
		_, err := fmt.Fprintf(w, "%s\n", payload)
		return err
	default:
		return nil
	}
}

func writeChunkFrame(w io.Writer, format streamFormat, chunk LogChunk) error {
	switch format {
	case formatSSE:
		payload, err := json.Marshal(struct {
			Kind string `json:"kind"`
			LogChunk
		}{Kind: "log", LogChunk: chunk})
		if err != nil {
			return err
		}
		if chunk.Seq > 0 {
			if _, err := fmt.Fprintf(w, "id: %d\n", chunk.Seq); err != nil {
				return err
			}
		}
		_, err = fmt.Fprintf(w, "event: log\ndata: %s\n\n", payload)
		return err
	case formatNDJSON:
		payload, err := json.Marshal(struct {
			Kind string `json:"kind"`
			LogChunk
		}{Kind: "log", LogChunk: chunk})
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "%s\n", payload)
		return err
	case formatText:
		_, err := io.WriteString(w, chunk.Log)
		return err
	default:
		return nil
	}
}

func writeDroppedFrame(w io.Writer, format streamFormat, dropped uint64) error {
	switch format {
	case formatSSE:
		payload, _ := json.Marshal(struct {
			Kind    string `json:"kind"`
			Dropped uint64 `json:"dropped"`
		}{Kind: "dropped", Dropped: dropped})
		_, err := fmt.Fprintf(w, "event: dropped\ndata: %s\n\n", payload)
		return err
	case formatNDJSON:
		payload, _ := json.Marshal(struct {
			Kind    string `json:"kind"`
			Dropped uint64 `json:"dropped"`
		}{Kind: "dropped", Dropped: dropped})
		_, err := fmt.Fprintf(w, "%s\n", payload)
		return err
	default:
		return nil
	}
}

func writeHeartbeatFrame(w io.Writer, format streamFormat) error {
	switch format {
	case formatSSE:
		_, err := io.WriteString(w, ": heartbeat\n\n")
		return err
	case formatNDJSON:
		payload, _ := json.Marshal(struct {
			Kind string    `json:"kind"`
			Time time.Time `json:"time"`
		}{Kind: "heartbeat", Time: time.Now()})
		_, err := fmt.Fprintf(w, "%s\n", payload)
		return err
	default:
		return nil
	}
}
