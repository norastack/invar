package pack_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/norastack/invar/internal/invar/blueprint"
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

func TestProviderTestingAndBlueprintOwnership(t *testing.T) {
	root := t.TempDir()
	if err := os.CopyFS(root, os.DirFS("../compiler/testdata/provider")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOWORK", "off")
	t.Setenv("INVAR_WORK", "invar.work")
	_, cat, err := pack.ResolveCatalog(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := pack.TestPack(t.Context(), cat["demo/hello"]); got.Status != "STATIC" || len(got.CreatedFiles) > 0 {
		t.Errorf("external test must be static: %+v", got)
	}
	bp := `apiVersion: invar.dev/v1alpha1
kind: Blueprint
metadata: {modulePath: example.org/greeting}
spec:
  steps:
    - {pack: demo/hello, params: {name: A}}
    - {pack: demo/hello, params: {name: B}}
`
	if err := os.WriteFile(filepath.Join(root, blueprint.DefaultBlueprintRelPath), []byte(bp), 0644); err != nil {
		t.Fatal(err)
	}
	for _, dry := range []bool{true, false} {
		if _, err := blueprint.Apply(root, "", false, dry); err == nil || !strings.Contains(err.Error(), "hello.txt") {
			t.Errorf("dry=%t accepted incompatible steps: %v", dry, err)
		}
		if _, err := os.Stat(filepath.Join(root, "hello.txt")); !os.IsNotExist(err) {
			t.Error("partial blueprint")
		}
	}
}

func TestBlueprintServiceTargetsSharePreflight(t *testing.T) {
	t.Setenv("INVAR_HOME", t.TempDir())
	t.Setenv("INVAR_WORK", "off")
	root, outside := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".invar"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "configs")); err != nil {
		t.Fatal(err)
	}
	bp := `apiVersion: invar.dev/v1alpha1
kind: Blueprint
metadata: {modulePath: example.org/greeting}
spec:
  services:
    - {name: web, binaryName: sample-server, archetype: webserver}
`
	if err := os.WriteFile(filepath.Join(root, blueprint.DefaultBlueprintRelPath), []byte(bp), 0644); err != nil {
		t.Fatal(err)
	}
	for _, dry := range []bool{true, false} {
		if _, err := blueprint.Apply(root, "", false, dry); err == nil || !strings.Contains(err.Error(), "configs") {
			t.Errorf("dry=%t symlink: %v", dry, err)
		}
		if _, err := os.Stat(filepath.Join(root, "go.mod")); !os.IsNotExist(err) {
			t.Error("partial service")
		}
		if files, err := os.ReadDir(outside); err != nil || len(files) > 0 {
			t.Fatal("wrote outside module")
		}
	}
}

func TestEmptyRequiredPatchCannotPublishFiles(t *testing.T) {
	root := t.TempDir()
	if err := os.CopyFS(root, os.DirFS("../compiler/testdata/provider")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOWORK", "off")
	t.Setenv("INVAR_WORK", "invar.work")
	file := filepath.Join(root, "invar/packs/hello/pack.yaml")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, []byte(`
    wiringPatches:
      - id: register
        file: wiring.go
        anchor: imports
        required: true
        content: '{{ if eq .name "Other" }}Other(),{{ end }}'
`)...)
	if err := os.WriteFile(file, data, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "wiring.go"), []byte("// +invar:wiring:begin imports\n// +invar:wiring:end imports\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, dry := range []bool{true, false} {
		if _, err := pack.Scaffold(root, "demo/hello", map[string]any{"name": "Test"}, false, dry); err == nil || !strings.Contains(err.Error(), "empty registration") {
			t.Fatalf("dry=%t: %v", dry, err)
		}
		if _, err := os.Stat(filepath.Join(root, "hello.txt")); !os.IsNotExist(err) {
			t.Fatal("partial write")
		}
	}
}
