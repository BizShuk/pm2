package network

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"os"
	"time"

	"github.com/bizshuk/pm2/model"
	"github.com/bizshuk/pm2/workflow"
)

// Handle reads one Request from conn, dispatches to the matching
// Manager method, and writes one Response. The connection is closed
// on return.
//
// CmdKill is special: it triggers os.Exit after the response is
// flushed, matching the original Server.handleConn behavior (the
// daemon exits once the kill request is acknowledged).
func Handle(conn net.Conn, m Manager) {
	defer conn.Close()

	var req model.Request
	if err := model.ReadJSON(conn, &req); err != nil {
		_ = model.WriteJSON(conn, model.Response{Error: err.Error()})
		return
	}

	if req.Command == model.CmdLogSubscribe {
		handleLogSubscribe(conn, req, m)
		return
	}

	resp := Dispatch(req, m)
	_ = model.WriteJSON(conn, resp)

	// Post-response hook: CmdKill schedules an os.Exit after the
	// reply is flushed. Only exit the local daemon when CmdKill targeted
	// the local daemon — killing a remote daemon must leave the local hub up.
	if req.Command == model.CmdKill && model.IsLocalTarget(req.Target) {
		go func() {
			time.Sleep(150 * time.Millisecond)
			slog.Info("daemon shutting down via kill command")
			os.Exit(0)
		}()
	}
}

func handleLogSubscribe(conn net.Conn, req model.Request, m Manager) {
	rc, ok := m.(RemoteCapable)
	if !ok {
		_ = model.WriteJSON(conn, model.Response{Error: "log streaming not supported"})
		return
	}
	var subReq model.LogSubscribeReq
	if len(req.Payload) > 0 {
		if err := json.Unmarshal(req.Payload, &subReq); err != nil {
			_ = model.WriteJSON(conn, model.Response{Error: "invalid log subscribe payload: " + err.Error()})
			return
		}
	}
	sub, err := rc.SubscribeLogs(req.Target, subReq)
	if err != nil {
		_ = model.WriteJSON(conn, model.Response{Error: err.Error()})
		return
	}
	defer sub.Close()

	if err := model.WriteJSON(conn, model.Response{OK: true}); err != nil {
		return
	}
	for chunk := range sub.Chunks() {
		if err := model.WriteJSON(conn, chunk); err != nil {
			return
		}
	}
}

// Dispatch is the per-command switch — exported so the remote TCP listener
// can reuse the exact same RPC dispatch logic as the local Unix socket.
func Dispatch(req model.Request, m Manager) model.Response {
	return dispatch(req, m)
}

// dispatch is the per-command switch — kept as a free function so the
// public Handle entry point is small and the dispatch logic is unit-
// testable in isolation.
func dispatch(req model.Request, m Manager) model.Response {
	// Hub management commands always execute locally regardless of Target.
	switch req.Command {
	case model.CmdRemoteConnect, model.CmdRemoteDisconnect, model.CmdRemoteList:
		return dispatchRemoteHub(req, m)
	}

	// Forward non-local requests through the remote hub.
	if !model.IsLocalTarget(req.Target) {
		rc, ok := m.(RemoteCapable)
		if !ok {
			return model.Response{Error: "remote forwarding not supported"}
		}
		resp, err := rc.Forward(req.Target, req)
		if err != nil {
			return model.Response{Error: err.Error()}
		}
		return resp
	}

	switch req.Command {
	case model.CmdPing:
		m.Ping()
		return model.Response{OK: true}

	case model.CmdStatus:
		info := m.Status()
		payload, _ := json.Marshal(info)
		return model.Response{OK: true, Payload: payload}

	case model.CmdStart:
		if req.App == nil {
			return model.Response{Error: "missing app config"}
		}
		infos, err := m.StartApp(req.App)
		if err != nil {
			return model.Response{Error: err.Error()}
		}
		payload, _ := json.Marshal(infos)
		return model.Response{OK: true, Payload: payload}

	case model.CmdStop:
		if err := m.StopByName(req.Name); err != nil {
			return model.Response{Error: err.Error()}
		}
		return model.Response{OK: true}

	case model.CmdRestart:
		if err := m.RestartByName(req.Name); err != nil {
			return model.Response{Error: err.Error()}
		}
		return model.Response{OK: true}

	case model.CmdPause:
		if err := m.PauseByName(req.Name); err != nil {
			return model.Response{Error: err.Error()}
		}
		return model.Response{OK: true}

	case model.CmdResume:
		if err := m.ResumeByName(req.Name); err != nil {
			return model.Response{Error: err.Error()}
		}
		return model.Response{OK: true}

	case model.CmdDelete:
		if err := m.DeleteByName(req.Name); err != nil {
			return model.Response{Error: err.Error()}
		}
		return model.Response{OK: true}

	case model.CmdList:
		infos := m.ListAll()
		payload, _ := json.Marshal(infos)
		return model.Response{OK: true, Payload: payload}

	case model.CmdSave:
		if err := m.Save(); err != nil {
			return model.Response{Error: err.Error()}
		}
		return model.Response{OK: true}

	case model.CmdResurrect:
		if err := m.Resurrect(); err != nil {
			return model.Response{Error: err.Error()}
		}
		return model.Response{OK: true}

	case model.CmdKill:
		// Gracefully stop every managed process; Handle's
		// post-response hook will schedule os.Exit.
		m.KillAll()
		return model.Response{OK: true}

	case model.CmdWorkflowRegister:
		if req.Workflow == nil {
			return model.Response{Error: "missing workflow payload"}
		}
		registered, warnings, err := m.RegisterWorkflows(req.Workflow.Configs, req.Workflow.ApplyPaused)
		if err != nil {
			return model.Response{Error: err.Error()}
		}
		result := model.RegisterResult{Registered: registered, Warnings: warnings}
		want := make(map[string]bool, len(registered))
		for _, key := range registered {
			want[key] = true
		}
		for _, st := range m.ListWorkflows() {
			if want[st.Key()] && st.Paused {
				result.Paused = append(result.Paused, st.Key())
			}
		}
		payload, _ := json.Marshal(result)
		return model.Response{OK: true, Payload: payload}

	case model.CmdWorkflowList:
		payload, _ := json.Marshal(m.ListWorkflows())
		return model.Response{OK: true, Payload: payload}

	case model.CmdWorkflowRun:
		if req.Workflow == nil {
			return model.Response{Error: "missing workflow payload"}
		}
		// With Wait set this holds the connection open for the whole
		// run, which can be hours. That is safe — Serve handles each
		// connection on its own goroutine and SendRequest's read is
		// already unbounded — but do not add a read deadline here, or
		// long workflows will be silently capped by it.
		run, err := m.RunWorkflow(req.Workflow.Ref, req.Workflow.Trigger(), req.Workflow.Wait, req.Workflow.Chain)
		if err != nil {
			return model.Response{Error: err.Error()}
		}
		payload, _ := json.Marshal(run)
		return model.Response{OK: true, Payload: payload}

	case model.CmdWorkflowDelete:
		if req.Workflow == nil {
			return model.Response{Error: "missing workflow payload"}
		}
		if err := m.DeleteWorkflow(req.Workflow.Ref); err != nil {
			return model.Response{Error: err.Error()}
		}
		return model.Response{OK: true}

	case model.CmdWorkflowRestart, model.CmdWorkflowRetry:
		if req.Workflow == nil {
			return model.Response{Error: "missing workflow payload"}
		}
		var run workflow.Run
		var err error
		switch {
		case req.Workflow.Stage != "" && req.Command == model.CmdWorkflowRetry:
			err = fmt.Errorf("retry acts on a whole workflow; restart the stage instead")
		case req.Workflow.Stage != "":
			run, err = m.RestartStage(req.Workflow.Ref, req.Workflow.Stage, req.Workflow.Wait, req.Workflow.Chain)
		case req.Command == model.CmdWorkflowRetry:
			run, err = m.RetryWorkflow(req.Workflow.Ref, req.Workflow.Wait, req.Workflow.Chain)
		default:
			run, err = m.RestartWorkflow(req.Workflow.Ref, req.Workflow.Wait, req.Workflow.Chain)
		}
		if err != nil {
			return model.Response{Error: err.Error()}
		}
		payload, _ := json.Marshal(run)
		return model.Response{OK: true, Payload: payload}

	case model.CmdWorkflowPause, model.CmdWorkflowResume:
		if req.Workflow == nil {
			return model.Response{Error: "missing workflow payload"}
		}
		pause := req.Command == model.CmdWorkflowPause
		var err error
		switch {
		case req.Workflow.Stage != "" && pause:
			err = m.PauseStage(req.Workflow.Ref, req.Workflow.Stage)
		case req.Workflow.Stage != "":
			err = m.ResumeStage(req.Workflow.Ref, req.Workflow.Stage)
		case pause:
			err = m.PauseWorkflow(req.Workflow.Ref)
		default:
			err = m.ResumeWorkflow(req.Workflow.Ref)
		}
		if err != nil {
			return model.Response{Error: err.Error()}
		}
		return model.Response{OK: true}

	case model.CmdWorkflowStop:
		if req.Workflow == nil {
			return model.Response{Error: "missing workflow payload"}
		}
		if err := m.StopWorkflowRun(req.Workflow.RunID); err != nil {
			return model.Response{Error: err.Error()}
		}
		return model.Response{OK: true}

	case model.CmdTaskRuns, model.CmdTaskLogs, model.CmdWorkflowRuns,
		model.CmdWorkflowRunInfo, model.CmdWorkflowStageLog:
		return dispatchInspection(req, m)

	default:
		return model.Response{Error: fmt.Sprintf("unknown command: %s", req.Command)}
	}
}

func dispatchRemoteHub(req model.Request, m Manager) model.Response {
	rc, ok := m.(RemoteCapable)
	if !ok {
		return model.Response{Error: "remote hub not supported"}
	}
	switch req.Command {
	case model.CmdRemoteConnect:
		var creq model.RemoteConnectReq
		if err := json.Unmarshal(req.Payload, &creq); err != nil {
			return model.Response{Error: "invalid remote_connect payload: " + err.Error()}
		}
		info, err := rc.ConnectRemote(creq)
		if err != nil {
			return model.Response{Error: err.Error()}
		}
		payload, _ := json.Marshal(info)
		return model.Response{OK: true, Payload: payload}

	case model.CmdRemoteDisconnect:
		var dreq model.RemoteDisconnectReq
		if err := json.Unmarshal(req.Payload, &dreq); err != nil {
			return model.Response{Error: "invalid remote_disconnect payload: " + err.Error()}
		}
		if err := rc.DisconnectRemote(dreq.Name); err != nil {
			return model.Response{Error: err.Error()}
		}
		return model.Response{OK: true}

	case model.CmdRemoteList:
		payload, _ := json.Marshal(rc.ListRemotes())
		return model.Response{OK: true, Payload: payload}
	}
	return model.Response{Error: fmt.Sprintf("unknown remote command: %s", req.Command)}
}

func dispatchInspection(req model.Request, m Manager) model.Response {
	rc, ok := m.(RemoteCapable)
	if !ok {
		return model.Response{Error: "inspection commands not supported"}
	}
	switch req.Command {
	case model.CmdTaskRuns:
		var q model.HistoryQueryReq
		if len(req.Payload) > 0 {
			_ = json.Unmarshal(req.Payload, &q)
		}
		records, err := rc.RecentTasks(q)
		if err != nil {
			return model.Response{Error: err.Error()}
		}
		payload, _ := json.Marshal(records)
		return model.Response{OK: true, Payload: payload}

	case model.CmdTaskLogs:
		var lreq model.TaskLogsReq
		if err := json.Unmarshal(req.Payload, &lreq); err != nil {
			return model.Response{Error: "invalid task_logs payload: " + err.Error()}
		}
		chunks, err := rc.TaskLogs(lreq)
		if err != nil {
			return model.Response{Error: err.Error()}
		}
		payload, _ := json.Marshal(chunks)
		return model.Response{OK: true, Payload: payload}

	case model.CmdWorkflowRuns:
		var q model.HistoryQueryReq
		if len(req.Payload) > 0 {
			_ = json.Unmarshal(req.Payload, &q)
		}
		records, err := rc.RecentWorkflows(q)
		if err != nil {
			return model.Response{Error: err.Error()}
		}
		payload, _ := json.Marshal(records)
		return model.Response{OK: true, Payload: payload}

	case model.CmdWorkflowRunInfo:
		rec, found, err := rc.WorkflowRunInfo(req.Name)
		if err != nil {
			return model.Response{Error: err.Error()}
		}
		if !found {
			return model.Response{Error: "not found"}
		}
		payload, _ := json.Marshal(rec)
		return model.Response{OK: true, Payload: payload}

	case model.CmdWorkflowStageLog:
		var sreq model.StageLogReq
		if err := json.Unmarshal(req.Payload, &sreq); err != nil {
			return model.Response{Error: "invalid stage_log payload: " + err.Error()}
		}
		text, err := rc.WorkflowStageLog(sreq)
		if err != nil {
			return model.Response{Error: err.Error()}
		}
		payload, _ := json.Marshal(text)
		return model.Response{OK: true, Payload: payload}
	}
	return model.Response{Error: fmt.Sprintf("unknown inspection command: %s", req.Command)}
}
