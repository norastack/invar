package workspace

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

func TestNestedModuleScopedStatus(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "sub")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	git := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", root, "-c", "user.name=Fixture", "-c", "user.email=test@example.org"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
	}
	write := func(file, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, file), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q")
	if err := os.MkdirAll(filepath.Join(dir, ".invar"), 0755); err != nil {
		t.Fatal(err)
	}
	write("sub/go.mod", "module example.org/sub\n")
	write("sub/.invar/config.yaml", "old")
	write("sibling", "before")
	git("add", ".")
	git("commit", "-qm", "base")
	write("sub/.invar/config.yaml", "changed")
	write("sibling", "after")
	git("add", ".")
	git("commit", "-qm", "update")
	write("sub/新 文件", "new")
	snapshot, err := LoadGitSubtreeFS(t.Context(), dir, "HEAD~1", ".invar")
	if err != nil {
		t.Fatal(err)
	}
	if data, err := snapshot.ReadFile(".invar/config.yaml"); err != nil || string(data) != "old" {
		t.Fatalf("wrong baseline %q %v", data, err)
	}
	info, err := Discover(t.Context(), dir, "HEAD~1")
	if err != nil {
		t.Fatal(err)
	}
	if !info.InvarModified || !slices.Equal(info.ChangedFiles, []string{".invar/config.yaml", "新 文件"}) {
		t.Fatalf("wrong module scope: %+v", info)
	}
}
