// Package newcmd implements `invar new <pack> -p key=val ...`, scaffolding 90%
// invariant plumbing and returning exact 10% fillSlots + wiringChecklist.
package newcmd

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	cmdutil "github.com/norastack/invar/internal/invar/cmd/util"
	"github.com/norastack/invar/internal/invar/pack"
	"github.com/norastack/invar/pkg/report"
)

func init() {
	cmdutil.Register(cmdutil.GroupPacks, NewCommand)
}

// NewCommand constructs `invar new`.
func NewCommand(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	var paramFlags []string
	var variant, expected string
	var action string
	var dryRun bool
	var force bool
	var output string

	cmd := &cobra.Command{
		Use:   "new <pack>",
		Short: "Scaffold a PatternPack with invariant plumbing and structured fill-in slots",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			params := make(map[string]any, len(paramFlags))
			for _, kv := range paramFlags {
				idx := strings.IndexByte(kv, '=')
				if idx <= 0 {
					return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: fmt.Sprintf("invalid -p parameter %q (expected key=value)", kv)}
				}
				params[strings.TrimSpace(kv[:idx])] = strings.TrimSpace(kv[idx+1:])
			}

			res, err := pack.ScaffoldWithOptions(f.WorkDir(), args[0], pack.ScaffoldOptions{
				ExpectedPlan: expected,
				Variant:      variant,
				Action:       action,
				Params:       params,
				Force:        force,
				DryRun:       dryRun,
			})
			if err != nil {
				return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: err.Error()}
			}

			if output == "json" {
				enc := json.NewEncoder(ioStreams.Out)
				enc.SetIndent("", "  ")
				return enc.Encode(res)
			}

			prefix := ""
			if res.DryRun {
				prefix = "[dry-run] "
			}
			qual := ""
			if res.Variant != "" || res.Action != "" {
				qual = fmt.Sprintf(" (variant=%s action=%s)", res.Variant, res.Action)
			}
			fmt.Fprintf(ioStreams.Out, "%sScaffolded PatternPack %q%s\n", prefix, res.Pack, qual)
			fmt.Fprintf(ioStreams.Out, "  SOURCE %s\n  PLAN %s\n", res.Origin, res.PlanDigest)
			for _, cf := range res.CreatedFiles {
				fmt.Fprintf(ioStreams.Out, "  CREATED  %s\n", cf)
			}
			for _, pf := range res.PatchedFiles {
				fmt.Fprintf(ioStreams.Out, "  PATCHED  %s\n", pf)
			}
			for _, sf := range res.SkippedFiles {
				fmt.Fprintf(ioStreams.Out, "  SKIPPED  %s\n", sf)
			}
			if len(res.WiringFallbacks) > 0 {
				fmt.Fprintln(ioStreams.Out, "\nWiring Fallbacks (No wiring anchor found; manual wiring required):")
				for i, fb := range res.WiringFallbacks {
					fmt.Fprintf(ioStreams.Out, "  %d. %s\n", i+1, fb)
				}
			}
			if len(res.FillSlots) > 0 {
				fmt.Fprintln(ioStreams.Out, "\nFill Slots (Code evolves here):")
				for _, sl := range res.FillSlots {
					fmt.Fprintf(ioStreams.Out, "  - [%s] %s (%s)\n      %s\n", sl.ID, sl.Path, strings.Join(sl.Symbols, ", "), sl.Instruction)
				}
			}
			if len(res.ProtectedPlumbing) > 0 {
				fmt.Fprintln(ioStreams.Out, "\nProtected Plumbing (Architecture holds here):")
				for _, pp := range res.ProtectedPlumbing {
					fmt.Fprintf(ioStreams.Out, "  - %s\n", pp)
				}
			}
			if len(res.WiringChecklist) > 0 {
				fmt.Fprintln(ioStreams.Out, "\nWiring Checklist (Required before T3 completion):")
				for i, step := range res.WiringChecklist {
					fmt.Fprintf(ioStreams.Out, "  %d. %s\n", i+1, step)
				}
			}
			return nil
		},
	}

	cmd.Flags().StringArrayVarP(&paramFlags, "param", "p", nil, "Template parameter key=value (repeatable)")
	cmd.Flags().StringVar(&expected, "expect-plan", "", "Require a matching preview plan digest")
	cmd.Flags().StringVar(&variant, "variant", "", "PatternPack variant (see `invar pack explain <pack>`)")
	cmd.Flags().StringVar(&action, "action", "", "PatternPack lifecycle action (e.g. bootstrap-group, add-kind)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Preview scaffolded files and slots without writing to disk")
	cmd.Flags().BoolVar(&force, "force", false, "Overwrite existing slot files")
	cmd.Flags().StringVarP(&output, "output", "o", "text", "Output format (text | json)")
	return cmd
}
