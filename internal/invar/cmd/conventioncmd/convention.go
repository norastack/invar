// Package conventioncmd implements `invar convention [overview | <card> | lint | init]`.
package conventioncmd

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/LiangNing7/invar/conventions"
	cmdutil "github.com/LiangNing7/invar/internal/invar/cmd/util"
	"github.com/LiangNing7/invar/internal/invar/compiler"
	"github.com/LiangNing7/invar/internal/invar/convention/card"
	"github.com/LiangNing7/invar/internal/invar/driver/golang"
	"github.com/LiangNing7/invar/internal/invar/driver/manifest"
	"github.com/LiangNing7/invar/internal/invar/workspace"
	"github.com/LiangNing7/invar/pkg/report"
)

func init() {
	cmdutil.Register(cmdutil.GroupInspect, NewCommand)
}

// NewCommand constructs `invar convention`.
func NewCommand(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	var output string
	var playbookID string

	cmd := &cobra.Command{
		Use:   "convention [overview | <card-name>]",
		Short: "Read, initialize, and lint 3-tier ConventionCards and on-demand Playbooks",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			topic := "overview"
			if len(args) == 1 && strings.TrimSpace(args[0]) != "" {
				topic = strings.TrimSpace(args[0])
			}

			cards, err := loadMergedCards(cmd, f)
			if err != nil {
				return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: err.Error()}
			}

			if topic == "overview" || topic == "list" {
				if output == "json" {
					enc := json.NewEncoder(ioStreams.Out)
					enc.SetIndent("", "  ")
					return enc.Encode(cards)
				}
				_, err := ioStreams.Out.Write([]byte(card.RenderOverview(cards)))
				return err
			}

			for _, c := range cards {
				if strings.EqualFold(c.Metadata.Name, topic) {
					if strings.TrimSpace(playbookID) != "" {
						pbText, pbErr := card.RenderPlaybook(c, playbookID)
						if pbErr != nil {
							return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: pbErr.Error()}
						}
						if output == "json" {
							enc := json.NewEncoder(ioStreams.Out)
							enc.SetIndent("", "  ")
							return enc.Encode(map[string]any{"card": c.Metadata.Name, "playbook": playbookID, "body": pbText})
						}
						_, err := ioStreams.Out.Write([]byte(pbText))
						return err
					}
					if output == "json" {
						enc := json.NewEncoder(ioStreams.Out)
						enc.SetIndent("", "  ")
						return enc.Encode(c)
					}
					_, err := ioStreams.Out.Write([]byte(card.RenderCard(c)))
					return err
				}
			}
			return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: fmt.Sprintf("unknown convention card %q (run `invar convention overview`)", topic)}
		},
	}

	cmd.Flags().StringVarP(&output, "output", "o", "text", "Output format (text | json)")
	cmd.Flags().StringVarP(&playbookID, "playbook", "p", "", "Expand a specific on-demand Playbook ID from the ConventionCard")

	cmd.AddCommand(
		newLintCmd(f, ioStreams),
		newInitCmd(f, ioStreams),
	)
	return cmd
}

func newLintCmd(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:   "lint",
		Short: "Validate structural integrity, unique rule IDs, playbook bodies, and analyzer bindings across all loaded ConventionCards",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cards, err := loadMergedCards(cmd, f)
			if err != nil {
				return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: err.Error()}
			}
			known := make(map[string]bool)
			for _, a := range golang.SupportedAnalyzers() {
				known[a] = true
			}
			for _, a := range manifest.SupportedAnalyzers() {
				known[a] = true
			}

			lintErrs := card.LintCards(cards, known)
			if output == "json" {
				enc := json.NewEncoder(ioStreams.Out)
				enc.SetIndent("", "  ")
				_ = enc.Encode(map[string]any{
					"cardsChecked": len(cards),
					"errors":       lintErrs,
					"status":       ternaryStatus(len(lintErrs) == 0),
				})
			} else if len(lintErrs) == 0 {
				fmt.Fprintf(ioStreams.Out, "[PASS] Validated %d ConventionCards across builtin/global/repo tiers (0 issues)\n", len(cards))
			} else {
				fmt.Fprintf(ioStreams.Out, "[FAIL] ConventionCard lint found %d issue(s):\n", len(lintErrs))
				for _, e := range lintErrs {
					fmt.Fprintf(ioStreams.Out, "  - %s\n", e)
				}
			}
			if len(lintErrs) > 0 {
				return &cmdutil.ExitError{Code: report.ExitViolation}
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "text", "Output format (text | json)")
	return cmd
}

func newInitCmd(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	var global, force, dryRun bool
	cmd := &cobra.Command{
		Use:   "init <card-name>",
		Short: "Create a custom ConventionCard + Playbook under .invar/conventions/ (or ~/.invar/conventions/ with --global)",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			ops, err := card.InitCustomCard(f.WorkDir(), args[0], global, force, dryRun)
			if err != nil {
				return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: err.Error()}
			}
			prefix := ""
			if dryRun {
				prefix = "[dry-run] "
			}
			for _, op := range ops {
				fmt.Fprintf(ioStreams.Out, "%s%-9s %s\n", prefix, op.Kind, op.Path)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&global, "global", false, "Initialize inside personal global memory (~/.invar/conventions)")
	cmd.Flags().BoolVar(&force, "force", false, "Overwrite existing files")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Preview without writing files")
	return cmd
}

func loadMergedCards(cmd *cobra.Command, f cmdutil.Factory) ([]compiler.ConventionCard, error) {
	if wsInfo, err := workspace.Discover(cmd.Context(), f.WorkDir(), ""); err == nil {
		bundle, _, bErr := f.Engine().LoadBundle(cmd.Context(), wsInfo.RootDir, "")
		if bErr != nil {
			return nil, bErr
		}
		return bundle.Cards, nil
	}
	builtin, err := conventions.LoadBuiltin()
	if err != nil {
		return nil, err
	}
	return card.ResolveCatalog(f.WorkDir(), builtin)
}

func ternaryStatus(ok bool) string {
	if ok {
		return "PASS"
	}
	return "FAIL"
}
