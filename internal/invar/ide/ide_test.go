package ide_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LiangNing7/invar/internal/invar/fsx"
	"github.com/LiangNing7/invar/internal/invar/ide"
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
