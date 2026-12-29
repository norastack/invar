// Package verifycmd implements `invar verify`, executing T3 completion static
// invariants + behavioral verifiers (`codegen.verify`, builds, tests, FeatureMap)
// and sealing a cryptographic `evidenceDigest`.
package verifycmd

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	cmdutil "github.com/norastack/invar/internal/invar/cmd/util"
	"github.com/norastack/invar/pkg/engine"
	"github.com/norastack/invar/pkg/report"
)

func init() {
	cmdutil.Register(cmdutil.GroupGovernance, NewCommand)
}

// NewCommand constructs `invar verify`.
func NewCommand(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	var profile string
	var scope string
	var baseRef string
	var trustedRef string
	var lockPolicy bool
	var output string

	cmd := &cobra.Command{
		Use:   "verify",
		Short: "Execute T3 completion invariants + behavioral verifiers (build, test, codegen, FeatureMap)",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := cmdutil.ValidateTrustedFlag(cmd); err != nil {
				return err
			}
			// Verifiers use their own process groups. Forward runner shutdown
			// through the context so they cannot outlive a cancelled CLI.
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			rep := f.Engine().Check(ctx, engine.CheckRequest{
				WorkspaceDir:     f.WorkDir(),
				Profile:          profile,
				Scope:            scope,
				BaseRef:          baseRef,
				TrustedPolicyRef: trustedRef,
				LockPolicy:       lockPolicy,
				RunVerifiers:     true,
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

	cmd.AddCommand(impactCommand(f, ioStreams))
	cmd.Flags().StringVar(&profile, "profile", "task", "Verification profile (task | ci | release)")
	cmd.Flags().StringVar(&scope, "scope", "diff", "Evaluation scope (diff | full)")
	cmd.Flags().StringVar(&baseRef, "base", "", "Base Git ref for diff scoping and arch diff")
	cmd.Flags().StringVar(&trustedRef, "trusted-policy-ref", "", "Load .invar/ contracts from a trusted Git ref")
	cmd.Flags().BoolVar(&lockPolicy, "lock-policy", false, "Fail if .invar/ was modified in working tree")
	cmd.Flags().StringVarP(&output, "output", "o", "text", "Output format (text | json | sarif)")
	return cmd
}
