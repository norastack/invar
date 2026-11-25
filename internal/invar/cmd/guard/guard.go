// Package guard implements `invar guard --pre-write <path>`, the sub-10ms T1
// PreToolUse gate that blocks unclaimed directories, forbidden PatternPack files,
// and locked `.invar/` edits before disk writes occur.
package guard

import (
	"fmt"

	"github.com/spf13/cobra"

	cmdutil "github.com/LiangNing7/invar/internal/invar/cmd/util"
	"github.com/LiangNing7/invar/pkg/engine"
	"github.com/LiangNing7/invar/pkg/report"
)

func init() {
	cmdutil.Register(cmdutil.GroupGovernance, NewCommand)
}

// NewCommand constructs `invar guard`.
func NewCommand(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	var preWritePath string
	var lockPolicy bool
	var trustedRef string
	var output string

	cmd := &cobra.Command{
		Use:   "guard",
		Short: "Sub-10ms pre-write architectural boundary guard (T1 PreToolUse hook)",
		RunE: func(cmd *cobra.Command, args []string) error {
			if preWritePath == "" && len(args) > 0 {
				preWritePath = args[0]
			}
			if preWritePath == "" {
				return &cmdutil.ExitError{
					Code: report.ExitIncomplete,
					Msg:  "guard requires --pre-write <path>",
				}
			}

			rep := f.Engine().Check(cmd.Context(), engine.CheckRequest{
				WorkspaceDir:     f.WorkDir(),
				Profile:          "pre-write",
				Scope:            "diff",
				TrustedPolicyRef: trustedRef,
				LockPolicy:       lockPolicy,
				PreWriteTarget:   preWritePath,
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

	cmd.Flags().StringVar(&preWritePath, "pre-write", "", "Candidate file path about to be created or edited")
	cmd.Flags().BoolVar(&lockPolicy, "lock-policy", false, "Forbid writing or modifying files inside .invar/")
	cmd.Flags().StringVar(&trustedRef, "trusted-policy-ref", "", "Load .invar/ contracts from a trusted Git ref")
	cmd.Flags().StringVarP(&output, "output", "o", "text", "Output format (text | json | sarif)")
	return cmd
}
