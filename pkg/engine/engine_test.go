package engine_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/LiangNing7/invar/internal/invar/cmd"
	_ "github.com/LiangNing7/invar/internal/invar/cmd/all"
	cmdutil "github.com/LiangNing7/invar/internal/invar/cmd/util"
	"github.com/LiangNing7/invar/pkg/engine"
	"github.com/LiangNing7/invar/pkg/report"
)

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func TestEndToEndLifecycleTrustedPolicyAndCLI(t *testing.T) {
	repo := t.TempDir()
	eng := engine.New(engine.Options{})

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

	writeFile("go.mod", "module example.com/e2e\n\ngo 1.24\n")
	writeFile("cmd/server/main.go", `package main

import "example.com/e2e/internal/order"

func main() {
	_ = order.NewService()
}
`)
	writeFile("internal/order/service.go", `package order

type Service struct{}

func NewService() *Service { return &Service{} }
`)

	// 1. CLI `invar init` + customize architecture with adapter reachability
	var stdout, stderr bytes.Buffer
	code := cmd.Execute(eng, []string{"-C", repo, "init"}, cmdutil.IOStreams{In: &bytes.Buffer{}, Out: &stdout, ErrOut: &stderr})
	if code != report.ExitPass {
		t.Fatalf("invar init failed (%d): %s", code, stderr.String())
	}

	writeFile(".invar/architecture.yaml", `apiVersion: invar.dev/v1alpha1
kind: ArchitectureMap
metadata:
  name: e2e-arch
spec:
  globalInvariants:
    noDependencyCycles: true
    requireFullUnitOwnership: true
    requireDirectDepRegistry: true
    compositionRoots: ["cmd/**"]
  components:
    - name: order
      root: internal/order
      composedBy: ["cmd/server"]
      pattern: hexagonal
      rings:
        core:
          paths: ["internal/order"]
          purity: stdlib-only
        adapters:
          paths: ["internal/order/adapter/*"]
          allowRings: ["core"]
          requireReachableFromComposedBy: true
`)

	runGit(t, repo, "init")
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "initial clean architecture")

	// 2. Clean repository passes `invar check --profile fast`
	stdout.Reset()
	stderr.Reset()
	if code := cmd.Execute(eng, []string{"-C", repo, "check", "--profile", "fast"}, cmdutil.IOStreams{In: &bytes.Buffer{}, Out: &stdout, ErrOut: &stderr}); code != report.ExitPass {
		t.Fatalf("expected clean pass, got %d:\n%s\n%s", code, stdout.String(), stderr.String())
	}

	// 3. T1 Pre-Write Guard blocks unclaimed shadow package before disk write!
	repT1 := eng.Check(context.Background(), engine.CheckRequest{
		WorkspaceDir:   repo,
		Profile:        "pre-write",
		PreWriteTarget: filepath.Join(repo, "internal/rogue/helper.go"),
	})
	if repT1.ExitCode != report.ExitViolation || len(repT1.Diagnostics) == 0 || repT1.Diagnostics[0].RuleID != "INV-ARCH-UNCLAIMED" {
		t.Fatalf("expected T1 pre-write to block unclaimed dir with INV-ARCH-UNCLAIMED, got: %+v", repT1)
	}

	// 4. T2 Per-Edit vs T3 Completion on unwired adapter:
	// Creating internal/order/adapter/stripe/stripe.go passes T2 edit, but fails T3 fast with INV-ARCH-ORPHAN until wired!
	writeFile("internal/order/adapter/stripe/stripe.go", `package stripe

import "example.com/e2e/internal/order"

type Client struct{ Svc *order.Service }
`)
	repT2 := eng.Check(context.Background(), engine.CheckRequest{
		WorkspaceDir: repo,
		Profile:      "edit",
		TargetFiles:  []string{"internal/order/adapter/stripe/stripe.go"},
	})
	if repT2.ExitCode != report.ExitPass {
		t.Fatalf("expected T2 per-edit to allow in-progress unwired adapter, got: %+v", repT2.Diagnostics)
	}

	repT3 := eng.Check(context.Background(), engine.CheckRequest{
		WorkspaceDir: repo,
		Profile:      "fast",
		Scope:        "full",
	})
	if repT3.ExitCode != report.ExitViolation {
		t.Fatalf("expected T3 completion check to fail on unwired stripe adapter")
	}

	// 5. Tamper with working-tree .invar/architecture.yaml to disable requireReachableFromComposedBy,
	// and verify BOTH `--lock-policy` AND `--trusted-policy-ref HEAD` defeat the tampering!
	writeFile(".invar/architecture.yaml", `apiVersion: invar.dev/v1alpha1
kind: ArchitectureMap
metadata:
  name: e2e-arch
spec:
  globalInvariants:
    noDependencyCycles: false
    requireFullUnitOwnership: false
`)
	repLocked := eng.Check(context.Background(), engine.CheckRequest{
		WorkspaceDir: repo,
		Profile:      "fast",
		LockPolicy:   true,
	})
	if repLocked.ExitCode != report.ExitViolation {
		t.Fatalf("expected --lock-policy to catch modified .invar/architecture.yaml")
	}

	repTrusted := eng.Check(context.Background(), engine.CheckRequest{
		WorkspaceDir:     repo,
		Profile:          "fast",
		TrustedPolicyRef: "HEAD",
	})
	if repTrusted.ExitCode != report.ExitViolation {
		t.Fatalf("expected --trusted-policy-ref HEAD to enforce original committed rules despite tampered workspace .invar/")
	}

	// 6. Malformed YAML in .invar/config.yaml MUST fail closed with ExitIncomplete = 2
	writeFile(".invar/config.yaml", "apiVersion: invar.dev/v1alpha1\nkind: Config\nspec:\n  badKey: [unclosed\n")
	repCorrupt := eng.Check(context.Background(), engine.CheckRequest{
		WorkspaceDir: repo,
		Profile:      "fast",
	})
	if repCorrupt.ExitCode != report.ExitIncomplete || repCorrupt.Status != report.StatusIncomplete {
		t.Fatalf("expected ExitIncomplete (2) on malformed YAML, got exit=%d status=%s", repCorrupt.ExitCode, repCorrupt.Status)
	}
}
