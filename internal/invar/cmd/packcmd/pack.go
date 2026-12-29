// Package packcmd implements `invar pack list|explain|init|test`.
package packcmd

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

// NewCommand constructs `invar pack`.
func NewCommand(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "pack",
		Short: "Inspect, author, and test Slot-Based PatternPacks",
	}
	cmd.AddCommand(
		newListCmd(f, ioStreams),
		newExplainCmd(f, ioStreams),
		newInitCmd(f, ioStreams),
		newTestCmd(f, ioStreams),
	)
	return cmd
}

func newListCmd(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List all available built-in, global (~/.invar/packs), and repo-local PatternPacks",
		RunE: func(cmd *cobra.Command, args []string) error {
			entries, _, err := pack.ResolveCatalog(f.WorkDir())
			if err != nil {
				return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: err.Error()}
			}
			if output == "json" {
				enc := json.NewEncoder(ioStreams.Out)
				enc.SetIndent("", "  ")
				return enc.Encode(entries)
			}
			for _, e := range entries {
				fmt.Fprintf(ioStreams.Out, "%-26s [%-7s] %s\n", e.Name, e.Pack.Origin, e.Pack.Metadata.Summary)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "text", "Output format (text | json)")
	return cmd
}

func newExplainCmd(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	var output string
	var section string
	cmd := &cobra.Command{
		Use:   "explain <pack>",
		Short: "Explain a PatternPack's decisionContract, variants, editableSlots, plumbing, invariants, or a reference section",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, catalog, err := pack.ResolveCatalog(f.WorkDir())
			if err != nil {
				return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: err.Error()}
			}
			entry, ok := catalog[args[0]]
			if !ok {
				return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: fmt.Sprintf("unknown PatternPack %q", args[0])}
			}
			if strings.TrimSpace(section) != "" {
				body, exists := entry.Pack.References[section]
				if !exists {
					var avail []string
					for _, ref := range entry.Pack.Spec.References {
						avail = append(avail, ref.ID)
					}
					return &cmdutil.ExitError{
						Code: report.ExitIncomplete,
						Msg:  fmt.Sprintf("unknown reference section %q on pack %q (available: %s)", section, args[0], strings.Join(avail, ", ")),
					}
				}
				if output == "json" {
					enc := json.NewEncoder(ioStreams.Out)
					enc.SetIndent("", "  ")
					return enc.Encode(map[string]any{"pack": entry.Name, "section": section, "body": body})
				}
				fmt.Fprintln(ioStreams.Out, strings.TrimSpace(body))
				return nil
			}
			if output == "json" {
				enc := json.NewEncoder(ioStreams.Out)
				enc.SetIndent("", "  ")
				return enc.Encode(entry)
			}
			fmt.Fprintf(ioStreams.Out, "Pack:    %s (%s)\nSummary: %s\n\n", entry.Name, entry.Pack.Origin, entry.Pack.Metadata.Summary)
			if entry.Pack.CardBody != "" {
				fmt.Fprintln(ioStreams.Out, strings.TrimSpace(entry.Pack.CardBody))
				fmt.Fprintln(ioStreams.Out)
			}
			if dc := entry.Pack.Spec.DecisionContract; dc != nil {
				fmt.Fprintln(ioStreams.Out, "Decision Contract:")
				if dc.Summary != "" {
					fmt.Fprintf(ioStreams.Out, "  %s\n", dc.Summary)
				}
				for _, rf := range dc.RequiredFacts {
					fmt.Fprintf(ioStreams.Out, "  - Fact [%s]: %s (default=%q)\n", rf.ID, rf.AskWhenMissing, rf.Default)
				}
				for _, se := range dc.SelectionTable {
					fmt.Fprintf(ioStreams.Out, "  - If %s => variant=%s (%s)\n", se.Condition, se.Variant, se.Notes)
				}
				fmt.Fprintln(ioStreams.Out)
			}
			if entry.Pack.Spec.Scaffold != nil {
				if len(entry.Pack.Spec.Scaffold.Variants) > 0 {
					fmt.Fprintf(ioStreams.Out, "Variants (default=%q):\n", entry.Pack.Spec.Scaffold.DefaultVariant)
					for _, v := range entry.Pack.Spec.Scaffold.Variants {
						fmt.Fprintf(ioStreams.Out, "  - %-20s %s\n", v.Name, v.Summary)
					}
					fmt.Fprintln(ioStreams.Out)
				}
				if len(entry.Pack.Spec.Scaffold.Actions) > 0 {
					fmt.Fprintf(ioStreams.Out, "Lifecycle Actions (default=%q):\n", entry.Pack.Spec.Scaffold.DefaultAction)
					for _, a := range entry.Pack.Spec.Scaffold.Actions {
						fmt.Fprintf(ioStreams.Out, "  - %-20s %s\n", a.Name, a.Summary)
					}
					fmt.Fprintln(ioStreams.Out)
				}
				fmt.Fprintln(ioStreams.Out, "Scaffold Parameters:")
				for k, sch := range entry.Pack.Spec.Scaffold.Params {
					fmt.Fprintf(ioStreams.Out, "  - %-16s type=%-12s required=%-5v default=%v\n", k, sch.Type, sch.Required, sch.Default)
				}
				fmt.Fprintln(ioStreams.Out, "\nEditable Slots:")
				for _, sl := range entry.Pack.Spec.Scaffold.EditableSlots {
					fmt.Fprintf(ioStreams.Out, "  - [%s] %s — %s\n", sl.ID, sl.Path, sl.Instruction)
				}
			}
			if len(entry.Pack.Spec.References) > 0 {
				fmt.Fprintln(ioStreams.Out, "\nOn-Demand References (--section <id>):")
				for _, ref := range entry.Pack.Spec.References {
					fmt.Fprintf(ioStreams.Out, "  - %-20s %s (when: %s)\n", ref.ID, ref.Title, ref.WhenToRead)
				}
			}
			fmt.Fprintln(ioStreams.Out, "\nEnforced Invariants:")
			for _, inv := range entry.Pack.Spec.Invariants {
				fmt.Fprintf(ioStreams.Out, "  - [%s] (%s) %s\n", inv.ID, inv.Kind, inv.Rationale)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "text", "Output format (text | json)")
	cmd.Flags().StringVarP(&section, "section", "s", "", "Read a specific on-demand reference section")
	return cmd
}

func newInitCmd(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	var global, force, dryRun bool
	cmd := &cobra.Command{
		Use:   "init <pack-name>",
		Short: "Create a custom PatternPack under .invar/packs/<pack-name>/ (or ~/.invar/packs/ with --global)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ops, err := pack.InitCustomPackAt(f.WorkDir(), args[0], global, force, dryRun)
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
	cmd.Flags().BoolVar(&global, "global", false, "Initialize inside personal global memory (~/.invar/packs)")
	cmd.Flags().BoolVar(&force, "force", false, "Overwrite existing files")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Preview without writing files")
	return cmd
}

func newTestCmd(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:   "test [pack-name]",
		Short: "Verify Generator-Gate Isomorphism across PatternPacks (generated templates must pass pack invariants)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			entries, catalog, err := pack.ResolveCatalog(f.WorkDir())
			if err != nil {
				return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: err.Error()}
			}
			var targets []pack.Entry
			if len(args) == 1 {
				e, ok := catalog[args[0]]
				if !ok {
					return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: fmt.Sprintf("unknown PatternPack %q", args[0])}
				}
				targets = []pack.Entry{e}
			} else {
				targets = entries
			}

			var results []pack.TestResult
			failed := 0
			for _, t := range targets {
				res := pack.TestPack(cmd.Context(), t)
				if res.Status != "PASS" && res.Status != "STATIC" {
					failed++
				}
				results = append(results, res)
			}

			if output == "json" {
				enc := json.NewEncoder(ioStreams.Out)
				enc.SetIndent("", "  ")
				_ = enc.Encode(results)
			} else {
				for _, r := range results {
					fmt.Fprintf(ioStreams.Out, "[%s] %-26s (%s, %d files)\n", r.Status, r.Pack, r.Tier, len(r.CreatedFiles))
					if r.Status == "STATIC" {
						fmt.Fprintln(ioStreams.Out, "  External templates checked. Run reviewed consumer tests separately.")
					}
					for _, limit := range r.NotRun {
						fmt.Fprintf(ioStreams.Out, "  [NOT RUN] %s\n", limit)
					}
					if r.Error != "" {
						fmt.Fprintf(ioStreams.Out, "  %s\n", strings.ReplaceAll(strings.TrimSpace(r.Error), "\n", "\n  "))
					}
				}
			}
			if failed > 0 {
				return &cmdutil.ExitError{Code: report.ExitViolation}
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "text", "Output format (text | json)")
	return cmd
}
