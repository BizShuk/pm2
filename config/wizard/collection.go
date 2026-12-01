package wizard

import (
	"bufio"
	"fmt"
	"io"

	"github.com/bizshuk/pm2/process"
	"github.com/bizshuk/pm2/workflow"
)

func collectAnswers(input io.Reader, output io.Writer) (Ecosystem, error) {
	reader, ok := input.(*bufio.Reader)
	if !ok {
		reader = bufio.NewReader(input)
	}

	var doc Ecosystem
	apps, err := collectApps(reader, output)
	if err != nil {
		return doc, err
	}
	doc.Apps = apps

	// Tasks with subtasks are collected after the script tasks, in the
	// same order `pm2 apply` registers them.
	doc.Workflows, err = collectWorkflows(reader, output)
	if err != nil {
		return doc, err
	}
	return doc, nil
}

func collectApps(reader *bufio.Reader, output io.Writer) ([]process.AppConfig, error) {
	apps := make([]process.AppConfig, 0, 1)
	for number := 1; number <= maxApps; number++ {
		fmt.Fprintf(output, "\n=== App #%d ===\n", number)
		app, err := askOneApp(reader, output)
		if err != nil {
			return nil, err
		}
		app.Normalize("")
		apps = append(apps, app)
		writeAppSummary(output, number, app)

		if number == maxApps {
			fmt.Fprintf(output, "(reached max of %d apps; stopping)\n", maxApps)
			break
		}
		more, err := promptYesNo(reader, output, "Add another app?", false)
		if err != nil {
			return nil, err
		}
		if !more {
			break
		}
	}
	return apps, nil
}

func collectWorkflows(reader *bufio.Reader, output io.Writer) ([]workflow.Config, error) {
	fmt.Fprintln(output, "\nA task with subtasks runs them in order, each once, and stops a branch at its first failure.")
	add, err := promptYesNo(reader, output, "Add a task with subtasks?", false)
	if err != nil || !add {
		return nil, err
	}

	workflows := make([]workflow.Config, 0, 1)
	for number := 1; number <= maxWorkflows; number++ {
		fmt.Fprintf(output, "\n=== Task with subtasks #%d ===\n", number)
		wf, err := askOneWorkflow(reader, output)
		if err != nil {
			return nil, err
		}
		workflows = append(workflows, wf)
		writeWorkflowSummary(output, number, wf)

		if number == maxWorkflows {
			fmt.Fprintf(output, "(reached max of %d tasks with subtasks; stopping)\n", maxWorkflows)
			break
		}
		more, err := promptYesNo(reader, output, "Add another task with subtasks?", false)
		if err != nil {
			return nil, err
		}
		if !more {
			break
		}
	}
	return workflows, nil
}

func writeAppSummary(output io.Writer, number int, app process.AppConfig) {
	fmt.Fprintf(
		output,
		"  -> app #%d: name=%s script=%s instances=%d namespace=%s watch=%t cron=%q cron_restart=%q max_restarts=%d optional=%t\n",
		number,
		app.Name,
		app.Script,
		app.Instances,
		app.Namespace,
		app.Watch,
		app.Cron,
		app.CronRestart,
		app.MaxRestarts,
		app.Optional,
	)
}

func writeWorkflowSummary(output io.Writer, number int, wf workflow.Config) {
	namespace := wf.Namespace
	if namespace == "" {
		namespace = workflow.DefaultNamespace
	}
	fmt.Fprintf(
		output,
		"  -> task #%d: key=%s:%s subtasks=%d cron=%q timeout=%q\n",
		number, namespace, wf.Name, len(wf.Stages), wf.Cron, wf.Timeout,
	)
	for i, st := range wf.Stages {
		fmt.Fprintf(output, "     subtask %d: name=%s script=%q\n", i+1, st.Name, st.Script)
	}
}
