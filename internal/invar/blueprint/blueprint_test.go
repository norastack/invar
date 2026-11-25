package blueprint_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/LiangNing7/invar/internal/invar/blueprint"
	"github.com/LiangNing7/invar/internal/invar/runtimebundle"
	"github.com/LiangNing7/invar/pkg/engine"
	"github.com/LiangNing7/invar/pkg/report"
)

func TestBlueprintApplyEightServiceArchetypesBornGoverned(t *testing.T) {
	tmp := t.TempDir()
	bpYAML := `apiVersion: invar.dev/v1alpha1
kind: Blueprint
metadata:
  name: miniblog
  modulePath: example.com/miniblog
  shortDescription: "Full 8-archetype multi-service platform"
  image:
    registryPrefix: ghcr.io/demo
    dockerfileMode: multi-stage
    distrolessMode: auto
  deploymentMethod: kubernetes
  makefileMode: structured
spec:
  services:
    - name: webapi
      binaryName: mb-webserver
      archetype: webserver
      starterKind: Post
    - name: jobs
      binaryName: mb-jobserver
      archetype: jobserver
      starterKind: AuditPost
    - name: events
      binaryName: mb-mqserver
      archetype: mqserver
      starterKind: Comment
    - name: mcpgw
      binaryName: mb-mcpserver
      archetype: mcpserver
      groups: [search]
      starterKind: QueryPosts
    - name: cli
      binaryName: mbctl
      archetype: clitool
      starterKind: GetProfile
    - name: declapi
      binaryName: mb-apiserver
      archetype: apiserver
      domain: miniblog.io
      groups: [apps]
      starterKind: Cluster
    - name: ctrlmgr
      binaryName: mb-controller-manager
      archetype: controller-manager
      domain: miniblog.io
      groups: [apps]
      starterKind: ClusterSync
    - name: op
      binaryName: mb-operator
      archetype: operator
      domain: k8s.miniblog.io
      groups: [batch]
      starterKind: BackupJob
`
	if err := os.MkdirAll(filepath.Join(tmp, ".invar"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, ".invar/blueprint.yaml"), []byte(bpYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Dry-run must not write cmd/ or go.mod
	dryRes, err := blueprint.Apply(tmp, ".invar/blueprint.yaml", false, true)
	if err != nil {
		t.Fatalf("dry-run Apply failed: %v", err)
	}
	if !dryRes.DryRun || len(dryRes.ServicesApplied) != 8 {
		t.Fatalf("unexpected dry-run result: %+v", dryRes)
	}
	if _, statErr := os.Stat(filepath.Join(tmp, "go.mod")); !os.IsNotExist(statErr) {
		t.Fatal("dry-run wrote go.mod to disk")
	}

	// 2. Real Apply materializes all 8 binaries, Makefile, Dockerfiles, K8s manifests, and .invar/architecture.yaml
	res, err := blueprint.Apply(tmp, ".invar/blueprint.yaml", false, false)
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	if len(res.ServicesApplied) != 8 || !res.SynchronizedArch {
		t.Fatalf("expected 8 applied services and synchronized architecture, got %+v", res)
	}

	for _, mustExist := range []string{
		"Makefile",
		"scripts/make-rules/golang.mk",
		"scripts/make-rules/invar.mk",
		"build/docker/mb-webserver/Dockerfile",
		"manifests/deploy/mb-webserver.yaml",
		"manifests/crd/batch_backupjobs.yaml",
		"manifests/rbac/batch_backupjobs_rbac.yaml",
		".invar/config.yaml",
		".invar/architecture.yaml",
	} {
		if _, err := os.Stat(filepath.Join(tmp, filepath.FromSlash(mustExist))); err != nil {
			t.Errorf("expected generated artifact %s: %v", mustExist, err)
		}
	}

	// 3. Born-Governed Proof: full CI check + build-all + race-tests across ALL 8 generated binaries MUST pass with 0 errors!
	eng := runtimebundle.NewDefaultEngine()
	rep := eng.Check(context.Background(), engine.CheckRequest{
		WorkspaceDir: tmp,
		Profile:      "ci",
		Scope:        "full",
		RunVerifiers: true,
	})
	if rep.ExitCode != report.ExitPass {
		t.Fatalf("Born-Governed multi-service workspace failed CI verification:\n%s", report.FormatText(rep))
	}
}
