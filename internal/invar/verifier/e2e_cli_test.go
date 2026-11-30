package verifier_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LiangNing7/invar/internal/invar/blueprint"
	"github.com/LiangNing7/invar/internal/invar/fsx"
	"github.com/LiangNing7/invar/internal/invar/pack"
)

func TestE2ECLIToolBootstrapAddCommandsStreamingIdempotentWiringAndGates(t *testing.T) {
	tmp := t.TempDir()
	env := testToolEnv(tmp)

	bpYAML := `apiVersion: invar.dev/v1alpha1
kind: Blueprint
metadata:
  name: acme
  modulePath: example.com/acme
  shortDescription: "Born-governed kubectl-style CLI E2E verification"
  deploymentMethod: kubernetes
  makefileMode: structured
spec:
  services:
    - name: cli
      binaryName: acmectl
      archetype: clitool
      starterKind: Status
`
	if err := os.MkdirAll(filepath.Join(tmp, ".invar"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, ".invar/blueprint.yaml"), []byte(bpYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Bootstrap six-layer CLI chassis with starter subcommand (status)
	applyRes, err := blueprint.Apply(tmp, ".invar/blueprint.yaml", false, false)
	if err != nil {
		t.Fatalf("blueprint.Apply (clitool) failed: %v", err)
	}
	if !applyRes.SynchronizedArch || len(applyRes.ServicesApplied) != 1 {
		t.Fatalf("unexpected ApplyResult: %+v", applyRes)
	}
	for _, mustExist := range []string{
		"cmd/acmectl/main.go",
		"internal/cli/cmd/cmd.go",
		"internal/cli/cmd/all/all.go",
		"internal/cli/cmd/util/iostreams.go",
		"internal/cli/cmd/util/exiterror.go",
		"internal/cli/cmd/util/factory.go",
		"internal/cli/cmd/util/registry.go",
		"internal/cli/cmd/status/status.go",
		"internal/cli/cmd/status/status_test.go",
	} {
		if _, statErr := os.Stat(filepath.Join(tmp, filepath.FromSlash(mustExist))); statErr != nil {
			t.Fatalf("expected bootstrapped CLI file %s: %v", mustExist, statErr)
		}
	}

	// 2. Add standard subcommand (get-cluster) + streaming subcommand (watch-events) via marker-anchored wiringPatches
	stdOpts := pack.ScaffoldOptions{
		Action:  "add-command",
		Variant: "standard",
		Params: map[string]any{
			"name":    "get-cluster",
			"cliRoot": "internal/cli/cmd",
			"group":   "core",
		},
	}
	stdRes, err := pack.ScaffoldWithOptions(tmp, "cli/kubectl-command", stdOpts)
	if err != nil {
		t.Fatalf("add-command standard get-cluster failed: %v", err)
	}
	if len(stdRes.WiringFallbacks) > 0 {
		t.Fatalf("expected zero wiring fallbacks for get-cluster, got %v", stdRes.WiringFallbacks)
	}
	allRel := "internal/cli/cmd/all/all.go"
	if len(stdRes.PatchedFiles) != 1 || stdRes.PatchedFiles[0] != allRel {
		t.Fatalf("expected %s patched for get-cluster, got %v", allRel, stdRes.PatchedFiles)
	}

	streamOpts := pack.ScaffoldOptions{
		Action:  "add-command",
		Variant: "streaming",
		Params: map[string]any{
			"name":    "watch-events",
			"cliRoot": "internal/cli/cmd",
			"group":   "operations",
		},
	}
	streamRes, err := pack.ScaffoldWithOptions(tmp, "cli/kubectl-command", streamOpts)
	if err != nil {
		t.Fatalf("add-command streaming watch-events failed: %v", err)
	}
	if len(streamRes.WiringFallbacks) > 0 {
		t.Fatalf("expected zero wiring fallbacks for watch-events, got %v", streamRes.WiringFallbacks)
	}
	if len(streamRes.PatchedFiles) != 1 || streamRes.PatchedFiles[0] != allRel {
		t.Fatalf("expected %s patched for watch-events, got %v", allRel, streamRes.PatchedFiles)
	}

	// 3. Re-run both add-command invocations -> strictly idempotent, preserves order status -> get-cluster -> watch-events
	for label, opts := range map[string]pack.ScaffoldOptions{"standard": stdOpts, "streaming": streamOpts} {
		reRes, reErr := pack.ScaffoldWithOptions(tmp, "cli/kubectl-command", opts)
		if reErr != nil {
			t.Fatalf("idempotent re-run (%s) failed: %v", label, reErr)
		}
		if len(reRes.PatchedFiles) != 0 {
			t.Fatalf("expected zero patched files on idempotent re-run (%s), got %v", label, reRes.PatchedFiles)
		}
	}

	allBytes, err := os.ReadFile(filepath.Join(tmp, filepath.FromSlash(allRel)))
	if err != nil {
		t.Fatal(err)
	}
	allSrc := string(allBytes)
	for _, imp := range []string{
		`_ "example.com/acme/internal/cli/cmd/status"`,
		`_ "example.com/acme/internal/cli/cmd/get-cluster"`,
		`_ "example.com/acme/internal/cli/cmd/watch-events"`,
	} {
		if strings.Count(allSrc, imp) != 1 {
			t.Fatalf("expected exactly one blank import %s in all.go, got:\n%s", imp, allSrc)
		}
	}
	if strings.Index(allSrc, "cmd/status") >= strings.Index(allSrc, "cmd/get-cluster") ||
		strings.Index(allSrc, "cmd/get-cluster") >= strings.Index(allSrc, "cmd/watch-events") {
		t.Fatalf("expected deterministic registration order in all.go, got:\n%s", allSrc)
	}

	// 4. Resolve go.sum cleanly, run real Invar governance check, build binary, and execute -race tests
	goBin := fsx.ResolveGoBin()
	invarBin := invarBinary(t, env)
	checkOut := runTool(t, tmp, env, invarBin, "check", "--profile", "fast", "--scope", "full")
	if !strings.Contains(checkOut, "Invar [PASS]") {
		t.Fatalf("expected Invar [PASS] on CLI workspace, got:\n%s", checkOut)
	}

	binOut := filepath.Join(tmp, "acmectl")
	runTool(t, tmp, env, goBin, "build", "-o", binOut, "./cmd/acmectl")
	helpOut := runTool(t, tmp, env, binOut, "--help")
	for _, want := range []string{"status", "get-cluster", "watch-events", "Core Commands:", "Operations Commands:"} {
		if !strings.Contains(helpOut, want) {
			t.Fatalf("expected %q in acmectl --help output:\n%s", want, helpOut)
		}
	}
	jsonOut := runTool(t, tmp, env, binOut, "get-cluster", "-o", "json")
	if !strings.Contains(jsonOut, `"command": "get-cluster"`) {
		t.Fatalf("unexpected acmectl get-cluster -o json output:\n%s", jsonOut)
	}

	testOut := runTool(t, tmp, env, goBin, "test", "-race", "-count=1", "-v", "./...")
	for _, wantTest := range []string{
		"TestStatusOptionsLifecycleTableAndJSON",
		"TestGetClusterOptionsLifecycleTableAndJSON",
		"TestWatchEventsStreamingResumeWithLastEventID",
		"TestWatchEventsStage1WaitStartTimeoutExits3",
	} {
		if !strings.Contains(testOut, wantTest) {
			t.Fatalf("expected test %s executed in race run, got:\n%s", wantTest, testOut)
		}
	}

	// 5. Negative governance gates: fmt.Println -> PACK-CLI-IOSTREAMS, os.Exit -> PACK-CLI-NO-EXIT, sibling import -> INV-ARCH-HEX
	probePath := filepath.Join(tmp, "internal/cli/cmd/get-cluster/violation_probe.go")
	runNegCheck := func(label, src, wantRule string) {
		t.Helper()
		if err := os.WriteFile(probePath, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Remove(probePath) }()
		cmd := exec.Command(invarBin, "check", "--profile", "fast", "--scope", "full")
		cmd.Dir = tmp
		cmd.Env = env
		out, runErr := cmd.CombinedOutput()
		if runErr == nil {
			t.Fatalf("expected invar check to fail for %s (%s), got PASS:\n%s", label, wantRule, string(out))
		}
		if !strings.Contains(string(out), wantRule) {
			t.Fatalf("expected diagnostic %s for %s, got:\n%s", wantRule, label, string(out))
		}
	}

	runNegCheck("fmt.Println stdout leak", `package getcluster

import "fmt"

func leakyDebug() {
	fmt.Println("leaked to stdout")
}
`, "PACK-CLI-IOSTREAMS")

	runNegCheck("os.Exit in subcommand", `package getcluster

import "os"

func badExit() {
	os.Exit(1)
}
`, "PACK-CLI-NO-EXIT")

	runNegCheck("cross-sibling subcommand import", `package getcluster

import _ "example.com/acme/internal/cli/cmd/status"
`, "INV-ARCH-HEX")

	// 6. After removing probes, governance returns cleanly to PASS
	finalOut := runTool(t, tmp, env, invarBin, "check", "--profile", "fast", "--scope", "full")
	if !strings.Contains(finalOut, "Invar [PASS]") {
		t.Fatalf("expected Invar [PASS] after cleanup, got:\n%s", finalOut)
	}
}
