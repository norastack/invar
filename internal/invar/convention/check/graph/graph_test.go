package graph_test

import (
	"testing"

	"github.com/LiangNing7/invar/internal/invar/compiler"
	"github.com/LiangNing7/invar/internal/invar/convention/check/graph"
	"github.com/LiangNing7/invar/pkg/ir"
	"github.com/LiangNing7/invar/pkg/report"
)

func TestGraphEvaluatorInvariantsAndPhaseAwareOrphan(t *testing.T) {
	bundle := &compiler.CompiledBundle{
		Architecture: compiler.ArchitectureMap{
			Spec: compiler.ArchitectureSpec{
				GlobalInvariants: compiler.GlobalInvariants{
					NoDependencyCycles:       true,
					RequireFullUnitOwnership: true,
					RequireDirectDepRegistry: true,
					CompositionRoots:         []string{"cmd/**"},
					PublicUnits: &compiler.PublicUnitsRule{
						Paths:         []string{"pkg/**"},
						ForbidImports: []string{"cmd/**", "internal/**"},
					},
				},
				ExternalDependencies: compiler.ExternalDependencies{
					FoundationalAllowlist: []string{"golang.org/x/**"},
					Confined: []compiler.ConfinedDepRule{
						{
							ID:       "INV-SDK-GORM",
							Packages: []string{"gorm.io/**"},
							AllowIn:  []string{"internal/channel/store/**"},
						},
					},
				},
				Components: []compiler.ComponentSpec{
					{
						Name:       "channel",
						Root:       "internal/channel",
						ComposedBy: []string{"cmd/app"},
						Pattern:    "hexagonal",
						Rings: map[string]compiler.RingSpec{
							"domain": {
								Paths:  []string{"internal/channel/domain"},
								Purity: "stdlib-only",
							},
							"adapters": {
								Paths:                          []string{"internal/channel/adapter/*"},
								AllowRings:                     []string{"domain"},
								IsolateSiblings:                true,
								RequireReachableFromComposedBy: true,
							},
							"store": {
								Paths:      []string{"internal/channel/store/**"},
								AllowRings: []string{"domain"},
							},
						},
					},
				},
			},
		},
	}

	pg := ir.NewProjectGraph("go", "/repo")
	pg.ModulePath = "example.com/repo"
	pg.DirectDeps = []ir.ExternalDep{
		{Path: "golang.org/x/sync", File: "go.mod", Line: 5},
		{Path: "github.com/rogue/sdk", File: "go.mod", Line: 6}, // Undeclared!
	}

	addUnit := func(relDir string) {
		pg.Units["example.com/repo/"+relDir] = &ir.Unit{
			ID:       "example.com/repo/" + relDir,
			RelDir:   relDir,
			Language: "go",
			Files:    []string{relDir + "/file.go"},
		}
	}
	addUnit("cmd/app")
	addUnit("pkg/api")
	addUnit("internal/shadow") // Unclaimed!
	addUnit("internal/channel/domain")
	addUnit("internal/channel/adapter/feishu")
	addUnit("internal/channel/adapter/slack") // Orphan (not imported by cmd/app)!

	pg.Edges = []ir.DependencyEdge{
		// cmd/app wires feishu adapter, NOT slack adapter
		{FromUnit: "example.com/repo/cmd/app", FromRelDir: "cmd/app", ToTarget: "example.com/repo/internal/channel/adapter/feishu", ToRelDir: "internal/channel/adapter/feishu", File: "cmd/app/main.go", Line: 10},
		// pkg/api imports internal/channel/domain -> INV-ARCH-PKG
		{FromUnit: "example.com/repo/pkg/api", FromRelDir: "pkg/api", ToTarget: "example.com/repo/internal/channel/domain", ToRelDir: "internal/channel/domain", File: "pkg/api/api.go", Line: 4},
		// domain imports external gorm.io/gorm -> INV-SDK-GORM + INV-ARCH-PURE
		{FromUnit: "example.com/repo/internal/channel/domain", FromRelDir: "internal/channel/domain", ToTarget: "gorm.io/gorm", IsExternal: true, File: "internal/channel/domain/model.go", Line: 8},
		// feishu cross-imports sibling slack -> INV-ARCH-HEX (sibling isolation)
		// Wait: keep slack unreachable from cmd/app to also test INV-ARCH-ORPHAN! Let's make slack cross-import feishu instead so slack remains unreachable from cmd/app!
		{FromUnit: "example.com/repo/internal/channel/adapter/slack", FromRelDir: "internal/channel/adapter/slack", ToTarget: "example.com/repo/internal/channel/adapter/feishu", ToRelDir: "internal/channel/adapter/feishu", File: "internal/channel/adapter/slack/slack.go", Line: 9},
		// Cycle between domain and pkg/api (domain -> pkg/api -> domain)
		{FromUnit: "example.com/repo/internal/channel/domain", FromRelDir: "internal/channel/domain", ToTarget: "example.com/repo/pkg/api", ToRelDir: "pkg/api", File: "internal/channel/domain/model.go", Line: 9},
	}

	// Phase 1: T2 per-edit MUST NOT report INV-ARCH-ORPHAN
	editDiags := graph.Evaluate(bundle, pg, report.PhasePerEdit)
	editRules := ruleSet(editDiags)
	for _, want := range []string{"INV-ARCH-UNCLAIMED", "INV-ARCH-UNDECLARED-DEP", "INV-ARCH-PKG", "INV-SDK-GORM", "INV-ARCH-PURE", "INV-ARCH-HEX", "INV-ARCH-CYCLE"} {
		if !editRules[want] {
			t.Errorf("per-edit expected rule %s, got rules: %v", want, editRules)
		}
	}
	if editRules["INV-ARCH-ORPHAN"] {
		t.Fatalf("per-edit phase must defer INV-ARCH-ORPHAN to completion phase")
	}

	// Phase 2: T3 completion MUST report INV-ARCH-ORPHAN for slack adapter
	compDiags := graph.Evaluate(bundle, pg, report.PhaseCompletion)
	compRules := ruleSet(compDiags)
	if !compRules["INV-ARCH-ORPHAN"] {
		t.Fatalf("completion phase expected INV-ARCH-ORPHAN for unwired slack adapter, got: %v", compRules)
	}
}

func ruleSet(diags []report.Diagnostic) map[string]bool {
	m := make(map[string]bool)
	for _, d := range diags {
		m[d.RuleID] = true
	}
	return m
}
