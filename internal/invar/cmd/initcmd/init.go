// Package initcmd implements `invar init`, scaffolding a clean `.invar/` contract
// layout into a target repository.
package initcmd

import (
	"fmt"
	"path/filepath"

	"github.com/spf13/cobra"

	cmdutil "github.com/LiangNing7/invar/internal/invar/cmd/util"
	"github.com/LiangNing7/invar/internal/invar/fsx"
)

func init() {
	cmdutil.Register(cmdutil.GroupGovernance, NewCommand)
}

// NewCommand constructs `invar init`.
func NewCommand(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	var preset string
	var force bool
	var dryRun bool

	cmd := &cobra.Command{
		Use:   "init",
		Short: "Initialize a deterministic .invar/ governance directory",
		RunE: func(cmd *cobra.Command, args []string) error {
			workDir := f.WorkDir()
			wsFS, err := fsx.NewOsFS(workDir)
			if err != nil {
				return err
			}
			fm := fsx.NewFileManager(wsFS, force, dryRun)
			projectName := filepath.Base(wsFS.Root())
			if projectName == "" || projectName == "." || projectName == "/" {
				projectName = "app"
			}

			files, err := starterFiles(preset, projectName)
			if err != nil {
				return err
			}

			for _, item := range files {
				if _, err := fm.WriteManaged(item.path, []byte(item.content), false); err != nil {
					return err
				}
			}

			prefix := ""
			if dryRun {
				prefix = "[dry-run] "
			}
			for _, op := range fm.Ops() {
				fmt.Fprintf(ioStreams.Out, "%s%-9s %s\n", prefix, op.Kind, op.Path)
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&preset, "preset", "hexagonal-go", "Architecture starter preset (hexagonal-go | minimal)")
	cmd.Flags().BoolVar(&force, "force", false, "Overwrite existing .invar/ files")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Preview file operations without writing to disk")
	return cmd
}

type fileSpec struct {
	path    string
	content string
}

func starterFiles(preset, projectName string) ([]fileSpec, error) {
	switch preset {
	case "hexagonal-go", "minimal", "":
	default:
		return nil, fmt.Errorf("unknown preset %q (supported: hexagonal-go, minimal)", preset)
	}

	cfgYAML := fmt.Sprintf(`apiVersion: invar.dev/v1alpha1
kind: Config
metadata:
  project: %s
spec:
  drivers:
    - language: go
      include: ["./..."]
  governance:
    trustedBaseRef: HEAD
    lockPolicyByDefault: false
    forbidInlineSuppressions: true
    failOnWarn: false
    maxAutoRepairRounds: 3
  profiles:
    pre-write:
      timeout: 500ms
      phase: pre-write
      analyzers: [arch.unclaimed, archetype.forbid-files, policy.lock]
    edit:
      timeout: 5s
      phase: per-edit
      analyzers: [arch.*, suppression.*, go.*]
    fast:
      timeout: 15s
      phase: completion
      analyzers: [arch.*, archetype.*, suppression.*, go.*]
    task:
      timeout: 3m
      phase: completion
      analyzers: ["@fast"]
      verifiers: [codegen.verify, go.build-affected, go.test-affected, feature.affected-fast]
    ci:
      timeout: 15m
      scope: full
      phase: completion
      analyzers: ["@fast"]
      verifiers: [codegen.verify, go.build-all, go.test-race, feature.affected-ci]
`, projectName)

	var archYAML string
	if preset == "minimal" {
		archYAML = fmt.Sprintf(`apiVersion: invar.dev/v1alpha1
kind: ArchitectureMap
metadata:
  name: %s-architecture
spec:
  globalInvariants:
    noDependencyCycles: true
    requireFullUnitOwnership: false
    requireDirectDepRegistry: false
    compositionRoots: ["cmd/**"]
    publicUnits:
      paths: ["pkg/**"]
      forbidImports: ["cmd/**", "internal/**"]
`, projectName)
	} else {
		archYAML = fmt.Sprintf(`apiVersion: invar.dev/v1alpha1
kind: ArchitectureMap
metadata:
  name: %s-architecture
spec:
  globalInvariants:
    noDependencyCycles: true
    requireFullUnitOwnership: true
    requireDirectDepRegistry: true
    compositionRoots: ["cmd/**"]
    publicUnits:
      paths: ["pkg/**"]
      forbidImports: ["cmd/**", "internal/**"]
  externalDependencies:
    foundationalAllowlist:
      - golang.org/x/**
      - gopkg.in/yaml.v3
    allowedAnywhere: []
    confined: []
  components:
    - name: core
      root: internal
      composedBy: ["cmd/**"]
      pattern: hexagonal
      rings:
        core:
          paths: ["internal/**"]
          purity: unrestricted
`, projectName)
	}

	policyYAML := fmt.Sprintf(`apiVersion: invar.dev/v1alpha1
kind: PolicyBundle
metadata:
  name: %s-go-core
spec:
  rules:
    - id: INV-GO-NO-PANIC
      title: Forbid panic/os.Exit/log.Fatal outside composition roots
      severity: error
      status: active
      phase: per-edit
      analyzer: go.no-panic
      match:
        paths: ["internal/**/*.go", "pkg/**/*.go"]
        excludePaths: ["**/*_test.go"]
      rationale: Library and service layers must return structured errors instead of crashing the process.
      remediation: Return a wrapped error up to the caller or composition root.

    - id: INV-GO-ERR-WRAP
      title: Require %%w when wrapping error values in fmt.Errorf
      severity: error
      status: active
      phase: per-edit
      analyzer: go.error-wrap
      match:
        paths: ["**/*.go"]
        excludePaths: ["**/*_test.go"]
      rationale: Using %%v or %%s erases error chains needed by errors.Is and errors.As.
      remediation: Replace %%v with %%w in fmt.Errorf when passing an error value.
`, projectName)

	featuresYAML := fmt.Sprintf(`apiVersion: invar.dev/v1alpha1
kind: FeatureMap
metadata:
  name: %s-features
spec:
  features: []
`, projectName)

	return []fileSpec{
		{path: ".invar/config.yaml", content: cfgYAML},
		{path: ".invar/architecture.yaml", content: archYAML},
		{path: ".invar/policies/go-core.yaml", content: policyYAML},
		{path: ".invar/features.yaml", content: featuresYAML},
	}, nil
}
