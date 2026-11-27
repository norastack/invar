package verifier_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LiangNing7/invar/internal/invar/blueprint"
	"github.com/LiangNing7/invar/internal/invar/fsx"
	"github.com/LiangNing7/invar/internal/invar/pack"
)

func TestE2EMQServerBootstrapAddConsumerIdempotentWiringAndLiveRuntime(t *testing.T) {
	tmp := t.TempDir()
	env := testToolEnv(tmp)

	bpYAML := `apiVersion: invar.dev/v1alpha1
kind: Blueprint
metadata:
  name: acme
  modulePath: example.com/acme
  shortDescription: "Born-governed MQServer runtime E2E verification"
  deploymentMethod: kubernetes
  makefileMode: structured
spec:
  services:
    - name: eventsvc
      binaryName: acme-mqserver
      archetype: mqserver
      starterKind: Order
`
	if err := os.MkdirAll(filepath.Join(tmp, ".invar"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, ".invar/blueprint.yaml"), []byte(bpYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Bootstrap MQServer with starter consumer #1 (Order)
	applyRes, err := blueprint.Apply(tmp, ".invar/blueprint.yaml", false, false)
	if err != nil {
		t.Fatalf("blueprint.Apply (mqserver) failed: %v", err)
	}
	if !applyRes.SynchronizedArch || len(applyRes.ServicesApplied) != 1 {
		t.Fatalf("unexpected ApplyResult: %+v", applyRes)
	}

	// 2. Append consumer #2 (Payment) via controlled marker-anchored wiringPatches
	addOpts := pack.ScaffoldOptions{
		Action: "add-consumer",
		Params: map[string]any{
			"kind":   "Payment",
			"mqRoot": "internal/eventsvc",
		},
	}
	res1, err := pack.ScaffoldWithOptions(tmp, "event/mq-consumer", addOpts)
	if err != nil {
		t.Fatalf("add-consumer Payment failed: %v", err)
	}
	if len(res1.WiringFallbacks) > 0 {
		t.Fatalf("expected zero wiring fallbacks, got %v", res1.WiringFallbacks)
	}
	wiringRel := "internal/eventsvc/runtime/wiring.go"
	if len(res1.PatchedFiles) != 1 || res1.PatchedFiles[0] != wiringRel {
		t.Fatalf("expected %s patched, got %v", wiringRel, res1.PatchedFiles)
	}

	// 3. Re-run identical add-consumer -> strictly idempotent, preserves Order before Payment
	res2, err := pack.ScaffoldWithOptions(tmp, "event/mq-consumer", addOpts)
	if err != nil {
		t.Fatalf("idempotent add-consumer Payment failed: %v", err)
	}
	if len(res2.PatchedFiles) != 0 {
		t.Fatalf("expected zero patched files on idempotent re-run, got %v", res2.PatchedFiles)
	}

	wiringBytes, err := os.ReadFile(filepath.Join(tmp, filepath.FromSlash(wiringRel)))
	if err != nil {
		t.Fatal(err)
	}
	wiringSrc := string(wiringBytes)
	if strings.Count(wiringSrc, "eng.Register(order.TopicName,") != 1 || strings.Count(wiringSrc, "eng.Register(payment.TopicName,") != 1 {
		t.Fatalf("expected exactly one topic registration per consumer, got:\n%s", wiringSrc)
	}
	if strings.Index(wiringSrc, "eng.Register(order.TopicName,") >= strings.Index(wiringSrc, "eng.Register(payment.TopicName,") {
		t.Fatalf("expected Order topic registration preserved before Payment:\n%s", wiringSrc)
	}

	// 4. Run Invar fast governance check via real CLI -> 0 errors (sibling consumer isolation, reachability, no-panic, companion tests)
	invarBin := invarBinary(t, env)
	checkOut := runTool(t, tmp, env, invarBin, "check", "--profile", "fast", "--scope", "full")
	if !strings.Contains(checkOut, "Invar [PASS]") {
		t.Fatalf("expected Invar [PASS] on mqserver workspace, got:\n%s", checkOut)
	}

	// 5. Build all packages and run live MQ runtime tests for BOTH Order and Payment under -race
	goBin := fsx.ResolveGoBin()
	runTool(t, tmp, env, goBin, "build", "./...")
	testOut := runTool(t, tmp, env, goBin, "test", "-race", "-count=1", "-v", "./...")
	if !strings.Contains(testOut, "TestOrderMQRuntimeEndToEnd") || !strings.Contains(testOut, "TestPaymentMQRuntimeEndToEnd") {
		t.Fatalf("expected both Order and Payment live MQ runtime tests executed, got:\n%s", testOut)
	}
}

func TestE2EJobServerBootstrapAddWatcherIdempotentWiringAndLiveRuntime(t *testing.T) {
	tmp := t.TempDir()
	env := testToolEnv(tmp)

	bpYAML := `apiVersion: invar.dev/v1alpha1
kind: Blueprint
metadata:
  name: acme
  modulePath: example.com/acme
  shortDescription: "Born-governed JobServer runtime E2E verification"
  deploymentMethod: kubernetes
  makefileMode: structured
spec:
  services:
    - name: jobsvc
      binaryName: acme-jobserver
      archetype: jobserver
      starterKind: SyncRepo
`
	if err := os.MkdirAll(filepath.Join(tmp, ".invar"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, ".invar/blueprint.yaml"), []byte(bpYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Bootstrap JobServer with starter watcher #1 (SyncRepo)
	applyRes, err := blueprint.Apply(tmp, ".invar/blueprint.yaml", false, false)
	if err != nil {
		t.Fatalf("blueprint.Apply (jobserver) failed: %v", err)
	}
	if !applyRes.SynchronizedArch || len(applyRes.ServicesApplied) != 1 {
		t.Fatalf("unexpected ApplyResult: %+v", applyRes)
	}

	// 2. Append watcher #2 (SendDigest) via controlled marker-anchored wiringPatches
	addOpts := pack.ScaffoldOptions{
		Action: "add-watcher",
		Params: map[string]any{
			"kind":       "SendDigest",
			"workerRoot": "internal/jobsvc",
		},
	}
	res1, err := pack.ScaffoldWithOptions(tmp, "worker/async-job", addOpts)
	if err != nil {
		t.Fatalf("add-watcher SendDigest failed: %v", err)
	}
	if len(res1.WiringFallbacks) > 0 {
		t.Fatalf("expected zero wiring fallbacks, got %v", res1.WiringFallbacks)
	}
	wiringRel := "internal/jobsvc/runtime/wiring.go"
	if len(res1.PatchedFiles) != 1 || res1.PatchedFiles[0] != wiringRel {
		t.Fatalf("expected %s patched, got %v", wiringRel, res1.PatchedFiles)
	}

	// 3. Re-run identical add-watcher -> strictly idempotent, preserves SyncRepo before SendDigest
	res2, err := pack.ScaffoldWithOptions(tmp, "worker/async-job", addOpts)
	if err != nil {
		t.Fatalf("idempotent add-watcher SendDigest failed: %v", err)
	}
	if len(res2.PatchedFiles) != 0 {
		t.Fatalf("expected zero patched files on idempotent re-run, got %v", res2.PatchedFiles)
	}

	wiringBytes, err := os.ReadFile(filepath.Join(tmp, filepath.FromSlash(wiringRel)))
	if err != nil {
		t.Fatal(err)
	}
	wiringSrc := string(wiringBytes)
	if strings.Count(wiringSrc, `r.Register("syncrepo",`) != 1 || strings.Count(wiringSrc, `r.Register("senddigest",`) != 1 {
		t.Fatalf("expected exactly one registration per watcher, got:\n%s", wiringSrc)
	}
	if strings.Index(wiringSrc, `r.Register("syncrepo",`) >= strings.Index(wiringSrc, `r.Register("senddigest",`) {
		t.Fatalf("expected syncrepo watcher registration preserved before senddigest:\n%s", wiringSrc)
	}

	// 4. Run Invar fast governance check via real CLI -> 0 errors (sibling watcher isolation, reachability, no-panic, companion tests)
	invarBin := invarBinary(t, env)
	checkOut := runTool(t, tmp, env, invarBin, "check", "--profile", "fast", "--scope", "full")
	if !strings.Contains(checkOut, "Invar [PASS]") {
		t.Fatalf("expected Invar [PASS] on jobserver workspace, got:\n%s", checkOut)
	}

	// 5. Build all packages and run live JobServer runtime tests for BOTH SyncRepo and SendDigest under -race
	goBin := fsx.ResolveGoBin()
	runTool(t, tmp, env, goBin, "build", "./...")
	testOut := runTool(t, tmp, env, goBin, "test", "-race", "-count=1", "-v", "./...")
	if !strings.Contains(testOut, "TestSyncRepoJobRuntimeEndToEnd") || !strings.Contains(testOut, "TestSendDigestJobRuntimeEndToEnd") {
		t.Fatalf("expected both SyncRepo and SendDigest live JobServer runtime tests executed, got:\n%s", testOut)
	}
}
