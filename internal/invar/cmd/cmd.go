// Package cmd constructs the root invar Cobra command and implements lightweight
// $PATH plugin discovery ("invar-<subcmd>") without pulling in k8s.io/kubectl.
package cmd

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"

	cmdutil "github.com/LiangNing7/invar/internal/invar/cmd/util"
	"github.com/LiangNing7/invar/pkg/engine"
	"github.com/LiangNing7/invar/pkg/report"
)

// NewRootCommand builds the root `invar` CLI command.
func NewRootCommand(eng *engine.Engine, ioStreams cmdutil.IOStreams) *cobra.Command {
	var workDir string

	root := &cobra.Command{
		Use:   "invar",
		Short: "Invar — Deterministic architectural invariants & verification engine (Code evolves. Architecture holds.)",
		Long: `Invar keeps software architecture invariant while Coding Agents evolve code at high velocity.

Code evolves [in slots]. Architecture holds [in plumbing].`,
		SilenceUsage:  true,
		SilenceErrors: true,
	}

	root.PersistentFlags().StringVarP(&workDir, "workdir", "C", "", "Target repository directory (defaults to current working directory)")

	factory := &lazyFactory{
		eng: eng,
		dirFn: func() string {
			if workDir != "" {
				return workDir
			}
			wd, _ := os.Getwd()
			return wd
		},
	}

	cmdutil.BuildRegistered(root, factory, ioStreams)
	return root
}

type lazyFactory struct {
	eng   *engine.Engine
	dirFn func() string
}

func (l *lazyFactory) Engine() *engine.Engine { return l.eng }
func (l *lazyFactory) WorkDir() string        { return l.dirFn() }

// Execute runs the CLI and translates errors into deterministic Fail-Closed exit codes.
// When an unknown top-level subcommand "foo" is invoked and "invar-foo" exists in $PATH,
// it delegates cleanly to that external plugin binary.
func Execute(eng *engine.Engine, args []string, ioStreams cmdutil.IOStreams) int {
	root := NewRootCommand(eng, ioStreams)
	root.SetArgs(args)
	root.SetIn(ioStreams.In)
	root.SetOut(ioStreams.Out)
	root.SetErr(ioStreams.ErrOut)

	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		if _, _, findErr := root.Find(args); findErr != nil && args[0] != "help" {
			if code, handled := tryExternalPlugin(args, ioStreams); handled {
				return code
			}
		}
	}

	if err := root.Execute(); err != nil {
		var exitErr *cmdutil.ExitError
		if errors.As(err, &exitErr) {
			if exitErr.Msg != "" {
				fmt.Fprintln(ioStreams.ErrOut, exitErr.Msg)
			}
			return exitErr.Code
		}
		fmt.Fprintf(ioStreams.ErrOut, "Error: %v\n", err)
		return report.ExitIncomplete
	}
	return report.ExitPass
}

func tryExternalPlugin(args []string, ioStreams cmdutil.IOStreams) (int, bool) {
	pluginName := "invar-" + args[0]
	bin, err := exec.LookPath(pluginName)
	if err != nil {
		return 0, false
	}
	c := exec.Command(bin, args[1:]...)
	c.Stdin = ioStreams.In
	c.Stdout = ioStreams.Out
	c.Stderr = ioStreams.ErrOut
	if runErr := c.Run(); runErr != nil {
		var ee *exec.ExitError
		if errors.As(runErr, &ee) {
			return ee.ExitCode(), true
		}
		fmt.Fprintf(ioStreams.ErrOut, "Plugin %s error: %v\n", pluginName, runErr)
		return report.ExitIncomplete, true
	}
	return report.ExitPass, true
}
