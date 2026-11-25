package card_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LiangNing7/invar/conventions"
	"github.com/LiangNing7/invar/internal/invar/convention/card"
	"github.com/LiangNing7/invar/internal/invar/driver/golang"
	"github.com/LiangNing7/invar/internal/invar/driver/manifest"
)

func TestThreeTierCatalogProgressivePlaybooksAndLint(t *testing.T) {
	globalHome := t.TempDir()
	repoDir := t.TempDir()
	t.Setenv("INVAR_HOME", globalHome)

	builtin, err := conventions.LoadBuiltin()
	if err != nil {
		t.Fatalf("LoadBuiltin failed: %v", err)
	}

	// 1. Scaffold a global personal ConventionCard + Playbook under $INVAR_HOME/conventions
	if _, err := card.InitCustomCard(repoDir, "go/lifecycle-assembly", true, false, false); err != nil {
		t.Fatalf("InitCustomCard(global) failed: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(globalHome, "conventions/go/lifecycle-assembly.yaml")); statErr != nil {
		t.Fatalf("expected global convention YAML created: %v", statErr)
	}

	// 2. Override a built-in card in repo tier (.invar/conventions) with an on-demand playbook
	repoCardDir := filepath.Join(repoDir, ".invar/conventions/go")
	if err := os.MkdirAll(filepath.Join(repoCardDir, "playbooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoCardDir, "playbooks/custom-err.md"), []byte("Detailed repo error playbook body without bloating T0."), 0o644); err != nil {
		t.Fatal(err)
	}
	overrideYAML := `apiVersion: invar.dev/v1alpha1
kind: ConventionCard
metadata:
  name: go/error-and-context
  title: "Repo Overridden Error & Context Discipline"
  language: go
  summary: "Repo-specific override with progressive playbook."
spec:
  triggers:
    paths: ["internal/**/*.go"]
  playbooks:
    - id: custom-err
      title: "Custom Error Wrapping Playbook"
      whenToRead: "Read when designing domain error taxonomies"
      file: playbooks/custom-err.md
  rules:
    - id: GO-ERR-REPO-001
      level: mandatory
      summary: "Wrap errors with %w."
      check:
        analyzer: go.error-wrap
`
	if err := os.WriteFile(filepath.Join(repoCardDir, "error-and-context.yaml"), []byte(overrideYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	merged, err := card.ResolveCatalog(repoDir, builtin)
	if err != nil {
		t.Fatalf("ResolveCatalog failed: %v", err)
	}

	// 3. Lint all merged cards against registered analyzers
	known := make(map[string]bool)
	for _, a := range golang.SupportedAnalyzers() {
		known[a] = true
	}
	for _, a := range manifest.SupportedAnalyzers() {
		known[a] = true
	}
	if lintErrs := card.LintCards(merged, known); len(lintErrs) != 0 {
		t.Fatalf("expected 0 lint errors on merged cards, got: %v", lintErrs)
	}

	// 4. Verify T0 MatchCards returns PlaybookIndex WITHOUT leaking long Playbook body
	matched := card.MatchCards(merged, []string{"internal/service/handler.go"}, nil)
	var foundOverride, foundGlobal bool
	for _, m := range matched {
		if m.Name == "go/error-and-context" {
			foundOverride = true
			if m.Tier != "repo" {
				t.Fatalf("expected repo tier override for go/error-and-context, got %q", m.Tier)
			}
			if len(m.Playbooks) != 1 || m.Playbooks[0].ID != "custom-err" {
				t.Fatalf("expected custom-err PlaybookIndex in T0 summary, got %+v", m.Playbooks)
			}
		}
		if m.Name == "go/lifecycle-assembly" {
			foundGlobal = true
			if m.Tier != "global" {
				t.Fatalf("expected global tier for go/lifecycle-assembly, got %q", m.Tier)
			}
		}
	}
	if !foundOverride || !foundGlobal {
		t.Fatalf("expected both repo override and global card to trigger, foundOverride=%v foundGlobal=%v", foundOverride, foundGlobal)
	}

	// 5. Verify RenderCard lists Playbook index without body, while RenderPlaybook expands full body
	for _, c := range merged {
		if c.Metadata.Name == "go/error-and-context" {
			renderedCard := card.RenderCard(c)
			if strings.Contains(renderedCard, "without bloating T0") {
				t.Fatalf("RenderCard must not inline full Playbook body:\n%s", renderedCard)
			}
			if !strings.Contains(renderedCard, "--playbook custom-err") {
				t.Fatalf("RenderCard must surface Playbook expansion command:\n%s", renderedCard)
			}
			pbBody, err := card.RenderPlaybook(c, "custom-err")
			if err != nil {
				t.Fatalf("RenderPlaybook failed: %v", err)
			}
			if !strings.Contains(pbBody, "without bloating T0") {
				t.Fatalf("RenderPlaybook missing body:\n%s", pbBody)
			}
		}
	}
}
