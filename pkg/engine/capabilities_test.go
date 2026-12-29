package engine_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/norastack/invar/pkg/engine"
	"github.com/norastack/invar/pkg/report"
)

func TestKnowledgeRequiredAnalyzer(t *testing.T) {
	root := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		path := filepath.Join(root, ".invar", name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("architecture.yaml", "apiVersion: invar.dev/v1alpha1\nkind: ArchitectureMap\nspec: {}\n")
	const config = `apiVersion: invar.dev/v1alpha1
kind: Config
spec:
  drivers: [{language: manifest, include: ["**/*.yaml"]}]
  profiles:
    fast:
      phase: completion
      analyzers: [manifest.*, javascript.*]
    edit:
      phase: per-edit
      analyzers: [manifest.*, javascript.*]
`
	write("config.yaml", config)
	eng := engine.New(engine.Options{Isolated: true})
	const card = `apiVersion: invar.dev/v1alpha1
kind: ConventionCard
metadata: {name: project/interaction, title: Interaction}
spec:
  rules:
    - id: FE-1
      level: mandatory
      summary: Require a machine check
      check: {analyzer: javascript.motion}
`
	for _, name := range []string{"javascript.motion", "manifest.missing", "manifest.k8s-rbac-binding"} {
		write("conventions/check.yaml", strings.Replace(card, "javascript.motion", name, 1))
		if c, err := eng.Browse(t.Context(), root); err != nil || len(c.Cards) != 1 {
			t.Fatalf("knowledge unavailable for %s: %v", name, err)
		}
		rep := eng.Check(t.Context(), engine.CheckRequest{WorkspaceDir: root, Profile: "fast"})
		if name == "manifest.k8s-rbac-binding" {
			if rep.ExitCode != report.ExitPass || rep.Summary.RulesEvaluated == 0 {
				t.Fatalf("supported analyzer should run: %+v", rep)
			}
		} else if rep.ExitCode != report.ExitIncomplete || !strings.Contains(rep.IncompleteReason, name) || !strings.Contains(rep.IncompleteReason, "FE-1") {
			t.Errorf("missing required %s should be incomplete, got %+v", name, rep)
		}
	}

	// Advice, future phases and unrelated edits must stay usable. Having a
	// graph provider cannot turn an unavailable semantic analyzer into a pass.
	for _, tc := range []struct {
		name, config, card, profile string
		targets                     []string
		want                        int
	}{
		{"advice", config, strings.Replace(card, "mandatory", "recommended", 1), "fast", nil, report.ExitPass},
		{"strict advice", strings.Replace(config, "  drivers:", "  governance: {failOnWarn: true}\n  drivers:", 1), strings.Replace(card, "mandatory", "recommended", 1), "fast", nil, report.ExitIncomplete},
		{"later phase", config, strings.Replace(card, "check: {", "check: {phase: completion, ", 1), "edit", nil, report.ExitPass},
		{"unrelated edit", config, strings.Replace(card, "check: {", "check: {match: {paths: ['web/**']}, ", 1), "edit", []string{"main.go"}, report.ExitPass},
		{"affected edit", config, strings.Replace(card, "check: {", "check: {match: {paths: ['web/**']}, ", 1), "edit", []string{"web/app.js"}, report.ExitIncomplete},
		{"external graph only", strings.Replace(config, "language: manifest", "language: javascript, command: [missing-graph-only]", 1), card, "fast", nil, report.ExitIncomplete},
		{"language mismatch", config, strings.Replace(card, "title: Interaction", "title: Interaction, language: go", 1), "fast", nil, report.ExitIncomplete},
		{"alias", strings.Replace(config, "language: manifest", "language: yaml", 1), strings.Replace(card, "javascript.motion", "manifest.k8s-rbac-binding", 1), "fast", nil, report.ExitPass},
	} {
		t.Run(tc.name, func(t *testing.T) {
			write("config.yaml", tc.config)
			write("conventions/check.yaml", tc.card)
			rep := eng.Check(t.Context(), engine.CheckRequest{WorkspaceDir: root, Profile: tc.profile, TargetFiles: tc.targets})
			if rep.ExitCode != tc.want || tc.want == report.ExitIncomplete && !strings.Contains(rep.IncompleteReason, "FE-1") {
				t.Fatalf("unexpected capability result: %+v", rep)
			}
			if tc.name == "advice" && (rep.Summary.Warnings != 1 || rep.Summary.RulesEvaluated != 0 || !strings.Contains(rep.Diagnostics[0].Message, "unsupported")) {
				t.Errorf("advice must disclose unsupported checks without counting them: %+v", rep)
			}
			if tc.name == "alias" && rep.Summary.RulesEvaluated == 0 {
				t.Fatal("language alias dropped canonical checks")
			}
		})
	}

	write("config.yaml", config)
	write("conventions/check.yaml", strings.Replace(card, "javascript.motion", "manifest.k8s-rbac-binding", 1))
	write("architecture.yaml", `apiVersion: invar.dev/v1alpha1
kind: ArchitectureMap
spec:
  archetypeBindings: [{id: test, uses: project/check}]
`)
	write("packs/check/card.md", "Test")
	for _, kind := range []string{"arch.missing", "archetype.missing", "archetype.forbid-files"} {
		write("packs/check/pack.yaml", `apiVersion: invar.dev/v1alpha1
kind: PatternPack
metadata: {name: project/check}
spec:
  invariants: [{id: PACK-1, kind: `+kind+`}]
`)
		rep := eng.Check(t.Context(), engine.CheckRequest{WorkspaceDir: root, Profile: "fast"})
		if kind == "archetype.forbid-files" {
			if rep.ExitCode != report.ExitPass {
				t.Fatalf("supported archetype rejected: %+v", rep)
			}
		} else if rep.ExitCode != report.ExitIncomplete || !strings.Contains(rep.IncompleteReason, "PACK-1") || !strings.Contains(rep.IncompleteReason, kind) {
			t.Errorf("unknown bound %s must be incomplete, got %+v", kind, rep)
		}
	}
}
