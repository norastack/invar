package verifier_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/norastack/invar/internal/invar/blueprint"
	"github.com/norastack/invar/internal/invar/fsx"
	"github.com/norastack/invar/internal/invar/pack"
)

func TestE2EGinServiceBootstrapAddResourceIdempotentWiringAndLiveHTTP(t *testing.T) {
	runWebFrameworkE2E(t, webFrameworkE2ECase{
		transport:       "gin",
		packName:        "service/gin-resource",
		serviceName:     "ordersvc",
		binaryName:      "acme-gin-orders",
		starterKind:     "Order",
		secondKind:      "Invoice",
		starterTestName: "TestOrderGinHTTPRoundTrip",
		secondTestName:  "TestInvoiceGinHTTPRoundTrip",
		badImportPath:   "github.com/gin-gonic/gin",
	})
}

func TestE2EEchoServiceBootstrapAddResourceIdempotentWiringAndLiveHTTP(t *testing.T) {
	runWebFrameworkE2E(t, webFrameworkE2ECase{
		transport:       "echo",
		packName:        "service/echo-resource",
		serviceName:     "ordersvc",
		binaryName:      "acme-echo-orders",
		starterKind:     "Order",
		secondKind:      "Invoice",
		starterTestName: "TestOrderEchoHTTPRoundTrip",
		secondTestName:  "TestInvoiceEchoHTTPRoundTrip",
		badImportPath:   "github.com/labstack/echo/v4",
	})
}

type webFrameworkE2ECase struct {
	transport       string
	packName        string
	serviceName     string
	binaryName      string
	starterKind     string
	secondKind      string
	starterTestName string
	secondTestName  string
	badImportPath   string
}

func runWebFrameworkE2E(t *testing.T, tc webFrameworkE2ECase) {
	t.Helper()
	tmp := t.TempDir()
	env := testToolEnv(tmp)

	bpYAML := `apiVersion: invar.dev/v1alpha1
kind: Blueprint
metadata:
  name: acme
  modulePath: example.com/acme
  shortDescription: "Born-governed ` + tc.transport + ` webserver E2E verification"
  deploymentMethod: kubernetes
  makefileMode: structured
spec:
  services:
    - name: ` + tc.serviceName + `
      binaryName: ` + tc.binaryName + `
      archetype: webserver
      transport: ` + tc.transport + `
      starterKind: ` + tc.starterKind + `
`
	if err := os.MkdirAll(filepath.Join(tmp, ".invar"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, ".invar/blueprint.yaml"), []byte(bpYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Bootstrap service with starter resource #1 (Order)
	applyRes, err := blueprint.Apply(tmp, ".invar/blueprint.yaml", false, false)
	if err != nil {
		t.Fatalf("blueprint.Apply (%s) failed: %v", tc.transport, err)
	}
	if !applyRes.SynchronizedArch || len(applyRes.ServicesApplied) != 1 {
		t.Fatalf("unexpected ApplyResult: %+v", applyRes)
	}

	// 2. Append resource #2 (Invoice) via controlled marker-anchored wiringPatches
	addOpts := pack.ScaffoldOptions{
		Action: "add-resource",
		Params: map[string]any{
			"kind":        tc.secondKind,
			"serviceRoot": "internal/" + tc.serviceName,
		},
	}
	res1, err := pack.ScaffoldWithOptions(tmp, tc.packName, addOpts)
	if err != nil {
		t.Fatalf("add-resource %s (%s) failed: %v", tc.secondKind, tc.transport, err)
	}
	if len(res1.WiringFallbacks) > 0 {
		t.Fatalf("expected zero wiring fallbacks, got %v", res1.WiringFallbacks)
	}
	wiringRel := "internal/" + tc.serviceName + "/server/wiring.go"
	if len(res1.PatchedFiles) != 1 || res1.PatchedFiles[0] != wiringRel {
		t.Fatalf("expected %s patched, got %v", wiringRel, res1.PatchedFiles)
	}

	// 3. Re-run identical add-resource -> strictly idempotent, preserves Order before Invoice
	res2, err := pack.ScaffoldWithOptions(tmp, tc.packName, addOpts)
	if err != nil {
		t.Fatalf("idempotent add-resource %s failed: %v", tc.secondKind, err)
	}
	if len(res2.PatchedFiles) != 0 {
		t.Fatalf("expected zero patched files on idempotent re-run, got %v", res2.PatchedFiles)
	}

	wiringBytes, err := os.ReadFile(filepath.Join(tmp, filepath.FromSlash(wiringRel)))
	if err != nil {
		t.Fatal(err)
	}
	wiringSrc := string(wiringBytes)
	starterToken := "New" + tc.starterKind + "Handler"
	secondToken := "New" + tc.secondKind + "Handler"
	if strings.Count(wiringSrc, starterToken) != 1 || strings.Count(wiringSrc, secondToken) != 1 {
		t.Fatalf("expected exactly one registration per resource, got:\n%s", wiringSrc)
	}
	if strings.Index(wiringSrc, starterToken) >= strings.Index(wiringSrc, secondToken) {
		t.Fatalf("expected %s preserved before %s:\n%s", starterToken, secondToken, wiringSrc)
	}

	// 4. Resolve go.sum and build all packages first so cold CI runners warm GOCACHE before fast check
	goBin := fsx.ResolveGoBin()
	runTool(t, tmp, env, goBin, "mod", "tidy")
	runTool(t, tmp, env, goBin, "build", "./...")

	// 5. Run Invar fast governance check via real CLI -> 0 errors (hexagonal rings, SDK confinement, reachability)
	invarBin := invarBinary(t, env)
	checkOut := runTool(t, tmp, env, invarBin, "check", "--profile", "fast", "--scope", "full")
	if !strings.Contains(checkOut, "Invar [PASS]") {
		t.Fatalf("expected Invar [PASS] on %s workspace, got:\n%s", tc.transport, checkOut)
	}

	// 6. Execute live HTTP loopback round-trip tests for BOTH Order and Invoice
	testOut := runTool(t, tmp, env, goBin, "test", "-race", "-count=1", "-v", "./...")
	if !strings.Contains(testOut, tc.starterTestName) || !strings.Contains(testOut, tc.secondTestName) {
		t.Fatalf("expected both %s and %s live HTTP tests executed, got:\n%s", tc.starterTestName, tc.secondTestName, testOut)
	}

	// 7. Negative governance check: importing web framework inside biz/ MUST be blocked by confinement & transport purity
	badBizPath := filepath.Join(tmp, "internal", tc.serviceName, "biz", strings.ToLower(tc.starterKind), "leak_probe.go")
	badBizSrc := "package " + strings.ToLower(tc.starterKind) + "\n\nimport _ \"" + tc.badImportPath + "\"\n"
	if err := os.WriteFile(badBizPath, []byte(badBizSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	negCmd := exec.Command(invarBin, "check", "--profile", "fast", "--scope", "full")
	negCmd.Dir = tmp
	negCmd.Env = env
	negOut, negErr := negCmd.CombinedOutput()
	if negErr == nil {
		t.Fatalf("expected invar check to fail when biz imports %s, output:\n%s", tc.badImportPath, string(negOut))
	}
	_ = os.Remove(badBizPath)
}
