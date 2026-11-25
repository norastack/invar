package main

import (
	"os"

	"github.com/LiangNing7/invar/internal/invar/cmd"
	_ "github.com/LiangNing7/invar/internal/invar/cmd/all"
	cmdutil "github.com/LiangNing7/invar/internal/invar/cmd/util"
	"github.com/LiangNing7/invar/internal/invar/fsx"
	"github.com/LiangNing7/invar/internal/invar/runtimebundle"
)

func main() {
	fsx.EnsureGoEnv(os.Args[1:]...)
	eng := runtimebundle.NewDefaultEngine()
	code := cmd.Execute(eng, os.Args[1:], cmdutil.StandardIOStreams())
	os.Exit(code)
}
