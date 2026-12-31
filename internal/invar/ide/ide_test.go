package ide_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/norastack/invar/internal/invar/fsx"
	"github.com/norastack/invar/internal/invar/ide"
)

func TestIDEInitLosslessMergeAndIdempotency(t *testing.T) {
	tmp := t.TempDir()

	// Seed existing .mcp.json, AGENTS.md, and .claude/settings.json
	existingMCP := `{
  "mcpServers": {
    "github": {
      "command": "npx",
      "args": ["-y", "@modelcontextprotocol/server-github"]
    }
  }
}`
	if err := os.WriteFile(filepath.Join(tmp, ".mcp.json"), []byte(existingMCP), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "AGENTS.md"), []byte("# Team Guide\n\nKeep code clean.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(tmp, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, ".claude/settings.json"), []byte(`{"permissions":{"allow":["Bash(git status)"]}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	ops1, err := ide.Init(ide.Options{
		TargetDir: tmp,
		TargetIDE: "all",
		Hooks:     true,
		GitHooks:  true,
	})
	if err != nil {
		t.Fatalf("ide.Init 1 failed: %v", err)
	}
	if len(ops1) == 0 {
		t.Fatalf("expected operations on first run")
	}

	// Verify .mcp.json preserved github server AND added invar server
	mcpBytes, err := os.ReadFile(filepath.Join(tmp, ".mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	var mcpDoc map[string]map[string]any
	if err := json.Unmarshal(mcpBytes, &mcpDoc); err != nil {
		t.Fatal(err)
	}
	if mcpDoc["mcpServers"]["github"] == nil || mcpDoc["mcpServers"]["invar"] == nil {
		t.Fatalf("expected lossless merge of github + invar in .mcp.json, got: %s", string(mcpBytes))
	}

	for _, folder := range []string{".agents", ".claude"} {
		skill, err := os.ReadFile(filepath.Join(tmp, folder, "skills", "invar-code-map", "SKILL.md"))
		if err != nil || !strings.Contains(string(skill), "invar_code_map") || !strings.Contains(string(skill), "file:line") {
			t.Fatalf("missing code map guidance: %s: %v", folder, err)
		}
	}

	// Verify AGENTS.md preserved user header AND injected anchor markers
	agentsMD, _ := os.ReadFile(filepath.Join(tmp, "AGENTS.md"))
	if !strings.Contains(string(agentsMD), "Keep code clean.") || !strings.Contains(string(agentsMD), ide.MarkerBegin) {
		t.Fatalf("unexpected AGENTS.md content:\n%s", string(agentsMD))
	}

	// Verify .claude/settings.json preserved permissions AND added PreToolUse/PostToolUse/Stop hooks
	settingsBytes, _ := os.ReadFile(filepath.Join(tmp, ".claude/settings.json"))
	if !strings.Contains(string(settingsBytes), "Bash(git status)") ||
		!strings.Contains(string(settingsBytes), "PreToolUse") ||
		!strings.Contains(string(settingsBytes), "PostToolUse") ||
		!strings.Contains(string(settingsBytes), "Stop") {
		t.Fatalf("unexpected .claude/settings.json:\n%s", string(settingsBytes))
	}

	// Second run MUST be 100% idempotent (UNCHANGED / SKIPPED, zero unexpected rewrites)
	ops2, err := ide.Init(ide.Options{
		TargetDir: tmp,
		TargetIDE: "all",
		Hooks:     true,
		GitHooks:  true,
	})
	if err != nil {
		t.Fatalf("ide.Init 2 failed: %v", err)
	}
	for _, op := range ops2 {
		if op.Kind != fsx.OpUnchanged && op.Kind != fsx.OpSkipped {
			t.Errorf("expected idempotent UNCHANGED/SKIPPED on second run, got %s on %s", op.Kind, op.Path)
		}
	}
}

func findOp(ops []fsx.FileOp, relPath string) (fsx.FileOp, bool) {
	for _, op := range ops {
		if op.Path == relPath {
			return op, true
		}
	}
	return fsx.FileOp{}, false
}

func seedGitRepoRoot(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestIDEInitGitHookFreshRepoAndIdempotency(t *testing.T) {
	tmp := t.TempDir()
	seedGitRepoRoot(t, tmp)

	ops1, err := ide.Init(ide.Options{
		TargetDir: tmp,
		TargetIDE: "codex",
		GitHooks:  true,
	})
	if err != nil {
		t.Fatalf("ide.Init failed: %v", err)
	}

	invarHookPath := filepath.Join(tmp, ".invar", "hooks", "pre-commit")
	staged, err := os.ReadFile(invarHookPath)
	if err != nil || !strings.Contains(string(staged), "--cached") || strings.Contains(string(staged), "--profile fast") {
		t.Fatalf("expected index-only pre-commit, got %s (%v)", staged, err)
	}
	invarInfo, err := os.Stat(invarHookPath)
	if err != nil {
		t.Fatalf("expected .invar/hooks/pre-commit to exist: %v", err)
	}
	if invarInfo.Mode().Perm()&0o111 == 0 {
		t.Fatalf("expected .invar/hooks/pre-commit to be executable, got mode %o", invarInfo.Mode().Perm())
	}

	gitHookOp, ok := findOp(ops1, ".git/hooks/pre-commit")
	if !ok || gitHookOp.Kind != fsx.OpCreated {
		t.Fatalf("expected CREATED op for .git/hooks/pre-commit, got ok=%v op=%+v", ok, gitHookOp)
	}

	gitHookPath := filepath.Join(tmp, ".git", "hooks", "pre-commit")
	gitInfo, err := os.Stat(gitHookPath)
	if err != nil {
		t.Fatalf("expected .git/hooks/pre-commit to exist: %v", err)
	}
	if gitInfo.Mode().Perm()&0o111 == 0 {
		t.Fatalf("expected .git/hooks/pre-commit to be executable, got mode %o", gitInfo.Mode().Perm())
	}
	raw, err := os.ReadFile(gitHookPath)
	if err != nil {
		t.Fatal(err)
	}
	content := string(raw)
	if !strings.Contains(content, ide.GitHookMarkerBegin) ||
		!strings.Contains(content, ide.GitHookMarkerEnd) ||
		!strings.Contains(content, ".invar/hooks/pre-commit") {
		t.Fatalf("unexpected managed .git/hooks/pre-commit content:\n%s", content)
	}

	// Second run must be idempotent and never duplicate markers.
	ops2, err := ide.Init(ide.Options{
		TargetDir: tmp,
		TargetIDE: "codex",
		GitHooks:  true,
	})
	if err != nil {
		t.Fatalf("ide.Init second run failed: %v", err)
	}
	gitHookOp2, ok := findOp(ops2, ".git/hooks/pre-commit")
	if !ok || gitHookOp2.Kind != fsx.OpUnchanged {
		t.Fatalf("expected UNCHANGED op on second run for .git/hooks/pre-commit, got ok=%v op=%+v", ok, gitHookOp2)
	}
	raw2, err := os.ReadFile(gitHookPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(raw2), ide.GitHookMarkerBegin) != 1 {
		t.Fatalf("expected single managed marker block, got:\n%s", string(raw2))
	}

	// Updating an existing managed marker block preserves surrounding user lines.
	wrappedCustom := "#!/usr/bin/env bash\necho before\n" + ide.GitHookMarkerBegin + "\n# old invar block\n" + ide.GitHookMarkerEnd + "\necho after\n"
	if err := os.WriteFile(gitHookPath, []byte(wrappedCustom), 0o755); err != nil {
		t.Fatal(err)
	}
	ops3, err := ide.Init(ide.Options{
		TargetDir: tmp,
		TargetIDE: "codex",
		GitHooks:  true,
	})
	if err != nil {
		t.Fatalf("ide.Init managed block update failed: %v", err)
	}
	gitHookOp3, ok := findOp(ops3, ".git/hooks/pre-commit")
	if !ok || gitHookOp3.Kind != fsx.OpUpdated {
		t.Fatalf("expected UPDATED op for managed marker refresh, got ok=%v op=%+v", ok, gitHookOp3)
	}
	raw3, err := os.ReadFile(gitHookPath)
	if err != nil {
		t.Fatal(err)
	}
	updatedText := string(raw3)
	if !strings.Contains(updatedText, "echo before") || !strings.Contains(updatedText, "echo after") || !strings.Contains(updatedText, ".invar/hooks/pre-commit") {
		t.Fatalf("expected user lines preserved around updated managed block, got:\n%s", updatedText)
	}
	if strings.Count(updatedText, ide.GitHookMarkerBegin) != 1 {
		t.Fatalf("expected exactly one managed marker block after update, got:\n%s", updatedText)
	}
}

func TestIDEInitGitHookExistingInvarReferenceIdempotent(t *testing.T) {
	tmp := t.TempDir()
	seedGitRepoRoot(t, tmp)

	existingHook := "#!/usr/bin/env bash\nset -euo pipefail\necho 'team lint'\nexec invar check --profile fast --scope diff\n"
	gitHookPath := filepath.Join(tmp, ".git", "hooks", "pre-commit")
	if err := os.MkdirAll(filepath.Dir(gitHookPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gitHookPath, []byte(existingHook), 0o755); err != nil {
		t.Fatal(err)
	}

	ops, err := ide.Init(ide.Options{
		TargetDir: tmp,
		TargetIDE: "codex",
		GitHooks:  true,
		Force:     false,
	})
	if err != nil {
		t.Fatalf("ide.Init failed: %v", err)
	}
	gitHookOp, ok := findOp(ops, ".git/hooks/pre-commit")
	if !ok || gitHookOp.Kind != fsx.OpUnchanged {
		t.Fatalf("expected UNCHANGED for existing invar-referencing hook, got ok=%v op=%+v", ok, gitHookOp)
	}
	after, err := os.ReadFile(gitHookPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != existingHook {
		t.Fatalf("expected existing invar-referencing hook to be preserved untouched, got:\n%s", string(after))
	}
}

func TestIDEInitGitHookCustomHookPreservedWithoutForceAndOverwrittenWithForce(t *testing.T) {
	tmp := t.TempDir()
	seedGitRepoRoot(t, tmp)

	customHook := "#!/usr/bin/env bash\necho 'custom linter'\nexec true\n"
	gitHookPath := filepath.Join(tmp, ".git", "hooks", "pre-commit")
	if err := os.MkdirAll(filepath.Dir(gitHookPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gitHookPath, []byte(customHook), 0o644); err != nil {
		t.Fatal(err)
	}

	// Without --force: preserve custom hook untouched and record SKIPPED with guidance note.
	opsNoForce, err := ide.Init(ide.Options{
		TargetDir: tmp,
		TargetIDE: "codex",
		GitHooks:  true,
		Force:     false,
	})
	if err != nil {
		t.Fatalf("ide.Init without force failed: %v", err)
	}
	skipOp, ok := findOp(opsNoForce, ".git/hooks/pre-commit")
	if !ok || skipOp.Kind != fsx.OpSkipped {
		t.Fatalf("expected SKIPPED op for existing custom hook, got ok=%v op=%+v", ok, skipOp)
	}
	if !strings.Contains(skipOp.Note, ".invar/hooks/pre-commit") {
		t.Fatalf("expected skip note to advise chaining .invar/hooks/pre-commit, got %q", skipOp.Note)
	}
	preserved, err := os.ReadFile(gitHookPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(preserved) != customHook {
		t.Fatalf("expected custom hook preserved untouched, got:\n%s", string(preserved))
	}

	// With --force: overwrite with managed executable hook (0755).
	opsForce, err := ide.Init(ide.Options{
		TargetDir: tmp,
		TargetIDE: "codex",
		GitHooks:  true,
		Force:     true,
	})
	if err != nil {
		t.Fatalf("ide.Init with force failed: %v", err)
	}
	updOp, ok := findOp(opsForce, ".git/hooks/pre-commit")
	if !ok || updOp.Kind != fsx.OpUpdated {
		t.Fatalf("expected UPDATED op with --force, got ok=%v op=%+v", ok, updOp)
	}
	info, err := os.Stat(gitHookPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("expected overwritten .git/hooks/pre-commit to be executable, got mode %o", info.Mode().Perm())
	}
	overwritten, err := os.ReadFile(gitHookPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(overwritten), ide.GitHookMarkerBegin) || !strings.Contains(string(overwritten), ".invar/hooks/pre-commit") {
		t.Fatalf("expected managed invar hook after --force, got:\n%s", string(overwritten))
	}
}

func TestIDEInitGitHookDryRun(t *testing.T) {
	tmp := t.TempDir()
	seedGitRepoRoot(t, tmp)

	ops, err := ide.Init(ide.Options{
		TargetDir: tmp,
		TargetIDE: "codex",
		GitHooks:  true,
		DryRun:    true,
	})
	if err != nil {
		t.Fatalf("ide.Init dry-run failed: %v", err)
	}
	invarOp, ok := findOp(ops, ".invar/hooks/pre-commit")
	if !ok || invarOp.Kind != fsx.OpCreated {
		t.Fatalf("expected CREATED op for .invar/hooks/pre-commit in dry-run, got ok=%v op=%+v", ok, invarOp)
	}
	gitOp, ok := findOp(ops, ".git/hooks/pre-commit")
	if !ok || gitOp.Kind != fsx.OpCreated {
		t.Fatalf("expected CREATED op for .git/hooks/pre-commit in dry-run, got ok=%v op=%+v", ok, gitOp)
	}
	if _, err := os.Stat(filepath.Join(tmp, ".invar", "hooks", "pre-commit")); !os.IsNotExist(err) {
		t.Fatalf("expected .invar/hooks/pre-commit not written during dry-run")
	}
	if _, err := os.Stat(filepath.Join(tmp, ".git", "hooks", "pre-commit")); !os.IsNotExist(err) {
		t.Fatalf("expected .git/hooks/pre-commit not written during dry-run")
	}

	// Dry-run with --force over an existing custom hook must not touch disk.
	customHook := "#!/usr/bin/env bash\necho keep-me\n"
	gitHookPath := filepath.Join(tmp, ".git", "hooks", "pre-commit")
	if err := os.MkdirAll(filepath.Dir(gitHookPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gitHookPath, []byte(customHook), 0o755); err != nil {
		t.Fatal(err)
	}
	opsForceDry, err := ide.Init(ide.Options{
		TargetDir: tmp,
		TargetIDE: "codex",
		GitHooks:  true,
		Force:     true,
		DryRun:    true,
	})
	if err != nil {
		t.Fatalf("ide.Init force+dry-run failed: %v", err)
	}
	updOp, ok := findOp(opsForceDry, ".git/hooks/pre-commit")
	if !ok || updOp.Kind != fsx.OpUpdated {
		t.Fatalf("expected UPDATED op for force+dry-run, got ok=%v op=%+v", ok, updOp)
	}
	diskBytes, err := os.ReadFile(gitHookPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(diskBytes) != customHook {
		t.Fatalf("expected disk hook untouched in force+dry-run, got:\n%s", string(diskBytes))
	}
}

func TestIDEInitGitHookNonGitDirAndWorktreeGitFile(t *testing.T) {
	// Non-git directory: only writes .invar/hooks/pre-commit cleanly.
	nonGitDir := t.TempDir()
	ops, err := ide.Init(ide.Options{
		TargetDir: nonGitDir,
		TargetIDE: "codex",
		GitHooks:  true,
	})
	if err != nil {
		t.Fatalf("ide.Init in non-git dir failed: %v", err)
	}
	if _, ok := findOp(ops, ".git/hooks/pre-commit"); ok {
		t.Fatalf("expected no .git/hooks/pre-commit op in non-git dir")
	}
	if _, err := os.Stat(filepath.Join(nonGitDir, ".git", "hooks", "pre-commit")); !os.IsNotExist(err) {
		t.Fatalf("expected no .git/hooks/pre-commit created in non-git dir")
	}
	invarInfo, err := os.Stat(filepath.Join(nonGitDir, ".invar", "hooks", "pre-commit"))
	if err != nil {
		t.Fatalf("expected .invar/hooks/pre-commit in non-git dir: %v", err)
	}
	if invarInfo.Mode().Perm()&0o111 == 0 {
		t.Fatalf("expected .invar/hooks/pre-commit to be executable, got mode %o", invarInfo.Mode().Perm())
	}

	// Worktree .git file: succeeds cleanly without clobbering .git file.
	worktreeDir := t.TempDir()
	gitFileContent := "gitdir: /tmp/nonexistent-main-repo/.git/worktrees/feat\n"
	if err := os.WriteFile(filepath.Join(worktreeDir, ".git"), []byte(gitFileContent), 0o644); err != nil {
		t.Fatal(err)
	}
	wtOps, err := ide.Init(ide.Options{
		TargetDir: worktreeDir,
		TargetIDE: "codex",
		GitHooks:  true,
	})
	if err != nil {
		t.Fatalf("ide.Init in worktree dir failed: %v", err)
	}
	wtSkip, ok := findOp(wtOps, ".git/hooks/pre-commit")
	if !ok || wtSkip.Kind != fsx.OpSkipped {
		t.Fatalf("expected SKIPPED op for worktree .git file, got ok=%v op=%+v", ok, wtSkip)
	}
	afterGitFile, err := os.ReadFile(filepath.Join(worktreeDir, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	if string(afterGitFile) != gitFileContent {
		t.Fatalf("expected worktree .git file untouched, got %q", string(afterGitFile))
	}
}

func TestIDEInitGitHookMemFS(t *testing.T) {
	mem := fsx.NewMemFS()
	if err := mem.WriteFile(".git/HEAD", []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ops, err := ide.InitFS(mem, ide.Options{
		TargetIDE: "codex",
		GitHooks:  true,
	})
	if err != nil {
		t.Fatalf("ide.InitFS on MemFS failed: %v", err)
	}
	gitOp, ok := findOp(ops, ".git/hooks/pre-commit")
	if !ok || gitOp.Kind != fsx.OpCreated {
		t.Fatalf("expected CREATED op on MemFS, got ok=%v op=%+v", ok, gitOp)
	}
	hookBytes, err := mem.ReadFile(".git/hooks/pre-commit")
	if err != nil {
		t.Fatalf("expected .git/hooks/pre-commit in MemFS: %v", err)
	}
	if !strings.Contains(string(hookBytes), ide.GitHookMarkerBegin) {
		t.Fatalf("unexpected MemFS hook content:\n%s", string(hookBytes))
	}
}

func TestCodeMapPreservesCustomMCPAndSkill(t *testing.T) {
	root := t.TempDir()
	for name, want := range map[string]string{
		".mcp.json":                              `{"mcpServers":{"invar":{"command":"my-invar","args":["mcp","--transport","stdio"]}}}`,
		".agents/skills/invar-code-map/SKILL.md": "custom guidance",
	} {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(want), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := ide.Init(ide.Options{TargetDir: root, TargetIDE: "codex"}); err != nil {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(file); err != nil || string(b) != want {
			t.Fatalf("changed user file %s: %v", name, err)
		}
	}
}

func TestIDEAnchorQuotedMarker(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "AGENTS.md")
	prefix := "See marker " + ide.MarkerBegin + " below.\r\nKeep branch and review rules here.\r\n"
	for _, malformed := range []bool{false, true} {
		original := prefix + ide.MarkerBegin + "\r\nold block\r\n" + ide.MarkerEnd + "\r\nAfter\r\n"
		if malformed {
			original += ide.MarkerBegin + "\n"
		}
		if err := os.WriteFile(name, []byte(original), 0644); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 2; i++ {
			_, err := ide.Init(ide.Options{TargetDir: dir, TargetIDE: "codex"})
			body, readErr := os.ReadFile(name)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if malformed {
				if err == nil || string(body) != original {
					t.Fatal("malformed anchor was rewritten")
				}
			} else if err != nil || !strings.HasPrefix(string(body), prefix) || !strings.HasSuffix(string(body), "After\r\n") || strings.Contains(string(body), "old block") {
				t.Fatal("lost unrelated content", err)
			}
		}
	}
}
