package check

import (
	"fmt"
	"path"
	"strings"

	"github.com/norastack/invar/internal/invar/compiler"
	"github.com/norastack/invar/internal/invar/tpl"
	"github.com/norastack/invar/internal/invar/workspace"
	"github.com/norastack/invar/pkg/report"
)

// EvaluatePreWrite runs <10ms zero-compile T1 pre-flight checks before a file is written or edited.
func EvaluatePreWrite(bundle *compiler.CompiledBundle, relFilePath string, lockPolicy bool) []report.Diagnostic {
	rel := strings.TrimPrefix(path.Clean(strings.ReplaceAll(relFilePath, "\\", "/")), "./")
	var diags []report.Diagnostic

	// 1. Policy lock gate
	if (lockPolicy || bundle.Config.Spec.Governance.LockPolicyByDefault) && !workspace.IsCodeMapData(rel) && (rel == ".invar" || strings.HasPrefix(rel, ".invar/")) {
		diags = append(diags, report.Diagnostic{
			RuleID:      "INV-POLICY-LOCKED",
			Severity:    report.SeverityError,
			Phase:       report.PhasePreWrite,
			Path:        rel,
			Symbol:      rel,
			Message:     fmt.Sprintf("Pre-write blocked: .invar/ contract %q is locked against routine task edits", rel),
			Rationale:   "日常功能与缺陷修复默认锁死架构契约，防止 Agent 通过修改规则绕过门禁。",
			Remediation: "请在现有架构轨道内完成实现；若需求确需扩容架构或新增外部依赖，请显式关闭 --lock-policy 并提交 invar arch diff 供审批。",
		})
	}

	// 2. Archetype forbidden files & Protected Plumbing gate
	for _, bind := range bundle.Architecture.Spec.ArchetypeBindings {
		pack := bundle.Packs[bind.Uses]
		if pack == nil {
			continue
		}
		for _, inv := range pack.Spec.Invariants {
			if inv.Kind != "archetype.forbid-files" {
				continue
			}
			for _, g := range inv.Globs {
				expanded := compiler.ExpandBindingGlob(g, bind.With)
				if MatchAnyGlob(expanded, rel) {
					diags = append(diags, report.Diagnostic{
						RuleID:      nonEmptyStr(inv.ID, "INV-PACK-FORBIDDEN-FILE"),
						Severity:    report.SeverityError,
						Phase:       report.PhasePreWrite,
						Path:        rel,
						Symbol:      rel,
						Message:     fmt.Sprintf("Pre-write blocked: file %q is forbidden by bound archetype %q", rel, bind.Uses),
						Rationale:   tpl.ExpandPlaceholders(inv.Rationale, bind.With),
						Remediation: nonEmptyStr(tpl.ExpandPlaceholders(inv.Remediation, bind.With), fmt.Sprintf("Run `invar pack explain %s` to see the allowed file layout.", bind.Uses)),
					})
				}
			}
		}
		if pack.Spec.Scaffold != nil && pack.Spec.Scaffold.ProtectedPlumbing != nil {
			for _, g := range pack.Spec.Scaffold.ProtectedPlumbing.Paths {
				expanded := compiler.ExpandBindingGlob(g, bind.With)
				if MatchAnyGlob(expanded, rel) {
					diags = append(diags, report.Diagnostic{
						RuleID:      "INV-PACK-FORBIDDEN-FILE",
						Severity:    report.SeverityWarn,
						Phase:       report.PhasePreWrite,
						Path:        rel,
						Symbol:      rel,
						Message:     fmt.Sprintf("Touching protected plumbing file %q governed by %q", rel, bind.Uses),
						Rationale:   pack.Spec.Scaffold.ProtectedPlumbing.Policy,
						Remediation: "Prefer editing only declared editableSlots unless performing required registration wiring.",
					})
				}
			}
		}
	}

	// 3. 100% Unit Ownership pre-write check for code directories (cmd/, internal/, pkg/)
	if bundle.Architecture.Spec.GlobalInvariants.RequireFullUnitOwnership && isCodeSourcePath(rel) {
		relDir := path.Dir(rel)
		if (strings.HasPrefix(relDir, "cmd/") || relDir == "cmd" ||
			strings.HasPrefix(relDir, "internal/") || relDir == "internal" ||
			strings.HasPrefix(relDir, "pkg/") || relDir == "pkg") &&
			!IsUnitClaimed(&bundle.Architecture, bundle.Packs, relDir) {
			diags = append(diags, report.Diagnostic{
				RuleID:      "INV-ARCH-UNCLAIMED",
				Severity:    report.SeverityError,
				Phase:       report.PhasePreWrite,
				Unit:        relDir,
				Path:        rel,
				Symbol:      relDir,
				Message:     fmt.Sprintf("Pre-write blocked: directory %q is not claimed by any component, publicUnit, compositionRoot, or archetypeBinding in .invar/architecture.yaml", relDir),
				Rationale:   "100% 包归属铁律拒绝往未登记的‘野目录’写入代码，防止产生无边界治理盲区。",
				Remediation: "请先选择既有合规组件目录，或在架构扩容模式下在 .invar/architecture.yaml 认领该组件/API Group（附 invar arch diff 审批）后再创建文件。",
			})
		}
	}

	return filterAndSeal(bundle, diags)
}

// IsUnitClaimed checks whether relDir is claimed by ArchitectureMap's roots, publicUnits,
// explicit claimedPaths, components, or bound PatternPacks.
func IsUnitClaimed(arch *compiler.ArchitectureMap, packs map[string]*compiler.PatternPack, relDir string) bool {
	g := arch.Spec.GlobalInvariants
	if MatchAnyGlob(g.UnclaimedExemptPaths, relDir) {
		return true
	}
	if MatchAnyGlob(g.CompositionRoots, relDir) || MatchAnyGlob(g.ClaimedPaths, relDir) {
		return true
	}
	if g.PublicUnits != nil && MatchAnyGlob(g.PublicUnits.Paths, relDir) {
		// Special rule for pkg/apis/<group>: if archetypeBindings manage pkg/apis, require explicit group registration!
		if apiRoot, group, isAPISubdir := extractManagedAPIGroup(arch, relDir); isAPISubdir {
			return isAPIGroupRegistered(arch, apiRoot, group)
		}
		return true
	}
	for _, c := range arch.Spec.Components {
		if relDir == c.Root || strings.HasPrefix(relDir, c.Root+"/") || MatchGlob(c.Root, relDir) {
			return true
		}
		for _, r := range c.Rings {
			if MatchAnyGlob(r.Paths, relDir) && !MatchAnyGlob(r.ExcludePaths, relDir) {
				return true
			}
		}
	}
	for _, bind := range arch.Spec.ArchetypeBindings {
		apisRoot, _ := bind.With["apisRoot"].(string)
		regRoot, _ := bind.With["registryRoot"].(string)
		for _, grp := range compiler.StringSliceFromAny(bind.With["groups"]) {
			if apisRoot != "" {
				p := apisRoot + "/" + grp
				if relDir == p || strings.HasPrefix(relDir, p+"/") {
					return true
				}
			}
			if regRoot != "" {
				p := regRoot + "/" + grp
				if relDir == p || strings.HasPrefix(relDir, p+"/") {
					return true
				}
			}
		}
		_ = packs
	}
	return false
}

func extractManagedAPIGroup(arch *compiler.ArchitectureMap, relDir string) (string, string, bool) {
	for _, bind := range arch.Spec.ArchetypeBindings {
		apisRoot, _ := bind.With["apisRoot"].(string)
		if apisRoot == "" {
			continue
		}
		if strings.HasPrefix(relDir, apisRoot+"/") {
			rest := strings.TrimPrefix(relDir, apisRoot+"/")
			seg := strings.SplitN(rest, "/", 2)[0]
			if seg != "" {
				return apisRoot, seg, true
			}
		}
	}
	return "", "", false
}

func isAPIGroupRegistered(arch *compiler.ArchitectureMap, apisRoot, group string) bool {
	for _, bind := range arch.Spec.ArchetypeBindings {
		r, _ := bind.With["apisRoot"].(string)
		if r != apisRoot {
			continue
		}
		for _, grp := range compiler.StringSliceFromAny(bind.With["groups"]) {
			if grp == group {
				return true
			}
		}
	}
	return false
}

func isCodeSourcePath(rel string) bool {
	for _, ext := range []string{".go", ".ts", ".tsx", ".py", ".rs"} {
		if strings.HasSuffix(rel, ext) {
			return true
		}
	}
	return false
}

func filterAndSeal(bundle *compiler.CompiledBundle, raw []report.Diagnostic) []report.Diagnostic {
	out := make([]report.Diagnostic, 0, len(raw))
	for _, d := range raw {
		d.EnsureFingerprint()
		if bundle.IsExempt(d) {
			continue
		}
		if bundle.IsBaselined(d) {
			d.Baselined = true
		}
		out = append(out, d)
	}
	return out
}

func nonEmptyStr(s, fallback string) string {
	if strings.TrimSpace(s) != "" {
		return s
	}
	return fallback
}
