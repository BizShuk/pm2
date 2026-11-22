package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	cliruntime "github.com/bizshuk/pm2/cmd/runtime"
	"github.com/bizshuk/pm2/logfile"
	"github.com/bizshuk/pm2/model"
	"github.com/bizshuk/pm2/process"
)

func streamLogs(
	ctx context.Context,
	socket string,
	target string,
	stdout io.Writer,
	stderr io.Writer,
) error {
	if cliruntime.IsRemoteTarget() {
		return streamRemoteLogs(ctx, socket, cliruntime.TargetHost(), target, stdout, stderr)
	}
	applications, err := loadLogApplications(socket)
	if err != nil {
		return err
	}
	sources, err := logSources(applications, target)
	if err != nil {
		return err
	}
	entries, followErrors := logfile.Follow(ctx, sources)
	return writeLogStream(ctx, entries, followErrors, stdout, stderr)
}

func streamRemoteLogs(
	ctx context.Context,
	socket string,
	host string,
	target string,
	stdout io.Writer,
	stderr io.Writer,
) error {
	applications, err := model.ListProcessesFor(socket, host)
	if err != nil {
		return fmt.Errorf("list remote applications: %w", err)
	}
	matched := matchLogApplications(applications, target)
	if len(matched) == 0 {
		if target == "" || target == "all" {
			return errors.New("no managed applications to stream on " + host)
		}
		return fmt.Errorf("no managed application matches %q on %s", target, host)
	}
	var taskKeys []string
	if target != "" && target != "all" {
		for _, app := range matched {
			ns := app.Namespace
			if ns == "" {
				ns = process.DefaultNamespace
			}
			taskKeys = append(taskKeys, ns+":"+app.Name)
		}
	}

	chunks, errs, err := model.StreamLogs(ctx, socket, host, model.LogSubscribeReq{Tasks: taskKeys})
	if err != nil {
		return err
	}
	for chunks != nil || errs != nil {
		select {
		case <-ctx.Done():
			return nil
		case c, ok := <-chunks:
			if !ok {
				chunks = nil
				continue
			}
			out := stdout
			if c.Stream == "stderr" {
				out = stderr
			}
			ts := c.Date.Format("2006-01-02 15:04:05")
			line := strings.TrimRight(c.Log, "\r\n")
			if _, err := fmt.Fprintf(out, "[%s] %s | %s\n", ts, c.Name, line); err != nil {
				return err
			}
		case err, ok := <-errs:
			if !ok {
				errs = nil
				continue
			}
			return err
		}
	}
	return nil
}

func loadLogApplications(socket string) ([]process.ProcessInfo, error) {
	response, err := model.SendRequest(socket, model.Request{Command: model.CmdList})
	if err != nil {
		return nil, fmt.Errorf("list applications for log stream: %w", err)
	}
	if response == nil {
		return nil, errors.New("list applications for log stream: empty response")
	}
	if !response.OK {
		return nil, fmt.Errorf("list applications for log stream: %s", response.Error)
	}

	var applications []process.ProcessInfo
	if err := json.Unmarshal(response.Payload, &applications); err != nil {
		return nil, fmt.Errorf("decode applications for log stream: %w", err)
	}
	return applications, nil
}

func logSources(applications []process.ProcessInfo, target string) ([]logfile.Source, error) {
	matched := matchLogApplications(applications, target)
	if len(matched) == 0 {
		if target == "" || target == "all" {
			return nil, errors.New("no managed applications to stream")
		}
		return nil, fmt.Errorf("no managed application matches %q", target)
	}

	sources := make([]logfile.Source, 0, len(matched)*2)
	for _, application := range matched {
		if application.LogFile != "" {
			sources = append(sources, logfile.Source{
				AppName: application.Name,
				Path:    application.LogFile,
				Stream:  logfile.StreamStdout,
			})
		}
		if application.ErrorFile != "" {
			sources = append(sources, logfile.Source{
				AppName: application.Name,
				Path:    application.ErrorFile,
				Stream:  logfile.StreamStderr,
			})
		}
	}
	if len(sources) == 0 {
		return nil, fmt.Errorf("matched application %q has no configured log paths", target)
	}
	return sources, nil
}

func matchLogApplications(
	applications []process.ProcessInfo,
	target string,
) []process.ProcessInfo {
	if target == "" || target == "all" {
		return applications
	}

	for _, application := range applications {
		namespace := application.Namespace
		if namespace == "" {
			namespace = process.DefaultNamespace
		}
		if namespace+":"+application.Name == target {
			return []process.ProcessInfo{application}
		}
	}

	if id, err := strconv.Atoi(target); err == nil {
		for _, application := range applications {
			if application.ID == id {
				return []process.ProcessInfo{application}
			}
		}
	}

	matched := make([]process.ProcessInfo, 0)
	for _, application := range applications {
		if application.Name == target {
			matched = append(matched, application)
		}
	}
	if len(matched) > 0 {
		return matched
	}

	for _, application := range applications {
		namespace := application.Namespace
		if namespace == "" {
			namespace = process.DefaultNamespace
		}
		if namespace == target {
			matched = append(matched, application)
		}
	}
	return matched
}

func writeLogStream(
	ctx context.Context,
	entries <-chan logfile.Entry,
	followErrors <-chan error,
	stdout io.Writer,
	stderr io.Writer,
) error {
	for entries != nil || followErrors != nil {
		select {
		case <-ctx.Done():
			return nil
		case entry, ok := <-entries:
			if !ok {
				entries = nil
				continue
			}
			output := stdout
			if entry.Stream == logfile.StreamStderr {
				output = stderr
			}
			if _, err := fmt.Fprintln(output, entry.String()); err != nil {
				return fmt.Errorf("write %s log stream: %w", entry.Stream, err)
			}
		case err, ok := <-followErrors:
			if !ok {
				followErrors = nil
				continue
			}
			return err
		}
	}
	return nil
}
