package task

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	cliruntime "github.com/bizshuk/pm2/cmd/runtime"
	"github.com/bizshuk/pm2/config"
	"github.com/bizshuk/pm2/model"
	"github.com/bizshuk/pm2/process"
	"github.com/bizshuk/pm2/workflow"
	"github.com/spf13/cobra"
)

// StartCmd runs tasks from a local ecosystem file or remote repository.
var StartCmd = &cobra.Command{
	Use:   "start [ecosystem.config.js|ecosystem.config.json|owner/repo|https://github.com/...]",
	Short: "Start tasks from an ecosystem file or remote GitHub repo (short alias: pm2 apply)",
	Args:  cobra.MaximumNArgs(1),
	RunE:  RunTasks,
	Example: `  pm2 task start ecosystem.config.js
  pm2 apply                     # short alias
  pm2 apply --single            # choose one app`,
}

func init() {
	BindStartFlags(StartCmd)
}

// BindStartFlags attaches the task-start flags shared by `pm2 task start`
// and the root `pm2 apply` alias.
func BindStartFlags(command *cobra.Command) {
	command.Flags().Bool("all", false, "Run optional apps instead of registering them paused")
	command.Flags().StringSlice("with", nil, "Run these optional apps instead of registering them paused (repeatable or comma-separated)")
	command.Flags().Bool("follow-optional", false, "Ignore registered tasks' paused state and apply each app's optional setting")
	command.Flags().Bool("single", false, "Choose and apply exactly one app from the ecosystem file")
	command.Flags().BoolP("delete", "d", false, "Delete every task declared by the ecosystem file instead of starting it")
}

// loadEcosystem resolves the CLI target (default ./ecosystem.config.js,
// optionally a remote GitHub reference) and parses it.
func loadEcosystem(args []string) (*config.EcosystemConfig, error) {
	target := "ecosystem.config.js"
	if len(args) > 0 {
		target = args[0]
	}

	// If target looks like a remote GitHub reference,
	// clone/pull into ~/.config/pm2/repos/ and resolve to the
	// ecosystem config inside.
	if config.IsRemoteRef(target) {
		cacheDir := filepath.Join(cliruntime.PM2Home(), "repos")
		resolved, err := config.ResolveRemote(target, cacheDir)
		if err != nil {
			return nil, fmt.Errorf("resolve remote %q: %w", target, err)
		}
		fmt.Fprintf(os.Stderr, "pm2: resolved remote %q -> %s\n", target, resolved)
		target = resolved
	}

	cfg, err := config.Load(target)
	if err != nil {
		return nil, fmt.Errorf("load config: %w", err)
	}
	return cfg, nil
}

// RunTasks is the shared handler for `pm2 task start` and `pm2 apply`.
func RunTasks(cmd *cobra.Command, args []string) error {
	runDeleteAll, err := cmd.Flags().GetBool("delete")
	if err != nil {
		return fmt.Errorf("read --delete: %w", err)
	}

	cfg, err := loadEcosystem(args)
	if err != nil {
		return err
	}

	runAll, err := cmd.Flags().GetBool("all")
	if err != nil {
		return fmt.Errorf("read --all: %w", err)
	}
	runWith, err := cmd.Flags().GetStringSlice("with")
	if err != nil {
		return fmt.Errorf("read --with: %w", err)
	}
	runSingle, err := cmd.Flags().GetBool("single")
	if err != nil {
		return fmt.Errorf("read --single: %w", err)
	}
	followOptional, err := cmd.Flags().GetBool("follow-optional")
	if err != nil {
		return fmt.Errorf("read --follow-optional: %w", err)
	}
	if err := validateDeleteFlags(runDeleteAll, runSingle, runAll, followOptional, runWith); err != nil {
		return err
	}
	if runDeleteAll {
		deleteEcosystemWorkflows(cfg.Workflows, cmd.OutOrStdout())
		return deleteEcosystemApps(cfg.Apps, cmd.OutOrStdout())
	}
	if err := validateSelectionFlags(runSingle, runAll, followOptional, runWith); err != nil {
		return err
	}
	client := cliruntime.NewCLIClient(cliruntime.SocketPath())
	// --with may name a workflow as well as an app; each half sees only
	// the entries that name something of its own.
	appWith, wfWith := splitWith(cfg.Apps, cfg.Workflows, runWith)
	if err := unknownWith(runWith, appWith, wfWith); err != nil {
		return err
	}
	var selected, paused []process.AppConfig
	if runSingle {
		app, chooseErr := chooseSingleApp(cfg.Apps, cmd.InOrStdin(), cmd.OutOrStdout())
		if chooseErr != nil {
			return chooseErr
		}
		selected = []process.AppConfig{app}
	} else {
		// --follow-optional leaves registered empty, so every app is
		// treated as new and gets the optional policy.
		var registered registeredTasks
		if !followOptional {
			var listErr error
			registered, listErr = listRegistered(client)
			if listErr != nil {
				return listErr
			}
		}
		selected, paused = selectApps(cfg.Apps, runAll, appWith, registered)
	}
	for _, app := range paused {
		fmt.Fprintf(os.Stderr, "pm2: %q will be registered paused — resume it with: pm2 task resume %s\n",
			app.Name, appSelectionKey(app))
	}

	for _, app := range selected {
		req := model.Request{
			Command: model.CmdStart,
			App: &model.AppStartReq{
				AppConfig: app,
			},
		}
		// CLI environment snapshot travels in the embedded AppConfig for
		// local applies only; shipping macOS PATH/env to a Linux remote
		// daemon would break remote commands.
		if !cliruntime.IsRemoteTarget() {
			req.App.AppConfig.BaseEnv = os.Environ()
		}

		resp, err := client.Send(req)
		if err != nil {
			return err
		}
		if !resp.OK {
			return fmt.Errorf("daemon error: %s", resp.Error)
		}

		var infos []process.ProcessInfo
		if err := json.Unmarshal(resp.Payload, &infos); err == nil {
			for _, info := range infos {
				if info.Status == process.StatusPaused {
					fmt.Printf("[%d] %s registered (paused)\n", info.ID, info.Name)
				} else if info.PID <= 0 {
					fmt.Printf("[%d] %s scheduled\n", info.ID, info.Name)
				} else {
					fmt.Printf("[%d] %s started (pid=%d)\n", info.ID, info.Name, info.PID)
				}
				if info.Cron != "" {
					fmt.Printf("     cron:         %s\n", info.Cron)
				}
				if info.CronRestart != "" {
					fmt.Printf("     cron_restart: %s\n", info.CronRestart)
				}
			}
		}
	}

	// Workflows are registered after the apps, for two reasons: a
	// `task:` stage resolves against a registry that already holds them,
	// and the dangling-reference warnings are therefore accurate.
	//
	// --single is skipped deliberately: the user asked for one app, not
	// for the file's whole workflow graph.
	if !runSingle {
		selectWorkflows(cfg.Workflows, runAll, wfWith)
		if err := registerWorkflows(cfg.Workflows, followOptional, cmd.OutOrStdout()); err != nil {
			return err
		}
	}
	return nil
}

// listRegistered reads the daemon's current task list so apply can keep
// each existing task's paused state. It goes through the auto-starting
// client: apply is about to start the daemon anyway, and an answer from
// "no daemon" would treat every task as new.
func listRegistered(client *cliruntime.CLIClient) (registeredTasks, error) {
	resp, err := client.Send(model.Request{Command: model.CmdList})
	if err != nil {
		return registeredTasks{}, err
	}
	if !resp.OK {
		return registeredTasks{}, fmt.Errorf("daemon error: %s", resp.Error)
	}
	var infos []process.ProcessInfo
	if err := json.Unmarshal(resp.Payload, &infos); err != nil {
		return registeredTasks{}, fmt.Errorf("decode process list: %w", err)
	}
	return newRegisteredTasks(infos), nil
}

// registerWorkflows sends the file's workflow definitions to the daemon
// and prints back any non-fatal warnings.
//
// An optional workflow arrives Paused; the daemon keeps the paused state
// of a workflow it already holds unless applyPaused (--follow-optional)
// says the optional policy decides.
func registerWorkflows(workflows []workflow.Config, applyPaused bool, out io.Writer) error {
	if len(workflows) == 0 {
		return nil
	}

	// The CLI environment snapshot travels with the definition for local
	// applies only.
	if !cliruntime.IsRemoteTarget() {
		baseEnv := os.Environ()
		for i := range workflows {
			workflows[i].BaseEnv = baseEnv
		}
	}

	client := cliruntime.NewCLIClient(cliruntime.SocketPath())
	resp, err := client.Send(model.Request{
		Command:  model.CmdWorkflowRegister,
		Workflow: &model.WorkflowReq{Configs: workflows, ApplyPaused: applyPaused},
	})
	if err != nil {
		return err
	}
	if !resp.OK {
		return fmt.Errorf("daemon error: %s", resp.Error)
	}

	var result model.RegisterResult
	if err := json.Unmarshal(resp.Payload, &result); err != nil {
		return fmt.Errorf("decode workflow registration: %w", err)
	}
	paused := make(map[string]bool, len(result.Paused))
	for _, key := range result.Paused {
		paused[key] = true
	}
	for _, key := range result.Registered {
		if paused[key] {
			fmt.Fprintf(out, "workflow %s registered (paused) — resume it with: pm2 workflow resume %s\n", key, key)
			continue
		}
		fmt.Fprintf(out, "workflow %s registered\n", key)
	}
	for _, warning := range result.Warnings {
		fmt.Fprintf(os.Stderr, "pm2: %s\n", warning)
	}
	return nil
}

// validateDeleteFlags keeps --delete a pure teardown verb: the selection
// flags only describe which apps to *start*, so combining them would ask
// the command to do two opposite things at once.
func validateDeleteFlags(deleteAll, single, all, followOptional bool, with []string) error {
	if deleteAll && (single || all || followOptional || len(with) > 0) {
		return fmt.Errorf("--delete cannot be used with --all, --with, --follow-optional, or --single")
	}
	return nil
}

func validateSelectionFlags(single, all, followOptional bool, with []string) error {
	if single && (all || followOptional || len(with) > 0) {
		return fmt.Errorf("--single cannot be used with --all, --with, or --follow-optional")
	}
	return nil
}
