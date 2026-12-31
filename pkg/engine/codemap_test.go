package engine_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/norastack/invar/internal/invar/cmd"
	_ "github.com/norastack/invar/internal/invar/cmd/all"
	cmdutil "github.com/norastack/invar/internal/invar/cmd/util"
	"github.com/norastack/invar/pkg/engine"
)

var outputs = []string{".invar/codemap/index.json", ".invar/codemap/symbols.json", ".invar/codemap/dependencies.json", ".invar/codemap/calls.json", ".invar/codemap/references.json", ".invar/codemap/implementations.json", "docs/codemap/index.html"}

func callMap(t *testing.T, root string, exit int, args ...string) string {
	t.Helper()
	var out, errs bytes.Buffer
	status := cmd.Execute(engine.New(engine.Options{}), append([]string{"-C", root}, args...), cmdutil.IOStreams{In: &bytes.Buffer{}, Out: &out, ErrOut: &errs})
	if status != exit {
		t.Fatalf("%v got %d want %d: %s %s", args, status, exit, out.String(), errs.String())
	}
	if exit != 0 {
		return out.String() + errs.String()
	}
	return out.String()
}
func putMap(t *testing.T, root, file, content string) {
	t.Helper()
	p := filepath.Join(root, file)
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}
func snapshot(t *testing.T, root string) string {
	t.Helper()
	var s strings.Builder
	for _, f := range outputs {
		data, err := os.ReadFile(filepath.Join(root, f))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), root) || strings.Contains(string(data), "private-value") {
			t.Fatalf("machine path or function body in %s", f)
		}
		s.Write(data)
	}
	return s.String()
}

func TestCodeMapCompletionOnly(t *testing.T) {
	root := t.TempDir()
	putMap(t, root, "go.mod", "module demo.local/app\n")
	putMap(t, root, "lib/api.go", "package lib\ntype Store interface { Find(key string) error }\nfunc Lookup() string {return \"private-value\"}\n")
	putMap(t, root, "client/a.go", "package client\nimport \"demo.local/app/lib\"\nvar _ = lib.Lookup()\n")
	callMap(t, root, 0, "init", "--dry-run")
	if _, err := os.Stat(filepath.Join(root, ".invar")); !os.IsNotExist(err) {
		t.Fatal("dry run wrote files")
	}
	callMap(t, root, 0, "init", "--preset", "minimal")
	orig := snapshot(t, root)
	callMap(t, root, 0, "codemap", "check")
	putMap(t, root, "lib/api.go", "package lib\nfunc Replacement() string {return \"other\"}\n")
	// Update the consumer too: a broken type check must now preserve the previous snapshot.
	putMap(t, root, "client/a.go", "package client\nimport \"demo.local/app/lib\"\nvar _ = lib.Replacement()\n")
	putMap(t, root, ".invar/features.yaml", "apiVersion: invar.dev/v1alpha1\nkind: FeatureMap\nmetadata: {name: demo}\nspec:\n  features:\n  - id: FIND\n    title: Search\n    owners: [\"lib/**\"]\n")
	callMap(t, root, 0, "init")
	got := callMap(t, filepath.Join(root, "lib"), 0, "codemap", "Find", "-o", "json")
	for _, s := range []string{"Store.Find", "lib/api.go", "client"} {
		if !strings.Contains(got, s) {
			t.Fatalf("missing %s in %s", s, got)
		}
	}
	if strings.Contains(got, "FIND") || !strings.Contains(callMap(t, root, 0, "codemap", "Replacement"), "0 of 0") {
		t.Fatal("query mixed snapshot with working tree")
	}
	if !strings.Contains(callMap(t, root, 1, "codemap", "check"), "codemap update") {
		t.Fatal("missing drift instruction")
	}
	if snapshot(t, root) != orig {
		t.Fatal("read/check/reinit modified map")
	}
	callMap(t, root, 0, "codemap", "update")
	callMap(t, root, 0, "codemap", "check")
	got = callMap(t, root, 0, "codemap", "Replacement", "-o", "json")
	if !strings.Contains(got, "FIND") || !strings.Contains(got, "Replacement() string") || strings.Contains(snapshot(t, root), "Store.Find") {
		t.Fatal(got)
	}
	updated := snapshot(t, root)
	putMap(t, root, "lib/api.go", "package lib\nfunc (")
	callMap(t, root, 2, "codemap", "update")
	if updated != snapshot(t, root) {
		t.Fatal("broken source corrupted prior map")
	}
}

func TestCodeMapGitPortability(t *testing.T) {
	roots := []string{t.TempDir(), t.TempDir()}
	for i, root := range roots {
		runGit(t, root, "init")
		putMap(t, root, ".gitignore", "ignored.go\n")
		putMap(t, root, "ignored.go", "invalid")
		putMap(t, root, "vendor/bad.go", "invalid")
		putMap(t, root, "nested/go.mod", "module local.test/nested\n")
		putMap(t, root, "nested/invalid.go", "invalid")
		src := "package lib\ntype Cache[T any] struct{}\nfunc (c *Cache[T]) Load(k string) T {var t T; return t}\n"
		if i == 1 {
			src = strings.ReplaceAll(src, "\n", "\r\n")
		}
		putMap(t, root, "api.go", src)
		callMap(t, root, 0, "init")
		if !strings.Contains(callMap(t, root, 0, "codemap", "Cache.Load"), "Cache.Load") {
			t.Fatal("missing generic method")
		}
		callMap(t, root, 0, "codemap", "update")
		runGit(t, root, "add", ".")
		callMap(t, root, 0, "codemap", "check")
	}
	if snapshot(t, roots[0]) != snapshot(t, roots[1]) {
		t.Fatal("map depends on path or native line endings")
	}
}

func TestCodeMapMissingAndCorrupt(t *testing.T) {
	root := t.TempDir()
	putMap(t, root, ".invar/config.yaml", "spec:\n  drivers: [{language: go, include: ['kept/**']}]\n")
	putMap(t, root, "kept/api.go", "package api\nfunc Hello() {}")
	putMap(t, root, "kept/api_test.go", "package api\nfunc TestHello() {}")
	putMap(t, root, "excluded/bad.go", "invalid")
	callMap(t, root, 2, "codemap")
	callMap(t, root, 1, "codemap", "check")
	if _, err := os.Stat(filepath.Join(root, ".invar/codemap")); !os.IsNotExist(err) {
		t.Fatal("read/check created a directory")
	}
	callMap(t, root, 0, "codemap", "update")
	var r engine.CodeMapResult
	if err := json.Unmarshal([]byte(callMap(t, root, 0, "codemap", "hello", "--limit", "1", "-o", "json")), &r); err != nil || r.Files != 2 || len(r.Hits) != 1 || r.Total != 2 || r.Hits[0].Name != "Hello" || len(r.Packages["kept"].Tests) != 1 {
		t.Fatal(r, err)
	}
	for _, name := range outputs {
		putMap(t, root, name, "corrupt")
		if !strings.Contains(callMap(t, root, 1, "codemap", "check"), name) {
			t.Fatal("no drift", name)
		}
		if strings.HasSuffix(name, "json") {
			callMap(t, root, 2, "codemap")
		}
		if err := os.Remove(filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
		callMap(t, root, 0, "codemap", "update")
	}
}

func TestCodeMapVerificationStages(t *testing.T) {
	root := t.TempDir()
	putMap(t, root, "go.mod", "module demo.local/example\n\ngo 1.24\n")
	putMap(t, root, "service.go", "package demo\nfunc Before() {}")
	callMap(t, root, 0, "init", "--preset", "minimal")
	putMap(t, root, "service.go", "package demo\nfunc After() {}")
	eng := engine.New(engine.Options{})
	check := func(profile string, want int) {
		t.Helper()
		r := eng.Check(t.Context(), engine.CheckRequest{WorkspaceDir: root, Profile: profile, Scope: "full", RunVerifiers: profile != "edit"})
		if r.ExitCode != want {
			t.Fatalf("%s: %+v", profile, r)
		}
		if profile == "ci" && (len(r.Verifications) != 1 || r.Verifications[0].VerifierID != "codemap.check") {
			t.Fatal("missing check", r)
		}
	}
	before := snapshot(t, root)
	check("edit", 0)
	check("task", 0)
	check("ci", 1)
	if snapshot(t, root) != before {
		t.Fatal("verification wrote snapshot")
	}
	callMap(t, root, 0, "codemap", "update")
	check("ci", 0)
}

func TestCodeMapProtection(t *testing.T) {
	root := t.TempDir()
	putMap(t, root, "go.mod", "module demo.local/example\n")
	callMap(t, root, 0, "init", "--preset", "minimal")
	callMap(t, root, 0, "guard", "--pre-write", outputs[0], "--lock-policy")
	callMap(t, root, 1, "guard", "--pre-write", ".invar/codemap/custom.json", "--lock-policy")
	callMap(t, root, 1, "guard", "--pre-write", ".invar/architecture.yaml", "--lock-policy")
	orig := snapshot(t, root)
	file := filepath.Join(root, outputs[1])
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "handmade")
	if err := os.WriteFile(other, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, file); err != nil {
		t.Skip(err)
	}
	callMap(t, root, 2, "codemap", "update")
	if b, _ := os.ReadFile(other); string(b) != "keep" || strings.Contains(orig, "handmade") {
		t.Fatal("wrote outside root")
	}
}
