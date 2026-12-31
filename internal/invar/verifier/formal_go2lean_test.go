package verifier_test

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/norastack/invar/internal/invar/compiler"
	"github.com/norastack/invar/internal/invar/fsx"
	"github.com/norastack/invar/internal/invar/verifier"
	"github.com/norastack/invar/internal/invar/workspace"
	"github.com/norastack/invar/pkg/report"
)

func TestSupportedVerifierIDsMatchCompilerKnownIDs(t *testing.T) {
	got := append([]string(nil), verifier.SupportedVerifierIDs()...)
	want := append([]string(nil), compiler.KnownVerifierIDs()...)
	sort.Strings(got)
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("verifier/compiler ID drift!\nverifier: %v\ncompiler: %v", got, want)
	}
}

func writeStubScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatalf("write stub %s: %v", name, err)
	}
	return p
}

func seedFormalRepo(t *testing.T, cfgYAML, archYAML, excYAML string) (string, *compiler.CompiledBundle) {
	t.Helper()
	repo := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("go.mod", "module example.com/formaldemo\n\ngo 1.24\n")
	write("internal/shared/math.go", `package shared

func Inc(x int) int { return x + 1 }
`)
	write("internal/policy/domain/eval.go", `package domain

import "example.com/formaldemo/internal/shared"

//lean:requires x >= 0
//lean:ensures res >= 1
func Eval(x int) int { return shared.Inc(x) }

//lean:trusted
func TrustedOne(x int) int { return x }

//lean:trusted legacy
func TrustedTwo(x int) int { return x }
`)
	write("internal/policy/domain/eval_test.go", `package domain

import "testing"

//lean:trusted in test
func TestEval(t *testing.T) {
	if Eval(1) != 2 {
		t.Fatal("bad")
	}
}
`)
	write("internal/other/misc.go", `package other

func Misc() int { return 42 }
`)
	write(".invar/config.yaml", cfgYAML)
	write(".invar/architecture.yaml", archYAML)
	if excYAML != "" {
		write(".invar/exceptions.yaml", excYAML)
	}

	osFS, err := fsx.NewOsFS(repo)
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := compiler.Compile(osFS, compiler.CompileOptions{
		Now: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("compiler.Compile failed: %v", err)
	}
	return repo, bundle
}

const baseFormalArchYAML = `apiVersion: invar.dev/v1alpha1
kind: ArchitectureMap
metadata:
  name: formal-demo-arch
spec:
  globalInvariants:
    noDependencyCycles: true
  components:
    - name: shared
      root: internal/shared
      rings:
        core:
          paths: ["internal/shared"]
          purity: stdlib-only
    - name: policy
      root: internal/policy
      rings:
        domain:
          paths: ["internal/policy/domain"]
          purity: stdlib-only
          formal:
            engine: go2lean
    - name: other
      root: internal/other
      rings:
        core:
          paths: ["internal/other"]
          purity: stdlib-only
`

func TestFormalGo2LeanTripleGateSkips(t *testing.T) {
	t.Setenv("GO_TEST_GUARD", "off")

	t.Run("not listed and not configured emits nothing", func(t *testing.T) {
		cfg := `apiVersion: invar.dev/v1alpha1
kind: Config
metadata:
  project: formaldemo
spec:
  drivers:
    - language: go
      include: ["./..."]
  profiles:
    task:
      verifiers: []
`
		repo, bundle := seedFormalRepo(t, cfg, baseFormalArchYAML, "")
		results, _, tcDigest, err := verifier.RunWithEvidence(context.Background(), repo, bundle, &workspace.Info{RootDir: repo}, "task")
		if err != nil {
			t.Fatalf("RunWithEvidence error: %v", err)
		}
		if len(results) != 0 || tcDigest != "" {
			t.Fatalf("expected 0 results and empty toolchainDigest when unused, got results=%+v tc=%q", results, tcDigest)
		}
	})

	t.Run("listed in profile but disabled returns SKIP disabled", func(t *testing.T) {
		cfg := `apiVersion: invar.dev/v1alpha1
kind: Config
metadata:
  project: formaldemo
spec:
  drivers:
    - language: go
      include: ["./..."]
  profiles:
    task:
      verifiers: [formal.go2lean]
`
		repo, bundle := seedFormalRepo(t, cfg, baseFormalArchYAML, "")
		results, _, tcDigest, err := verifier.RunWithEvidence(context.Background(), repo, bundle, &workspace.Info{
			RootDir:      repo,
			ChangedFiles: []string{"internal/policy/domain/eval.go"},
		}, "task")
		if err != nil {
			t.Fatalf("RunWithEvidence error: %v", err)
		}
		if len(results) != 1 || results[0].Status != report.StatusSkip || results[0].Output != "disabled" || tcDigest != "" {
			t.Fatalf("expected SKIP disabled with empty toolchainDigest, got results=%+v tc=%q", results, tcDigest)
		}
	})

	t.Run("enabled but no opted-in ring returns SKIP no-formal-rings", func(t *testing.T) {
		cfg := `apiVersion: invar.dev/v1alpha1
kind: Config
metadata:
  project: formaldemo
spec:
  drivers:
    - language: go
      include: ["./..."]
  verifiers:
    formal.go2lean:
      enabled: true
  profiles:
    task:
      verifiers: [formal.go2lean]
`
		archNoFormal := strings.ReplaceAll(baseFormalArchYAML, "          formal:\n            engine: go2lean\n", "")
		repo, bundle := seedFormalRepo(t, cfg, archNoFormal, "")
		results, _, tcDigest, err := verifier.RunWithEvidence(context.Background(), repo, bundle, &workspace.Info{
			RootDir:      repo,
			ChangedFiles: []string{"internal/policy/domain/eval.go"},
		}, "task")
		if err != nil {
			t.Fatalf("RunWithEvidence error: %v", err)
		}
		if len(results) != 1 || results[0].Status != report.StatusSkip || results[0].Output != "no-formal-rings" || tcDigest != "" {
			t.Fatalf("expected SKIP no-formal-rings, got results=%+v tc=%q", results, tcDigest)
		}
	})

	t.Run("enabled but task diff touches no formal ring returns SKIP without needing toolchain", func(t *testing.T) {
		cfg := `apiVersion: invar.dev/v1alpha1
kind: Config
metadata:
  project: formaldemo
spec:
  drivers:
    - language: go
      include: ["./..."]
  verifiers:
    formal.go2lean:
      enabled: true
      command: "definitely-nonexistent-go2lean-bin"
  profiles:
    task:
      verifiers: [formal.go2lean]
`
		repo, bundle := seedFormalRepo(t, cfg, baseFormalArchYAML, "")
		results, _, tcDigest, err := verifier.RunWithEvidence(context.Background(), repo, bundle, &workspace.Info{
			RootDir:      repo,
			ChangedFiles: []string{"internal/other/misc.go"},
		}, "task")
		if err != nil {
			t.Fatalf("RunWithEvidence error: %v", err)
		}
		if len(results) != 1 || results[0].Status != report.StatusSkip || results[0].Output != "no-affected-formal-units" || tcDigest != "" {
			t.Fatalf("expected SKIP no-affected-formal-units, got results=%+v tc=%q", results, tcDigest)
		}
	})
}

func TestFormalGo2LeanFailClosedToolchainChecks(t *testing.T) {
	t.Setenv("GO_TEST_GUARD", "off")

	t.Run("missing go2lean binary fails closed", func(t *testing.T) {
		cfg := `apiVersion: invar.dev/v1alpha1
kind: Config
metadata:
  project: formaldemo
spec:
  drivers:
    - language: go
      include: ["./..."]
  verifiers:
    formal.go2lean:
      enabled: true
      command: "missing-go2lean-xyz"
  profiles:
    ci:
      scope: full
      verifiers: [formal.go2lean]
`
		repo, bundle := seedFormalRepo(t, cfg, baseFormalArchYAML, "")
		results, _, tcDigest, err := verifier.RunWithEvidence(context.Background(), repo, bundle, &workspace.Info{RootDir: repo}, "ci")
		if err != nil {
			t.Fatalf("RunWithEvidence error: %v", err)
		}
		if len(results) != 1 || results[0].Status != report.StatusFail || results[0].ProofKind != "formal" {
			t.Fatalf("expected FAIL with proofKind=formal, got %+v", results)
		}
		if !strings.Contains(results[0].Output, "missing-go2lean-xyz") {
			t.Fatalf("expected missing executable name in output, got: %s", results[0].Output)
		}
		if tcDigest != "" {
			t.Fatalf("expected empty toolchainDigest when go2lean missing, got %q", tcDigest)
		}
	})

	t.Run("version mismatch fails closed with expected and actual versions", func(t *testing.T) {
		stubDir := t.TempDir()
		go2leanStub := writeStubScript(t, stubDir, "go2lean", `
if [ "$1" = "version" ]; then
  echo "go2lean version v0.2.9"
  exit 0
fi
exit 0
`)
		writeStubScript(t, stubDir, "lake", `echo "Lake version 5.0.0 (Lean version 4.14.0)"`)
		t.Setenv("PATH", stubDir+string(os.PathListSeparator)+os.Getenv("PATH"))

		cfg := `apiVersion: invar.dev/v1alpha1
kind: Config
metadata:
  project: formaldemo
spec:
  drivers:
    - language: go
      include: ["./..."]
  verifiers:
    formal.go2lean:
      enabled: true
      command: "` + go2leanStub + `"
      version: "v0.5.0"
  profiles:
    ci:
      scope: full
      verifiers: [formal.go2lean]
`
		repo, bundle := seedFormalRepo(t, cfg, baseFormalArchYAML, "")
		results, _, _, err := verifier.RunWithEvidence(context.Background(), repo, bundle, &workspace.Info{RootDir: repo}, "ci")
		if err != nil {
			t.Fatalf("RunWithEvidence error: %v", err)
		}
		if len(results) != 1 || results[0].Status != report.StatusFail {
			t.Fatalf("expected FAIL on version mismatch, got %+v", results)
		}
		if !strings.Contains(results[0].Output, "v0.5.0") || !strings.Contains(results[0].Output, "v0.2.9") {
			t.Fatalf("expected both expected and actual versions in output, got: %s", results[0].Output)
		}
	})

	t.Run("missing lake binary fails closed", func(t *testing.T) {
		stubDir := t.TempDir()
		go2leanStub := writeStubScript(t, stubDir, "go2lean", `
if [ "$1" = "version" ]; then
  echo "v0.5.0"
  exit 0
fi
exit 0
`)
		// Isolated PATH containing only stubDir (with a symlink to go, and zero lake binary anywhere).
		if err := os.Symlink(fsx.ResolveGoBin(), filepath.Join(stubDir, "go")); err != nil {
			t.Fatalf("symlink go: %v", err)
		}
		t.Setenv("PATH", stubDir)

		cfg := `apiVersion: invar.dev/v1alpha1
kind: Config
metadata:
  project: formaldemo
spec:
  drivers:
    - language: go
      include: ["./..."]
  verifiers:
    formal.go2lean:
      enabled: true
      command: "` + go2leanStub + `"
      version: "v0.5.0"
  profiles:
    ci:
      scope: full
      verifiers: [formal.go2lean]
`
		repo, bundle := seedFormalRepo(t, cfg, baseFormalArchYAML, "")
		results, _, _, err := verifier.RunWithEvidence(context.Background(), repo, bundle, &workspace.Info{RootDir: repo}, "ci")
		if err != nil {
			t.Fatalf("RunWithEvidence error: %v", err)
		}
		if len(results) != 1 || results[0].Status != report.StatusFail {
			t.Fatalf("expected FAIL when lake missing, got %+v", results)
		}
		if !strings.Contains(strings.ToLower(results[0].Output), "lake") {
			t.Fatalf("expected lake missing error message, got: %s", results[0].Output)
		}
	})

	t.Run("empty go2lean version output fails closed", func(t *testing.T) {
		stubDir := t.TempDir()
		go2leanStub := writeStubScript(t, stubDir, "go2lean", `
if [ "$1" = "version" ]; then
  exit 0
fi
exit 0
`)
		writeStubScript(t, stubDir, "lake", `echo "Lake version 5.0.0"`)
		t.Setenv("PATH", stubDir+string(os.PathListSeparator)+os.Getenv("PATH"))

		cfg := `apiVersion: invar.dev/v1alpha1
kind: Config
metadata:
  project: formaldemo
spec:
  drivers:
    - language: go
      include: ["./..."]
  verifiers:
    formal.go2lean:
      enabled: true
      command: "` + go2leanStub + `"
  profiles:
    ci:
      scope: full
      verifiers: [formal.go2lean]
`
		repo, bundle := seedFormalRepo(t, cfg, baseFormalArchYAML, "")
		results, _, tcDigest, err := verifier.RunWithEvidence(context.Background(), repo, bundle, &workspace.Info{RootDir: repo}, "ci")
		if err != nil {
			t.Fatalf("RunWithEvidence error: %v", err)
		}
		if len(results) != 1 || results[0].Status != report.StatusFail || tcDigest != "" {
			t.Fatalf("expected FAIL with empty toolchainDigest on empty version output, got results=%+v tc=%q", results, tcDigest)
		}
	})
}

func TestFormalGo2LeanExecutionScopingMetricsAndDigest(t *testing.T) {
	t.Setenv("GO_TEST_GUARD", "off")

	excYAML := `apiVersion: invar.dev/v1alpha1
kind: ExceptionList
spec:
  exceptions:
    - id: exc-trusted-1
      ruleId: INV-FORMAL-LEAN-TRUSTED
      path: internal/policy/domain/eval.go
      approvedBy: "@arch"
      reason: "Approved legacy axiom"
      expiresAt: "2027-01-01T00:00:00Z"
`

	t.Run("reverse dependency triggers prove then run-diff with metrics and trustedCount including excepted sites", func(t *testing.T) {
		stubDir := t.TempDir()
		invLog := filepath.Join(stubDir, "calls.log")
		go2leanStub := writeStubScript(t, stubDir, "go2lean", `
echo "$@" >> "`+invLog+`"
case "$1" in
  version)
    echo "v0.5.0"
    ;;
  check)
    echo "checked 5 theorems, 0 with sorry or other axioms"
    echo "checked 2 contracts, 0 without a proof"
    ;;
  run-diff)
    echo "./internal/policy/domain: 64 calls, 0 with different results"
    ;;
  *)
    echo "unexpected subcommand: $1" >&2
    exit 2
    ;;
esac
`)
		// Exercise the lake fallback without picking up a working host Lean.
		writeStubScript(t, stubDir, "lean", `exit 1`)
		writeStubScript(t, stubDir, "lake", `echo "Lake version 5.0.0 (Lean version 4.14.0)"`)
		t.Setenv("PATH", stubDir+string(os.PathListSeparator)+os.Getenv("PATH"))

		cfg := `apiVersion: invar.dev/v1alpha1
kind: Config
metadata:
  project: formaldemo
spec:
  drivers:
    - language: go
      include: ["./..."]
  verifiers:
    formal.go2lean:
      enabled: true
      command: "` + go2leanStub + `"
      version: "v0.5.0"
  profiles:
    task:
      verifiers: [formal.go2lean]
`
		repo, bundle := seedFormalRepo(t, cfg, baseFormalArchYAML, excYAML)
		// Change internal/shared/math.go -> reverse dependent internal/policy/domain MUST be verified!
		results, _, tcDigest1, err := verifier.RunWithEvidence(context.Background(), repo, bundle, &workspace.Info{
			RootDir:      repo,
			ChangedFiles: []string{"internal/shared/math.go"},
		}, "task")
		if err != nil {
			t.Fatalf("RunWithEvidence error: %v", err)
		}
		if len(results) != 1 || results[0].Status != report.StatusPass || results[0].ProofKind != "formal" {
			t.Fatalf("expected PASS proofKind=formal, got %+v", results)
		}
		res := results[0]
		if !reflect.DeepEqual(res.Targets, []string{"./internal/policy/domain"}) {
			t.Fatalf("expected target [./internal/policy/domain], got %v", res.Targets)
		}
		if res.Metrics == nil || res.Metrics.TheoremsProved == nil || *res.Metrics.TheoremsProved != 5 ||
			res.Metrics.DifferentialCases == nil || *res.Metrics.DifferentialCases != 64 ||
			res.Metrics.TrustedCount == nil || *res.Metrics.TrustedCount != 3 {
			t.Fatalf("unexpected metrics (wanted theorems=5, diff=64, trusted=3 incl excepted): %+v", res.Metrics)
		}
		if !strings.HasPrefix(tcDigest1, "sha256:") {
			t.Fatalf("expected sha256 toolchainDigest, got %q", tcDigest1)
		}

		// Verify ordering: version -> check -> run-diff
		callsRaw, err := os.ReadFile(invLog)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(callsRaw)), "\n")
		if len(lines) != 3 || !strings.HasPrefix(lines[0], "version") ||
			!strings.HasPrefix(lines[1], "check ./internal/policy/domain") ||
			!strings.HasPrefix(lines[2], "run-diff ./internal/policy/domain") {
			t.Fatalf("unexpected go2lean invocation sequence: %q", string(callsRaw))
		}

		// Changing Lean version MUST alter toolchainDigest!
		writeStubScript(t, stubDir, "lake", `echo "Lake version 5.1.0 (Lean version 4.15.0)"`)
		_, _, tcDigest2, err := verifier.RunWithEvidence(context.Background(), repo, bundle, &workspace.Info{
			RootDir:      repo,
			ChangedFiles: []string{"internal/shared/math.go"},
		}, "task")
		if err != nil {
			t.Fatalf("second RunWithEvidence error: %v", err)
		}
		if tcDigest1 == tcDigest2 {
			t.Fatalf("expected Lean version change to alter toolchainDigest, both were %s", tcDigest1)
		}
	})

	t.Run("prove failure stops before run-diff", func(t *testing.T) {
		stubDir := t.TempDir()
		diffMarker := filepath.Join(stubDir, "diff-ran")
		go2leanStub := writeStubScript(t, stubDir, "go2lean", `
case "$1" in
  version) echo "v0.5.0" ;;
  check)
    echo "proof obligation failed on Eval" >&2
    exit 1
    ;;
  run-diff)
    echo "should-not-run" > "`+diffMarker+`"
    exit 0
    ;;
esac
`)
		writeStubScript(t, stubDir, "lake", `echo "Lake version 5.0.0"`)
		t.Setenv("PATH", stubDir+string(os.PathListSeparator)+os.Getenv("PATH"))

		cfg := `apiVersion: invar.dev/v1alpha1
kind: Config
metadata:
  project: formaldemo
spec:
  drivers:
    - language: go
      include: ["./..."]
  verifiers:
    formal.go2lean:
      enabled: true
      command: "` + go2leanStub + `"
  profiles:
    ci:
      scope: full
      verifiers: [formal.go2lean]
`
		repo, bundle := seedFormalRepo(t, cfg, baseFormalArchYAML, "")
		results, _, _, err := verifier.RunWithEvidence(context.Background(), repo, bundle, &workspace.Info{RootDir: repo}, "ci")
		if err != nil {
			t.Fatalf("RunWithEvidence error: %v", err)
		}
		if len(results) != 1 || results[0].Status != report.StatusFail || results[0].ProofKind != "formal" {
			t.Fatalf("expected FAIL on prove failure, got %+v", results)
		}
		if !strings.Contains(results[0].Output, "proof obligation failed") {
			t.Fatalf("expected proof output in failure result, got: %s", results[0].Output)
		}
		if _, statErr := os.Stat(diffMarker); statErr == nil {
			t.Fatalf("run-diff MUST NOT execute after prove fails")
		}
	})

	t.Run("run-diff failure fails verifier", func(t *testing.T) {
		stubDir := t.TempDir()
		go2leanStub := writeStubScript(t, stubDir, "go2lean", `
case "$1" in
  version) echo "v0.5.0" ;;
  check) echo "all proofs ok" ;;
  run-diff)
    echo "counterexample mismatch on MinInt64" >&2
    exit 1
    ;;
esac
`)
		writeStubScript(t, stubDir, "lake", `echo "Lake version 5.0.0"`)
		t.Setenv("PATH", stubDir+string(os.PathListSeparator)+os.Getenv("PATH"))

		cfg := `apiVersion: invar.dev/v1alpha1
kind: Config
metadata:
  project: formaldemo
spec:
  drivers:
    - language: go
      include: ["./..."]
  verifiers:
    formal.go2lean:
      enabled: true
      command: "` + go2leanStub + `"
  profiles:
    ci:
      scope: full
      verifiers: [formal.go2lean]
`
		repo, bundle := seedFormalRepo(t, cfg, baseFormalArchYAML, "")
		results, _, _, err := verifier.RunWithEvidence(context.Background(), repo, bundle, &workspace.Info{RootDir: repo}, "ci")
		if err != nil {
			t.Fatalf("RunWithEvidence error: %v", err)
		}
		if len(results) != 1 || results[0].Status != report.StatusFail || !strings.Contains(results[0].Output, "counterexample mismatch") {
			t.Fatalf("expected FAIL with run-diff output, got %+v", results)
		}
	})

	t.Run("unparseable output still passes and omits unparseable metrics", func(t *testing.T) {
		stubDir := t.TempDir()
		go2leanStub := writeStubScript(t, stubDir, "go2lean", `
case "$1" in
  version) echo "v0.5.0" ;;
  check) echo "ok" ;;
  run-diff) echo "ok" ;;
esac
`)
		writeStubScript(t, stubDir, "lake", `echo "Lake version 5.0.0"`)
		t.Setenv("PATH", stubDir+string(os.PathListSeparator)+os.Getenv("PATH"))

		cfg := `apiVersion: invar.dev/v1alpha1
kind: Config
metadata:
  project: formaldemo
spec:
  drivers:
    - language: go
      include: ["./..."]
  verifiers:
    formal.go2lean:
      enabled: true
      command: "` + go2leanStub + `"
  profiles:
    ci:
      scope: full
      verifiers: [formal.go2lean]
`
		repo, bundle := seedFormalRepo(t, cfg, baseFormalArchYAML, "")
		results, _, _, err := verifier.RunWithEvidence(context.Background(), repo, bundle, &workspace.Info{RootDir: repo}, "ci")
		if err != nil {
			t.Fatalf("RunWithEvidence error: %v", err)
		}
		if len(results) != 1 || results[0].Status != report.StatusPass {
			t.Fatalf("expected PASS on exit 0 with unparseable output, got %+v", results)
		}
		if results[0].Metrics == nil || results[0].Metrics.TheoremsProved != nil || results[0].Metrics.DifferentialCases != nil ||
			results[0].Metrics.TrustedCount == nil || *results[0].Metrics.TrustedCount != 3 {
			t.Fatalf("expected nil TheoremsProved/DifferentialCases and TrustedCount=3, got %+v", results[0].Metrics)
		}
	})

	t.Run("step timeout terminates process tree and returns FAIL with timeout message", func(t *testing.T) {
		stubDir := t.TempDir()
		go2leanStub := writeStubScript(t, stubDir, "go2lean", `
case "$1" in
  version) echo "v0.5.0" ;;
  check)
    sleep 30 &
    wait
    ;;
esac
`)
		writeStubScript(t, stubDir, "lake", `echo "Lake version 5.0.0"`)
		t.Setenv("PATH", stubDir+string(os.PathListSeparator)+os.Getenv("PATH"))

		cfg := `apiVersion: invar.dev/v1alpha1
kind: Config
metadata:
  project: formaldemo
spec:
  drivers:
    - language: go
      include: ["./..."]
  verifiers:
    formal.go2lean:
      enabled: true
      command: "` + go2leanStub + `"
      timeout: "300ms"
  profiles:
    ci:
      scope: full
      verifiers: [formal.go2lean]
`
		repo, bundle := seedFormalRepo(t, cfg, baseFormalArchYAML, "")
		start := time.Now()
		results, _, _, err := verifier.RunWithEvidence(context.Background(), repo, bundle, &workspace.Info{RootDir: repo}, "ci")
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("RunWithEvidence error: %v", err)
		}
		if elapsed > 5*time.Second {
			t.Fatalf("expected timeout to terminate process tree quickly, took %s", elapsed)
		}
		if len(results) != 1 || results[0].Status != report.StatusFail {
			t.Fatalf("expected FAIL on timeout, got %+v", results)
		}
		if !strings.Contains(strings.ToLower(results[0].Output), "timed out") && !strings.Contains(strings.ToLower(results[0].Output), "timeout") {
			t.Fatalf("expected timeout message in output, got: %s", results[0].Output)
		}
	})

	t.Run("lake-manifest hash, proveArgs override, and resource gate flock path", func(t *testing.T) {
		stubDir := t.TempDir()
		invLog := filepath.Join(stubDir, "opts-calls.log")
		go2leanStub := writeStubScript(t, stubDir, "go2lean", `
echo "$@" >> "`+invLog+`"
case "$1" in
  version) echo "v0.5.0" ;;
  prove) echo '{"theoremsProved": 9}' ;;
  run-diff) echo '{"differentialCases": 40}' ;;
  *) exit 2 ;;
esac
`)
		writeStubScript(t, stubDir, "lake", `echo "Lake version 5.0.0"`)
		t.Setenv("PATH", stubDir+string(os.PathListSeparator)+os.Getenv("PATH"))
		t.Setenv("GO_TEST_GUARD", "1")
		t.Setenv("GO_TEST_CGROUP", "off")
		t.Setenv("GO_TEST_LOCK_FILE", filepath.Join(t.TempDir(), "formal.lock"))
		t.Setenv("NORAFLOW_GO_TEST_GUARD_HELD", "")

		cfg := `apiVersion: invar.dev/v1alpha1
kind: Config
metadata:
  project: formaldemo
spec:
  drivers:
    - language: go
      include: ["./..."]
  verifiers:
    formal.go2lean:
      enabled: true
      command: ["` + go2leanStub + `"]
      options:
        proveArgs: ["prove"]
  profiles:
    ci:
      scope: full
      verifiers: [formal.go2lean]
`
		repo, bundle := seedFormalRepo(t, cfg, baseFormalArchYAML, "")
		resNoManifest, _, tcNoManifest, err := verifier.RunWithEvidence(context.Background(), repo, bundle, &workspace.Info{RootDir: repo}, "ci")
		if err != nil {
			t.Fatalf("RunWithEvidence without manifest failed: %v", err)
		}
		if len(resNoManifest) != 1 || resNoManifest[0].Status != report.StatusPass {
			t.Fatalf("expected PASS, got %+v", resNoManifest)
		}
		if resNoManifest[0].Metrics == nil || resNoManifest[0].Metrics.TheoremsProved == nil || *resNoManifest[0].Metrics.TheoremsProved != 9 ||
			resNoManifest[0].Metrics.DifferentialCases == nil || *resNoManifest[0].Metrics.DifferentialCases != 40 {
			t.Fatalf("expected JSON metrics theorems=9 diff=40, got %+v", resNoManifest[0].Metrics)
		}

		// Add lean/lake-manifest.json and verify digest changes and artifact is recorded.
		if err := os.MkdirAll(filepath.Join(repo, "lean"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, "lean", "lake-manifest.json"), []byte(`{"version":7}`), 0o644); err != nil {
			t.Fatal(err)
		}
		resWithManifest, _, tcWithManifest, err := verifier.RunWithEvidence(context.Background(), repo, bundle, &workspace.Info{RootDir: repo}, "ci")
		if err != nil {
			t.Fatalf("RunWithEvidence with manifest failed: %v", err)
		}
		if tcNoManifest == tcWithManifest {
			t.Fatalf("expected adding lean/lake-manifest.json to change toolchainDigest")
		}
		if len(resWithManifest) != 1 || !reflect.DeepEqual(resWithManifest[0].Artifacts, []string{"lean/lake-manifest.json"}) {
			t.Fatalf("expected artifacts=[lean/lake-manifest.json], got %+v", resWithManifest)
		}
		calls, err := os.ReadFile(invLog)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(calls), "prove ./internal/policy/domain") {
			t.Fatalf("expected proveArgs override to invoke `prove`, got:\n%s", string(calls))
		}
	})
}
