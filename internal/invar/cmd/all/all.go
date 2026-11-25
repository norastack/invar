// Package all registers all built-in Invar CLI subcommands via side-effect imports.
package all

import (
	_ "github.com/LiangNing7/invar/internal/invar/cmd/arch"
	_ "github.com/LiangNing7/invar/internal/invar/cmd/baseline"
	_ "github.com/LiangNing7/invar/internal/invar/cmd/blueprintcmd"
	_ "github.com/LiangNing7/invar/internal/invar/cmd/checkcmd"
	_ "github.com/LiangNing7/invar/internal/invar/cmd/completion"
	_ "github.com/LiangNing7/invar/internal/invar/cmd/conventioncmd"
	_ "github.com/LiangNing7/invar/internal/invar/cmd/featurecmd"
	_ "github.com/LiangNing7/invar/internal/invar/cmd/guard"
	_ "github.com/LiangNing7/invar/internal/invar/cmd/idecmd"
	_ "github.com/LiangNing7/invar/internal/invar/cmd/initcmd"
	_ "github.com/LiangNing7/invar/internal/invar/cmd/mcpcmd"
	_ "github.com/LiangNing7/invar/internal/invar/cmd/newcmd"
	_ "github.com/LiangNing7/invar/internal/invar/cmd/packcmd"
	_ "github.com/LiangNing7/invar/internal/invar/cmd/policy"
	_ "github.com/LiangNing7/invar/internal/invar/cmd/rules"
	_ "github.com/LiangNing7/invar/internal/invar/cmd/verifycmd"
	_ "github.com/LiangNing7/invar/internal/invar/cmd/versioncmd"
)
