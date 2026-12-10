package compiler_test

import (
	"strings"
	"testing"
	"time"

	"github.com/norastack/invar/internal/invar/compiler"
	"github.com/norastack/invar/internal/invar/fsx"
	"github.com/norastack/invar/pkg/report"
)

func seedValidContracts(mem *fsx.MemFS) {
	_ = mem.WriteFile(".invar/config.yaml", []byte(`apiVersion: invar.dev/v1alpha1
kind: Config
metadata:
  project: demo
spec:
  drivers:
    - language: go
      include: ["./..."]
  governance:
    forbidInlineSuppressions: true
`), 0o644)

	_ = mem.WriteFile(".invar/architecture.yaml", []byte(`apiVersion: invar.dev/v1alpha1
kind: ArchitectureMap
metadata:
  name: demo-arch
spec:
  globalInvariants:
    noDependencyCycles: true
    requireFullUnitOwnership: true
    requireDirectDepRegistry: true
    compositionRoots: ["cmd/**"]
  externalDependencies:
    foundationalAllowlist: ["golang.org/x/**"]
  components:
    - name: runtime
      root: internal/runtime
      composedBy: ["cmd/demo/**"]
      pattern: hexagonal
      rings:
        domain:
          paths: ["internal/runtime"]
          purity: stdlib-only
`), 0o644)
}

func TestCompileStrictSchemaRejectsUnknownField(t *testing.T) {
	mem := fsx.NewMemFS()
	seedValidContracts(mem)
	_ = mem.WriteFile(".invar/config.yaml", []byte(`apiVersion: invar.dev/v1alpha1
kind: Config
metadata:
  project: demo
spec:
  unknownTypoField: true
`), 0o644)

	_, err := compiler.Compile(mem, compiler.CompileOptions{})
	if err == nil || !strings.Contains(err.Error(), "unknownTypoField") {
		t.Fatalf("expected strict schema error for unknownTypoField, got: %v", err)
	}
}

func TestCompileExceptionsExpirationAndBaseline(t *testing.T) {
	mem := fsx.NewMemFS()
	seedValidContracts(mem)

	_ = mem.WriteFile(".invar/exceptions.yaml", []byte(`apiVersion: invar.dev/v1alpha1
kind: ExceptionList
spec:
  exceptions:
    - id: exc-active
      ruleId: INV-NO-ESCAPE-HATCH
      path: internal/runtime/legacy.go
      approvedBy: "@arch"
      reason: "Legacy migration"
      expiresAt: "2027-01-01T00:00:00Z"
    - id: exc-expired
      ruleId: INV-GO-NO-PANIC
      path: internal/runtime/old.go
      approvedBy: "@arch"
      reason: "Expired"
      expiresAt: "2025-01-01T00:00:00Z"
`), 0o644)

	fp := report.ComputeFingerprint("INV-GO-ERR-WRAP", "example.com/demo/internal/runtime", "internal/runtime/err.go", "fmt.Errorf")
	_ = mem.WriteFile(".invar/baseline.json", []byte(`{
  "schemaVersion": "invar.dev/v1alpha1",
  "generatedAt": "2026-01-01T00:00:00Z",
  "entries": [
    {"ruleId": "INV-GO-ERR-WRAP", "path": "internal/runtime/err.go", "fingerprint": "`+fp+`"}
  ]
}`), 0o644)

	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	b, err := compiler.Compile(mem, compiler.CompileOptions{Now: now})
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}
	if len(b.ActiveExceptions) != 1 || b.ActiveExceptions[0].ID != "exc-active" {
		t.Fatalf("unexpected ActiveExceptions: %+v", b.ActiveExceptions)
	}
	if len(b.ExpiredExceptions) != 1 || b.ExpiredExceptions[0].ID != "exc-expired" {
		t.Fatalf("unexpected ExpiredExceptions: %+v", b.ExpiredExceptions)
	}

	activeDiag := report.Diagnostic{RuleID: "INV-NO-ESCAPE-HATCH", Path: "internal/runtime/legacy.go"}
	activeDiag.EnsureFingerprint()
	if !b.IsExempt(activeDiag) {
		t.Fatalf("expected active exception to exempt diagnostic")
	}

	expiredDiag := report.Diagnostic{RuleID: "INV-GO-NO-PANIC", Path: "internal/runtime/old.go"}
	expiredDiag.EnsureFingerprint()
	if b.IsExempt(expiredDiag) {
		t.Fatalf("expired exception must NOT exempt diagnostic")
	}

	baseDiag := report.Diagnostic{RuleID: "INV-GO-ERR-WRAP", Unit: "example.com/demo/internal/runtime", Path: "internal/runtime/err.go", Symbol: "fmt.Errorf"}
	baseDiag.EnsureFingerprint()
	if !b.IsBaselined(baseDiag) {
		t.Fatalf("expected fingerprint %s to match baseline", baseDiag.Fingerprint)
	}
}

func TestExpandBindingGlobAndDiffBundles(t *testing.T) {
	globs := compiler.ExpandBindingGlob("${apisRoot}/{group:in(groups)}/{version:v*}/*_types.go", map[string]any{
		"apisRoot": "pkg/apis",
		"groups":   []string{"agent", "ai"},
	})
	if len(globs) != 2 || globs[0] != "pkg/apis/agent/v*/*_types.go" || globs[1] != "pkg/apis/ai/v*/*_types.go" {
		t.Fatalf("unexpected expanded globs: %v", globs)
	}

	oldMem := fsx.NewMemFS()
	seedValidContracts(oldMem)
	oldB, err := compiler.Compile(oldMem, compiler.CompileOptions{})
	if err != nil {
		t.Fatal(err)
	}

	newMem := fsx.NewMemFS()
	seedValidContracts(newMem)
	_ = newMem.WriteFile(".invar/architecture.yaml", []byte(`apiVersion: invar.dev/v1alpha1
kind: ArchitectureMap
metadata:
  name: demo-arch
spec:
  globalInvariants:
    noDependencyCycles: true
    requireFullUnitOwnership: true
    requireDirectDepRegistry: true
    compositionRoots: ["cmd/**"]
  externalDependencies:
    foundationalAllowlist: ["golang.org/x/**", "github.com/redis/go-redis/v9/**"]
  components:
    - name: runtime
      root: internal/runtime
      composedBy: ["cmd/demo/**"]
      pattern: hexagonal
      rings:
        domain:
          paths: ["internal/runtime"]
          purity: stdlib-only
    - name: billing
      root: internal/billing
      composedBy: ["cmd/demo/**"]
      pattern: hexagonal
`), 0o644)
	newB, err := compiler.Compile(newMem, compiler.CompileOptions{})
	if err != nil {
		t.Fatal(err)
	}

	diff := compiler.DiffBundles("HEAD", oldB, newB)
	if !diff.HasChanges || len(diff.Changes) < 2 {
		t.Fatalf("expected architectural changes in diff, got: %+v", diff)
	}
}

func TestCompileVerifierIDValidationAndSuggestions(t *testing.T) {
	t.Run("typo in profile verifier fails with suggestion", func(t *testing.T) {
		mem := fsx.NewMemFS()
		seedValidContracts(mem)
		_ = mem.WriteFile(".invar/config.yaml", []byte(`apiVersion: invar.dev/v1alpha1
kind: Config
metadata:
  project: demo
spec:
  drivers:
    - language: go
      include: ["./..."]
  profiles:
    ci:
      scope: full
      verifiers: [go.build-all, go.test-rcae]
`), 0o644)

		_, err := compiler.Compile(mem, compiler.CompileOptions{})
		if err == nil {
			t.Fatalf("expected compile error for typo go.test-rcae")
		}
		msg := err.Error()
		if !strings.Contains(msg, "ci") || !strings.Contains(msg, "go.test-rcae") || !strings.Contains(msg, "go.test-race") {
			t.Fatalf("expected error naming profile ci, unknown ID go.test-rcae, and suggestion go.test-race, got: %s", msg)
		}
	})

	t.Run("far unknown verifier fails without bogus suggestion", func(t *testing.T) {
		mem := fsx.NewMemFS()
		seedValidContracts(mem)
		_ = mem.WriteFile(".invar/config.yaml", []byte(`apiVersion: invar.dev/v1alpha1
kind: Config
metadata:
  project: demo
spec:
  drivers:
    - language: go
      include: ["./..."]
  profiles:
    task:
      verifiers: [totally.unknown.verifier]
`), 0o644)

		_, err := compiler.Compile(mem, compiler.CompileOptions{})
		if err == nil {
			t.Fatalf("expected compile error for unknown verifier")
		}
		if !strings.Contains(err.Error(), "task") || !strings.Contains(err.Error(), "totally.unknown.verifier") {
			t.Fatalf("unexpected error: %v", err)
		}
		if strings.Contains(err.Error(), "did you mean") {
			t.Fatalf("did not expect suggestion for distant unknown ID, got: %v", err)
		}
	})

	t.Run("unknown key in spec.verifiers fails", func(t *testing.T) {
		mem := fsx.NewMemFS()
		seedValidContracts(mem)
		_ = mem.WriteFile(".invar/config.yaml", []byte(`apiVersion: invar.dev/v1alpha1
kind: Config
metadata:
  project: demo
spec:
  drivers:
    - language: go
      include: ["./..."]
  verifiers:
    formal.tlc:
      enabled: true
`), 0o644)

		_, err := compiler.Compile(mem, compiler.CompileOptions{})
		if err == nil || !strings.Contains(err.Error(), "formal.tlc") || !strings.Contains(err.Error(), "not a configurable verifier") {
			t.Fatalf("expected configurable-verifier error for formal.tlc, got: %v", err)
		}
	})

	t.Run("valid built-in and formal.go2lean IDs compile cleanly", func(t *testing.T) {
		mem := fsx.NewMemFS()
		seedValidContracts(mem)
		_ = mem.WriteFile(".invar/config.yaml", []byte(`apiVersion: invar.dev/v1alpha1
kind: Config
metadata:
  project: demo
spec:
  drivers:
    - language: go
      include: ["./..."]
  verifiers:
    formal.go2lean:
      enabled: true
      command: ["go", "tool", "go2lean"]
      version: "v0.3.0"
      timeout: "6m"
      options:
        proveArgs: ["check"]
        diffArgs: ["run-diff"]
  profiles:
    task:
      verifiers: [codegen.verify, go.build-affected, go.test-affected, feature.affected-fast, formal.go2lean]
    ci:
      scope: full
      verifiers: [codegen.verify, go.build-all, go.test-race, feature.affected-ci, formal.go2lean]
    release:
      scope: full
      verifiers: [feature.all, formal.go2lean]
`), 0o644)
		_ = mem.WriteFile(".invar/architecture.yaml", []byte(`apiVersion: invar.dev/v1alpha1
kind: ArchitectureMap
metadata:
  name: demo-arch
spec:
  components:
    - name: runtime
      root: internal/runtime
      pattern: hexagonal
      rings:
        domain:
          paths: ["internal/runtime"]
          purity: stdlib-only
          formal:
            engine: go2lean
`), 0o644)

		b, err := compiler.Compile(mem, compiler.CompileOptions{})
		if err != nil {
			t.Fatalf("expected valid formal.go2lean config to compile, got: %v", err)
		}
		if !b.IsFormalGo2LeanEnabled() {
			t.Fatalf("expected IsFormalGo2LeanEnabled() to be true")
		}
		vcfg, ok := b.FormalGo2LeanConfig()
		if !ok || len(vcfg.Command) != 3 || vcfg.Command[2] != "go2lean" {
			t.Fatalf("unexpected FormalGo2LeanConfig: %+v (ok=%v)", vcfg, ok)
		}
		semRules := b.CompileSemanticRules("go", report.PhasePerEdit)
		foundTrusted := false
		for _, r := range semRules {
			if r.ID == compiler.RuleFormalLeanTrusted && r.Analyzer == "go.lean-trusted" {
				foundTrusted = true
			}
		}
		if !foundTrusted {
			t.Fatalf("expected synthesized %s semantic rule when go2lean enabled", compiler.RuleFormalLeanTrusted)
		}
	})

	t.Run("scalar string command in spec.verifiers works without shell", func(t *testing.T) {
		mem := fsx.NewMemFS()
		seedValidContracts(mem)
		_ = mem.WriteFile(".invar/config.yaml", []byte(`apiVersion: invar.dev/v1alpha1
kind: Config
metadata:
  project: demo
spec:
  drivers:
    - language: go
      include: ["./..."]
  verifiers:
    formal.go2lean:
      enabled: true
      command: "/usr/local/bin/go2lean"
`), 0o644)
		b, err := compiler.Compile(mem, compiler.CompileOptions{})
		if err != nil {
			t.Fatalf("expected scalar command string to compile, got: %v", err)
		}
		vcfg, _ := b.FormalGo2LeanConfig()
		if len(vcfg.Command) != 1 || vcfg.Command[0] != "/usr/local/bin/go2lean" {
			t.Fatalf("unexpected scalar command: %#v", vcfg.Command)
		}
	})
}

func TestCompileFormalPlacementAndEngineValidation(t *testing.T) {
	disallowedProfiles := []struct {
		name string
		yaml string
		want string
	}{
		{
			name: "edit profile",
			yaml: `    edit:
      verifiers: [formal.go2lean]`,
			want: "edit",
		},
		{
			name: "fast profile",
			yaml: `    fast:
      verifiers: [formal.go2lean]`,
			want: "fast",
		},
		{
			name: "pre-write profile",
			yaml: `    pre-write:
      verifiers: [formal.go2lean]`,
			want: "pre-write",
		},
		{
			name: "custom per-edit phase profile",
			yaml: `    quick-dev:
      phase: per-edit
      verifiers: [formal.go2lean]`,
			want: "quick-dev",
		},
	}

	for _, tc := range disallowedProfiles {
		t.Run(tc.name, func(t *testing.T) {
			mem := fsx.NewMemFS()
			seedValidContracts(mem)
			_ = mem.WriteFile(".invar/config.yaml", []byte(`apiVersion: invar.dev/v1alpha1
kind: Config
metadata:
  project: demo
spec:
  drivers:
    - language: go
      include: ["./..."]
  profiles:
`+tc.yaml+"\n"), 0o644)
			_, err := compiler.Compile(mem, compiler.CompileOptions{})
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "formal.go2lean") {
				t.Fatalf("expected placement error naming %q and formal.go2lean, got: %v", tc.want, err)
			}
		})
	}

	t.Run("unsupported ring formal.engine fails", func(t *testing.T) {
		mem := fsx.NewMemFS()
		seedValidContracts(mem)
		_ = mem.WriteFile(".invar/architecture.yaml", []byte(`apiVersion: invar.dev/v1alpha1
kind: ArchitectureMap
metadata:
  name: demo-arch
spec:
  components:
    - name: policy
      root: internal/policy
      rings:
        domain:
          paths: ["internal/policy/domain"]
          formal:
            engine: tlc
`), 0o644)
		_, err := compiler.Compile(mem, compiler.CompileOptions{})
		if err == nil || !strings.Contains(err.Error(), "domain") || !strings.Contains(err.Error(), "tlc") {
			t.Fatalf("expected unsupported engine error naming ring domain and tlc, got: %v", err)
		}
	})

	t.Run("profile analyzer matching expands @fast", func(t *testing.T) {
		mem := fsx.NewMemFS()
		seedValidContracts(mem)
		_ = mem.WriteFile(".invar/config.yaml", []byte(`apiVersion: invar.dev/v1alpha1
kind: Config
metadata:
  project: demo
spec:
  drivers:
    - language: go
      include: ["./..."]
  profiles:
    arch-only:
      phase: per-edit
      analyzers: [arch.*]
`), 0o644)
		b, err := compiler.Compile(mem, compiler.CompileOptions{})
		if err != nil {
			t.Fatalf("Compile failed: %v", err)
		}
		if !b.ProfileIncludesAnalyzer("edit", "go.lean-trusted") {
			t.Fatalf("expected edit profile to include go.lean-trusted via go.*")
		}
		if !b.ProfileIncludesAnalyzer("task", "go.lean-trusted") {
			t.Fatalf("expected task profile to include go.lean-trusted via @fast")
		}
		if b.ProfileIncludesAnalyzer("arch-only", "go.lean-trusted") {
			t.Fatalf("expected arch-only profile NOT to include go.lean-trusted")
		}
	})
}
