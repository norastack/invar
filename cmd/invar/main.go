package main

import (
	"os"

	"github.com/norastack/invar/internal/invar/cmd"
	_ "github.com/norastack/invar/internal/invar/cmd/all"
	cmdutil "github.com/norastack/invar/internal/invar/cmd/util"
	"github.com/norastack/invar/internal/invar/fsx"
	"github.com/norastack/invar/internal/invar/runtimebundle"
)

func main() {
	fsx.EnsureGoEnv(os.Args[1:]...)
	eng := runtimebundle.NewDefaultEngine()
	code := cmd.Execute(eng, os.Args[1:], cmdutil.StandardIOStreams())
	os.Exit(code)
}
