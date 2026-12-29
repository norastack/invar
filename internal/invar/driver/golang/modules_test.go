package golang

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestModuleInputRequiresWorkspaceMembership(t *testing.T) {
	dir := t.TempDir()
	module := "example.org/demo"
	for _, name := range []string{"consumer", "demo", "alias"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name, "go.mod"), []byte("module example.org/"+name+"\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	root := filepath.Join(dir, "consumer")
	raw := []byte("module example.org/consumer\n")
	for _, tc := range []struct{ work, want string }{
		{"use ./demo", "not in go.work"},
		{"use ./consumer\nreplace example.org/demo => ./demo", "missing"},
		{"use ./consumer\nuse ./demo\nuse ./alias", "conflicting"},
		{"use ./consumer\nuse ./demo", ""},
	} {
		work := filepath.Join(dir, "go.work")
		if err := os.WriteFile(work, []byte("go 1.27.1\n"+tc.work+"\n"), 0644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("GOWORK", work)
		v, src, err := ModuleInput(root, raw, module, []string{"example.org/alias"}, true)
		if tc.want != "" {
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%s: %v", tc.work, err)
			}
		} else if err != nil || v != "local" || src != filepath.Join(dir, "demo") {
			t.Fatalf("%s: got %q %q %v", tc.work, v, src, err)
		}
	}
}
