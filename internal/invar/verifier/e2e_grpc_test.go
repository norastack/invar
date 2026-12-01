package verifier_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/norastack/invar/internal/invar/blueprint"
	"github.com/norastack/invar/internal/invar/fsx"
	"github.com/norastack/invar/internal/invar/pack"
)

func testToolEnv(workDir string) []string {
	base := fsx.EnvWithGoPath(workDir)
	home, _ := os.UserHomeDir()
	extraDirs := []string{}
	if home != "" {
		extraDirs = append(extraDirs,
			filepath.Join(home, "bin"),
			filepath.Join(home, "workspace", "golang", "bin"),
			filepath.Join(home, ".local", "bin"),
		)
	}
	var goPathVal string
	for _, kv := range base {
		if strings.HasPrefix(kv, "GOPATH=") {
			goPathVal = strings.TrimPrefix(kv, "GOPATH=")
		}
	}
	if goPathVal == "" && home != "" {
		cand := filepath.Join(home, "workspace", "golang")
		if st, err := os.Stat(filepath.Join(cand, "pkg", "mod")); err == nil && st.IsDir() {
			goPathVal = cand
			base = append(base, "GOPATH="+cand)
		}
	}
	if goPathVal != "" {
		extraDirs = append(extraDirs, filepath.Join(goPathVal, "bin"))
	}

	prefix := strings.Join(extraDirs, string(os.PathListSeparator))
	out := make([]string, 0, len(base))
	for _, kv := range base {
		if strings.HasPrefix(kv, "PATH=") && prefix != "" {
			out = append(out, "PATH="+prefix+string(os.PathListSeparator)+strings.TrimPrefix(kv, "PATH="))
		} else {
			out = append(out, kv)
		}
	}
	return out
}

func lookToolInEnv(name string, env []string) bool {
	for _, kv := range env {
		if !strings.HasPrefix(kv, "PATH=") {
			continue
		}
		for _, dir := range filepath.SplitList(strings.TrimPrefix(kv, "PATH=")) {
			if dir == "" {
				continue
			}
			if st, err := os.Stat(filepath.Join(dir, name)); err == nil && !st.IsDir() {
				return true
			}
		}
	}
	return false
}

func runTool(t *testing.T, dir string, env []string, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = env
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if err := cmd.Run(); err != nil {
		t.Fatalf("command `%s %s` failed: %v\noutput:\n%s", name, strings.Join(args, " "), err, buf.String())
	}
	return buf.String()
}

var (
	builtInvarOnce sync.Once
	builtInvarBin  string
	builtInvarErr  error
)

func invarBinary(t *testing.T, env []string) string {
	t.Helper()
	builtInvarOnce.Do(func() {
		repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
		if err != nil {
			builtInvarErr = err
			return
		}
		dir, err := os.MkdirTemp("", "invar-e2e-bin-*")
		if err != nil {
			builtInvarErr = err
			return
		}
		bin := filepath.Join(dir, "invar")
		cmd := exec.Command(fsx.ResolveGoBin(), "build", "-o", bin, "./cmd/invar")
		cmd.Dir = repoRoot
		cmd.Env = env
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		if err := cmd.Run(); err != nil {
			builtInvarErr = os.NewSyscallError("go build invar: "+out.String(), err)
			return
		}
		builtInvarBin = bin
	})
	if builtInvarErr != nil {
		t.Fatalf("build invar binary: %v", builtInvarErr)
	}
	return builtInvarBin
}

func TestE2EGRPCServiceBootstrapAddRPCIdempotentWiringAndLiveCall(t *testing.T) {
	tmp := t.TempDir()
	env := testToolEnv(tmp)
	for _, tool := range []string{"protoc", "protoc-gen-go", "protoc-gen-go-grpc"} {
		if !lookToolInEnv(tool, env) {
			t.Skipf("required protobuf tool %q not found in PATH", tool)
		}
	}

	bpYAML := `apiVersion: invar.dev/v1alpha1
kind: Blueprint
metadata:
  name: acme
  modulePath: example.com/acme
  shortDescription: "Born-governed gRPC service E2E verification"
  deploymentMethod: kubernetes
  makefileMode: structured
spec:
  services:
    - name: ordersvc
      binaryName: acme-orders
      archetype: webserver
      transport: grpc
      starterKind: Order
`
	if err := os.MkdirAll(filepath.Join(tmp, ".invar"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, ".invar/blueprint.yaml"), []byte(bpYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Bootstrap gRPC service with starter RPC #1 (Order)
	applyRes, err := blueprint.Apply(tmp, ".invar/blueprint.yaml", false, false)
	if err != nil {
		t.Fatalf("blueprint.Apply failed: %v", err)
	}
	if !applyRes.SynchronizedArch || len(applyRes.ServicesApplied) != 1 {
		t.Fatalf("unexpected ApplyResult: %+v", applyRes)
	}

	// 2. Append RPC #2 (Invoice) via controlled marker-anchored wiringPatches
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
	res1, err := pack.ScaffoldWithOptions(tmp, "service/grpc-resource", addOpts)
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
	res2, err := pack.ScaffoldWithOptions(tmp, "service/grpc-resource", addOpts)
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
	if strings.Count(wiringSrc, "RegisterOrderServiceServer") != 1 || strings.Count(wiringSrc, "RegisterInvoiceServiceServer") != 1 {
		t.Fatalf("expected exactly one registration per RPC service, got:\n%s", wiringSrc)
	}
	if strings.Index(wiringSrc, "RegisterOrderServiceServer") >= strings.Index(wiringSrc, "RegisterInvoiceServiceServer") {
		t.Fatalf("expected Order registration preserved before Invoice:\n%s", wiringSrc)
	}

	// 4. Generate protobuf/gRPC Go bindings and verify zero codegen drift
	runTool(t, tmp, env, "make", "proto")
	runTool(t, tmp, env, "make", "verify-proto")

	// 5. Resolve go.sum and build all packages first so cold CI runners warm GOCACHE before fast check
	goBin := fsx.ResolveGoBin()
	runTool(t, tmp, env, goBin, "mod", "tidy")
	runTool(t, tmp, env, goBin, "build", "./...")

	// 6. Run Invar fast governance check via real CLI -> 0 errors (hexagonal rings, gRPC confinement, reachability, proto companions)
	invarBin := invarBinary(t, env)
	checkOut := runTool(t, tmp, env, invarBin, "check", "--profile", "fast", "--scope", "full")
	if !strings.Contains(checkOut, "Invar [PASS]") {
		t.Fatalf("expected Invar [PASS] on gRPC workspace, got:\n%s", checkOut)
	}

	// 7. Execute live gRPC loopback RPC round-trip tests for BOTH Order and Invoice
	testOut := runTool(t, tmp, env, goBin, "test", "-race", "-count=1", "-v", "./...")
	if !strings.Contains(testOut, "TestOrderGRPCServiceRoundTrip") || !strings.Contains(testOut, "TestInvoiceGRPCServiceRoundTrip") {
		t.Fatalf("expected both Order and Invoice live gRPC tests executed, got:\n%s", testOut)
	}

	// 8. Negative check: introduce codegen drift in order.pb.go -> verify-proto MUST fail
	pbPath := filepath.Join(tmp, "pkg/api/ordersvc/v1/order.pb.go")
	pbOrig, err := os.ReadFile(pbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pbPath, append(pbOrig, []byte("\n// manual drift\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	driftCmd := exec.Command("make", "verify-proto")
	driftCmd.Dir = tmp
	driftCmd.Env = env
	if err := driftCmd.Run(); err == nil {
		t.Fatal("expected make verify-proto to fail when generated .pb.go drifts from .proto")
	}
}
