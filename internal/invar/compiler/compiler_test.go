package compiler_test

import (
	"strings"
	"testing"
	"time"

	"github.com/LiangNing7/invar/internal/invar/compiler"
	"github.com/LiangNing7/invar/internal/invar/fsx"
	"github.com/LiangNing7/invar/pkg/report"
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
