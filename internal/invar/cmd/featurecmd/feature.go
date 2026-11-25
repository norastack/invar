// Package featurecmd implements `invar feature list|affected`.
package featurecmd

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	cmdutil "github.com/LiangNing7/invar/internal/invar/cmd/util"
	"github.com/LiangNing7/invar/internal/invar/compiler"
	"github.com/LiangNing7/invar/internal/invar/feature"
	"github.com/LiangNing7/invar/internal/invar/workspace"
	"github.com/LiangNing7/invar/pkg/report"
)

func init() {
	cmdutil.Register(cmdutil.GroupInspect, NewCommand)
}

// NewCommand constructs `invar feature`.
func NewCommand(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "feature",
		Short: "Inspect FeatureMap ownership and reverse-dependency blast radius",
	}
	cmd.AddCommand(
		newListCmd(f, ioStreams),
		newAffectedCmd(f, ioStreams),
	)
	return cmd
}

func newListCmd(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List all features declared in .invar/features.yaml",
		RunE: func(cmd *cobra.Command, args []string) error {
			wsInfo, err := workspace.Discover(cmd.Context(), f.WorkDir(), "")
			if err != nil {
				return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: err.Error()}
			}
			bundle, _, err := f.Engine().LoadBundle(cmd.Context(), wsInfo.RootDir, "")
			if err != nil {
				return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: err.Error()}
			}
			var feats []compiler.FeatureEntry
			if bundle.Features != nil {
				feats = bundle.Features.Spec.Features
			}
			if output == "json" {
				enc := json.NewEncoder(ioStreams.Out)
				enc.SetIndent("", "  ")
				return enc.Encode(feats)
			}
			if len(feats) == 0 {
				fmt.Fprintln(ioStreams.Out, "No features declared in .invar/features.yaml")
				return nil
			}
			for _, ft := range feats {
				fmt.Fprintf(ioStreams.Out, "%-24s %s (owners: %s)\n", ft.ID, ft.Title, strings.Join(ft.Owners, ", "))
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "text", "Output format (text | json)")
	return cmd
}

func newAffectedCmd(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	var baseRef string
	var output string
	cmd := &cobra.Command{
		Use:   "affected",
		Short: "Compute features impacted directly or transitively by workspace changes",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			pg, bundle, rootDir, err := f.Engine().BuildFullGraph(ctx, f.WorkDir())
			if err != nil {
				return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: err.Error()}
			}
			wsInfo, err := workspace.Discover(ctx, rootDir, baseRef)
			if err != nil {
				return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: err.Error()}
			}
			affected := feature.AnalyzeAffected(bundle, pg, wsInfo.ChangedFiles, false)
			if output == "json" {
				enc := json.NewEncoder(ioStreams.Out)
				enc.SetIndent("", "  ")
				return enc.Encode(affected)
			}
			if len(affected) == 0 {
				fmt.Fprintln(ioStreams.Out, "No features affected by current workspace changes.")
				return nil
			}
			for _, af := range affected {
				fmt.Fprintf(ioStreams.Out, "%-24s [%-18s via %s] %s\n", af.Feature.ID, af.Reason, af.MatchedUnit, af.Feature.Title)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&baseRef, "base", "", "Base Git ref for diff calculation")
	cmd.Flags().StringVarP(&output, "output", "o", "text", "Output format (text | json)")
	return cmd
}
