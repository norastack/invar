// Package ide implements lossless AI IDE & Coding Agent configuration (`invar ide init`),
// merging `.mcp.json`, injecting `<!-- BEGIN invar -->` anchor blocks into `AGENTS.md`/`CLAUDE.md`,
// installing `invar-conventions` skills/commands, and wiring real-time `T1/T2/T3` hooks.
package ide

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/LiangNing7/invar/internal/invar/fsx"
)

const (
	MarkerBegin = "<!-- BEGIN invar -->"
	MarkerEnd   = "<!-- END invar -->"
)

// Options configures `invar ide init`.
type Options struct {
	TargetDir string
	TargetIDE string // all | claude | codex | cursor | opencode
	Hooks     bool
	GitHooks  bool
	Force     bool
	DryRun    bool
	BinaryCmd string // defaults to "invar"
}

// Init applies lossless IDE, MCP, Skill, Anchor, and Hook configurations into opts.TargetDir.
func Init(opts Options) ([]fsx.FileOp, error) {
	wsFS, err := fsx.NewOsFS(opts.TargetDir)
	if err != nil {
		return nil, err
	}
	fm := fsx.NewFileManager(wsFS, opts.Force, opts.DryRun)
	bin := opts.BinaryCmd
	if strings.TrimSpace(bin) == "" {
		bin = "invar"
	}

	target := strings.ToLower(strings.TrimSpace(opts.TargetIDE))
	if target == "" {
		target = "all"
	}
	switch target {
	case "all", "claude", "codex", "cursor", "opencode":
	default:
		return nil, fmt.Errorf("unsupported --ide %q (expected all, claude, codex, cursor, or opencode)", opts.TargetIDE)
	}

	wantClaude := target == "all" || target == "claude"
	wantCodex := target == "all" || target == "codex" || target == "opencode"
	wantCursor := target == "all" || target == "cursor"

	// 1. Lossless .mcp.json merge
	if err := mergeMCPJSON(fm, bin); err != nil {
		return nil, err
	}

	// 2. Anchor block injection in AGENTS.md / CLAUDE.md
	if wantCodex || target == "all" {
		if err := upsertAnchorDoc(fm, "AGENTS.md", "# Repository Agent Instructions\n", buildAgentAnchorBlock()); err != nil {
			return nil, err
		}
	}
	if wantClaude {
		if err := upsertAnchorDoc(fm, "CLAUDE.md", "# Claude Code Instructions\n", buildAgentAnchorBlock()); err != nil {
			return nil, err
		}
		if _, err := fm.WriteManaged(".claude/skills/invar-conventions/SKILL.md", []byte(buildSkillMarkdown()), false); err != nil {
			return nil, err
		}
		if _, err := fm.WriteManaged(".claude/commands/invar-review.md", []byte(buildReviewCommandMD()), false); err != nil {
			return nil, err
		}
		if _, err := fm.WriteManaged(".claude/commands/invar-commit.md", []byte(buildCommitCommandMD()), false); err != nil {
			return nil, err
		}
	}

	// 3. Cursor rule (.cursor/rules/invar.mdc)
	if wantCursor {
		if _, err := fm.WriteManaged(".cursor/rules/invar.mdc", []byte(buildCursorRuleMDC()), false); err != nil {
			return nil, err
		}
	}

	// 4. Real-time T1/T2/T3 Enforcement Hooks (--hooks)
	if opts.Hooks {
		if _, err := fm.WriteAlways(".invar/hooks/pre-tool-use.sh", []byte(buildPreToolScript(bin))); err != nil {
			return nil, err
		}
		if _, err := fm.WriteAlways(".invar/hooks/post-tool-use.sh", []byte(buildPostToolScript(bin))); err != nil {
			return nil, err
		}
		if err := mergeClaudeSettingsHooks(fm, bin); err != nil {
			return nil, err
		}
		if !opts.DryRun {
			// Ensure hook scripts have executable permissions on disk
			_ = wsFS.WriteFile(".invar/hooks/pre-tool-use.sh", []byte(buildPreToolScript(bin)), 0o755)
			_ = wsFS.WriteFile(".invar/hooks/post-tool-use.sh", []byte(buildPostToolScript(bin)), 0o755)
		}
	}

	// 5. Optional Git pre-commit hook (--git-hooks)
	if opts.GitHooks {
		if _, err := fm.WriteAlways(".invar/hooks/pre-commit", []byte(buildGitPreCommitScript(bin))); err != nil {
			return nil, err
		}
		if !opts.DryRun {
			_ = wsFS.WriteFile(".invar/hooks/pre-commit", []byte(buildGitPreCommitScript(bin)), 0o755)
		}
	}

	return fm.Ops(), nil
}

func mergeMCPJSON(fm *fsx.FileManager, bin string) error {
	doc := make(map[string]any)
	if exists, _ := fm.FS().Exists(".mcp.json"); exists {
		raw, err := fm.FS().ReadFile(".mcp.json")
		if err != nil {
			return err
		}
		if len(bytes.TrimSpace(raw)) > 0 {
			if err := json.Unmarshal(raw, &doc); err != nil {
				return fmt.Errorf("parse existing .mcp.json: %w", err)
			}
		}
	}
	servers, ok := doc["mcpServers"].(map[string]any)
	if !ok || servers == nil {
		servers = make(map[string]any)
	}
	servers["invar"] = map[string]any{
		"command": bin,
		"args":    []string{"mcp", "--transport", "stdio"},
	}
	doc["mcpServers"] = servers

	encoded, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	_, err = fm.WriteAlways(".mcp.json", encoded)
	return err
}

func mergeClaudeSettingsHooks(fm *fsx.FileManager, bin string) error {
	const settingsPath = ".claude/settings.json"
	doc := make(map[string]any)
	if exists, _ := fm.FS().Exists(settingsPath); exists {
		raw, err := fm.FS().ReadFile(settingsPath)
		if err != nil {
			return err
		}
		if len(bytes.TrimSpace(raw)) > 0 {
			if err := json.Unmarshal(raw, &doc); err != nil {
				return fmt.Errorf("parse existing %s: %w", settingsPath, err)
			}
		}
	}

	hooksMap, ok := doc["hooks"].(map[string]any)
	if !ok || hooksMap == nil {
		hooksMap = make(map[string]any)
	}

	hooksMap["PreToolUse"] = upsertHookEntry(hooksMap["PreToolUse"], "Write|Edit|MultiEdit", "bash .invar/hooks/pre-tool-use.sh")
	hooksMap["PostToolUse"] = upsertHookEntry(hooksMap["PostToolUse"], "Write|Edit|MultiEdit", "bash .invar/hooks/post-tool-use.sh")
	hooksMap["Stop"] = upsertHookEntry(hooksMap["Stop"], "", bin+" check --profile fast --scope diff")
	doc["hooks"] = hooksMap

	encoded, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	_, err = fm.WriteAlways(settingsPath, encoded)
	return err
}

func upsertHookEntry(existing any, matcher, command string) []any {
	var list []any
	if arr, ok := existing.([]any); ok {
		for _, elem := range arr {
			if m, isMap := elem.(map[string]any); isMap {
				raw, _ := json.Marshal(m)
				if strings.Contains(string(raw), ".invar/hooks/") || strings.Contains(string(raw), " check --profile fast") {
					continue
				}
			}
			list = append(list, elem)
		}
	}
	entry := map[string]any{
		"hooks": []any{
			map[string]any{
				"type":    "command",
				"command": command,
			},
		},
	}
	if matcher != "" {
		entry["matcher"] = matcher
	}
	return append(list, entry)
}

func upsertAnchorDoc(fm *fsx.FileManager, relPath, defaultHeader, blockContent string) error {
	wrapped := MarkerBegin + "\n" + strings.TrimSpace(blockContent) + "\n" + MarkerEnd
	var final string

	if exists, _ := fm.FS().Exists(relPath); exists {
		raw, err := fm.FS().ReadFile(relPath)
		if err != nil {
			return err
		}
		text := string(raw)
		beginIdx := strings.Index(text, MarkerBegin)
		endIdx := strings.Index(text, MarkerEnd)
		if beginIdx >= 0 && endIdx > beginIdx {
			final = text[:beginIdx] + wrapped + text[endIdx+len(MarkerEnd):]
		} else {
			trimmed := strings.TrimRight(text, "\n")
			final = trimmed + "\n\n" + wrapped + "\n"
		}
	} else {
		final = strings.TrimRight(defaultHeader, "\n") + "\n\n" + wrapped + "\n"
	}

	if !strings.HasSuffix(final, "\n") {
		final += "\n"
	}
	_, err := fm.WriteAlways(relPath, []byte(final))
	return err
}

func buildAgentAnchorBlock() string {
	return strings.Join([]string{
		"## Invar Architectural Governance (Code evolves. Architecture holds.)",
		"",
		"This repository is governed by **Invar** (`.invar/` + `~/.invar/`). Follow the four-stage workflow on every task:",
		"",
		"1. **T0 · Before Writing Code**:",
		"   - Call MCP `invar_arch_map` (or `invar arch graph`) on the target directory to inspect ring boundaries, allowed external SDKs, and auto-triggered `ConventionCards`.",
		"   - If a triggered card lists an on-demand `playbook` matching your task (`whenToRead`), expand it via `invar_convention(topic, playbook)` before designing.",
		"   - When adding a new component, adapter, CLI/daemon entrypoint, ComponentConfig, or Kubernetes API/controller, inspect `invar_pattern_explain` (`decisionContract`, `variants`, `actions`), resolve any missing required facts, and scaffold plumbing deterministically via `invar_new` (`invar new <pack> --variant ... --action ...`). Edit inside `fillSlots`; keep `protectedPlumbing` intact.",
		"2. **T1 · Pre-Write Boundary (`invar guard --pre-write <path>`)**:",
		"   - Never create unclaimed shadow packages under `cmd/`, `internal/`, or `pkg/` without registering ownership in `.invar/architecture.yaml`.",
		"3. **T2 · Per-Edit Invariants (`invar check --profile edit --file <path>`)**:",
		"   - Fix ring direction (`INV-ARCH-HEX`), core purity (`INV-ARCH-PURE`), `%w` error wrapping, `no-panic`, and domain semantic diagnostics immediately. Never add inline `//nolint` suppressions (`INV-NO-ESCAPE-HATCH`).",
		"4. **T3 · Task Completion (`invar verify --profile task`)**:",
		"   - Ensure all new adapters/APIs/controllers are wired into `cmd/*` composition roots (`INV-ARCH-ORPHAN`), companion manifests/tests exist, and affected tests pass.",
	}, "\n")
}

func buildSkillMarkdown() string {
	return `---
name: invar-conventions
description: Query and enforce repository architecture invariants, progressive Playbooks, PatternPack variants/slots, and coding conventions via Invar.
---

# Invar Conventions & Architecture Skill

1. Call ` + "`invar_arch_map`" + ` with your target directory path before creating or modifying packages.
2. Read auto-triggered ConventionCards via ` + "`invar_convention`" + `, and pass ` + "`playbook`" + ` whenever a listed Playbook's ` + "`whenToRead`" + ` applies.
3. When adding a new resource, controller, config, or adapter, inspect ` + "`invar_pattern_explain`" + ` (` + "`decisionContract`" + `, ` + "`variants`" + `, ` + "`actions`" + `), scaffold via ` + "`invar_new`" + `, and fill ` + "`fillSlots`" + `.
4. Before finishing, run ` + "`invar_verify`" + ` (` + "`profile: \"task\"`" + `) and confirm ` + "`status == \"PASS\"`" + `.
`
}

func buildReviewCommandMD() string {
	return `Run ` + "`invar check --profile fast -o json`" + ` and ` + "`invar arch diff HEAD`" + `, then review all architectural, dependency, and convention findings with exact file:line citations.
`
}

func buildCommitCommandMD() string {
	return `Before creating a Git commit, execute ` + "`invar verify --profile task --scope diff`" + `. Proceed with committing only when Invar reports ` + "`PASS (exit 0)`" + `.
`
}

func buildCursorRuleMDC() string {
	return `---
description: Invar architectural boundaries, PatternPack slots, and real-time verification rules
globs: ["**/*.go", "**/*.yaml", ".invar/**"]
alwaysApply: true
---

` + buildAgentAnchorBlock() + "\n"
}

func buildPreToolScript(bin string) string {
	return fmt.Sprintf(`#!/usr/bin/env bash
set -euo pipefail
export PATH="$HOME/.local/bin:$HOME/go/bin:$HOME/.g/go/bin:/usr/local/go/bin:$PATH"
INPUT="$(cat || true)"
FILE_PATH="$(printf '%%s' "$INPUT" | sed -n 's/.*"file_path"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n1)"
if [ -z "$FILE_PATH" ]; then
  FILE_PATH="$(printf '%%s' "$INPUT" | sed -n 's/.*"path"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n1)"
fi
if [ -n "$FILE_PATH" ]; then
  %s guard --pre-write "$FILE_PATH"
fi
`, bin)
}

func buildPostToolScript(bin string) string {
	return fmt.Sprintf(`#!/usr/bin/env bash
set -euo pipefail
export PATH="$HOME/.local/bin:$HOME/go/bin:$HOME/.g/go/bin:/usr/local/go/bin:$PATH"
INPUT="$(cat || true)"
FILE_PATH="$(printf '%%s' "$INPUT" | sed -n 's/.*"file_path"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n1)"
if [ -z "$FILE_PATH" ]; then
  FILE_PATH="$(printf '%%s' "$INPUT" | sed -n 's/.*"path"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n1)"
fi
case "$FILE_PATH" in
  *.go|*.yaml|*.yml)
    %s check --profile edit --file "$FILE_PATH"
    ;;
esac
`, bin)
}

func buildGitPreCommitScript(bin string) string {
	return fmt.Sprintf(`#!/usr/bin/env bash
set -euo pipefail
export PATH="$HOME/.local/bin:$HOME/go/bin:$HOME/.g/go/bin:/usr/local/go/bin:$PATH"
exec %s check --profile fast --scope diff
`, bin)
}
