package runhistory

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	// DefaultLimit bounds a query that did not ask for one.
	DefaultLimit = 100

	// maxScanBytes caps how much of a single day file is read. A journal
	// that has grown past this is read from its tail, which is the half a
	// newest-first query wants anyway.
	maxScanBytes = 32 << 20
)

// Query selects records from a journal. The zero value means "the most
// recent DefaultLimit records of any name and status".
type Query struct {
	// Name matches a task's "ns:name" or bare name, or a workflow's
	// "namespace:name" or bare name. Empty matches everything.
	Name   string
	Status Status
	Limit  int
}

func (q Query) limit() int {
	if q.Limit <= 0 {
		return DefaultLimit
	}
	return q.Limit
}

// RecentTasks returns finished task records, newest first.
func (s *Store) RecentTasks(q Query) ([]TaskRecord, error) {
	return scan(TasksDir(s.root), q.limit(), func(r TaskRecord) bool {
		return matchName(q.Name, r.Namespace, r.Name) && matchStatus(q.Status, r.Status)
	})
}

// RecentWorkflows returns finished runs of tasks with subtasks, newest
// first, each with its subtask lines folded back into Stages.
func (s *Store) RecentWorkflows(q Query) ([]WorkflowRecord, error) {
	keep := func(r WorkflowRecord) bool {
		return matchName(q.Name, r.Namespace, r.Name) && matchStatus(q.Status, r.Status)
	}
	var out []WorkflowRecord
	for _, path := range dayFiles(WorkflowsDir(s.root)) {
		recs, err := scanWorkflowFile(path, q.limit()-len(out), keep)
		if err != nil {
			return out, err
		}
		out = append(out, recs...)
		if len(out) >= q.limit() {
			break
		}
	}
	return out, nil
}

// WorkflowRun looks up one run by ID. A run ID carries its own date and
// every line of a run is written to that day's file, so the ordinary
// case opens exactly one file; an identifier from some other source
// falls back to scanning the directory.
func (s *Store) WorkflowRun(runID string) (WorkflowRecord, bool, error) {
	keep := func(r WorkflowRecord) bool { return r.RunID == runID }
	dir := WorkflowsDir(s.root)

	if day, ok := dayOfRunID(runID); ok {
		recs, err := scanWorkflowFile(filepath.Join(dir, day+".jsonl"), 1, keep)
		if err != nil {
			return WorkflowRecord{}, false, err
		}
		if len(recs) > 0 {
			return recs[0], true, nil
		}
	}
	for _, path := range dayFiles(dir) {
		recs, err := scanWorkflowFile(path, 1, keep)
		if err != nil {
			return WorkflowRecord{}, false, err
		}
		if len(recs) > 0 {
			return recs[0], true, nil
		}
	}
	return WorkflowRecord{}, false, nil
}

// scanWorkflowFile reads one day file and returns up to limit matching
// summaries, newest first, each carrying the subtask lines of its run in
// flattened order.
func scanWorkflowFile(path string, limit int, keep func(WorkflowRecord) bool) ([]WorkflowRecord, error) {
	if limit <= 0 {
		return nil, nil
	}
	data, err := readTail(path, maxScanBytes)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var (
		summaries []WorkflowRecord
		stages    = map[string][]StageRecord{}
	)
	for _, raw := range bytes.Split(data, []byte{'\n'}) {
		line := bytes.TrimSpace(raw)
		if len(line) == 0 {
			continue
		}
		var head struct {
			Kind string `json:"kind"`
		}
		if err := json.Unmarshal(line, &head); err != nil {
			continue
		}
		switch head.Kind {
		case KindSubtask:
			var st subtaskLine
			if err := json.Unmarshal(line, &st); err == nil {
				stages[st.RunID] = append(stages[st.RunID], st.StageRecord)
			}
		case KindWorkflow:
			var rec WorkflowRecord
			if err := json.Unmarshal(line, &rec); err == nil {
				summaries = append(summaries, rec)
			}
		}
	}

	out := make([]WorkflowRecord, 0, limit)
	for i := len(summaries) - 1; i >= 0 && len(out) < limit; i-- {
		rec := summaries[i]
		if !keep(rec) {
			continue
		}
		rec.Stages = foldStages(stages[rec.RunID])
		out = append(out, rec)
	}
	return out, nil
}

// foldStages orders a run's subtask lines by flattened index. A subtask
// written twice keeps its last line.
func foldStages(lines []StageRecord) []StageRecord {
	byIndex := make(map[int]StageRecord, len(lines))
	for _, st := range lines {
		byIndex[st.Index] = st
	}
	out := make([]StageRecord, 0, len(byIndex))
	for _, st := range byIndex {
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Index < out[j].Index })
	return out
}

// StageLogPath names the file a subtask's output was written to.
func (s *Store) StageLogPath(workflow, runID, stage string) string {
	return filepath.Join(WorkflowLogsDir(s.root), stageLogName(workflow, runID, stage))
}

// RunLogPath names the file a workflow run's own log was written to.
func (s *Store) RunLogPath(workflow, runID string) string {
	return filepath.Join(WorkflowLogsDir(s.root), RunLogName(workflow, runID))
}

// StageLogName builds the basename stored in StageRecord.Log.
func StageLogName(workflow, runID, stage string) string {
	return stageLogName(workflow, runID, stage)
}

// RunLogName builds the basename of a workflow run's own log: the run's
// lifecycle events, and every stage's output prefixed with its stage
// name, in the order they happened. Stored in WorkflowRecord.Log. It
// cannot collide with a stage log, which always has one more component.
func RunLogName(workflow, runID string) string {
	return safeComponent(workflow) + "." + runID + ".log"
}

// stageLogName joins a subtask's path components with "." — "test/unit"
// becomes "test.unit" — so a nested subtask's log stays a flat file in
// the workflow log directory.
func stageLogName(workflow, runID, stage string) string {
	parts := strings.Split(stage, "/")
	for i, p := range parts {
		parts[i] = safeComponent(p)
	}
	return safeComponent(workflow) + "." + runID + "." + strings.Join(parts, ".") + ".log"
}

// safeComponent keeps a user-supplied name from steering a path out of
// the directory pm2 owns — the same reason process.TaskLogPath
// normalizes a task name.
func safeComponent(s string) string {
	s = strings.ToLower(s)
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteRune('-')
		}
	}
	if b.Len() == 0 {
		return "unnamed"
	}
	return b.String()
}

func matchName(want, namespace, name string) bool {
	if want == "" {
		return true
	}
	return want == name || want == namespace+":"+name
}

func matchStatus(want, got Status) bool { return want == "" || want == got }

// scan walks a journal directory newest-first and returns up to limit
// matching records.
func scan[T any](dir string, limit int, keep func(T) bool) ([]T, error) {
	var out []T
	for _, path := range dayFiles(dir) {
		recs, err := scanFile(path, limit-len(out), keep)
		if err != nil {
			return out, err
		}
		out = append(out, recs...)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// scanFile reads one day file and returns up to limit matching records,
// newest first.
//
// A malformed line is skipped, never fatal: a truncated final line is
// the ordinary shape of a journal whose writer was killed, and one bad
// byte must not make the whole history unreadable.
func scanFile[T any](path string, limit int, keep func(T) bool) ([]T, error) {
	if limit <= 0 {
		return nil, nil
	}
	data, err := readTail(path, maxScanBytes)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	lines := bytes.Split(data, []byte{'\n'})
	out := make([]T, 0, limit)
	for i := len(lines) - 1; i >= 0 && len(out) < limit; i-- {
		line := bytes.TrimSpace(lines[i])
		if len(line) == 0 {
			continue
		}
		var rec T
		if err := json.Unmarshal(line, &rec); err != nil {
			continue
		}
		if keep(rec) {
			out = append(out, rec)
		}
	}
	return out, nil
}

// readTail returns the last max bytes of path, starting at a line
// boundary so a partially-read record is dropped rather than parsed.
func readTail(path string, max int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() <= max {
		return io.ReadAll(f)
	}
	if _, err := f.Seek(info.Size()-max, io.SeekStart); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	if i := bytes.IndexByte(data, '\n'); i >= 0 {
		data = data[i+1:]
	}
	return data, nil
}
