package manifest_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/LiangNing7/invar/internal/invar/driver/manifest"
	"github.com/LiangNing7/invar/pkg/ir"
	"github.com/LiangNing7/invar/pkg/report"
)

func TestManifestK8sRBACBindingAnalyzer(t *testing.T) {
	tmp := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(tmp, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("manifests/rbac/clean.yaml", `apiVersion: v1
kind: ServiceAccount
metadata:
  name: na-agent-controller
  namespace: nora-system
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: nora-agent-controller
rules: []
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: nora-agent-controller
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: nora-agent-controller
subjects:
  - kind: ServiceAccount
    name: na-agent-controller
    namespace: nora-system
`)

	write("manifests/rbac/drifted.yaml", `apiVersion: v1
kind: ServiceAccount
metadata:
  name: na-controller-manager
  namespace: nora-system
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: broken-binding
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: missing-cluster-role
subjects:
  - kind: ServiceAccount
    name: na-agent-controller
    namespace: nora-system
  - kind: ServiceAccount
    name: ghost-sa
    namespace: nora-system
`)

	drv := manifest.New()
	ctx := context.Background()
	pg, err := drv.BuildGraph(ctx, ir.BuildOptions{
		RootDir: tmp,
		Include: []string{"manifests/**"},
	})
	if err != nil {
		t.Fatalf("BuildGraph: %v", err)
	}

	diags, err := drv.RunSemanticChecks(ctx, ir.SemanticCheckRequest{
		RootDir: tmp,
		Graph:   pg,
		Rules: []ir.SemanticRuleSpec{
			{
				ID:         "R-RBAC",
				Severity:   report.SeverityError,
				Phase:      report.PhasePerEdit,
				Analyzer:   "manifest.k8s-rbac-binding",
				MatchPaths: []string{"manifests/**/*.yaml"},
			},
		},
	})
	if err != nil {
		t.Fatalf("RunSemanticChecks: %v", err)
	}

	for _, d := range diags {
		if d.Path == "manifests/rbac/clean.yaml" {
			t.Fatalf("unexpected false positive in clean manifest: %+v", d)
		}
	}
	if len(diags) != 3 {
		t.Fatalf("expected 3 diagnostics (missing ClusterRole, mismatched local SA, undeclared ghost-sa), got %d: %+v", len(diags), diags)
	}
}
