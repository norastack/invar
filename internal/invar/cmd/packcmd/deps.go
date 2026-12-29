package packcmd

import (
	"fmt"
	"path/filepath"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	cmdutil "github.com/norastack/invar/internal/invar/cmd/util"
	"github.com/norastack/invar/internal/invar/compiler"
	"github.com/norastack/invar/internal/invar/fsx"
	"github.com/norastack/invar/internal/invar/workspace"
	"github.com/norastack/invar/pkg/report"
)

func init() { cmdutil.Register(cmdutil.GroupPacks, newDeps) }

func newDeps(f cmdutil.Factory, streams cmdutil.IOStreams) *cobra.Command {
	deps := &cobra.Command{Use: "deps", Short: "Inspect and prepare explicitly selected provider assets"}
	var locked bool
	var trusted string
	run := func(cmd *cobra.Command, args []string) error {
		if err := cmdutil.ValidateTrustedFlag(cmd); err != nil {
			return err
		}
		root, err := filepath.Abs(f.WorkDir())
		if err != nil {
			return err
		}
		root = workspace.Root(root)
		disk, err := fsx.NewOsFS(root)
		if err != nil {
			return err
		}
		r := compiler.Resolution{Root: root, Contracts: disk, Prepare: cmd.Name() != "list", Locked: locked}
		if cmd.Name() == "update" {
			r.Update = args[0]
		}
		if trusted != "" {
			if cmd.Name() == "update" {
				return fmt.Errorf("cannot update trusted input")
			}
			r.Contracts, err = workspace.LoadGitSubtreeFS(cmd.Context(), root, trusted, ".invar")
			if err != nil {
				return err
			}
			r.Trusted, r.Locked = true, true
		}
		var prior compiler.DependencyLock
		if r.Update != "" {
			b, err := disk.ReadFile(compiler.LockFile)
			if err != nil {
				return err
			}
			if err := compiler.DecodeStrictYAML(compiler.LockFile, b, &prior); err != nil {
				return err
			}
		}
		lock, err := f.Engine().Dependencies(cmd.Context(), r)
		if err != nil {
			return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: err.Error()}
		}
		for _, old := range prior.Dependencies {
			for _, entry := range lock.Dependencies {
				if old.Name == r.Update && entry.Name == r.Update {
					fmt.Fprintf(streams.ErrOut, "%s -> %s\nchanged assets %v\n", old.Origin(), entry.Origin(), entry.Changes(old))
				}
			}
		}
		return yaml.NewEncoder(streams.Out).Encode(lock)
	}
	syncCmd := &cobra.Command{Use: "sync", Short: "Prepare a new lock or replay the current lock", Args: cobra.NoArgs, RunE: run}
	syncCmd.Flags().BoolVar(&locked, "locked", false, "Require an existing lock and never write to the repository")
	deps.PersistentFlags().StringVar(&trusted, "trusted-policy-ref", "", "Read declarations and lock from this trusted Git ref")
	deps.AddCommand(syncCmd, &cobra.Command{Use: "list", Short: "Inspect effective local or locked selections offline", Args: cobra.NoArgs, RunE: run}, &cobra.Command{Use: "update NAME", Short: "Recompute only one declared provider", Args: cobra.ExactArgs(1), RunE: run})
	return deps
}
