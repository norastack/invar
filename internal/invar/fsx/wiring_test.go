package fsx_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/norastack/invar/internal/invar/fsx"
)

func TestPatchAnchorIdempotentMultiUnitAndDryRun(t *testing.T) {
	tmp := t.TempDir()
	wsFS, err := fsx.NewOsFS(tmp)
	if err != nil {
		t.Fatal(err)
	}

	initial := `package app

import (
	// +invar:wiring:begin imports
	// +invar:wiring:end imports
)

func Register() []string {
	return []string{
		// +invar:wiring:begin entries
		// +invar:wiring:end entries
	}
}
`
	if err := os.WriteFile(filepath.Join(tmp, "wiring.go"), []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Dry-run applies multi-anchor patches in memory without touching disk.
	dryFM := fsx.NewFileManager(wsFS, false, true)
	out1, err := dryFM.PatchAnchor("wiring.go", "imports", `"example.com/a"`, "\t\"example.com/a\"")
	if err != nil || out1 != fsx.PatchApplied {
		t.Fatalf("dry-run patch 1: outcome=%s err=%v", out1, err)
	}
	out2, err := dryFM.PatchAnchor("wiring.go", "entries", `"alpha"`, "\t\t\"alpha\",")
	if err != nil || out2 != fsx.PatchApplied {
		t.Fatalf("dry-run patch 2: outcome=%s err=%v", out2, err)
	}
	onDisk, err := os.ReadFile(filepath.Join(tmp, "wiring.go"))
	if err != nil {
		t.Fatal(err)
	}
	if string(onDisk) != initial {
		t.Fatalf("dry-run modified file on disk:\n%s", string(onDisk))
	}

	// 2. Real patch adds unit 1, re-run is idempotent, then unit 2 appends preserving unit 1.
	fm := fsx.NewFileManager(wsFS, false, false)
	if out, err := fm.PatchAnchor("wiring.go", "entries", `"alpha"`, "\t\t\"alpha\","); err != nil || out != fsx.PatchApplied {
		t.Fatalf("patch alpha: out=%s err=%v", out, err)
	}
	if out, err := fm.PatchAnchor("wiring.go", "entries", `"alpha"`, "\t\t\"alpha\","); err != nil || out != fsx.PatchUnchanged {
		t.Fatalf("idempotent re-run alpha: out=%s err=%v", out, err)
	}
	if out, err := fm.PatchAnchor("wiring.go", "entries", `"beta"`, "\t\t\"beta\","); err != nil || out != fsx.PatchApplied {
		t.Fatalf("patch beta: out=%s err=%v", out, err)
	}

	gotBytes, err := os.ReadFile(filepath.Join(tmp, "wiring.go"))
	if err != nil {
		t.Fatal(err)
	}
	got := string(gotBytes)
	if strings.Count(got, `"alpha"`) != 1 || strings.Count(got, `"beta"`) != 1 {
		t.Fatalf("unexpected patched contents:\n%s", got)
	}
	if strings.Index(got, `"alpha"`) >= strings.Index(got, `"beta"`) {
		t.Fatalf("expected alpha preserved before beta:\n%s", got)
	}
}

func TestPatchAnchorFallbacksAndFailClosedMalformed(t *testing.T) {
	mem := fsx.NewMemFS()
	fm := fsx.NewFileManager(mem, false, false)

	// Missing file -> PatchMissingFile
	out, err := fm.PatchAnchor("does_not_exist.go", "entries", "x", "x")
	if err != nil || out != fsx.PatchMissingFile {
		t.Fatalf("expected PatchMissingFile, got out=%s err=%v", out, err)
	}

	// Handwritten file without anchor -> PatchMissingAnchor
	_ = mem.WriteFile("legacy.go", []byte("package legacy\n"), 0o644)
	out, err = fm.PatchAnchor("legacy.go", "entries", "x", "x")
	if err != nil || out != fsx.PatchMissingAnchor {
		t.Fatalf("expected PatchMissingAnchor, got out=%s err=%v", out, err)
	}

	// Unpaired begin marker -> fail-closed error
	_ = mem.WriteFile("broken.go", []byte("// +invar:wiring:begin entries\n"), 0o644)
	if _, err := fm.PatchAnchor("broken.go", "entries", "x", "x"); err == nil {
		t.Fatal("expected error for unpaired begin marker, got nil")
	}

	// Duplicate begin marker -> fail-closed error
	_ = mem.WriteFile("dup.go", []byte("// +invar:wiring:begin entries\n// +invar:wiring:begin entries\n// +invar:wiring:end entries\n"), 0o644)
	if _, err := fm.PatchAnchor("dup.go", "entries", "x", "x"); err == nil {
		t.Fatal("expected error for duplicate begin marker, got nil")
	}
}

func TestRegistrationNamesAreNotSubstrings(t *testing.T) {
	mem := fsx.NewMemFS()
	body := "// +invar:wiring:begin controllers\nMySampleController(),\n// SampleController(),\n// +invar:wiring:end controllers\n"
	if err := mem.WriteFile("run.go", []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	fm := fsx.NewFileManager(mem, false, false)
	for _, want := range []fsx.PatchOutcome{fsx.PatchApplied, fsx.PatchUnchanged} {
		got, err := fm.PatchAnchor("run.go", "controllers", "", "\tSampleController(),")
		if got != want || err != nil {
			t.Fatalf("got %q %v, want %q", got, err, want)
		}
	}
}

func TestDuplicateRegistrationRejected(t *testing.T) {
	mem := fsx.NewMemFS()
	body := "// +invar:wiring:begin registrations\nGroup(),\nGroup(),\n// +invar:wiring:end registrations\n"
	if err := mem.WriteFile("run.go", []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := fsx.NewFileManager(mem, false, false).PatchAnchor("run.go", "registrations", "", "Group(),"); err == nil || !strings.Contains(err.Error(), "duplicate registration") {
		t.Fatal(err)
	}
}

func TestRootedReplacementPreservesLinkedFiles(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	target := filepath.Join(outside, "owned")
	if err := os.WriteFile(target, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(target, filepath.Join(root, "copy")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	disk, err := fsx.NewOsFS(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := disk.ReplaceFile("link/owned", []byte("wrong"), 0644); err == nil {
		t.Fatal("escaped through parent")
	}
	if err := disk.ReplaceFile("copy", []byte("changed"), 0644); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "original" {
		t.Fatalf("modified outside link %q %v", got, err)
	}
}

func TestOutputPathConflictPreflight(t *testing.T) {
	root := t.TempDir()
	disk, err := fsx.NewOsFS(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := disk.ReplaceFile("../outside", []byte("unsafe"), 0600); err == nil {
		t.Fatal("relative traversal accepted")
	}
}
