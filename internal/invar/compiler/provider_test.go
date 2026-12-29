package compiler

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/norastack/invar/internal/invar/fsx"
)

func fixture(t *testing.T) (Dependency, string) {
	t.Helper()
	root := t.TempDir()
	if err := os.CopyFS(root, os.DirFS("testdata/provider")); err != nil {
		t.Fatal(err)
	}
	fs, err := fsx.NewOsFS(root)
	if err != nil {
		t.Fatal(err)
	}
	ds, err := readRequests(fs)
	if err != nil {
		t.Fatal(err)
	}
	return ds[0], root
}

func change(t *testing.T, file, old, new string) {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), old) {
		t.Fatalf("%s missing %s", file, old)
	}
	if err := os.WriteFile(file, []byte(strings.Replace(string(b), old, new, 1)), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestManifestBounds(t *testing.T) {
	for _, tc := range []struct{ file, old, new, want string }{
		{"manifest.yaml", "module-selection", "unknown-v2", "upgrade"},
		{"manifest.yaml", "example.org/demo", "example.org/other", "module"},
		{"manifest.yaml", "path: packs/hello", "path: ../hello", "invalid export"},
		{"manifest.yaml", "requires:", "surprise: true\n  requires:", "surprise"},
		{"manifest.yaml", "name: demo", "name: other", "expected demo"},
		{"manifest.yaml", "id: demo/style", "id: demo/hello", "duplicate"},
		{"packs/hello/pack.yaml", "demo/hello", "demo/world", "metadata.name"},
		{"packs/hello/pack.yaml", "spec:", "spec:\n  verifiers: [{id: codegen.verify, command: [forbidden]}]", "forbidden"},
		{"packs/hello/pack.yaml", "hello.txt.tmpl", "../alien.tmpl", "invalid templates"},
		{"packs/hello/pack.yaml", "spec:", "spec:\n  references: [{id: bad, file: /etc/passwd}]", "invalid references"},
		{"conventions/style.yaml", "playbooks/greeting.md", "../other.md", "invalid playbook"},
		{"conventions/style.yaml", "demo/style", "demo/other", "metadata.name"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			d, dir := fixture(t)
			change(t, filepath.Join(dir, "invar", tc.file), tc.old, tc.new)
			if _, err := directoryProvider(d, dir, "invar"); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %s, got %v", tc.want, err)
			}
		})
	}
	d, dir := fixture(t)
	path := filepath.Join(dir, "invar/packs/hello/card.md")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "go.mod"), path); err != nil {
		t.Fatal(err)
	}
	if _, err := directoryProvider(d, dir, "invar"); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatal(err)
	}
}

func TestClosedSnapshotAndCache(t *testing.T) {
	t.Setenv("INVAR_CACHE", t.TempDir())
	d, root := fixture(t)
	pack := filepath.Join(root, "invar/packs/hello")
	if err := os.Mkdir(filepath.Join(pack, "references"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pack, "references/ref.md"), []byte("reference"), 0644); err != nil {
		t.Fatal(err)
	}
	change(t, filepath.Join(pack, "pack.yaml"), "spec:", "spec:\n  references: [{id: ref, file: references/ref.md}]")
	p, err := directoryProvider(d, root, "invar")
	if err != nil {
		t.Fatal(err)
	}
	digest, _ := p.fingerprints()
	for _, file := range []string{"packs/hello/templates/hello.txt.tmpl", "conventions/playbooks/greeting.md", "packs/hello/card.md", "packs/hello/references/ref.md"} {
		t.Run(file, func(t *testing.T) {
			if err := storeProvider(digest, p); err != nil {
				t.Fatal(err)
			}
			cached, err := cachedProvider(d, digest)
			if err != nil {
				t.Fatal(err)
			}
			cached.files[file] = append(cached.files[file], '!')
			if got, _ := cached.fingerprints(); got == digest {
				t.Fatal("changed file not covered")
			}
			raw, _ := json.Marshal(cached.files)
			name, err := cacheFile(digest)
			if err != nil {
				t.Fatal(err)
			}
			if err := atomicWrite(name, raw, 0444); err != nil {
				t.Fatal(err)
			}
			if _, err := cachedProvider(d, digest); err == nil {
				t.Fatal("accepted corrupt cache")
			}
		})
	}
}

func TestLegacyLayersAndExplicitCollisions(t *testing.T) {
	home := t.TempDir()
	t.Setenv("INVAR_HOME", home)
	t.Setenv("INVAR_WORK", "off")
	root := t.TempDir()
	disk, _ := fsx.NewOsFS(root)
	global, _ := fsx.NewOsFS(home)
	r := Resolution{Root: root, Contracts: disk}
	opts := CompileOptions{BuiltinPacks: map[string]*PatternPack{"demo/hello": {}}}
	check := func(want string) {
		t.Helper()
		c, err := r.Catalog(context.Background(), opts)
		if err != nil || c.Packs["demo/hello"].Tier != want {
			t.Fatalf("expected %s, got %v %v", want, c, err)
		}
	}
	check("builtin")
	data, err := os.ReadFile("testdata/provider/invar/packs/hello/pack.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if err := global.WriteFile("packs/hello/pack.yaml", data, 0644); err != nil {
		t.Fatal(err)
	}
	check("global")
	r.Trusted = true
	check("builtin")
	r.Trusted = false
	if err := disk.WriteFile(".invar/packs/custom/pack.yaml", data, 0644); err != nil {
		t.Fatal(err)
	}
	check("repo")
	if err := disk.WriteFile(DeclarationFile, []byte("apiVersion: invar.dev/v1alpha1\nkind: Dependencies\nspec: {dependencies: []}"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Catalog(context.Background(), opts); err == nil || !strings.Contains(err.Error(), "builtin:demo/hello and repo:.invar/packs/custom") {
		t.Fatal(err)
	}
}

func TestMalformedProviderTemplate(t *testing.T) {
	d, root := fixture(t)
	change(t, filepath.Join(root, "invar/packs/hello/templates/hello.txt.tmpl"), "Hello", "{{if}}")
	if _, err := directoryProvider(d, root, "invar"); err == nil || !strings.Contains(err.Error(), "hello.txt.tmpl") {
		t.Fatalf("invalid template accepted: %v", err)
	}
}

func TestDiffTracksVerifierChangesAndRemovedBindings(t *testing.T) {
	old, current := &CompiledBundle{}, &CompiledBundle{}
	old.Architecture.Spec.ArchetypeBindings = []ArchetypeBinding{{ID: "app", Uses: "demo/hello"}}
	current.Config.Spec.Drivers = []DriverConfig{{Command: []string{"sensitive-command"}}}
	current.Features = &FeatureMap{}
	result := DiffBundles("HEAD", old, current)
	for _, item := range []string{"demo/hello", ".invar/config.yaml", ".invar/features.yaml"} {
		if !strings.Contains(result.MarkdownSummary, item) {
			t.Fatalf("missing %s: %v", item, result)
		}
	}
	if strings.Contains(result.MarkdownSummary, "sensitive-command") {
		t.Fatal("command arguments leaked")
	}
}

func TestScaffoldParams(t *testing.T) {
	schema := map[string]ParamSchema{
		"kind":  {Type: "string", Required: true, Pattern: "[A-Z][A-Za-z0-9]*", Reserved: []string{"Group"}},
		"other": {Type: "string", Default: "value"},
	}
	for _, bad := range []any{"Group", "bad", 42, "Mixed-case", nil} {
		if _, err := ResolvePackParams(schema, map[string]any{"kind": bad}); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
	got, err := ResolvePackParams(schema, map[string]any{"kind": "HTTPRoute", "other": nil})
	if err != nil || got["other"] != "value" {
		t.Fatal(got, err)
	}
}
