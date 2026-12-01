package wizard

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/bizshuk/pm2/hook"
	"github.com/bizshuk/pm2/process"
)

const (
	appIndent   = "        "
	fieldIndent = "            "
)

func renderEcosystemJS(doc Ecosystem) string {
	var output strings.Builder
	output.WriteString("module.exports = {\n")
	// One apps: list holds both kinds; a task with subtasks follows the
	// script tasks, as `pm2 apply` registers them.
	total := len(doc.Apps) + len(doc.Workflows)
	output.WriteString("    apps: [\n")
	for i, app := range doc.Apps {
		writeAppJS(&output, appForRender(app))
		if i < total-1 {
			output.WriteString(",")
		}
		output.WriteString("\n")
	}
	for i, wf := range doc.Workflows {
		writeWorkflowJS(&output, workflowForRender(wf))
		if len(doc.Apps)+i < total-1 {
			output.WriteString(",")
		}
		output.WriteString("\n")
	}
	output.WriteString("    ],\n")

	output.WriteString("};\n")
	return output.String()
}

func writeAppJS(output *strings.Builder, app renderedApp) {
	namespace := app.Namespace
	if namespace == "" {
		namespace = process.DefaultNamespace
	}
	fmt.Fprintf(output, "%s// %s (%s)\n", appIndent, app.Name, namespace)

	output.WriteString(appIndent + "{\n")
	writeJSString(output, fieldIndent, "name", app.Name)
	fmt.Fprintf(output, "%sscript: %s,\n", fieldIndent, strconv.Quote(app.Script))
	writeJSArgs(output, fieldIndent, app.Args)
	writeJSString(output, fieldIndent, "namespace", app.Namespace)
	writeJSString(output, fieldIndent, "cwd", app.CWD)
	fmt.Fprintf(output, "%sinstances: %d,\n", fieldIndent, app.Instances)
	if app.Watch {
		output.WriteString(fieldIndent + "watch: true,\n")
	}
	writeJSEnv(output, fieldIndent, app.Env)
	writeJSString(output, fieldIndent, "cron_restart", app.CronRestart)
	writeJSString(output, fieldIndent, "cron", app.Cron)
	fmt.Fprintf(output, "%smax_restarts: %d,\n", fieldIndent, app.MaxRestarts)
	if app.Optional {
		output.WriteString(fieldIndent + "optional: true,\n")
	}
	writeJSHooks(output, fieldIndent, app.Hooks)
	output.WriteString(appIndent + "}")
}

func writeWorkflowJS(output *strings.Builder, wf renderedWorkflow) {
	fmt.Fprintf(output, "%s// %s (%s) — runs its subtasks\n", appIndent, wf.Name, wf.Namespace)

	output.WriteString(appIndent + "{\n")
	writeJSString(output, fieldIndent, "name", wf.Name)
	writeJSString(output, fieldIndent, "namespace", wf.Namespace)
	writeJSString(output, fieldIndent, "cron", wf.Cron)
	writeJSString(output, fieldIndent, "timeout", wf.Timeout)
	writeJSString(output, fieldIndent, "cwd", wf.CWD)
	if wf.Watch {
		output.WriteString(fieldIndent + "watch: true,\n")
	}
	writeJSEnv(output, fieldIndent, wf.Env)
	if wf.Optional {
		output.WriteString(fieldIndent + "optional: true,\n")
	}
	writeJSHooks(output, fieldIndent, wf.Hooks)
	writeSubtasksJS(output, fieldIndent, wf.Subtasks)
	output.WriteString(appIndent + "}")
}

// writeSubtasksJS writes a subtasks: list at indent, recursing into
// groups one level deeper each time.
func writeSubtasksJS(output *strings.Builder, indent string, stages []renderedStage) {
	item := indent + "    "
	field := item + "    "
	output.WriteString(indent + "subtasks: [\n")
	for i, st := range stages {
		output.WriteString(item + "{\n")
		writeJSString(output, field, "name", st.Name)
		writeJSString(output, field, "script", st.Script)
		writeJSArgs(output, field, st.Args)
		writeJSEnv(output, field, st.Env)
		writeJSString(output, field, "cwd", st.CWD)
		writeJSString(output, field, "timeout", st.Timeout)
		writeJSStringList(output, field, "depends_on", st.DependsOn)
		if len(st.ContinueOnError) > 0 {
			writeJSStringList(output, field, "continue_on_error", st.ContinueOnError)
		}
		if len(st.Subtasks) > 0 {
			writeSubtasksJS(output, field, st.Subtasks)
		}
		output.WriteString(item + "}")
		if i < len(stages)-1 {
			output.WriteString(",")
		}
		output.WriteString("\n")
	}
	output.WriteString(indent + "],\n")
}

// writeJSStringList writes nothing for nil and `[]` for an empty list,
// so depends_on keeps its implicit previous-stage dependency apart from
// an explicit root.
// writeJSHooks writes a hooks: block, phases in lifecycle order so the
// file reads the way a run unfolds.
func writeJSHooks(output *strings.Builder, indent string, hooks hook.Commands) {
	if len(hooks) == 0 {
		return
	}
	output.WriteString(indent + "hooks: {\n")
	for _, phase := range hook.UserPhases {
		writeJSStringList(output, indent+"    ", string(phase), hooks[phase])
	}
	output.WriteString(indent + "},\n")
}

func writeJSStringList(output *strings.Builder, indent, key string, values []string) {
	if values == nil {
		return
	}
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = strconv.Quote(v)
	}
	fmt.Fprintf(output, "%s%s: [%s],\n", indent, key, strings.Join(quoted, ", "))
}

func writeJSArgs(output *strings.Builder, indent string, args []string) {
	if len(args) == 0 {
		return
	}
	fmt.Fprintf(output, "%sargs: [", indent)
	for i, arg := range args {
		if i > 0 {
			output.WriteString(", ")
		}
		output.WriteString(strconv.Quote(arg))
	}
	output.WriteString("],\n")
}

func writeJSString(output *strings.Builder, indent, key, value string) {
	if value != "" {
		fmt.Fprintf(output, "%s%s: %s,\n", indent, key, strconv.Quote(value))
	}
}

func writeJSEnv(output *strings.Builder, indent string, env map[string]string) {
	if len(env) == 0 {
		return
	}

	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	fmt.Fprintf(output, "%senv: {\n", indent)
	for i, key := range keys {
		fmt.Fprintf(output, "%s    %s: %s", indent, strconv.Quote(key), strconv.Quote(env[key]))
		if i < len(keys)-1 {
			output.WriteString(",")
		}
		output.WriteString("\n")
	}
	fmt.Fprintf(output, "%s},\n", indent)
}
