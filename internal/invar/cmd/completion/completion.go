// Package completion implements `invar completion [bash|zsh|fish|powershell]`.
package completion

import (
	"fmt"

	"github.com/spf13/cobra"

	cmdutil "github.com/LiangNing7/invar/internal/invar/cmd/util"
)

func init() {
	cmdutil.Register(cmdutil.GroupOther, NewCommand)
}

// NewCommand constructs `invar completion`.
func NewCommand(_ cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	return &cobra.Command{
		Use:       "completion [bash|zsh|fish|powershell]",
		Short:     "Generate shell autocompletion scripts",
		ValidArgs: []string{"bash", "zsh", "fish", "powershell"},
		Args:      cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			root := cmd.Root()
			switch args[0] {
			case "bash":
				return root.GenBashCompletion(ioStreams.Out)
			case "zsh":
				return root.GenZshCompletion(ioStreams.Out)
			case "fish":
				return root.GenFishCompletion(ioStreams.Out, true)
			case "powershell":
				return root.GenPowerShellCompletionWithDesc(ioStreams.Out)
			default:
				return fmt.Errorf("unsupported shell %q", args[0])
			}
		},
	}
}
