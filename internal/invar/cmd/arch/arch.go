// Package arch implements `invar arch map`, `invar arch graph`, and `invar arch diff`
// for T0 architecture context inspection and CODEOWNERS review of `.invar/` contract deltas.
package arch

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	cmdutil "github.com/LiangNing7/invar/internal/invar/cmd/util"
	"github.com/LiangNing7/invar/internal/invar/compiler"
	"github.com/LiangNing7/invar/internal/invar/convention/card"
	"github.com/LiangNing7/invar/internal/invar/convention/check"
	"github.com/LiangNing7/invar/internal/invar/workspace"
	"github.com/LiangNing7/invar/pkg/ir"
	"github.com/LiangNing7/invar/pkg/report"
)

func init() {
	cmdutil.Register(cmdutil.GroupInspect, NewCommand)
}

// NewCommand constructs `invar arch`.
func NewCommand(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "arch",
		Short: "Inspect T0 architecture context, topology graphs, and .invar/ contract diffs",
	}
	cmd.AddCommand(
		newMapCmd(f, ioStreams),
		newGraphCmd(f, ioStreams),
		newDiffCmd(f, ioStreams),
	)
	return cmd
}

type archMapOutput struct {
	TargetPath            string                      `json:"targetPath,omitempty"`
	MatchedComponent      *compiler.ComponentSpec     `json:"matchedComponent,omitempty"`
	MatchedRing           string                      `json:"matchedRing,omitempty"`
	ArchetypeBindings     []compiler.ArchetypeBinding `json:"archetypeBindings,omitempty"`
	TriggeredConventions  []card.TriggeredSummary     `json:"triggeredConventions,omitempty"`
	FoundationalAllowlist []string                    `json:"foundationalAllowlist,omitempty"`
	ConfinedSDKs          []compiler.ConfinedDepRule  `json:"confinedSDKs,omitempty"`
}

func newMapCmd(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:   "map [path]",
		Short: "Inspect component/ring boundaries, bound PatternPacks, and auto-triggered ConventionCards for a path (T0)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			targetPath := ""
			if len(args) > 0 {
				targetPath = strings.TrimSuffix(filepath.ToSlash(args[0]), "/")
			}
			wsInfo, err := workspace.Discover(cmd.Context(), f.WorkDir(), "")
			if err != nil {
				return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: fmt.Sprintf("discover workspace: %v", err)}
			}
			bundle, _, err := f.Engine().LoadBundle(cmd.Context(), wsInfo.RootDir, "")
			if err != nil {
				return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: fmt.Sprintf("load bundle: %v", err)}
			}

			var paths, imports []string
			if targetPath != "" {
				paths = []string{targetPath, targetPath + "/placeholder.go"}
				if pg, _, _, gErr := f.Engine().BuildFullGraph(cmd.Context(), wsInfo.RootDir); gErr == nil {
					for _, e := range pg.Edges {
						if e.FromRelDir == targetPath || e.File == targetPath || strings.HasPrefix(e.FromRelDir, targetPath+"/") {
							imports = append(imports, e.ToTarget)
						}
					}
				}
			}

			triggered := card.MatchCards(bundle.Cards, paths, imports)

			var matchedComp *compiler.ComponentSpec
			var matchedRing string
			if targetPath != "" {
				for i := range bundle.Architecture.Spec.Components {
					comp := &bundle.Architecture.Spec.Components[i]
					if targetPath == comp.Root || strings.HasPrefix(targetPath, comp.Root+"/") || check.MatchGlob(comp.Root, targetPath) {
						matchedComp = comp
						for rName, rSpec := range comp.Rings {
							if check.MatchAnyGlob(rSpec.Paths, targetPath) {
								matchedRing = rName
								break
							}
						}
						break
					}
				}
			}

			out := archMapOutput{
				TargetPath:            targetPath,
				MatchedComponent:      matchedComp,
				MatchedRing:           matchedRing,
				ArchetypeBindings:     bundle.Architecture.Spec.ArchetypeBindings,
				TriggeredConventions:  triggered,
				FoundationalAllowlist: bundle.Architecture.Spec.ExternalDependencies.FoundationalAllowlist,
				ConfinedSDKs:          bundle.Architecture.Spec.ExternalDependencies.Confined,
			}

			switch strings.ToLower(output) {
			case "json":
				enc := json.NewEncoder(ioStreams.Out)
				enc.SetIndent("", "  ")
				return enc.Encode(out)
			case "text", "":
				fmt.Fprintf(ioStreams.Out, "Architecture Map: %s\n", bundle.Architecture.Metadata.Name)
				if targetPath != "" {
					fmt.Fprintf(ioStreams.Out, "Target Path:      %s\n", targetPath)
				}
				if matchedComp != nil {
					fmt.Fprintf(ioStreams.Out, "Component:        %s (root=%s, pattern=%s, composedBy=%v)\n",
						matchedComp.Name, matchedComp.Root, matchedComp.Pattern, matchedComp.ComposedBy)
					if matchedRing != "" {
						fmt.Fprintf(ioStreams.Out, "Matched Ring:     %s\n", matchedRing)
					}
				}
				if len(out.ArchetypeBindings) > 0 {
					fmt.Fprintln(ioStreams.Out, "Bound PatternPacks:")
					for _, b := range out.ArchetypeBindings {
						fmt.Fprintf(ioStreams.Out, "  - %s -> %s\n", b.ID, b.Uses)
					}
				}
				if len(triggered) > 0 {
					fmt.Fprintln(ioStreams.Out, "Auto-Triggered ConventionCards:")
					for _, tc := range triggered {
						fmt.Fprintf(ioStreams.Out, "  - %s (%s)\n", tc.Name, tc.MatchedWhy)
					}
				}
				return nil
			default:
				return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: fmt.Sprintf("unsupported output format %q (expected text or json)", output)}
			}
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "text", "Output format (text | json)")
	return cmd
}

func newGraphCmd(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	var format string
	cmd := &cobra.Command{
		Use:   "graph",
		Short: "Render the normalized ProjectGraph IR as Mermaid or JSON",
		RunE: func(cmd *cobra.Command, args []string) error {
			pg, _, _, err := f.Engine().BuildFullGraph(cmd.Context(), f.WorkDir())
			if err != nil {
				return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: fmt.Sprintf("build graph: %v", err)}
			}

			switch strings.ToLower(format) {
			case "json":
				enc := json.NewEncoder(ioStreams.Out)
				enc.SetIndent("", "  ")
				return enc.Encode(pg)
			case "mermaid", "":
				_, err := ioStreams.Out.Write([]byte(renderMermaid(pg)))
				return err
			default:
				return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: fmt.Sprintf("unsupported graph format %q (expected mermaid or json)", format)}
			}
		},
	}
	cmd.Flags().StringVar(&format, "format", "mermaid", "Graph output format (mermaid | json)")
	return cmd
}

func newDiffCmd(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:   "diff [base-ref]",
		Short: "Compute structured architectural contract delta against base-ref (defaults to HEAD)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			baseRef := "HEAD"
			if len(args) > 0 && args[0] != "" {
				baseRef = args[0]
			}
			diffRep, err := f.Engine().ArchDiff(cmd.Context(), f.WorkDir(), baseRef)
			if err != nil {
				return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: fmt.Sprintf("arch diff failed: %v", err)}
			}

			switch strings.ToLower(output) {
			case "json":
				enc := json.NewEncoder(ioStreams.Out)
				enc.SetIndent("", "  ")
				return enc.Encode(diffRep)
			case "markdown", "md", "text", "":
				if diffRep.MarkdownSummary != "" {
					fmt.Fprintln(ioStreams.Out, diffRep.MarkdownSummary)
					return nil
				}
				fmt.Fprintf(ioStreams.Out, "ArchDiff against %s: hasChanges=%v risk=%s\n", diffRep.BaseRef, diffRep.HasChanges, diffRep.RiskLevel)
				for _, c := range diffRep.Changes {
					fmt.Fprintf(ioStreams.Out, "  - [%s] %s %s: %s\n", c.Action, c.Category, c.Subject, c.Detail)
				}
				return nil
			default:
				return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: fmt.Sprintf("unsupported output format %q (expected text, markdown, or json)", output)}
			}
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "markdown", "Output format (markdown | text | json)")
	return cmd
}

func renderMermaid(pg *ir.ProjectGraph) string {
	var b bytes.Buffer
	b.WriteString("flowchart TD\n")
	unitDirs := make([]string, 0, len(pg.Units))
	for _, u := range pg.Units {
		if u.RelDir != "" {
			unitDirs = append(unitDirs, u.RelDir)
		}
	}
	sort.Strings(unitDirs)
	for _, d := range unitDirs {
		id := sanitizeNodeID(d)
		fmt.Fprintf(&b, "  %s[\"%s\"]\n", id, d)
	}

	seen := make(map[string]bool)
	var edgeLines []string
	for _, e := range pg.Edges {
		if e.IsExternal || e.IsStdlib || e.FromRelDir == "" || e.ToRelDir == "" || e.FromRelDir == e.ToRelDir {
			continue
		}
		key := e.FromRelDir + "->" + e.ToRelDir
		if seen[key] {
			continue
		}
		seen[key] = true
		edgeLines = append(edgeLines, fmt.Sprintf("  %s --> %s", sanitizeNodeID(e.FromRelDir), sanitizeNodeID(e.ToRelDir)))
	}
	sort.Strings(edgeLines)
	for _, line := range edgeLines {
		b.WriteString(line + "\n")
	}
	return b.String()
}

func sanitizeNodeID(rel string) string {
	r := strings.NewReplacer("/", "_", "-", "_", ".", "_")
	return "u_" + r.Replace(rel)
}
