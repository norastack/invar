package verifycmd

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	cmdutil "github.com/norastack/invar/internal/invar/cmd/util"
	"github.com/norastack/invar/internal/invar/verifier"
)

func impactCommand(f cmdutil.Factory, streams cmdutil.IOStreams) *cobra.Command {
	var before []string
	var policy string
	cmd := &cobra.Command{
		Use: "impact", Short: "Select PR packages and features from NUL-separated Git paths on stdin", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if strings.TrimSpace(policy) == "" {
				return fmt.Errorf("impact requires --trusted-policy-ref")
			}
			raw, err := io.ReadAll(streams.In)
			if err != nil {
				return fmt.Errorf("read PR paths: %w", err)
			}
			if len(raw) == 0 || raw[len(raw)-1] != 0 {
				return fmt.Errorf("empty or truncated PR paths")
			}
			root := f.WorkDir()
			bundle, _, err := f.Engine().LoadBundle(cmd.Context(), root, policy)
			if err != nil {
				return err
			}
			result, err := verifier.SelectImpact(cmd.Context(), bundle, before, root, strings.Split(string(raw[:len(raw)-1]), "\x00"))
			if err != nil {
				return err
			}
			return json.NewEncoder(streams.Out).Encode(result)
		},
	}
	cmd.Flags().StringArrayVar(&before, "before", nil, "Absolute path to an old checkout (repeatable)")
	cmd.Flags().StringVar(&policy, "trusted-policy-ref", "", "Trusted target SHA")
	return cmd
}
