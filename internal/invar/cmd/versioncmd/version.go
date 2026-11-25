// Package versioncmd implements `invar version`.
package versioncmd

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	cmdutil "github.com/LiangNing7/invar/internal/invar/cmd/util"
	"github.com/LiangNing7/invar/internal/invar/version"
)

func init() {
	cmdutil.Register(cmdutil.GroupOther, NewCommand)
}

// NewCommand constructs `invar version`.
func NewCommand(_ cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Print Invar build and runtime version metadata",
		RunE: func(cmd *cobra.Command, args []string) error {
			info := version.Get()
			if output == "json" {
				enc := json.NewEncoder(ioStreams.Out)
				enc.SetIndent("", "  ")
				return enc.Encode(info)
			}
			fmt.Fprintf(ioStreams.Out, "invar %s (commit=%s built=%s go=%s platform=%s)\n",
				info.GitVersion, info.GitCommit, info.BuildDate, info.GoVersion, info.Platform)
			return nil
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "text", "Output format (text | json)")
	return cmd
}
