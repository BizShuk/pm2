package cmd

import (
	"fmt"
	"os"
	"strings"

	wizardcmd "github.com/bizshuk/pm2/cmd/wizard"
	corewizard "github.com/bizshuk/pm2/config/wizard"
	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"
)

// isTerminalFunc is the terminal-detection function used by the wizard.
// Overridden in tests to bypass TTY detection when piping stdin from a
// strings.Reader.
var isTerminalFunc = isatty.IsTerminal

// interactiveFlags are shared by the interactive wizard (currently the
// top-level `pm2 wizard` command). Hoisted so subcommands and helpers
// can read them without re-binding.
type interactiveFlags struct {
	output  string
	force   bool
	format  string
	yesAll  bool
	noMerge bool
}

var wizardFlags = defaultInteractiveFlags()

// WizardCmd is the `pm2 wizard` command. It only wires Cobra
// flags + I/O streams and delegates every behavioural step to
// config/wizard (see docs/specs/2026-07-01-architecture-wizard-decoupling.md).
//
// Subcommands live in cmd/wizard/:
//
//   - install.go       — InstallCmd
//   - install_flags.go — shared planner flag binding
//   - prompt/          — planner prompt-template domain
var WizardCmd = &cobra.Command{
	Use:     "wizard",
	Aliases: []string{"w"},
	Short:   "Interactively build an ecosystem.config.js (or .json) (short alias: pm2 w)",
	Long: "Walks through a series of questions and writes a valid ecosystem.config.js " +
		"in the current directory that `pm2 task start` can load directly. " +
		"Prompts in order: namespace, name, script, args, instances, watch mode, env, cron schedule, cron restart, max restarts, cwd, optional, add another app, " +
		"then optional tasks with subtasks, then write to file. " +
		"Namespace choices: " + strings.Join(corewizard.Namespaces(), ", ") + ". " +
		"Generated names use uppercase NAMESPACE SCRIPT - NAME. " +
		"Enter r for a random daily time between 2am and 8am. " +
		"Defaults: max restarts 15; cwd uses the ecosystem file directory; config and log paths follow PM2 defaults. " +
		"Optional choice 1 registers the app paused. " +
		"A task with subtasks runs each subtask once, in order, and stops a branch at its first failure; " +
		"it asks purpose, cron, timeout, cwd, watch, env, optional, then each subtask's name, script, args, env, cwd, and timeout. " +
		"Nesting a group of subtasks, or a depends_on other than the previous subtask, is an edit to the written file. " +
		"If the output file already exists, wizard merges the new tasks " +
		"into it by default (script tasks by name, tasks with subtasks by namespace:name); pass --force " +
		"to replace, or --no-merge to abort.",
	Args: cobra.NoArgs,
	RunE: runEcoInteractive,
}

func init() {
	bindInteractiveFlags(WizardCmd, &wizardFlags)
	WizardCmd.AddCommand(wizardcmd.InstallCmd)
}

func defaultInteractiveFlags() interactiveFlags {
	return interactiveFlags{format: corewizard.FormatJS}
}

func bindInteractiveFlags(cmd *cobra.Command, f *interactiveFlags) {
	cmd.Flags().StringVarP(&f.output, "output", "o", "", "output file path (default: ./ecosystem.config.js)")
	cmd.Flags().BoolVarP(&f.force, "force", "f", false,
		"replace the entire output file with the newly collected apps, "+
			"bypassing the merge and bypassing parse errors on the existing file")
	cmd.Flags().StringVar(&f.format, "format", "js",
		"output format when creating a new file: js|json "+
			"(existing file's extension wins on merge)")
	cmd.Flags().BoolVarP(&f.yesAll, "yes", "y", false, "accept all defaults (non-interactive)")
	cmd.Flags().BoolVar(&f.noMerge, "no-merge", false,
		"if the output file exists, abort instead of merging (legacy behavior). "+
			"Combine with --force to replace.")
}

func runEcoInteractive(cmd *cobra.Command, _ []string) error {
	flags := defaultInteractiveFlags()
	if v, err := cmd.Flags().GetString("output"); err == nil {
		flags.output = v
	}
	if v, err := cmd.Flags().GetBool("force"); err == nil {
		flags.force = v
	}
	if v, err := cmd.Flags().GetString("format"); err == nil {
		flags.format = v
	}
	if v, err := cmd.Flags().GetBool("yes"); err == nil {
		flags.yesAll = v
	}
	if v, err := cmd.Flags().GetBool("no-merge"); err == nil {
		flags.noMerge = v
	}
	return runInteractive(cmd, &flags)
}

// runInteractive is the thin Cobra shell around wizard.RunInteractive.
// Two responsibilities that DO NOT belong in the wizard package:
//
//  1. TTY gate: refuse to read prompts from a non-terminal stdin
//     unless --yes is set. The wizard never touches os.Stdin
//     directly so it cannot tell — we pass the verdict in via
//     WizardContext.YesAll.
//  2. Stream binding: pull cobra's In/Out/Err into a WizardContext
//     so the wizard never reaches into cobra or os types.
func runInteractive(cmd *cobra.Command, flags *interactiveFlags) error {
	tty := isTerminalFunc(os.Stdin.Fd())
	if !tty && !flags.yesAll {
		fmt.Fprintln(cmd.ErrOrStderr(),
			"pm2 wizard requires an interactive terminal. "+
				"Re-run with --yes to generate a config with all defaults.")
		return fmt.Errorf("non-interactive mode requires --yes")
	}

	ctx := corewizard.WizardContext{
		In:     cmd.InOrStdin(),
		Out:    cmd.OutOrStdout(),
		ErrOut: cmd.ErrOrStderr(),
		YesAll: flags.yesAll,
	}
	return corewizard.RunInteractive(ctx, corewizard.WriteOptions{
		Output:  flags.output,
		Format:  flags.format,
		Force:   flags.force,
		NoMerge: flags.noMerge,
	})
}
