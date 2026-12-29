package pack_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/norastack/invar/internal/invar/pack"
)

func TestExplicitGenericSelection(t *testing.T) {
	t.Setenv("INVAR_WORK", "off")
	t.Setenv("INVAR_HOME", t.TempDir())
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".invar"), 0755); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.org/myapp\nrequire github.com/LiangNing7/goutils v1.3.0 // indirect\n")
	write(".invar/dependencies.yaml", "apiVersion: invar.dev/v1alpha1\nkind: Dependencies\nspec: {dependencies: []}")
	entries, cat, err := pack.ResolveCatalog(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 17 {
		t.Fatalf("generic packs %d", len(entries))
	}
	if _, ok := cat["goutils/cmd-app"]; ok {
		t.Fatal("unexpected provider")
	}
	for _, id := range []string{"k8s/controller", "k8s/apiserver-group", "k8s/component-config", "k8s/e2e-spec"} {
		for _, v := range cat[id].Pack.Spec.Scaffold.Variants {
			if strings.HasPrefix(v.Name, "controlplane") {
				t.Fatal(id, v.Name)
			}
		}
	}
	if _, err := pack.Scaffold(root, "k8s/native-crd-group", map[string]any{"kind": "Thing", "group": "demo"}, false, true); err == nil || !strings.Contains(err.Error(), "domain") {
		t.Fatalf("implicit domain: %v", err)
	}
	params := map[string]any{"binary": "demo", "service": "demo"}
	if _, err := pack.Scaffold(root, "go/cmd-app", params, false, false); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(root, "cmd/demo/app/server.go"))
	if err != nil || strings.Contains(string(body), "goutils") {
		t.Fatal(err, string(body))
	}
	write(".invar/config.yaml", "invalid")
	if _, _, err := pack.ResolveCatalog(root); err == nil {
		t.Fatal("invalid configuration ignored")
	}
}
