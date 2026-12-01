// Package idecmd implements `invar ide init`.
package idecmd

import (
	"fmt"

	"github.com/spf13/cobra"

	cmdutil "github.com/norastack/invar/internal/invar/cmd/util"
	"github.com/norastack/invar/internal/invar/ide"
	"github.com/norastack/invar/pkg/report"
)

func init() {
	cmdutil.Register(cmdutil.GroupAI, NewCommand)
}

// NewCommand constructs `invar ide`.
func NewCommand(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "ide",
		Short: "Configure AI Coding Agent IDEs, lossless .mcp.json, anchors, skills, and T1/T2/T3 hooks",
	}
	cmd.AddCommand(newInitCmd(f, ioStreams))
	return cmd
}

func newInitCmd(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	var targetIDE string
	var hooks bool
	var gitHooks bool
	var force bool
	var dryRun bool
	var binCmd string

	cmd := &cobra.Command{
		Use:   "init",
		Short: "Losslessly configure MCP, AGENTS.md/CLAUDE.md anchors, skills, and real-time enforcement hooks",
		RunE: func(cmd *cobra.Command, args []string) error {
			ops, err := ide.Init(ide.Options{
				TargetDir: f.WorkDir(),
				TargetIDE: targetIDE,
				Hooks:     hooks,
				GitHooks:  gitHooks,
				Force:     force,
				DryRun:    dryRun,
				BinaryCmd: binCmd,
			})
			if err != nil {
				return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: err.Error()}
			}
			prefix := ""
			if dryRun {
				prefix = "[dry-run] "
			}
			for _, op := range ops {
				if op.Note != "" {
					fmt.Fprintf(ioStreams.Out, "%s%-9s %s (%s)\n", prefix, op.Kind, op.Path, op.Note)
				} else {
					fmt.Fprintf(ioStreams.Out, "%s%-9s %s\n", prefix, op.Kind, op.Path)
				}
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&targetIDE, "ide", "all", "Target IDE integration (all | claude | codex | cursor | opencode)")
	cmd.Flags().BoolVar(&hooks, "hooks", false, "Inject real-time PreToolUse (T1), PostToolUse (T2), and Stop (T3) hooks")
	cmd.Flags().BoolVar(&gitHooks, "git-hooks", false, "Generate .invar/hooks/pre-commit and safely install .git/hooks/pre-commit in Git repositories")
	cmd.Flags().BoolVar(&force, "force", false, "Overwrite managed skill/command files and existing custom .git/hooks/pre-commit")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Preview operations without modifying disk")
	cmd.Flags().StringVar(&binCmd, "bin", "invar", "Invar executable path/name written into .mcp.json and hooks")
	return cmd
}
