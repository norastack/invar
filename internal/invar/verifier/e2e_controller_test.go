package verifier_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/norastack/invar/internal/invar/blueprint"
	"github.com/norastack/invar/internal/invar/fsx"
	"github.com/norastack/invar/internal/invar/pack"
)

func TestE2EOperatorControllerRuntimeAddSecondCRDIdempotentWiringAndReconcile(t *testing.T) {
	tmp := t.TempDir()
	env := testToolEnv(tmp)

	bpYAML := `apiVersion: invar.dev/v1alpha1
kind: Blueprint
metadata:
  name: acme
  modulePath: example.com/acme
  shortDescription: "Born-governed controller-runtime Operator E2E"
  deploymentMethod: kubernetes
  makefileMode: structured
spec:
  services:
    - name: op
      binaryName: acme-operator
      archetype: operator
      runtime: controller-runtime
      domain: k8s.acme.io
      groups: [batch]
      starterKind: Workload
`
	if err := os.MkdirAll(filepath.Join(tmp, ".invar"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, ".invar/blueprint.yaml"), []byte(bpYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Bootstrap Operator with starter CRD & Controller #1 (Workload)
	if _, err := blueprint.Apply(tmp, ".invar/blueprint.yaml", false, false); err != nil {
		t.Fatalf("blueprint.Apply failed: %v", err)
	}

	// 2. Append CRD & Controller #2 (BackupJob) via marker-anchored wiringPatches
	addOpts := pack.ScaffoldOptions{
		Action: "add-crd",
		Params: map[string]any{
			"group":      "batch",
			"version":    "v1alpha1",
			"kind":       "BackupJob",
			"domain":     "k8s.acme.io",
			"binaryName": "acme-operator",
			"runtime":    "controller-runtime",
		},
	}
	res1, err := pack.ScaffoldWithOptions(tmp, "k8s/native-crd-group", addOpts)
	if err != nil {
		t.Fatalf("add-crd BackupJob failed: %v", err)
	}
	if len(res1.WiringFallbacks) > 0 {
		t.Fatalf("expected zero wiring fallbacks, got %v", res1.WiringFallbacks)
	}

	// 3. Re-run identical add-crd -> strictly idempotent, existing registrations preserved
	res2, err := pack.ScaffoldWithOptions(tmp, "k8s/native-crd-group", addOpts)
	if err != nil {
		t.Fatalf("idempotent add-crd BackupJob failed: %v", err)
	}
	if len(res2.PatchedFiles) != 0 {
		t.Fatalf("expected zero patched files on idempotent re-run, got %v", res2.PatchedFiles)
	}

	regSrc, err := os.ReadFile(filepath.Join(tmp, "pkg/apis/batch/v1alpha1/register.go"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(regSrc), "&Workload{}") != 1 || strings.Count(string(regSrc), "&BackupJob{}") != 1 {
		t.Fatalf("expected both Workload and BackupJob registered once in register.go:\n%s", string(regSrc))
	}

	ctrlSrc, err := os.ReadFile(filepath.Join(tmp, "cmd/acme-operator/app/controllers.go"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(ctrlSrc), "workloadctrl.ControllerName") != 1 || strings.Count(string(ctrlSrc), "backupjobctrl.ControllerName") != 1 {
		t.Fatalf("expected both controllers registered once in controllers.go:\n%s", string(ctrlSrc))
	}
	if strings.Index(string(ctrlSrc), "workloadctrl.ControllerName") >= strings.Index(string(ctrlSrc), "backupjobctrl.ControllerName") {
		t.Fatalf("expected Workload controller preserved before BackupJob:\n%s", string(ctrlSrc))
	}

	// 4. Add a multi-controller Manager wiring test verifying BOTH controllers reconcile via NewControllerDescriptors()
	multiTest := `package app_test

import (
	"context"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"example.com/acme/cmd/acme-operator/app"
	batchv1alpha1 "example.com/acme/pkg/apis/batch/v1alpha1"
)

func TestBothControllersWiredAndReconcile(t *testing.T) {
	ctx := context.Background()
	scheme, err := app.BuildScheme()
	if err != nil {
		t.Fatalf("BuildScheme: %v", err)
	}

	descs := make(map[string]app.ControllerDescriptor)
	for _, d := range app.NewControllerDescriptors() {
		descs[d.Name] = d
	}
	if _, ok := descs["workload-operator"]; !ok {
		t.Fatalf("missing workload-operator descriptor, got %v", app.KnownControllers())
	}
	if _, ok := descs["backup-job-operator"]; !ok {
		t.Fatalf("missing backup-job-operator descriptor, got %v", app.KnownControllers())
	}

	wl := &batchv1alpha1.Workload{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "wl-1", Generation: 4},
		Spec:       batchv1alpha1.WorkloadSpec{Replicas: 2},
	}
	bj := &batchv1alpha1.BackupJob{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "bj-1", Generation: 7},
		Spec:       batchv1alpha1.BackupJobSpec{Replicas: 3},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(wl, bj).
		WithObjects(wl, bj).
		Build()

	for _, tc := range []struct {
		ctrlName string
		key      types.NamespacedName
	}{
		{"workload-operator", types.NamespacedName{Namespace: "default", Name: "wl-1"}},
		{"backup-job-operator", types.NamespacedName{Namespace: "default", Name: "bj-1"}},
	} {
		rec := descs[tc.ctrlName].NewReconcilerFunc(cl)
		if _, err := rec.Reconcile(ctx, ctrl.Request{NamespacedName: tc.key}); err != nil {
			t.Fatalf("%s turn 1 failed: %v", tc.ctrlName, err)
		}
		if _, err := rec.Reconcile(ctx, ctrl.Request{NamespacedName: tc.key}); err != nil {
			t.Fatalf("%s turn 2 failed: %v", tc.ctrlName, err)
		}
	}

	var gotWL batchv1alpha1.Workload
	if err := cl.Get(ctx, types.NamespacedName{Namespace: "default", Name: "wl-1"}, &gotWL); err != nil {
		t.Fatal(err)
	}
	if gotWL.Status.Phase != "Ready" || gotWL.Status.ObservedGeneration != 4 || gotWL.Status.ReadyReplicas != 2 {
		t.Fatalf("unexpected Workload status: %+v", gotWL.Status)
	}

	var gotBJ batchv1alpha1.BackupJob
	if err := cl.Get(ctx, types.NamespacedName{Namespace: "default", Name: "bj-1"}, &gotBJ); err != nil {
		t.Fatal(err)
	}
	if gotBJ.Status.Phase != "Ready" || gotBJ.Status.ObservedGeneration != 7 || gotBJ.Status.ReadyReplicas != 3 {
		t.Fatalf("unexpected BackupJob status: %+v", gotBJ.Status)
	}
}
`
	if err := os.WriteFile(filepath.Join(tmp, "cmd/acme-operator/app/multi_controller_test.go"), []byte(multiTest), 0o644); err != nil {
		t.Fatal(err)
	}

	// 5. Resolve go.sum and build all packages first so cold CI runners warm GOCACHE before fast check
	goBin := fsx.ResolveGoBin()
	runTool(t, tmp, env, goBin, "mod", "tidy")
	runTool(t, tmp, env, goBin, "build", "./...")

	// 6. Run Invar fast check via real CLI -> 0 errors (CRD domain/json/manifest/reconciler safety/reachability)
	invarBin := invarBinary(t, env)
	checkOut := runTool(t, tmp, env, invarBin, "check", "--profile", "fast", "--scope", "full")
	if !strings.Contains(checkOut, "Invar [PASS]") {
		t.Fatalf("expected Invar [PASS] on controller-runtime Operator workspace, got:\n%s", checkOut)
	}

	// 7. Run race tests (both controller unit tests + multi-controller Manager wiring + envtest compiles)
	testOut := runTool(t, tmp, env, goBin, "test", "-race", "-count=1", "-v", "./...")
	if !strings.Contains(testOut, "TestBothControllersWiredAndReconcile") || !strings.Contains(testOut, "TestManagerSchemeAndStarterControllerWiring") {
		t.Fatalf("expected multi-controller tests to pass, got:\n%s", testOut)
	}
}

func TestE2EControllerManagerRuntimeAddSecondControllerAndReconcile(t *testing.T) {
	tmp := t.TempDir()
	env := testToolEnv(tmp)

	bpYAML := `apiVersion: invar.dev/v1alpha1
kind: Blueprint
metadata:
  name: acme
  modulePath: example.com/acme
  shortDescription: "Born-governed controller-runtime ControllerManager E2E"
  deploymentMethod: kubernetes
  makefileMode: structured
spec:
  services:
    - name: ctrlmgr
      binaryName: acme-controller-manager
      archetype: controller-manager
      runtime: controller-runtime
      domain: acme.io
      groups: [core]
      starterKind: Workload
`
	if err := os.MkdirAll(filepath.Join(tmp, ".invar"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, ".invar/blueprint.yaml"), []byte(bpYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Bootstrap controller-manager with starter external-lifecycle controller (Workload)
	if _, err := blueprint.Apply(tmp, ".invar/blueprint.yaml", false, false); err != nil {
		t.Fatalf("blueprint.Apply failed: %v", err)
	}

	// 2. Add a 2nd API type (ScaleSet) into pkg/apis/core/v1alpha1 and wire via known-types anchor
	scaleSetTypes := `package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// ScaleSet is the second watched API kind in core.acme.io.
type ScaleSet struct {
	metav1.TypeMeta   ` + "`json:\",inline\"`" + `
	metav1.ObjectMeta ` + "`json:\"metadata,omitempty\"`" + `

	Spec   ScaleSetSpec   ` + "`json:\"spec,omitempty\"`" + `
	Status ScaleSetStatus ` + "`json:\"status,omitempty\"`" + `
}

// ScaleSetSpec defines desired replicas for ScaleSet.
type ScaleSetSpec struct {
	Replicas int32 ` + "`json:\"replicas,omitempty\"`" + `
	Suspend  bool  ` + "`json:\"suspend,omitempty\"`" + `
}

// ScaleSetStatus defines observed state for ScaleSet.
type ScaleSetStatus struct {
	ObservedGeneration int64  ` + "`json:\"observedGeneration,omitempty\"`" + `
	Phase              string ` + "`json:\"phase,omitempty\"`" + `
	ReadyReplicas      int32  ` + "`json:\"readyReplicas,omitempty\"`" + `
	Reason             string ` + "`json:\"reason,omitempty\"`" + `
	Message            string ` + "`json:\"message,omitempty\"`" + `
}

// ScaleSetList contains a list of ScaleSet.
type ScaleSetList struct {
	metav1.TypeMeta ` + "`json:\",inline\"`" + `
	metav1.ListMeta ` + "`json:\"metadata,omitempty\"`" + `
	Items           []ScaleSet ` + "`json:\"items\"`" + `
}

func (in *ScaleSet) DeepCopyInto(out *ScaleSet) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
}

func (in *ScaleSet) DeepCopy() *ScaleSet {
	if in == nil {
		return nil
	}
	out := new(ScaleSet)
	in.DeepCopyInto(out)
	return out
}

func (in *ScaleSet) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *ScaleSetList) DeepCopyInto(out *ScaleSetList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]ScaleSet, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

func (in *ScaleSetList) DeepCopy() *ScaleSetList {
	if in == nil {
		return nil
	}
	out := new(ScaleSetList)
	in.DeepCopyInto(out)
	return out
}

func (in *ScaleSetList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
`
	if err := os.WriteFile(filepath.Join(tmp, "pkg/apis/core/v1alpha1/scale_set_types.go"), []byte(scaleSetTypes), 0o644); err != nil {
		t.Fatal(err)
	}
	wsFS, err := fsx.NewOsFS(tmp)
	if err != nil {
		t.Fatal(err)
	}
	fm := fsx.NewFileManager(wsFS, false, false)
	if _, err := fm.PatchAnchor("pkg/apis/core/v1alpha1/register.go", "known-types", "&ScaleSet{}", "\t\t&ScaleSet{},\n\t\t&ScaleSetList{},"); err != nil {
		t.Fatalf("patch ScaleSet into register.go: %v", err)
	}

	// 3. Append Controller #2 (ScaleSet, aggregate variant) via k8s/controller wiringPatches
	addOpts := pack.ScaffoldOptions{
		Variant: "aggregate",
		Action:  "add-controller",
		Params: map[string]any{
			"group":          "core",
			"version":        "v1alpha1",
			"kind":           "ScaleSet",
			"domain":         "acme.io",
			"controllerRoot": "internal/ctrlmgr",
			"binaryName":     "acme-controller-manager",
			"runtime":        "controller-runtime",
		},
	}
	res1, err := pack.ScaffoldWithOptions(tmp, "k8s/controller", addOpts)
	if err != nil {
		t.Fatalf("add-controller ScaleSet failed: %v", err)
	}
	if len(res1.WiringFallbacks) > 0 {
		t.Fatalf("expected zero wiring fallbacks, got %v", res1.WiringFallbacks)
	}

	// 4. Re-run identical add-controller -> idempotent
	res2, err := pack.ScaffoldWithOptions(tmp, "k8s/controller", addOpts)
	if err != nil {
		t.Fatalf("idempotent add-controller ScaleSet failed: %v", err)
	}
	if len(res2.PatchedFiles) != 0 {
		t.Fatalf("expected zero patched files on idempotent re-run, got %v", res2.PatchedFiles)
	}

	// 5. Resolve go.sum, build all packages (warming GOCACHE on cold CI), run Invar fast check, and run race tests
	goBin := fsx.ResolveGoBin()
	runTool(t, tmp, env, goBin, "mod", "tidy")
	runTool(t, tmp, env, goBin, "build", "./...")

	invarBin := invarBinary(t, env)
	checkOut := runTool(t, tmp, env, invarBin, "check", "--profile", "fast", "--scope", "full")
	if !strings.Contains(checkOut, "Invar [PASS]") {
		t.Fatalf("expected Invar [PASS] on controller-runtime ControllerManager workspace, got:\n%s", checkOut)
	}

	testOut := runTool(t, tmp, env, goBin, "test", "-race", "-count=1", "-v", "./...")
	if !strings.Contains(testOut, "TestReconcilerExternalLifecycleAndFinalizerSafety") || !strings.Contains(testOut, "TestReconcilerConvergenceWithoutUnneededFinalizer") {
		t.Fatalf("expected both external-lifecycle and aggregate controller tests to pass, got:\n%s", testOut)
	}
}
