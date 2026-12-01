package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/dop251/goja"

	"github.com/bizshuk/pm2/process"
	"github.com/bizshuk/pm2/workflow"
)

// EcosystemConfig is a loaded ecosystem file.
//
// The file has one list, `apps:`, and every entry in it is a task. An
// entry with a `script` is a script task (Apps); an entry with
// `subtasks` is a task that runs its subtasks by their dependencies
// (Workflows — the Go name of that kind). The loader sorts them.
type EcosystemConfig struct {
	Apps      []process.AppConfig
	Workflows []workflow.Config
}

// rawEcosystem is the file as written, before each entry is sorted by
// kind.
type rawEcosystem struct {
	Apps      []json.RawMessage `json:"apps"`
	Workflows json.RawMessage   `json:"workflows"`
}

// decode sorts each `apps:` entry into its kind. A task with subtasks is
// strict about its keys: script, args, instances, cron_restart, and
// max_restarts describe one supervised command, which it does not have,
// so naming one is a load error rather than a silent no-op.
func decode(data []byte) (*EcosystemConfig, error) {
	var raw rawEcosystem
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	if raw.Workflows != nil {
		return nil, fmt.Errorf("the workflows: block is gone; declare each workflow as a task in apps: with subtasks")
	}
	var cfg EcosystemConfig
	for i, entry := range raw.Apps {
		var keys map[string]json.RawMessage
		if err := json.Unmarshal(entry, &keys); err != nil {
			return nil, fmt.Errorf("apps[%d]: %w", i, err)
		}
		if _, container := keys["subtasks"]; !container {
			// A script task has no dependencies and no per-run timeout:
			// only a subtask runs inside a run. Its other keys stay
			// lenient, as they always were.
			var misplaced []string
			for _, k := range []string{"depends_on", "continue_on_error", "timeout"} {
				if _, ok := keys[k]; ok {
					misplaced = append(misplaced, k)
				}
			}
			if len(misplaced) > 0 {
				var name string
				_ = json.Unmarshal(keys["name"], &name)
				return nil, fmt.Errorf("task %q: %s only applies to a subtask", name, strings.Join(misplaced, ", "))
			}
			var app process.AppConfig
			if err := json.Unmarshal(entry, &app); err != nil {
				return nil, fmt.Errorf("apps[%d]: %w", i, err)
			}
			cfg.Apps = append(cfg.Apps, app)
			continue
		}
		var name string
		_ = json.Unmarshal(keys["name"], &name)
		var unknown []string
		for k := range keys {
			if !workflow.TopFields[k] {
				unknown = append(unknown, k)
			}
		}
		if len(unknown) > 0 {
			sort.Strings(unknown)
			return nil, fmt.Errorf("task %q: %s cannot be set on a task with subtasks", name, strings.Join(unknown, ", "))
		}
		var wf workflow.Config
		if err := json.Unmarshal(entry, &wf); err != nil {
			return nil, fmt.Errorf("task %q: %w", name, err)
		}
		cfg.Workflows = append(cfg.Workflows, wf)
	}
	return &cfg, nil
}

// Load parses an ecosystem config file (.js or .json)
func Load(path string) (*EcosystemConfig, error) {
	absPath, err := filepath.Abs(path)
	if err == nil {
		path = absPath
	}
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".json":
		return loadJSON(path)
	case ".js":
		return loadJS(path)
	default:
		return nil, fmt.Errorf("unsupported config format: %s", ext)
	}
}

func loadJSON(path string) (*EcosystemConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	cfg, err := decode(data)
	if err != nil {
		return nil, fmt.Errorf("parse json config: %w", err)
	}
	if err := cfg.postProcess(path); err != nil {
		return nil, err
	}
	return cfg, nil
}

func loadJS(path string) (*EcosystemConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}

	vm := goja.New()

	// Provide a minimal module.exports shim
	moduleObj := vm.NewObject()
	_ = vm.Set("module", moduleObj)

	_, err = vm.RunString(string(data))
	if err != nil {
		return nil, fmt.Errorf("execute js config: %w", err)
	}

	exports := moduleObj.Get("exports")
	if exports == nil {
		return nil, fmt.Errorf("ecosystem.config.js must set module.exports")
	}

	jsonBytes, err := json.Marshal(exports.Export())
	if err != nil {
		return nil, fmt.Errorf("serialize js exports: %w", err)
	}

	cfg, err := decode(jsonBytes)
	if err != nil {
		return nil, fmt.Errorf("parse js exports: %w", err)
	}
	if err := cfg.postProcess(path); err != nil {
		return nil, err
	}
	return cfg, nil
}

// postProcess applies defaults and validation to a freshly unmarshalled
// config. Both loaders call it, which is what keeps the .js and .json
// paths from drifting apart — they already converge on one
// json.Unmarshal, and this is the other half of that convergence.
//
// Every task — either kind — follows the task naming rule, and no two
// tasks in the file may share a key: a full name addresses one thing.
// Subtask validation runs here too, so a malformed tree fails
// `pm2 apply` at parse time rather than at execution time.
func (c *EcosystemConfig) postProcess(path string) error {
	configDir := filepath.Dir(path)
	keys := map[string]bool{}

	for i := range c.Apps {
		c.Apps[i].Normalize(configDir)
		c.Apps[i].ConfigFile = path
		if err := process.ValidateTaskName(c.Apps[i].Name); err != nil {
			return fmt.Errorf("invalid task in %s: %w", filepath.Base(path), err)
		}
		if err := process.ValidateNamespace(c.Apps[i].Namespace); err != nil {
			return fmt.Errorf("invalid task %s in %s: %w", c.Apps[i].Name, filepath.Base(path), err)
		}
		if err := c.Apps[i].Hooks.Validate(); err != nil {
			return fmt.Errorf("invalid task %s in %s: %w", c.Apps[i].Name, filepath.Base(path), err)
		}
		keys[c.Apps[i].Namespace+":"+c.Apps[i].Name] = true
	}

	for i := range c.Workflows {
		c.Workflows[i].Normalize(configDir)
		c.Workflows[i].ConfigFile = path
		if err := process.ValidateTaskName(c.Workflows[i].Name); err != nil {
			return fmt.Errorf("invalid task in %s: %w", filepath.Base(path), err)
		}
		if err := process.ValidateNamespace(c.Workflows[i].Namespace); err != nil {
			return fmt.Errorf("invalid task %s in %s: %w", c.Workflows[i].Name, filepath.Base(path), err)
		}
		if err := c.Workflows[i].Hooks.Validate(); err != nil {
			return fmt.Errorf("invalid task %s in %s: %w", c.Workflows[i].Name, filepath.Base(path), err)
		}
		if keys[c.Workflows[i].Key()] {
			return fmt.Errorf("invalid task in %s: %s is declared twice", filepath.Base(path), c.Workflows[i].Key())
		}
	}
	if err := workflow.ValidateAll(c.Workflows); err != nil {
		return fmt.Errorf("invalid task in %s: %w", filepath.Base(path), err)
	}
	return nil
}
