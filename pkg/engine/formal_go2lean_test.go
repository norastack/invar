package engine_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/norastack/invar/internal/invar/compiler"
	"github.com/norastack/invar/internal/invar/runtimebundle"
	"github.com/norastack/invar/pkg/engine"
	"github.com/norastack/invar/pkg/report"
)

func writeExecStub(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatalf("write stub %s: %v", name, err)
	}
	return p
}

func TestEndToEndFormalGo2LeanTrustedDiagnosticsAndVerifyEvidence(t *testing.T) {
	t.Setenv("GO_TEST_GUARD", "off")
	repo := t.TempDir()
	stubDir := t.TempDir()

	writeFile := func(rel, body string) {
		t.Helper()
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	go2leanStub := writeExecStub(t, stubDir, "go2lean", `
case "$1" in
  version) echo "v0.5.0" ;;
  check) echo "checked 4 theorems, 0 with sorry or other axioms" ;;
  run-diff) echo "./internal/policy/domain: 32 calls, 0 with different results" ;;
  *) exit 2 ;;
esac
`)
	writeExecStub(t, stubDir, "lake", `echo "Lake version 5.0.0 (Lean version 4.14.0)"`)
	// Exercise the preferred probe even on hosts without Lean installed.
	writeExecStub(t, stubDir, "lean", `echo "Lean version 4.14.0"`)
	t.Setenv("PATH", stubDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	writeFile("go.mod", "module example.com/formal-e2e\n\ngo 1.24\n")
	writeFile("cmd/app/main.go", `package main

import "example.com/formal-e2e/internal/policy/domain"

func main() {
	_ = domain.Eval(1)
}
`)
	writeFile("internal/policy/domain/eval.go", `package domain

//nolint:all
//lean:trusted legacy fast-path
func Eval(x int) int {
	return x + 1
}
`)
	writeFile(".invar/architecture.yaml", `apiVersion: invar.dev/v1alpha1
kind: ArchitectureMap
metadata:
  name: formal-e2e-arch
spec:
  globalInvariants:
    noDependencyCycles: true
    requireFullUnitOwnership: true
    compositionRoots: ["cmd/**"]
  components:
    - name: policy
      root: internal/policy
      composedBy: ["cmd/app"]
      pattern: hexagonal
      rings:
        domain:
          paths: ["internal/policy/domain"]
          purity: stdlib-only
          formal:
            engine: go2lean
`)
	writeCfg := func(enabled bool, extraProfiles string) {
		en := "false"
		if enabled {
			en = "true"
		}
		writeFile(".invar/config.yaml", `apiVersion: invar.dev/v1alpha1
kind: Config
metadata:
  project: formal-e2e
spec:
  drivers:
    - language: go
      include: ["./..."]
  governance:
    forbidInlineSuppressions: true
  verifiers:
    formal.go2lean:
      enabled: `+en+`
      command: "`+go2leanStub+`"
      version: "v0.5.0"
  profiles:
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
      verifiers: [go.build-affected, formal.go2lean]
    ci:
      timeout: 5m
      scope: full
      phase: completion
      analyzers: ["@fast"]
      verifiers: [go.build-all, formal.go2lean]
`+extraProfiles)
	}

	writeCfg(true, `    arch-only:
      timeout: 5s
      phase: per-edit
      analyzers: [arch.*]
`)
	runGit(t, repo, "init")
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "init formal repo")

	eng := runtimebundle.NewDefaultEngine()
	ctx := context.Background()

	// 1. Unregistered //lean:trusted with adjacent //nolint MUST still emit INV-FORMAL-LEAN-TRUSTED in edit profile.
	repEdit := eng.Check(ctx, engine.CheckRequest{
		WorkspaceDir: repo,
		Profile:      "edit",
		TargetFiles:  []string{"internal/policy/domain/eval.go"},
	})
	if repEdit.ExitCode != report.ExitViolation {
		t.Fatalf("expected ExitViolation for unregistered //lean:trusted, got %d", repEdit.ExitCode)
	}
	foundTrusted := false
	foundEscape := false
	for _, d := range repEdit.Diagnostics {
		if d.RuleID == compiler.RuleFormalLeanTrusted && d.Path == "internal/policy/domain/eval.go" && d.Line == 4 {
			foundTrusted = true
		}
		if d.RuleID == "INV-NO-ESCAPE-HATCH" {
			foundEscape = true
		}
	}
	if !foundTrusted || !foundEscape {
		t.Fatalf("expected both INV-FORMAL-LEAN-TRUSTED (line 4) and INV-NO-ESCAPE-HATCH, got: %+v", repEdit.Diagnostics)
	}

	// 2. Profile without go.* in analyzers MUST NOT emit INV-FORMAL-LEAN-TRUSTED.
	repArchOnly := eng.Check(ctx, engine.CheckRequest{
		WorkspaceDir: repo,
		Profile:      "arch-only",
		TargetFiles:  []string{"internal/policy/domain/eval.go"},
	})
	for _, d := range repArchOnly.Diagnostics {
		if d.RuleID == compiler.RuleFormalLeanTrusted {
			t.Fatalf("did not expect INV-FORMAL-LEAN-TRUSTED in arch-only profile: %+v", d)
		}
	}

	// Remove //nolint so only //lean:trusted remains, then verify exception handling.
	writeFile("internal/policy/domain/eval.go", `package domain

//lean:trusted legacy fast-path
func Eval(x int) int {
	return x + 1
}
`)
	writeFile(".invar/exceptions.yaml", `apiVersion: invar.dev/v1alpha1
kind: ExceptionList
spec:
  exceptions:
    - id: exc-lean-trusted-eval
      ruleId: INV-FORMAL-LEAN-TRUSTED
      path: internal/policy/domain/eval.go
      approvedBy: "@arch"
      reason: "Approved during migration"
      expiresAt: "2035-01-01T00:00:00Z"
`)
	repExcepted := eng.Check(ctx, engine.CheckRequest{
		WorkspaceDir: repo,
		Profile:      "edit",
		TargetFiles:  []string{"internal/policy/domain/eval.go"},
	})
	if repExcepted.ExitCode != report.ExitPass || len(repExcepted.Diagnostics) != 0 {
		t.Fatalf("expected non-expired exception to suppress INV-FORMAL-LEAN-TRUSTED, got exit=%d diags=%+v", repExcepted.ExitCode, repExcepted.Diagnostics)
	}

	// 3. Full `invar verify --profile ci` runs formal.go2lean, counts excepted trusted site, and seals toolchainDigest.
	repCI1 := eng.Check(ctx, engine.CheckRequest{
		WorkspaceDir: repo,
		Profile:      "ci",
		Scope:        "full",
		RunVerifiers: true,
	})
	if repCI1.ExitCode != report.ExitPass || repCI1.Status != report.StatusPass {
		t.Fatalf("expected CI PASS, got status=%s exit=%d diags=%+v verifs=%+v", repCI1.Status, repCI1.ExitCode, repCI1.Diagnostics, repCI1.Verifications)
	}
	if repCI1.Digests.ToolchainDigest == "" {
		t.Fatalf("expected non-empty toolchainDigest after formal.go2lean run")
	}
	foundFormal := false
	for _, v := range repCI1.Verifications {
		if v.VerifierID == compiler.VerifierFormalGo2Lean {
			foundFormal = true
			if v.ProofKind != "formal" || v.Metrics == nil || v.Metrics.TrustedCount == nil || *v.Metrics.TrustedCount != 1 {
				t.Fatalf("expected proofKind=formal and trustedCount=1 (including excepted site), got %+v", v)
			}
		}
	}
	if !foundFormal {
		t.Fatalf("missing formal.go2lean in verifications: %+v", repCI1.Verifications)
	}

	// 4. Changing Lean toolchain version alters BOTH toolchainDigest and evidenceDigest!
	writeExecStub(t, stubDir, "lean", `echo "Lean version 4.16.0"`)
	repCI2 := eng.Check(ctx, engine.CheckRequest{
		WorkspaceDir: repo,
		Profile:      "ci",
		Scope:        "full",
		RunVerifiers: true,
	})
	if repCI2.ExitCode != report.ExitPass {
		t.Fatalf("expected second CI PASS, got %+v", repCI2)
	}
	if repCI1.Digests.ToolchainDigest == repCI2.Digests.ToolchainDigest {
		t.Fatalf("expected different toolchainDigest when Lean version changed")
	}
	if repCI1.Digests.EvidenceDigest == repCI2.Digests.EvidenceDigest {
		t.Fatalf("expected different evidenceDigest when Lean version changed")
	}

	// 5. Kill-switch / disabled mode: no INV-FORMAL-LEAN-TRUSTED diagnostic (even without exception) and neutral SKIP in verify.
	_ = os.Remove(filepath.Join(repo, ".invar/exceptions.yaml"))
	writeCfg(false, "")
	repDisabledEdit := eng.Check(ctx, engine.CheckRequest{
		WorkspaceDir: repo,
		Profile:      "edit",
		TargetFiles:  []string{"internal/policy/domain/eval.go"},
	})
	if repDisabledEdit.ExitCode != report.ExitPass {
		t.Fatalf("expected zero INV-FORMAL-LEAN-TRUSTED when go2lean disabled, got: %+v", repDisabledEdit.Diagnostics)
	}
	repDisabledVerify := eng.Check(ctx, engine.CheckRequest{
		WorkspaceDir: repo,
		Profile:      "ci",
		Scope:        "full",
		RunVerifiers: true,
	})
	if repDisabledVerify.ExitCode != report.ExitPass || repDisabledVerify.Status != report.StatusPass {
		t.Fatalf("expected PASS when formal.go2lean is SKIP disabled, got status=%s exit=%d verifs=%+v", repDisabledVerify.Status, repDisabledVerify.ExitCode, repDisabledVerify.Verifications)
	}
	if repDisabledVerify.Summary.VerifiersSkipped != 1 || repDisabledVerify.Summary.VerifiersPassed != 1 || repDisabledVerify.Digests.ToolchainDigest != "" {
		t.Fatalf("expected 1 skipped + 1 passed + empty toolchainDigest, got summary=%+v tc=%q", repDisabledVerify.Summary, repDisabledVerify.Digests.ToolchainDigest)
	}
	rawJSON, err := json.Marshal(repDisabledVerify)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawJSON), `"toolchainDigest"`) {
		t.Fatalf("toolchainDigest must be omitted when verifier skipped: %s", string(rawJSON))
	}

	// 6. Typo in profile verifier ID fails closed with ExitIncomplete and runs zero verifiers.
	writeFile(".invar/config.yaml", `apiVersion: invar.dev/v1alpha1
kind: Config
metadata:
  project: formal-e2e
spec:
  drivers:
    - language: go
      include: ["./..."]
  profiles:
    ci:
      scope: full
      verifiers: [go.test-rcae]
`)
	repTypo := eng.Check(ctx, engine.CheckRequest{
		WorkspaceDir: repo,
		Profile:      "ci",
		Scope:        "full",
		RunVerifiers: true,
	})
	if repTypo.Status != report.StatusIncomplete || repTypo.ExitCode != report.ExitIncomplete {
		t.Fatalf("expected ExitIncomplete on typo verifier ID, got status=%s exit=%d", repTypo.Status, repTypo.ExitCode)
	}
	if !strings.Contains(repTypo.IncompleteReason, "go.test-rcae") || !strings.Contains(repTypo.IncompleteReason, "go.test-race") || len(repTypo.Verifications) != 0 {
		t.Fatalf("expected suggestion and 0 verifications run, got reason=%q verifs=%+v", repTypo.IncompleteReason, repTypo.Verifications)
	}
}
