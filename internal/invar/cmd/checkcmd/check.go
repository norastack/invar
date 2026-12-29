// Package checkcmd implements `invar check`, executing static architectural and
// semantic invariants across per-edit (T2) and completion/fast (T3) profiles.
package checkcmd

import (
	"fmt"

	"github.com/spf13/cobra"

	cmdutil "github.com/norastack/invar/internal/invar/cmd/util"
	"github.com/norastack/invar/pkg/engine"
	"github.com/norastack/invar/pkg/report"
)

func init() {
	cmdutil.Register(cmdutil.GroupGovernance, NewCommand)
}

// NewCommand constructs `invar check`.
func NewCommand(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	var profile string
	var scope string
	var baseRef string
	var trustedRef string
	var lockPolicy bool
	var files []string
	var output string

	cmd := &cobra.Command{
		Use:   "check",
		Short: "Evaluate architectural and semantic invariants (T2 edit / T3 fast)",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := cmdutil.ValidateTrustedFlag(cmd); err != nil {
				return err
			}
			targetFiles := append([]string(nil), files...)
			targetFiles = append(targetFiles, args...)

			rep := f.Engine().Check(cmd.Context(), engine.CheckRequest{
				WorkspaceDir:     f.WorkDir(),
				Profile:          profile,
				Scope:            scope,
				BaseRef:          baseRef,
				TrustedPolicyRef: trustedRef,
				LockPolicy:       lockPolicy,
				TargetFiles:      targetFiles,
				RunVerifiers:     false,
			})
			if err := report.Write(ioStreams.Out, rep, output); err != nil {
				return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: fmt.Sprintf("format output: %v", err)}
			}
			if rep.ExitCode != report.ExitPass {
				return &cmdutil.ExitError{Code: rep.ExitCode}
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&profile, "profile", "fast", "Execution profile (edit | fast | task | ci)")
	cmd.Flags().StringVar(&scope, "scope", "full", "Evaluation scope (full | diff)")
	cmd.Flags().StringVar(&baseRef, "base", "", "Base Git ref for diff scoping and arch diff")
	cmd.Flags().StringVar(&trustedRef, "trusted-policy-ref", "", "Load .invar/ contracts from a trusted Git ref")
	cmd.Flags().BoolVar(&lockPolicy, "lock-policy", false, "Fail if .invar/ was modified in working tree")
	cmd.Flags().StringSliceVar(&files, "file", nil, "Specific file(s) edited (used with --profile edit)")
	cmd.Flags().StringVarP(&output, "output", "o", "text", "Output format (text | json | sarif)")
	return cmd
}
