package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/bizshuk/pm2/daemon/logstream"
	"github.com/bizshuk/pm2/daemon/remote"
	"github.com/bizshuk/pm2/daemon/web"
	"github.com/bizshuk/pm2/daemon/wfengine"
	"github.com/bizshuk/pm2/model"
	"github.com/bizshuk/pm2/process"
	"github.com/bizshuk/pm2/runhistory"
	"github.com/bizshuk/pm2/workflow"
)

// This file adapts ProcessManager to web.Backend. The conversion lives
// here, on the daemon side of the interface, so daemon/web can compile
// and be tested without importing the workflow package at all.

// ListTasks satisfies web.Backend.
func (pm *ProcessManager) ListTasks() []process.ProcessInfo { return pm.ListAll() }

// TaskStatus returns the current status string of taskKey, or "".
func (pm *ProcessManager) TaskStatus(taskKey string) string {
	if info, ok := pm.reg.SnapshotOne(taskKey); ok {
		return string(info.Status)
	}
	return ""
}

// DaemonStatus satisfies web.Backend.
func (pm *ProcessManager) DaemonStatus() process.DaemonInfo { return pm.Status() }

// WebWorkflows converts the domain type into the web projection. It
// cannot be called ListWorkflows: network.Manager already claims that
// name for the domain shape, and the two interfaces genuinely want
// different things — one returns workflow.Status, the other a view with
// no secrets in it.
func (pm *ProcessManager) WebWorkflows() []web.WorkflowSummary {
	list := pm.workflows.List()
	out := make([]web.WorkflowSummary, 0, len(list))
	for _, st := range list {
		stages := make([]string, 0, len(st.Stages))
		for _, stage := range st.Stages {
			stages = append(stages, stage.Name)
		}
		out = append(out, web.WorkflowSummary{
			Key: st.Key(), Namespace: st.Namespace, Name: st.Name,
			Cron: st.Cron, Stages: stages,
			Running: st.Running, RunID: st.RunID,
			LastStatus: string(st.LastStatus), LastRunAt: st.LastRunAt,
		})
	}
	return out
}

// WebActiveRuns projects the runs in flight.
func (pm *ProcessManager) WebActiveRuns() []web.RunSummary {
	runs := pm.workflows.LiveRuns()
	out := make([]web.RunSummary, 0, len(runs))
	for _, run := range runs {
		out = append(out, web.RunSummary{
			RunID: run.ID, Workflow: run.Key(), Trigger: run.Trigger,
			Stage: run.CurrentStage(), StartedAt: run.StartedAt, Running: true,
		})
	}
	return out
}

// WebTriggerWorkflow starts a run and returns as soon as it is claimed.
// The webhook must not hold a connection open for the length of a run.
func (pm *ProcessManager) WebTriggerWorkflow(name, trigger string) (web.RunSummary, error) {
	run, err := pm.workflows.Run(name, trigger, false)
	if err != nil {
		return web.RunSummary{}, err
	}
	return web.RunSummary{
		RunID: run.ID, Workflow: run.Key(), Trigger: run.Trigger,
		StartedAt: run.StartedAt, Running: true,
	}, nil
}

// webBackend adapts ProcessManager's method names to web.Backend's.
// A thin named type rather than renaming the Manager methods: the two
// interfaces genuinely want different things from ListWorkflows — one
// returns the domain type, the other a projection with no secrets in it.
type webBackend struct{ pm *ProcessManager }

func (b webBackend) ListTasks() []process.ProcessInfo { return b.pm.ListTasks() }
func (b webBackend) TaskStatus(taskKey string) string {
	if info, ok := b.pm.reg.SnapshotOne(taskKey); ok {
		return string(info.Status)
	}
	return ""
}
func (b webBackend) DaemonStatus() process.DaemonInfo     { return b.pm.DaemonStatus() }
func (b webBackend) ListWorkflows() []web.WorkflowSummary { return b.pm.WebWorkflows() }
func (b webBackend) ActiveRuns() []web.RunSummary         { return b.pm.WebActiveRuns() }

func (b webBackend) TriggerWorkflow(name, trigger string) (web.RunSummary, error) {
	return b.pm.WebTriggerWorkflow(name, trigger)
}

func (b webBackend) SubscribeLogs(tasks []string, stream string) web.LogSubscription {
	var taskSet map[string]struct{}
	if len(tasks) > 0 {
		taskSet = make(map[string]struct{}, len(tasks))
		for _, t := range tasks {
			taskSet[t] = struct{}{}
		}
	}
	sub := b.pm.logs.Subscribe(logstream.Filter{
		Tasks:  taskSet,
		Stream: logstream.Stream(stream),
	}, 0)
	return newWebLogSub(sub)
}

type webLogSub struct {
	sub *logstream.Subscription
	ch  chan web.LogChunk
}

func newWebLogSub(sub *logstream.Subscription) *webLogSub {
	out := make(chan web.LogChunk, 256)
	go func() {
		defer close(out)
		for chunk := range sub.C {
			out <- web.LogChunk{
				Seq:       chunk.Seq,
				Date:      chunk.Time,
				Task:      chunk.Task,
				Namespace: chunk.Namespace,
				Name:      chunk.Name,
				Stream:    string(chunk.Stream),
				Log:       chunk.Data,
			}
		}
	}()
	return &webLogSub{sub: sub, ch: out}
}

func (s *webLogSub) Chunks() <-chan web.LogChunk { return s.ch }
func (s *webLogSub) TakeDropped() uint64         { return s.sub.TakeDropped() }
func (s *webLogSub) Close()                      { s.sub.Close() }

// ListHosts satisfies web.HostResolver: returns "local" first, followed by
// every configured remote daemon.
func (b webBackend) ListHosts() []web.HostSummary {
	localStatus := b.pm.Status()
	out := []web.HostSummary{{
		Name:         model.LocalHostName,
		Hostname:     localStatus.Hostname,
		Local:        true,
		Connected:    true,
		Version:      localStatus.Version,
		ProcessCount: localStatus.ProcessCount,
	}}
	for _, r := range b.pm.ListRemotes() {
		out = append(out, web.HostSummary{
			Name:         r.Name,
			Hostname:     r.Hostname,
			Addr:         r.Addr,
			Connected:    r.Connected,
			Version:      r.Version,
			ProcessCount: r.ProcessCount,
			LastError:    r.LastError,
			ConnectedAt:  r.ConnectedAt,
		})
	}
	return out
}

// ResolveHost satisfies web.HostResolver.
func (b webBackend) ResolveHost(host string) (web.Backend, web.HistoryReader, error) {
	if b.pm.remoteHub == nil || !b.pm.remoteHub.Has(host) {
		return nil, nil, fmt.Errorf("%w: %s", web.ErrHostNotFound, host)
	}
	for _, r := range b.pm.ListRemotes() {
		if r.Name == host && !r.Connected {
			return nil, nil, fmt.Errorf("%w: %s", web.ErrHostOffline, host)
		}
	}
	rb := remoteWebBackend{pm: b.pm, host: host}
	return rb, rb, nil
}

// remoteWebBackend adapts a remote peer in ProcessManager.remoteHub to
// web.Backend, web.HistoryReader, web.TaskLogTailReader, and web.StageLogReader.
type remoteWebBackend struct {
	pm   *ProcessManager
	host string
}

func (r remoteWebBackend) forward(req model.Request) (model.Response, error) {
	resp, err := r.pm.Forward(r.host, req)
	if err != nil {
		return model.Response{}, err
	}
	if !resp.OK {
		return resp, errors.New(resp.Error)
	}
	return resp, nil
}

func (r remoteWebBackend) ListTasks() []process.ProcessInfo {
	resp, err := r.forward(model.Request{Command: model.CmdList})
	if err != nil {
		return nil
	}
	var infos []process.ProcessInfo
	_ = json.Unmarshal(resp.Payload, &infos)
	return infos
}

func (r remoteWebBackend) TaskStatus(taskKey string) string {
	for _, info := range r.ListTasks() {
		ns := info.Namespace
		if ns == "" {
			ns = process.DefaultNamespace
		}
		if ns+":"+info.Name == taskKey {
			return string(info.Status)
		}
	}
	return ""
}

func (r remoteWebBackend) DaemonStatus() process.DaemonInfo {
	resp, err := r.forward(model.Request{Command: model.CmdStatus})
	if err != nil {
		return process.DaemonInfo{Hostname: r.host}
	}
	var info process.DaemonInfo
	_ = json.Unmarshal(resp.Payload, &info)
	return info
}

func (r remoteWebBackend) ListWorkflows() []web.WorkflowSummary {
	resp, err := r.forward(model.Request{Command: model.CmdWorkflowList})
	if err != nil {
		return nil
	}
	var list []workflow.Status
	if err := json.Unmarshal(resp.Payload, &list); err != nil {
		return nil
	}
	out := make([]web.WorkflowSummary, 0, len(list))
	for _, st := range list {
		stages := make([]string, 0, len(st.Stages))
		for _, stage := range st.Stages {
			stages = append(stages, stage.Name)
		}
		out = append(out, web.WorkflowSummary{
			Key: st.Key(), Namespace: st.Namespace, Name: st.Name,
			Cron: st.Cron, Stages: stages,
			Running: st.Running, RunID: st.RunID,
			LastStatus: string(st.LastStatus), LastRunAt: st.LastRunAt,
		})
	}
	return out
}

func (r remoteWebBackend) ActiveRuns() []web.RunSummary {
	list := r.ListWorkflows()
	var out []web.RunSummary
	for _, wf := range list {
		if wf.Running {
			out = append(out, web.RunSummary{
				RunID:     wf.RunID,
				Workflow:  wf.Key,
				StartedAt: wf.LastRunAt,
				Running:   true,
			})
		}
	}
	return out
}

func (r remoteWebBackend) TriggerWorkflow(name, trigger string) (web.RunSummary, error) {
	resp, err := r.forward(model.Request{
		Command:  model.CmdWorkflowRun,
		Workflow: &model.WorkflowReq{Ref: name, Wait: false},
	})
	if err != nil {
		msg := err.Error()
		switch {
		case strings.Contains(msg, "in progress") || strings.Contains(msg, "already running"):
			return web.RunSummary{}, wfengine.ErrRunInProgress
		case strings.Contains(msg, "unknown workflow") || strings.Contains(msg, "not found"):
			return web.RunSummary{}, wfengine.ErrUnknownWorkflow
		case strings.Contains(msg, "too many"):
			return web.RunSummary{}, wfengine.ErrTooManyRuns
		}
		return web.RunSummary{}, err
	}
	var run workflow.Run
	if err := json.Unmarshal(resp.Payload, &run); err != nil {
		return web.RunSummary{}, err
	}
	return web.RunSummary{
		RunID:     run.ID,
		Workflow:  run.Key(),
		Trigger:   run.Trigger,
		StartedAt: run.StartedAt,
		Running:   true,
	}, nil
}

func (r remoteWebBackend) SubscribeLogs(tasks []string, stream string) web.LogSubscription {
	sub, err := r.pm.SubscribeLogs(r.host, model.LogSubscribeReq{
		Tasks:  tasks,
		Stream: stream,
	})
	if err != nil {
		closed := make(chan web.LogChunk)
		close(closed)
		return closedWebLogSub{ch: closed}
	}
	return newRemoteWebLogSub(sub)
}

func (r remoteWebBackend) ReadTaskLogs(target, stream string, tail int) ([]web.LogChunk, error) {
	payload, _ := json.Marshal(model.TaskLogsReq{Target: target, Stream: stream, Tail: tail})
	resp, err := r.forward(model.Request{Command: model.CmdTaskLogs, Payload: payload})
	if err != nil {
		return nil, err
	}
	var raw []model.LogChunk
	if err := json.Unmarshal(resp.Payload, &raw); err != nil {
		return nil, err
	}
	out := make([]web.LogChunk, 0, len(raw))
	for _, c := range raw {
		out = append(out, toWebLogChunk(c))
	}
	return out, nil
}

func (r remoteWebBackend) RecentTasks(q runhistory.Query) ([]runhistory.TaskRecord, error) {
	payload, _ := json.Marshal(model.HistoryQueryReq{Name: q.Name, Status: string(q.Status), Limit: q.Limit})
	resp, err := r.forward(model.Request{Command: model.CmdTaskRuns, Payload: payload})
	if err != nil {
		return nil, err
	}
	var out []runhistory.TaskRecord
	if err := json.Unmarshal(resp.Payload, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (r remoteWebBackend) RecentWorkflows(q runhistory.Query) ([]runhistory.WorkflowRecord, error) {
	payload, _ := json.Marshal(model.HistoryQueryReq{Name: q.Name, Status: string(q.Status), Limit: q.Limit})
	resp, err := r.forward(model.Request{Command: model.CmdWorkflowRuns, Payload: payload})
	if err != nil {
		return nil, err
	}
	var out []runhistory.WorkflowRecord
	if err := json.Unmarshal(resp.Payload, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (r remoteWebBackend) WorkflowRun(id string) (runhistory.WorkflowRecord, bool, error) {
	resp, err := r.forward(model.Request{Command: model.CmdWorkflowRunInfo, Name: id})
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			return runhistory.WorkflowRecord{}, false, nil
		}
		return runhistory.WorkflowRecord{}, false, err
	}
	var rec runhistory.WorkflowRecord
	if err := json.Unmarshal(resp.Payload, &rec); err != nil {
		return runhistory.WorkflowRecord{}, false, err
	}
	return rec, true, nil
}

func (r remoteWebBackend) StageLogPath(_, _, _ string) string { return "" }

func (r remoteWebBackend) ReadStageLog(runID, stage string, tail int) ([]byte, error) {
	payload, _ := json.Marshal(model.StageLogReq{RunID: runID, Stage: stage, Tail: tail})
	resp, err := r.forward(model.Request{Command: model.CmdWorkflowStageLog, Payload: payload})
	if err != nil {
		return nil, err
	}
	var text string
	if err := json.Unmarshal(resp.Payload, &text); err != nil {
		return nil, err
	}
	return []byte(text), nil
}

type remoteWebLogSub struct {
	sub remote.LogStream
	ch  chan web.LogChunk
}

func newRemoteWebLogSub(sub remote.LogStream) *remoteWebLogSub {
	out := make(chan web.LogChunk, 256)
	go func() {
		defer close(out)
		for c := range sub.Chunks() {
			out <- toWebLogChunk(c)
		}
	}()
	return &remoteWebLogSub{sub: sub, ch: out}
}

func (s *remoteWebLogSub) Chunks() <-chan web.LogChunk { return s.ch }
func (s *remoteWebLogSub) TakeDropped() uint64         { return s.sub.TakeDropped() }
func (s *remoteWebLogSub) Close()                      { s.sub.Close() }

type closedWebLogSub struct{ ch chan web.LogChunk }

func (s closedWebLogSub) Chunks() <-chan web.LogChunk { return s.ch }
func (s closedWebLogSub) TakeDropped() uint64         { return 0 }
func (s closedWebLogSub) Close()                      {}

func toWebLogChunk(c model.LogChunk) web.LogChunk {
	return web.LogChunk{
		Seq:       c.Seq,
		Date:      c.Date,
		Task:      c.Task,
		Namespace: c.Namespace,
		Name:      c.Name,
		Status:    c.Status,
		Stream:    c.Stream,
		Log:       c.Log,
	}
}

var (
	_ web.Backend           = webBackend{}
	_ web.HostResolver      = webBackend{}
	_ web.Backend           = remoteWebBackend{}
	_ web.HistoryReader     = remoteWebBackend{}
	_ web.TaskLogTailReader = remoteWebBackend{}
	_ web.StageLogReader    = remoteWebBackend{}
)
