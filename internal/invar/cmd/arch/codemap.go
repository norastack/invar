package arch

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	cmdutil "github.com/norastack/invar/internal/invar/cmd/util"
	"github.com/norastack/invar/pkg/engine"
	"github.com/norastack/invar/pkg/report"
)

func init() { cmdutil.Register(cmdutil.GroupInspect, newCodeMapCmd) }

func newCodeMapCmd(f cmdutil.Factory, streams cmdutil.IOStreams) *cobra.Command {
	var output string
	var limit int
	var opt engine.RelationQuery

	c := &cobra.Command{
		Use:     "codemap [symbol|path|feature]",
		Aliases: []string{"code-map"},
		Short:   "Read the versioned Go Code Map snapshot (use update after tests or check for drift)",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 && args[0] == "watch" && cmd.ArgsLenAtDash() != 0 {
				return fmt.Errorf("watch was removed; use invar codemap update at completion, or -- watch to search by name")
			}
			if cmd.Flags().Changed("depth") && opt.Depth < 1 {
				return fmt.Errorf("--depth must be between 1 and 5")
			}
			if limit < 1 || limit > 100 {
				return fmt.Errorf("--limit must be between 1 and 100")
			}
			if output != "text" && output != "json" {
				return fmt.Errorf("unknown output format %q", output)
			}
			res, err := engine.QueryCodeMap(cmd.Context(), f.WorkDir(), strings.Join(args, ""), limit, opt)
			if err != nil {
				return err
			}
			if output == "json" {
				return json.NewEncoder(streams.Out).Encode(res)
			}
			fmt.Fprintf(streams.Out, "Code Map snapshot: %s\nIndex: %s\nRevision: %s · %d files\n", res.Root, res.IndexPath, res.Revision, res.Files)
			if len(res.Incomplete)+len(res.Excluded) > 0 {
				fmt.Fprintf(streams.ErrOut, "Partial graph: %d packages with unresolved types, %d files excluded by build constraints (see JSON).\n", len(res.Incomplete), len(res.Excluded))
			}
			if res.Relations != nil {
				fmt.Fprintf(streams.Out, "Roots: %s\n", strings.Join(res.Roots, ", "))
				for _, h := range res.Relations {
					extra := ""
					if h.Via != "" {
						extra = " via " + h.Via
					}
					fmt.Fprintf(streams.Out, "%d  %s:%d:%d  %s --%s/%s--> %s%s\n", h.Depth, h.File, h.Line, h.Column, h.From, h.Category, h.Kind, h.To, extra)
				}
				fmt.Fprintf(streams.Out, "%d relations (truncated=%t)\n", len(res.Relations), res.Truncated)
				return nil
			}
			for _, area := range slices.Sorted(maps.Keys(res.Areas)) {
				fmt.Fprintf(streams.Out, "%s: %d package dirs\n", area, res.Areas[area])
			}
			for _, h := range res.Hits {
				name := h.ID
				if name == "" {
					name = h.Name
				}
				fmt.Fprintf(streams.Out, "%s:%d  %s %s  %s  %s\n", h.File, h.Line, h.Kind, name, h.Signature, strings.Join(h.Features, ","))
			}
			for _, dir := range slices.Sorted(maps.Keys(res.Packages)) {
				p := res.Packages[dir]
				fmt.Fprintf(streams.Out, "%s  imports=%v  importedBy=%v  tests=%v\n", dir, p.Imports, p.ImportedBy, p.Tests)
			}
			fmt.Fprintf(streams.Out, "%d of %d matches\n", len(res.Hits), res.Total)
			return nil
		},
	}
	var format, entry string
	var source bool
	graph := &cobra.Command{Use: "graph", Short: "Export the verified call graph or a standalone offline page", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if source && format != "json" && format != "html" {
			return fmt.Errorf("--with-source requires json or html")
		}
		if format == "shell" {
			return engine.WriteGraphPage(streams.Out, nil, "")
		}
		export := engine.ExportCallGraph
		if source {
			export = engine.ExportSourceGraph
		}
		g, err := export(cmd.Context(), f.WorkDir(), entry)
		if err != nil {
			return err
		}
		switch format {
		case "json":
			return json.NewEncoder(streams.Out).Encode(g)
		case "html":
			return engine.WriteGraphPage(streams.Out, g, "")
		case "entries":
			return json.NewEncoder(streams.Out).Encode(g.Entries)
		default:
			return fmt.Errorf("unknown graph format %q", format)
		}
	}}
	graph.Flags().StringVar(&format, "format", "json", "json | entries | html | shell")
	graph.Flags().StringVar(&entry, "entry", "", "exact registration label or qualified symbol")
	graph.Flags().BoolVar(&source, "with-source", false, "include verified local Go method bodies in private exports")
	c.AddCommand(graph, semanticCommands(f, streams))
	c.PersistentFlags().StringVarP(&output, "output", "o", "text", "Output format (text | json)")
	c.Flags().StringVar(&opt.Relation, "relation", "", "calls | references | implementations | all | flow")
	c.Flags().StringVar(&opt.Direction, "direction", "", "out (forward), in (reverse), both (default)")
	c.Flags().IntVar(&opt.Depth, "depth", 0, "Follow 1–5 hops (default 1)")
	c.Flags().IntVar(&limit, "limit", 15, "Maximum number of hits (1–100)")
	for _, op := range []struct {
		name, desc string
		run        func(context.Context, string) (*engine.CodeMapChanges, error)
	}{
		{"update", "Regenerate versioned files after successful validation", engine.UpdateCodeMap},
		{"check", "Compare the snapshot with sources without writing (exit 1 on drift)", engine.CheckCodeMap},
	} {
		c.AddCommand(&cobra.Command{Use: op.name, Short: op.desc, Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
			if output != "text" && output != "json" {
				return fmt.Errorf("unknown output format %q", output)
			}
			result, err := op.run(cmd.Context(), f.WorkDir())
			if err != nil {
				return err
			}
			if output == "json" {
				if err := json.NewEncoder(streams.Out).Encode(result); err != nil {
					return err
				}
			} else {
				fmt.Fprintf(streams.Out, "Code Map %s: %d files · %d differences · %s\n", op.name, result.Files, len(result.Changed), result.Revision)
				if op.name == "update" && result.Pending > 0 {
					fmt.Fprintf(streams.Out, "Agent continuation: %d pending business entries. Use this session to complete invar codemap semantics plan and apply before sign-off.\n", result.Pending)
				}
				for _, item := range result.Changed {
					fmt.Fprintln(streams.Out, item)
				}
			}
			if op.name == "check" && len(result.Changed) > 0 {
				return &cmdutil.ExitError{Code: report.ExitViolation, Msg: "Code Map differs; run invar codemap update after tests"}
			}
			return nil
		}})
	}
	return c
}
