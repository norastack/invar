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

func TestE2EKratosServiceBootstrapAddRPCIdempotentWiringAndDualProtocol(t *testing.T) {
	tmp := t.TempDir()
	env := testToolEnv(tmp)
	for _, tool := range []string{"protoc", "protoc-gen-go", "protoc-gen-go-grpc", "protoc-gen-go-http"} {
		if !lookToolInEnv(tool, env) {
			t.Skipf("required protobuf/kratos tool %q not found in PATH", tool)
		}
	}

	bpYAML := `apiVersion: invar.dev/v1alpha1
kind: Blueprint
metadata:
  name: acme
  modulePath: example.com/acme
  shortDescription: "Born-governed Go Kratos v2 dual-protocol service E2E verification"
  deploymentMethod: kubernetes
  makefileMode: structured
spec:
  services:
    - name: ordersvc
      binaryName: acme-orders
      archetype: webserver
      transport: kratos
      starterKind: Order
`
	if err := os.MkdirAll(filepath.Join(tmp, ".invar"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, ".invar/blueprint.yaml"), []byte(bpYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Bootstrap Kratos HTTP+gRPC service with starter resource #1 (Order)
	applyRes, err := blueprint.Apply(tmp, ".invar/blueprint.yaml", false, false)
	if err != nil {
		t.Fatalf("blueprint.Apply failed: %v", err)
	}
	if !applyRes.SynchronizedArch || len(applyRes.ServicesApplied) != 1 {
		t.Fatalf("unexpected ApplyResult: %+v", applyRes)
	}

	// 2. Append resource #2 (Invoice) via marker-anchored wiringPatches
	addOpts := pack.ScaffoldOptions{
		Action: "add-rpc",
		Params: map[string]any{
			"kind":        "Invoice",
			"serviceRoot": "internal/ordersvc",
			"protoRoot":   "pkg/api",
			"apiPackage":  "ordersvc",
			"apiVersion":  "v1",
		},
	}
	res1, err := pack.ScaffoldWithOptions(tmp, "service/kratos-resource", addOpts)
	if err != nil {
		t.Fatalf("add-rpc Invoice failed: %v", err)
	}
	if len(res1.WiringFallbacks) > 0 {
		t.Fatalf("expected zero wiring fallbacks, got %v", res1.WiringFallbacks)
	}
	if len(res1.PatchedFiles) != 1 || res1.PatchedFiles[0] != "internal/ordersvc/server/wiring.go" {
		t.Fatalf("expected server/wiring.go patched, got %v", res1.PatchedFiles)
	}

	// 3. Re-run identical add-rpc for Invoice -> strictly idempotent, preserves Order before Invoice
	res2, err := pack.ScaffoldWithOptions(tmp, "service/kratos-resource", addOpts)
	if err != nil {
		t.Fatalf("idempotent add-rpc Invoice failed: %v", err)
	}
	if len(res2.PatchedFiles) != 0 {
		t.Fatalf("expected zero patched files on idempotent re-run, got %v", res2.PatchedFiles)
	}

	wiringBytes, err := os.ReadFile(filepath.Join(tmp, "internal/ordersvc/server/wiring.go"))
	if err != nil {
		t.Fatal(err)
	}
	wiringSrc := string(wiringBytes)
	for _, sym := range []string{
		"RegisterOrderServiceServer",
		"RegisterOrderServiceHTTPServer",
		"RegisterInvoiceServiceServer",
		"RegisterInvoiceServiceHTTPServer",
	} {
		if strings.Count(wiringSrc, sym) != 1 {
			t.Fatalf("expected %s registered exactly once in server/wiring.go:\n%s", sym, wiringSrc)
		}
	}
	if strings.Index(wiringSrc, "RegisterOrderServiceHTTPServer") >= strings.Index(wiringSrc, "RegisterInvoiceServiceHTTPServer") {
		t.Fatalf("expected Order registration preserved before Invoice:\n%s", wiringSrc)
	}

	// 4. Generate protobuf, gRPC, and Kratos HTTP Go bindings and verify zero drift
	runTool(t, tmp, env, "make", "proto")
	runTool(t, tmp, env, "make", "verify-proto")

	for _, genFile := range []string{
		"pkg/api/ordersvc/v1/order.pb.go",
		"pkg/api/ordersvc/v1/order_grpc.pb.go",
		"pkg/api/ordersvc/v1/order_http.pb.go",
		"pkg/api/ordersvc/v1/invoice.pb.go",
		"pkg/api/ordersvc/v1/invoice_grpc.pb.go",
		"pkg/api/ordersvc/v1/invoice_http.pb.go",
	} {
		if _, err := os.Stat(filepath.Join(tmp, filepath.FromSlash(genFile))); err != nil {
			t.Fatalf("expected generated proto binding %s: %v", genFile, err)
		}
	}

	// 5. Resolve go.sum and build all packages first so cold CI runners warm GOCACHE before fast check
	goBin := fsx.ResolveGoBin()
	runTool(t, tmp, env, goBin, "mod", "tidy")
	runTool(t, tmp, env, goBin, "build", "./...")

	// 6. Run real compiled invar check --profile fast -> 0 errors (Kratos/gRPC confinement, biz purity, proto HTTP+gRPC companions)
	invarBin := invarBinary(t, env)
	checkOut := runTool(t, tmp, env, invarBin, "check", "--profile", "fast", "--scope", "full")
	if !strings.Contains(checkOut, "Invar [PASS]") {
		t.Fatalf("expected Invar [PASS] on Kratos workspace, got:\n%s", checkOut)
	}

	// 7. Execute live HTTP + gRPC dual-protocol race tests for BOTH Order and Invoice
	testOut := runTool(t, tmp, env, goBin, "test", "-race", "-count=1", "-v", "./...")
	if !strings.Contains(testOut, "TestOrderKratosDualProtocolHTTPAndGRPC") || !strings.Contains(testOut, "TestInvoiceKratosDualProtocolHTTPAndGRPC") {
		t.Fatalf("expected both Order and Invoice dual-protocol Kratos tests to pass, got:\n%s", testOut)
	}

	// 8. Negative check: tamper order_http.pb.go -> verify-proto MUST fail
	httpPBPath := filepath.Join(tmp, "pkg/api/ordersvc/v1/order_http.pb.go")
	httpPBOrig, err := os.ReadFile(httpPBPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(httpPBPath, append(httpPBOrig, []byte("\n// manual http drift\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	driftCmd := exec.Command("make", "verify-proto")
	driftCmd.Dir = tmp
	driftCmd.Env = env
	if err := driftCmd.Run(); err == nil {
		t.Fatal("expected make verify-proto to fail when generated _http.pb.go drifts from .proto")
	}
}
