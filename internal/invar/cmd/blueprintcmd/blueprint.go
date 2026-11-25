// Package blueprintcmd implements `invar blueprint init` and `invar blueprint apply`
// for born-governed multi-service topology scaffolding.
package blueprintcmd

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/LiangNing7/invar/internal/invar/blueprint"
	cmdutil "github.com/LiangNing7/invar/internal/invar/cmd/util"
	"github.com/LiangNing7/invar/pkg/report"
)

func init() {
	cmdutil.Register(cmdutil.GroupPacks, NewCommand)
}

// NewCommand constructs `invar blueprint`.
func NewCommand(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "blueprint",
		Short: "Bootstrap and synchronize born-governed multi-service topologies from .invar/blueprint.yaml",
	}
	cmd.AddCommand(
		newInitCmd(f, ioStreams),
		newApplyCmd(f, ioStreams),
	)
	return cmd
}

func newInitCmd(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	var (
		projectName string
		modulePath  string
		force       bool
		dryRun      bool
	)
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Create a starter .invar/blueprint.yaml manifest",
		RunE: func(cmd *cobra.Command, args []string) error {
			ops, err := blueprint.Init(f.WorkDir(), projectName, modulePath, force, dryRun)
			if err != nil {
				return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: err.Error()}
			}
			for _, op := range ops {
				fmt.Fprintf(ioStreams.Out, "[%s] %s\n", op.Kind, op.Path)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&projectName, "name", "", "Project short name")
	cmd.Flags().StringVar(&modulePath, "module", "", "Go module path (defaults to go.mod or example.com/<name>)")
	cmd.Flags().BoolVarP(&force, "force", "f", false, "Overwrite existing .invar/blueprint.yaml")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Preview changes without writing files")
	return cmd
}

func newApplyCmd(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	var (
		configPath string
		output     string
		force      bool
		dryRun     bool
	)
	cmd := &cobra.Command{
		Use:   "apply",
		Short: "Scaffold multi-service binaries/build/deploy artifacts and synchronize .invar/architecture.yaml",
		RunE: func(cmd *cobra.Command, args []string) error {
			res, err := blueprint.Apply(f.WorkDir(), configPath, force, dryRun)
			if err != nil {
				return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: err.Error()}
			}
			switch strings.ToLower(output) {
			case "json":
				enc := json.NewEncoder(ioStreams.Out)
				enc.SetIndent("", "  ")
				return enc.Encode(res)
			case "text", "":
				fmt.Fprintf(ioStreams.Out, "Blueprint Applied: %s (dryRun=%v)\n", res.BlueprintPath, res.DryRun)
				fmt.Fprintf(ioStreams.Out, "Services (%d): %s\n", len(res.ServicesApplied), strings.Join(res.ServicesApplied, ", "))
				fmt.Fprintf(ioStreams.Out, "Created/Updated (%d files), Skipped (%d existing files)\n",
					len(res.CreatedOrUpdated), len(res.SkippedExisting))
				for _, step := range res.NextSteps {
					fmt.Fprintf(ioStreams.Out, "  -> %s\n", step)
				}
				return nil
			default:
				return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: fmt.Sprintf("unsupported output format %q", output)}
			}
		},
	}
	cmd.Flags().StringVarP(&configPath, "config", "c", blueprint.DefaultBlueprintRelPath, "Relative path to blueprint YAML")
	cmd.Flags().StringVarP(&output, "output", "o", "text", "Output format (text | json)")
	cmd.Flags().BoolVarP(&force, "force", "f", false, "Overwrite existing service/build files")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Preview generated files without writing to disk")
	return cmd
}
