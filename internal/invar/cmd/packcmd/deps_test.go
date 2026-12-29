package packcmd

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	cmdutil "github.com/norastack/invar/internal/invar/cmd/util"
	"github.com/norastack/invar/internal/invar/compiler"
	"github.com/norastack/invar/internal/invar/runtimebundle"
	"github.com/norastack/invar/pkg/engine"
)

func TestGitLockReplayAndTrust(t *testing.T) {
	t.Setenv("INVAR_HOME", t.TempDir())
	t.Setenv("INVAR_CACHE", t.TempDir())
	t.Setenv("INVAR_WORK", "off")
	t.Setenv("GOWORK", "off")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_DIR", "")
	t.Setenv("GIT_WORK_TREE", "")
	os.Unsetenv("GIT_DIR")
	os.Unsetenv("GIT_WORK_TREE")
	ctx := context.Background()
	src, root := t.TempDir(), t.TempDir()
	write := func(dir, name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	contents := func(dir, name string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir, "-c", "user.name=Fixture", "-c", "user.email=test@example.org", "-c", "commit.gpgsign=false"}, args...)...)
		b, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v %s", args, err, b)
		}
		return strings.TrimSpace(string(b))
	}
	commit := func(dir string) string {
		git(dir, "add", ".")
		git(dir, "commit", "-qm", "fixture")
		return git(dir, "rev-parse", "HEAD")
	}
	for _, dir := range []string{src, root} {
		git(dir, "init", "-q")
	}
	if err := os.CopyFS(src, os.DirFS("../../compiler/testdata/provider")); err != nil {
		t.Fatal(err)
	}
	oldRev := commit(src)
	const asset = "invar/packs/hello/templates/hello.txt.tmpl"
	write(src, asset, "updated {{ .name }}")
	newRev := commit(src)
	if err := os.Mkdir(filepath.Join(root, ".invar"), 0755); err != nil {
		t.Fatal(err)
	}
	originalMod := contents(src, "go.mod")
	write(root, "go.mod", originalMod)
	moduleFixture(t, src, root)
	checksums := contents(root, "go.sum")
	write(root, ".invar/config.yaml", "apiVersion: invar.dev/v1alpha1\nkind: Config\nspec: {profiles: {task: {phase: completion, verifiers: [codegen.verify]}}}")
	write(root, ".invar/architecture.yaml", "apiVersion: invar.dev/v1alpha1\nkind: ArchitectureMap\nspec: {}")
	declare := func(rev string) {
		d := strings.Replace(contents(src, compiler.DeclarationFile), "source: example.org/demo", "source: "+src, 1)
		write(root, compiler.DeclarationFile, strings.Replace(d, "version: auto", "version: "+rev, 1))
	}
	declare(oldRev)
	eng := runtimebundle.NewDefaultEngine()
	call := func(args ...string) error {
		var out bytes.Buffer
		c := newDeps(cmdutil.NewFactory(eng, root), cmdutil.IOStreams{Out: &out, ErrOut: io.Discard})
		c.SetArgs(args)
		c.SilenceUsage, c.SilenceErrors = true, true
		return c.ExecuteContext(ctx)
	}
	if err := call("sync", "--trusted-policy-ref="); err == nil || !strings.Contains(err.Error(), "nonempty") {
		t.Fatalf("empty trusted ref: %v", err)
	}
	if err := call("sync", "--locked"); err == nil {
		t.Fatal("missing lock accepted")
	}
	if err := call("sync"); err != nil {
		t.Fatal(err)
	}
	base := commit(root)
	original := contents(root, compiler.LockFile)
	if !strings.Contains(original, oldRev) {
		t.Fatal(original)
	}
	t.Setenv("INVAR_CACHE", t.TempDir())
	if err := call("list"); err == nil || !strings.Contains(err.Error(), "cache") {
		t.Fatalf("empty cache: %v", err)
	}
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			if err := call("sync", "--locked"); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if contents(root, compiler.LockFile) != original {
		t.Fatal("locked sync edited lock")
	}
	declare(newRev)
	write(root, "go.mod", originalMod+"\n// module edit\n")
	if err := call("sync"); err == nil {
		t.Fatal("silent upgrade")
	}
	if err := call("update", "missing"); err == nil {
		t.Fatal("unknown dependency")
	}
	if contents(root, compiler.LockFile) != original {
		t.Fatal("failed update replaced lock")
	}
	if err := call("update", "demo"); err != nil {
		t.Fatal(err)
	}
	candidate := contents(root, compiler.LockFile)
	if !strings.Contains(candidate, newRev) {
		t.Fatal("upgrade missed revision")
	}
	diff, err := eng.ArchDiff(ctx, root, base)
	if err != nil || !strings.Contains(diff.MarkdownSummary, "hello.txt.tmpl") {
		t.Fatalf("missing asset diff: %v %+v", err, diff)
	}
	if _, _, err := eng.LoadBundle(ctx, root, base); err == nil || !strings.Contains(err.Error(), "go.mod changed") {
		t.Fatalf("trusted verification accepted module drift: %v", err)
	}
	write(root, "go.mod", originalMod)
	write(root, compiler.DeclarationFile, contents(src, compiler.DeclarationFile))
	if err := call("update", "demo"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(contents(root, compiler.LockFile), "revision: h1:") {
		t.Fatal("missing Go module sum")
	}
	if contents(root, "go.sum") != checksums || contents(root, "go.mod") != originalMod {
		t.Fatal("preparation edited Go inputs")
	}
	declare(newRev)
	write(root, "go.mod", originalMod+"\n// module edit\n")
	write(root, compiler.LockFile, candidate)
	if err := os.Rename(src, src+"-offline"); err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(src + "-offline")
	if err := call("list"); err != nil {
		t.Fatal(err)
	}
	write(root, "go.mod", originalMod)
	write(root, compiler.LockFile, "untrusted: true")
	write(root, compiler.DeclarationFile, "untrusted: true")
	write(root, ".invar/config.yaml", "untrusted: true")
	if _, _, err := eng.LoadBundle(ctx, root, ""); err == nil {
		t.Fatal("invalid candidate ignored")
	}
	if err := call("sync", "--locked", "--trusted-policy-ref", base); err != nil {
		t.Fatal(err)
	}
	trusted, _, err := eng.LoadBundle(ctx, root, base)
	if err != nil || trusted.Dependencies[0].Revision != oldRev {
		t.Fatalf("baseline changed: %v", err)
	}
	write(root, "Makefile", "verify-codegen:\n\ttouch unapproved\n")
	result := eng.Check(ctx, engine.CheckRequest{WorkspaceDir: root, TrustedPolicyRef: base, Profile: "task", RunVerifiers: true})
	if result.ExitCode != 0 || len(result.Verifications) != 0 {
		t.Fatalf("candidate verification input used: %+v", result)
	}
	if _, err := os.Stat(filepath.Join(root, "unapproved")); !os.IsNotExist(err) {
		t.Fatal("candidate Makefile executed")
	}
	if contents(root, compiler.LockFile) != "untrusted: true" {
		t.Fatal("baseline preparation changed candidate")
	}
	t.Setenv("INVAR_WORK", "unexpected.work")
	if _, _, err := eng.LoadBundle(ctx, root, base); err == nil || !strings.Contains(err.Error(), "INVAR_WORK") {
		t.Fatalf("trusted replacement: %v", err)
	}
}

// Seed an isolated file proxy with a complete module and a published manifest.
func moduleFixture(t *testing.T, src, root string) {
	t.Helper()
	proxy := t.TempDir()
	t.Setenv("GOMODCACHE", t.TempDir())
	t.Setenv("GOPROXY", (&url.URL{Scheme: "file", Path: filepath.ToSlash(proxy)}).String())
	t.Setenv("GONOSUMDB", "example.org/demo")
	t.Setenv("GONOPROXY", "none")
	prefix := filepath.Join(proxy, "example.org/demo/@v/v1.0.0")
	if err := os.MkdirAll(filepath.Dir(prefix), 0755); err != nil {
		t.Fatal(err)
	}
	mod := []byte("module example.org/demo\n\ngo 1.24.0\n")
	if err := os.WriteFile(prefix+".mod", mod, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(prefix+".info", []byte(`{"Version":"v1.0.0","Time":"2025-01-01T00:00:00Z"}`), 0644); err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(prefix + ".zip")
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(file)
	add := func(path string, body []byte) error {
		w, err := zw.Create("example.org/demo@v1.0.0/" + path)
		if err != nil {
			return err
		}
		_, err = w.Write(body)
		return err
	}
	if err := add("go.mod", mod); err != nil {
		t.Fatal(err)
	}
	if err := fs.WalkDir(os.DirFS(src), "invar", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(filepath.Join(src, path))
		if err != nil {
			return err
		}
		return add(path, data)
	}); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "go", "mod", "download", "-modcacherw", "example.org/demo")
	cmd.Dir = root
	if data, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("seed fixture: %v %s", err, data)
	}
}

func TestArchDiffIgnoresPersonalCatalog(t *testing.T) {
	root := t.TempDir()
	t.Setenv("INVAR_HOME", t.TempDir())
	t.Setenv("INVAR_WORK", "off")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=Review", "-c", "user.email=test@example.org", "commit", "-qm", "base"}} {
		if args[0] == "add" {
			if err := os.Mkdir(filepath.Join(root, ".invar"), 0755); err != nil {
				t.Fatal(err)
			}
			for name, kind := range map[string]string{"config": "Config", "architecture": "ArchitectureMap"} {
				if err := os.WriteFile(filepath.Join(root, ".invar", name+".yaml"), []byte("apiVersion: invar.dev/v1alpha1\nkind: "+kind+"\nspec: {}"), 0644); err != nil {
					t.Fatal(err)
				}
			}
		}
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", root}, args...)...)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, b)
		}
	}
	dir := filepath.Join(os.Getenv("INVAR_HOME"), "conventions")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "personal.yaml"), []byte("apiVersion: invar.dev/v1alpha1\nkind: ConventionCard\nmetadata: {name: my/card}\nspec: {}"), 0644); err != nil {
		t.Fatal(err)
	}
	eng := runtimebundle.NewDefaultEngine()
	diff, err := eng.ArchDiff(t.Context(), root, "HEAD")
	if err != nil || diff.HasChanges {
		t.Fatalf("spurious diff: %v %+v", err, diff)
	}
	if err := os.WriteFile(filepath.Join(root, compiler.DeclarationFile), []byte("apiVersion: invar.dev/v1alpha1\nkind: Dependencies\nspec: {dependencies: []}"), 0644); err != nil {
		t.Fatal(err)
	}
	diff, err = eng.ArchDiff(t.Context(), root, "HEAD")
	if err != nil || !strings.Contains(diff.MarkdownSummary, compiler.DeclarationFile) {
		t.Fatalf("mode change not reported: %v %+v", err, diff)
	}
}
