// Package baseline implements `invar baseline snapshot`, freezing legacy brownfield
// findings by line-resilient SHA-256 fingerprint into `.invar/baseline.json` so
// newly introduced regressions fail closed immediately.
package baseline

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"time"

	"github.com/spf13/cobra"

	cmdutil "github.com/LiangNing7/invar/internal/invar/cmd/util"
	"github.com/LiangNing7/invar/internal/invar/compiler"
	"github.com/LiangNing7/invar/internal/invar/fsx"
	"github.com/LiangNing7/invar/internal/invar/workspace"
	"github.com/LiangNing7/invar/pkg/engine"
	"github.com/LiangNing7/invar/pkg/report"
)

func init() {
	cmdutil.Register(cmdutil.GroupGovernance, NewCommand)
}

// NewCommand constructs `invar baseline`.
func NewCommand(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "baseline",
		Short: "Manage brownfield .invar/baseline.json fingerprint snapshots",
	}
	cmd.AddCommand(newSnapshotCmd(f, ioStreams))
	return cmd
}

func newSnapshotCmd(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	var dryRun bool

	cmd := &cobra.Command{
		Use:   "snapshot",
		Short: "Record current diagnostics into .invar/baseline.json",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			wsInfo, err := workspace.Discover(ctx, f.WorkDir(), "")
			if err != nil {
				return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: err.Error()}
			}

			rep := f.Engine().Check(ctx, engine.CheckRequest{
				WorkspaceDir: wsInfo.RootDir,
				Profile:      "fast",
				Scope:        "full",
			})
			if rep.Status == report.StatusIncomplete {
				return &cmdutil.ExitError{Code: rep.ExitCode, Msg: fmt.Sprintf("cannot snapshot incomplete run: %s", rep.IncompleteReason)}
			}

			seen := make(map[string]compiler.BaselineEntry)
			for _, d := range rep.Diagnostics {
				d.EnsureFingerprint()
				seen[d.Fingerprint] = compiler.BaselineEntry{
					RuleID:      d.RuleID,
					Path:        d.Path,
					Fingerprint: d.Fingerprint,
				}
			}

			entries := make([]compiler.BaselineEntry, 0, len(seen))
			for _, e := range seen {
				entries = append(entries, e)
			}
			sort.Slice(entries, func(i, j int) bool {
				if entries[i].Path != entries[j].Path {
					return entries[i].Path < entries[j].Path
				}
				if entries[i].RuleID != entries[j].RuleID {
					return entries[i].RuleID < entries[j].RuleID
				}
				return entries[i].Fingerprint < entries[j].Fingerprint
			})

			bl := compiler.Baseline{
				SchemaVersion: report.SchemaVersionV1Alpha1,
				GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
				Entries:       entries,
			}
			data, err := json.MarshalIndent(bl, "", "  ")
			if err != nil {
				return err
			}
			data = append(data, '\n')

			wsFS, err := fsx.NewOsFS(wsInfo.RootDir)
			if err != nil {
				return err
			}
			fm := fsx.NewFileManager(wsFS, true, dryRun)
			if _, err := fm.WriteAlways(filepath.ToSlash(".invar/baseline.json"), data); err != nil {
				return err
			}

			prefix := ""
			if dryRun {
				prefix = "[dry-run] "
			}
			fmt.Fprintf(ioStreams.Out, "%sBaseline snapshot written to .invar/baseline.json (%d entries)\n", prefix, len(entries))
			return nil
		},
	}

	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Preview baseline snapshot without writing .invar/baseline.json")
	return cmd
}
