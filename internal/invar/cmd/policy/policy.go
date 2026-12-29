// Package policy implements `invar policy validate` to verify `.invar/` YAML/JSON
// contract syntax, strict schemas, PatternPack bindings, and exception timestamps.
package policy

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	cmdutil "github.com/norastack/invar/internal/invar/cmd/util"
	"github.com/norastack/invar/internal/invar/workspace"
	"github.com/norastack/invar/pkg/report"
)

func init() {
	cmdutil.Register(cmdutil.GroupGovernance, NewCommand)
}

// NewCommand constructs `invar policy`.
func NewCommand(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "policy",
		Short: "Validate and inspect .invar/ governance contracts",
	}
	cmd.AddCommand(newValidateCmd(f, ioStreams))
	return cmd
}

func newValidateCmd(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	var trustedRef string
	var output string

	cmd := &cobra.Command{
		Use:   "validate",
		Short: "Strictly validate .invar/ contract schemas, bindings, and exception timestamps",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := cmdutil.ValidateTrustedFlag(cmd); err != nil {
				return err
			}
			ctx := cmd.Context()
			wsInfo, err := workspace.Discover(ctx, f.WorkDir(), "")
			if err != nil {
				return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: fmt.Sprintf("Policy validation failed: %v", err)}
			}
			bundle, _, err := f.Engine().LoadBundle(ctx, wsInfo.RootDir, trustedRef)
			if err != nil {
				return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: fmt.Sprintf("Policy validation failed: %v", err)}
			}

			if output == "json" {
				payload := map[string]any{
					"status":             "PASS",
					"project":            bundle.Config.Metadata.Project,
					"architectureDigest": bundle.ArchitectureDigest,
					"packsDigest":        bundle.PacksDigest,
					"policyDigest":       bundle.PolicyDigest,
					"components":         len(bundle.Architecture.Spec.Components),
					"policyBundles":      len(bundle.Policies),
					"activeExceptions":   len(bundle.ActiveExceptions),
					"expiredExceptions":  len(bundle.ExpiredExceptions),
				}
				enc := json.NewEncoder(ioStreams.Out)
				enc.SetIndent("", "  ")
				return enc.Encode(payload)
			}

			fmt.Fprintf(ioStreams.Out, "Policy VALID (%s)\n", bundle.Config.Metadata.Project)
			fmt.Fprintf(ioStreams.Out, "  architectureDigest: %s\n", bundle.ArchitectureDigest)
			fmt.Fprintf(ioStreams.Out, "  packsDigest:        %s\n", bundle.PacksDigest)
			fmt.Fprintf(ioStreams.Out, "  policyDigest:       %s\n", bundle.PolicyDigest)
			fmt.Fprintf(ioStreams.Out, "  components=%d policies=%d activeExceptions=%d expiredExceptions=%d\n",
				len(bundle.Architecture.Spec.Components),
				len(bundle.Policies),
				len(bundle.ActiveExceptions),
				len(bundle.ExpiredExceptions),
			)
			return nil
		},
	}

	cmd.Flags().StringVar(&trustedRef, "trusted-policy-ref", "", "Validate .invar/ from a trusted Git ref instead of working tree")
	cmd.Flags().StringVarP(&output, "output", "o", "text", "Output format (text | json)")
	return cmd
}
