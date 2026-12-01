package workflow

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/bizshuk/pm2/process"
)

// DefaultNamespace is the namespace of a workflow that declares none.
// It is the task default itself, not a copy: a workflow is a task that
// runs a graph instead of one command, and both share one namespace
// space — the monitor lists them under the same chip.
const DefaultNamespace = process.DefaultNamespace

// StageKind is which of the three mutually exclusive stage forms a
// stage uses.
type StageKind string

const (
	StageScript   StageKind = "script"
	StageTask     StageKind = "task"
	StageWorkflow StageKind = "workflow"
)

// Stage is one step of a workflow.
//
// Exactly one of Script, Task, or Workflow must be set. Args, Env, and
// CWD belong to Script alone: a task stage runs the registered task's
// own command and environment, and a workflow stage runs another
// workflow, so supplying them there would silently do nothing.
type Stage struct {
	Name     string            `json:"name"`
	Script   string            `json:"script,omitempty"`
	Args     []string          `json:"args,omitempty"`
	Task     string            `json:"task,omitempty"`
	Workflow string            `json:"workflow,omitempty"`
	Env      map[string]string `json:"env,omitempty"`
	CWD      string            `json:"cwd,omitempty"`
	Timeout  string            `json:"timeout,omitempty"`

	// DependsOn names the stages of the same workflow that must finish
	// before this one starts. nil (the key absent) means "the previous
	// stage", so a list written without it still runs in declaration
	// order; an explicit empty list makes the stage a root that starts
	// with the run. omitzero, not omitempty: the two must survive a
	// dump round trip as different values.
	DependsOn []string `json:"depends_on,omitzero"`

	// ContinueOnError names the dependencies whose failure this stage
	// tolerates: it still starts once they end, success or failed. The
	// decision lives on the dependent, not on the failing stage, because
	// one failed stage may feed a stage that can live without it and
	// another that cannot. Every entry must be one of the stage's
	// effective dependencies. The run as a whole is still not a success.
	ContinueOnError []string `json:"continue_on_error,omitempty"`

	// Paused keeps this stage from starting: it stays pending, and so
	// does everything downstream of it — a paused task is not run, it is
	// not skipped. Daemon state like Config.Paused: Register carries it
	// over by stage name, so re-applying a file never resumes a stage.
	Paused bool `json:"paused,omitempty"`
}

// Kind reports which form this stage uses, or "" when it is not exactly
// one of the three.
func (s Stage) Kind() StageKind {
	switch {
	case s.Script != "" && s.Task == "" && s.Workflow == "":
		return StageScript
	case s.Task != "" && s.Script == "" && s.Workflow == "":
		return StageTask
	case s.Workflow != "" && s.Script == "" && s.Task == "":
		return StageWorkflow
	default:
		return ""
	}
}

// Ref is what a task or workflow stage points at; empty for a script stage.
func (s Stage) Ref() string {
	switch s.Kind() {
	case StageTask:
		return s.Task
	case StageWorkflow:
		return s.Workflow
	default:
		return ""
	}
}

// Config is one declared workflow, as written in the `workflows:` block
// of an ecosystem file.
//
// A workflow is a larger task: its fields are the task fields
// (process.AppConfig) with the same names and meanings wherever one can
// apply to a graph of stages. Three task fields have no counterpart —
// script and args (the stages are the command) and instances (one run
// at a time is what single flight guarantees) — and timeout and stages
// exist only here.
//
// The JSON tags are the file and wire contract; do not rename them
// without a migration plan.
type Config struct {
	Namespace string            `json:"namespace"`
	Name      string            `json:"name"`
	Stages    []Stage           `json:"stages"`
	Env       map[string]string `json:"env,omitempty"`
	CWD       string            `json:"cwd,omitempty"`
	Timeout   string            `json:"timeout,omitempty"`

	// Cron starts a run on schedule. A fire that finds a run still in
	// flight is recorded as skipped: a workflow that runs longer than its
	// interval runs late, it is never truncated.
	Cron string `json:"cron,omitempty"`
	// CronRestart restarts on schedule: the run in flight is stopped and
	// the whole workflow runs again — what cron_restart does to a task.
	CronRestart string `json:"cron_restart,omitempty"`
	// Watch restarts the workflow when a file directly inside CWD
	// changes. A task watches its script; a workflow has no single
	// script, and its stages run in CWD, so CWD is what it watches.
	Watch bool `json:"watch,omitempty"`
	// MaxRestarts is how many times a failed run is retried
	// automatically — the failed and never-run stages again, successes
	// carried over — before it is left failed. Zero, the default, never
	// retries: unlike a crashed service, a failed run has already been
	// reported, and re-running a stage repeats its side effects.
	MaxRestarts int `json:"max_restarts,omitempty"`
	// Version is display metadata, probed from the nearest package.json
	// above CWD when the file does not set it.
	Version string `json:"version,omitempty"`

	ConfigFile string `json:"config_file,omitempty"`

	// Paused disarms every trigger the daemon owns — cron, cron_restart,
	// watch, and automatic retries — the workflow analogue of
	// `pm2 task pause`. It is daemon state, not configuration: Register
	// carries it over from the registered definition, so re-applying a
	// file never resumes a workflow.
	Paused bool `json:"paused,omitempty"`

	// Optional registers the workflow paused unless `pm2 apply` is given
	// --all or names it with --with, exactly as it does for an app.
	Optional bool `json:"optional,omitempty"`

	// BaseEnv is the CLI's os.Environ() snapshot, stamped at apply time
	// so a stage script sees the user's PATH rather than the daemon's
	// minimal environment. Never written by hand in a config file.
	BaseEnv []string `json:"base_env,omitempty"`
}

// Dependencies returns the effective dependency names of stage i: its
// DependsOn when declared, otherwise the previous stage. Call it on a
// normalized config — the implicit dependency is a stage name, and
// Normalize is what fills an empty one in.
func (c Config) Dependencies(i int) []string {
	if st := c.Stages[i]; st.DependsOn != nil {
		return st.DependsOn
	}
	if i == 0 {
		return nil
	}
	return []string{c.Stages[i-1].Name}
}

// StageIndex returns the position of the stage called name.
func (c Config) StageIndex(name string) (int, bool) {
	for i, st := range c.Stages {
		if st.Name == name {
			return i, true
		}
	}
	return 0, false
}

// Downstream returns stage i and every stage that transitively depends
// on it, keyed by name.
func (c Config) Downstream(i int) map[string]bool {
	out := map[string]bool{c.Stages[i].Name: true}
	for grew := true; grew; {
		grew = false
		for j, st := range c.Stages {
			if out[st.Name] {
				continue
			}
			for _, dep := range c.Dependencies(j) {
				if out[dep] {
					out[st.Name], grew = true, true
					break
				}
			}
		}
	}
	return out
}

// Key is the workflow's identity: "<namespace>:<name>".
func (c Config) Key() string { return c.Namespace + ":" + c.Name }

// ParseKey splits a reference. A bare name yields an empty namespace,
// which callers resolve against DefaultNamespace or by unique-name match.
func ParseKey(ref string) (namespace, name string) {
	if i := strings.Index(ref, ":"); i >= 0 {
		return ref[:i], ref[i+1:]
	}
	return "", ref
}

// Normalize fills defaults and resolves relative script paths against
// baseDir, the directory of the ecosystem file. Only script stages have
// their path resolved — a task or workflow reference is a name, not a
// path, and rewriting it would turn "unit-tests" into a directory entry.
//
// It deliberately does not invent a name: an unnamed app derives one
// from its script filename, but a workflow has no single script to
// derive from, so an unnamed workflow is a validation error.
func (c *Config) Normalize(baseDir string) {
	if c.Namespace == "" {
		c.Namespace = DefaultNamespace
	}
	if c.CWD == "" {
		c.CWD = baseDir
	}
	for i := range c.Stages {
		st := &c.Stages[i]
		if st.Name == "" {
			st.Name = fmt.Sprintf("stage-%d", i+1)
		}
		if st.CWD == "" {
			st.CWD = c.CWD
		}
		if st.Kind() == StageScript && baseDir != "" {
			st.Script = process.ResolveScriptPath(baseDir, st.Script)
		}
	}
}

// Validate reports the first structural problem with the workflow. Every
// message names the workflow and, where relevant, the stage.
func (c Config) Validate() error {
	if c.Name == "" {
		return fmt.Errorf("workflow in %q: name is required", c.ConfigFile)
	}
	if len(c.Stages) == 0 {
		return fmt.Errorf("workflow %q: at least one stage is required", c.Key())
	}
	if _, err := parseTimeout(c.Timeout); err != nil {
		return fmt.Errorf("workflow %q: timeout %q: %w", c.Key(), c.Timeout, err)
	}
	if c.MaxRestarts < 0 {
		return fmt.Errorf("workflow %q: max_restarts must not be negative", c.Key())
	}

	seen := make(map[string]int, len(c.Stages))
	for i, st := range c.Stages {
		if err := validateStage(c.Key(), i, st); err != nil {
			return err
		}
		if prev, dup := seen[st.Name]; dup {
			return fmt.Errorf("workflow %q: stage %d (%q) repeats the name used by stage %d",
				c.Key(), i+1, st.Name, prev+1)
		}
		seen[st.Name] = i
	}
	// Names are checked as a whole set first: a dependency may point at a
	// stage declared later, so it cannot be resolved inside the loop above.
	for i, st := range c.Stages {
		if err := validateDependsOn(c.Key(), i, st, seen); err != nil {
			return err
		}
		if err := validateContinueOnError(c, i); err != nil {
			return err
		}
	}
	return checkStageGraph(c)
}

// Tolerates reports whether stage i proceeds past a failure of dep.
func (c Config) Tolerates(i int, dep string) bool {
	for _, name := range c.Stages[i].ContinueOnError {
		if name == dep {
			return true
		}
	}
	return false
}

func validateContinueOnError(c Config, idx int) error {
	st := c.Stages[idx]
	deps := make(map[string]bool)
	for _, dep := range c.Dependencies(idx) {
		deps[dep] = true
	}
	listed := make(map[string]bool, len(st.ContinueOnError))
	for _, name := range st.ContinueOnError {
		if listed[name] {
			return fmt.Errorf("workflow %q: stage %d (%q) lists continue_on_error %q twice", c.Key(), idx+1, st.Name, name)
		}
		if !deps[name] {
			return fmt.Errorf("workflow %q: stage %d (%q): continue_on_error %q is not one of its dependencies",
				c.Key(), idx+1, st.Name, name)
		}
		listed[name] = true
	}
	return nil
}

func validateDependsOn(key string, idx int, st Stage, names map[string]int) error {
	listed := make(map[string]bool, len(st.DependsOn))
	for _, dep := range st.DependsOn {
		switch {
		case dep == st.Name:
			return fmt.Errorf("workflow %q: stage %d (%q) depends on itself", key, idx+1, st.Name)
		case listed[dep]:
			return fmt.Errorf("workflow %q: stage %d (%q) lists dependency %q twice", key, idx+1, st.Name, dep)
		}
		if _, ok := names[dep]; !ok {
			return fmt.Errorf("workflow %q: stage %d (%q) depends on %q, which is not a stage of this workflow",
				key, idx+1, st.Name, dep)
		}
		listed[dep] = true
	}
	return nil
}

func validateStage(key string, idx int, st Stage) error {
	kind := st.Kind()
	if kind == "" {
		return fmt.Errorf("workflow %q: stage %d (%q): exactly one of script/task/workflow is required, found: %s",
			key, idx+1, st.Name, describeStageKeys(st))
	}
	// A field that cannot take effect is a mistake, not a nicety to
	// ignore: someone who wrote `env` on a task stage expected it to
	// reach the process.
	if kind != StageScript {
		var offenders []string
		if len(st.Args) > 0 {
			offenders = append(offenders, "args")
		}
		if len(st.Env) > 0 {
			offenders = append(offenders, "env")
		}
		if len(offenders) > 0 {
			return fmt.Errorf("workflow %q: stage %d (%q): %s only applies to a script stage; a %s stage uses the referenced definition",
				key, idx+1, st.Name, strings.Join(offenders, " and "), kind)
		}
	}
	if _, err := parseTimeout(st.Timeout); err != nil {
		return fmt.Errorf("workflow %q: stage %d (%q): timeout %q: %w", key, idx+1, st.Name, st.Timeout, err)
	}
	return nil
}

// describeStageKeys lists which of the three keys were actually present,
// so the error tells the user what they wrote rather than only what was
// wanted.
func describeStageKeys(st Stage) string {
	var found []string
	if st.Script != "" {
		found = append(found, "script")
	}
	if st.Task != "" {
		found = append(found, "task")
	}
	if st.Workflow != "" {
		found = append(found, "workflow")
	}
	if len(found) == 0 {
		return "none"
	}
	return strings.Join(found, ", ")
}

// TimeoutDuration returns the stage's effective timeout, falling back to
// the workflow's. Zero means no limit.
func (c Config) TimeoutDuration(st Stage) time.Duration {
	if d, err := parseTimeout(st.Timeout); err == nil && d > 0 {
		return d
	}
	d, _ := parseTimeout(c.Timeout)
	return d
}

func parseTimeout(s string) (time.Duration, error) {
	if s == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, err
	}
	if d < 0 {
		return 0, fmt.Errorf("must not be negative")
	}
	return d, nil
}

// ValidateAll normalizes nothing but checks a whole declared set:
// each workflow individually, no duplicate keys, and no cycles among
// the workflow stages.
func ValidateAll(cfgs []Config) error {
	defs := make(map[string]Config, len(cfgs))
	for _, c := range cfgs {
		if err := c.Validate(); err != nil {
			return err
		}
		if prev, dup := defs[c.Key()]; dup {
			return fmt.Errorf("workflow %q is declared twice (both in %q and %q)",
				c.Key(), prev.ConfigFile, c.ConfigFile)
		}
		defs[c.Key()] = c
	}
	return CheckAcyclic(defs)
}

// Keys returns the sorted identities of a definition set — used wherever
// output has to be deterministic.
func Keys(defs map[string]Config) []string {
	out := make([]string, 0, len(defs))
	for k := range defs {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
