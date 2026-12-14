package wizard

import (
	"bufio"
	"fmt"
	"io"
	"strings"

	"github.com/bizshuk/pm2/process"
	"github.com/bizshuk/pm2/workflow"
)

// askOneWorkflow collects one task with subtasks: the top-level fields
// that apply to it, then its subtasks. The wizard asks for script
// subtasks in declaration order; nesting a group, or a depends_on other
// than "the previous one", is an edit to the written file.
func askOneWorkflow(reader *bufio.Reader, output io.Writer) (workflow.Config, error) {
	var wf workflow.Config

	namespace, err := promptLine(reader, output, "Namespace", workflow.DefaultNamespace)
	if err != nil {
		return wf, err
	}
	wf.Namespace = strings.TrimSpace(namespace)

	project, err := promptLine(reader, output, "Project", defaultProject)
	if err != nil {
		return wf, err
	}
	if strings.TrimSpace(project) == "" {
		project = defaultProject
	}
	purpose, err := promptLine(reader, output, "Purpose", defaultWorkflowName)
	if err != nil {
		return wf, err
	}
	if strings.TrimSpace(purpose) == "" {
		purpose = defaultWorkflowName
	}

	cron, err := promptLine(reader, output, "Cron schedule ("+cronOptionPrompt+")", "")
	if err != nil {
		return wf, err
	}
	wf.Cron = resolveCronSchedule(cron)

	wf.Timeout, err = promptDuration(reader, output, "Timeout (e.g. 30m; blank = no limit)")
	if err != nil {
		return wf, err
	}

	cwd, err := promptLine(reader, output, "CWD (blank = ecosystem file directory)", "")
	if err != nil {
		return wf, err
	}
	wf.CWD = strings.TrimSpace(cwd)

	wf.Watch, err = promptYesNo(reader, output, "Watch mode (restart when a subtask script file changes)?", false)
	if err != nil {
		return wf, err
	}

	wf.Env, err = promptEnvVars(reader, output)
	if err != nil {
		return wf, err
	}

	optionalChoice, err := promptChoice(reader, output, "Optional", optionalOptions, 1)
	if err != nil {
		return wf, err
	}
	wf.Optional = optionalChoice == 1

	// The name follows the task naming rule, its frequency read from the
	// schedule exactly as a script task's is.
	wf.Name = formatWizardName(strings.TrimSpace(project), strings.TrimSpace(purpose), process.AppConfig{Cron: wf.Cron, Optional: wf.Optional})

	wf.Stages, err = collectStages(reader, output)
	if err != nil {
		return wf, err
	}
	return wf, nil
}

func collectStages(reader *bufio.Reader, output io.Writer) ([]workflow.Stage, error) {
	stages := make([]workflow.Stage, 0, 1)
	for number := 1; number <= maxStages; number++ {
		fmt.Fprintf(output, "\n  --- Subtask #%d ---\n", number)
		stage, err := askOneStage(reader, output, number)
		if err != nil {
			return nil, err
		}
		stages = append(stages, stage)

		if number == maxStages {
			fmt.Fprintf(output, "(reached max of %d subtasks; stopping)\n", maxStages)
			break
		}
		more, err := promptYesNo(reader, output, "Add another subtask?", false)
		if err != nil {
			return nil, err
		}
		if !more {
			break
		}
	}
	return stages, nil
}

// askOneStage collects one script subtask. A subtask has no schedule
// and no supervision fields, so none are asked.
func askOneStage(reader *bufio.Reader, output io.Writer, number int) (workflow.Stage, error) {
	var stage workflow.Stage

	name, err := promptLine(reader, output, "Subtask name", fmt.Sprintf("subtask-%d", number))
	if err != nil {
		return stage, err
	}
	stage.Name = strings.TrimSpace(name)

	// A subtask with no script is not a subtask, so the loop refuses an
	// empty answer rather than deferring to Validate and discarding every
	// other answer already given.
	stage.Script, err = promptRequiredLine(reader, output, "Script")
	if err != nil {
		return stage, err
	}

	args, err := promptLine(reader, output, "Args (space-separated)", "")
	if err != nil {
		return stage, err
	}
	stage.Args = strings.Fields(args)

	stage.Env, err = promptEnvVars(reader, output)
	if err != nil {
		return stage, err
	}

	cwd, err := promptLine(reader, output, "Subtask CWD (blank = task cwd)", "")
	if err != nil {
		return stage, err
	}
	stage.CWD = strings.TrimSpace(cwd)

	stage.Timeout, err = promptDuration(reader, output, "Subtask timeout (blank = task timeout)")
	if err != nil {
		return stage, err
	}
	return stage, nil
}
