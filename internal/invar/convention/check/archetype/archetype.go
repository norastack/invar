// Package archetype evaluates PatternPack file-structure invariants (forbid-files,
// companion-files) and inline escape-hatch suppression bans over Workspace FS + IR.
//
// Architectural Invariant (INV-SELF-002): zero imports of go/ast, go/types, or go/packages.
package archetype

import (
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/LiangNing7/invar/internal/invar/compiler"
	"github.com/LiangNing7/invar/internal/invar/convention/check"
	"github.com/LiangNing7/invar/internal/invar/fsx"
	"github.com/LiangNing7/invar/internal/invar/tpl"
	"github.com/LiangNing7/invar/pkg/ir"
	"github.com/LiangNing7/invar/pkg/report"
)

// Evaluate runs PatternPack file invariants and escape-hatch suppression rules.
func Evaluate(bundle *compiler.CompiledBundle, wsFS fsx.FS, pg *ir.ProjectGraph, phase report.Phase) ([]report.Diagnostic, error) {
	var allFiles []string
	if err := wsFS.WalkFiles("", func(relPath string, _ []byte) error {
		allFiles = append(allFiles, relPath)
		return nil
	}); err != nil {
		return nil, err
	}
	fileSet := make(map[string]bool, len(allFiles))
	for _, f := range allFiles {
		fileSet[f] = true
	}

	var diags []report.Diagnostic

	// 1. Escape-hatch suppression check (per-edit + completion)
	if bundle.Config.Spec.Governance.ForbidInlineSuppressions && pg != nil {
		for _, sup := range pg.Suppressions {
			diags = append(diags, report.Diagnostic{
				RuleID:      "INV-NO-ESCAPE-HATCH",
				Severity:    report.SeverityError,
				Phase:       report.PhasePerEdit,
				Language:    pg.Language,
				Path:        sup.File,
				Line:        sup.Line,
				Symbol:      sup.Kind,
				Message:     fmt.Sprintf("Unauthorized inline suppression %q (%s) is forbidden", sup.Raw, sup.Kind),
				Rationale:   "封死逃生舱原则：禁止使用行内注释抑制符掩盖架构或代码缺陷；唯一合法豁免通道是受保护且必填到期时间的 .invar/exceptions.yaml。",
				Remediation: "从根源修复告警问题；若确属合理特例，请在 .invar/exceptions.yaml 提交带 expiresAt 的审批记录。",
			})
		}
	}

	// 2. PatternPack file-level invariants
	for _, bind := range bundle.Architecture.Spec.ArchetypeBindings {
		pack := bundle.Packs[bind.Uses]
		if pack == nil {
			continue
		}
		for _, inv := range pack.Spec.Invariants {
			switch inv.Kind {
			case "archetype.forbid-files":
				for _, g := range inv.Globs {
					patterns := compiler.ExpandBindingGlob(g, bind.With)
					for _, f := range allFiles {
						if check.MatchAnyGlob(patterns, f) {
							diags = append(diags, report.Diagnostic{
								RuleID:      nonEmpty(inv.ID, "INV-PACK-FORBIDDEN-FILE"),
								Severity:    report.SeverityError,
								Phase:       report.PhasePreWrite,
								Path:        f,
								Symbol:      f,
								Message:     fmt.Sprintf("Forbidden file %q violates bound archetype %q", f, bind.Uses),
								Rationale:   tpl.ExpandPlaceholders(inv.Rationale, bind.With),
								Remediation: nonEmpty(tpl.ExpandPlaceholders(inv.Remediation, bind.With), "Remove the forbidden file or align with the bound PatternPack."),
							})
						}
					}
				}

			case "archetype.companion-files":
				// Companion-file completeness is enforced only at completion (T3)!
				if phase != report.PhaseCompletion || inv.ForEach == nil {
					continue
				}
				diags = append(diags, evalCompanionFiles(bind, inv, allFiles, fileSet)...)
			}
		}
	}

	return diags, nil
}

var tokenPlaceholderRe = regexp.MustCompile(`\{([a-zA-Z0-9_]+)(?::([^}]+))?\}`)

func evalCompanionFiles(bind compiler.ArchetypeBinding, inv compiler.PackInvariant, allFiles []string, fileSet map[string]bool) []report.Diagnostic {
	var diags []report.Diagnostic
	baseGlob := tpl.ExpandPlaceholders(inv.ForEach.Glob, bind.With)
	regex, captureNames, err := compileCaptureGlob(baseGlob, bind.With)
	if err != nil {
		return nil
	}

	excludeSet := make(map[string]bool, len(inv.ForEach.ExcludeNames))
	for _, n := range inv.ForEach.ExcludeNames {
		excludeSet[n] = true
	}

	for _, f := range allFiles {
		if excludeSet[path.Base(f)] {
			continue
		}
		m := regex.FindStringSubmatch(f)
		if m == nil {
			continue
		}
		vars := make(map[string]any, len(bind.With)+len(captureNames))
		for k, v := range bind.With {
			vars[k] = v
		}
		for idx, name := range captureNames {
			if name != "" && idx+1 < len(m) {
				vars[name] = m[idx+1]
			}
		}
		for _, reqPattern := range inv.RequireFiles {
			expected := tpl.ExpandPlaceholders(reqPattern, vars)
			if !matchExistingFile(expected, allFiles, fileSet) {
				diags = append(diags, report.Diagnostic{
					RuleID:      nonEmpty(inv.ID, "INV-PACK-COMPANION-MISSING"),
					Severity:    report.SeverityError,
					Phase:       report.PhaseCompletion,
					Path:        f,
					Symbol:      expected,
					Message:     fmt.Sprintf("Source file %q (%s) is missing required companion file %q", f, bind.Uses, expected),
					Rationale:   tpl.ExpandPlaceholders(inv.Rationale, vars),
					Remediation: nonEmpty(tpl.ExpandPlaceholders(inv.Remediation, vars), fmt.Sprintf("Create or generate companion file %q.", expected)),
				})
			}
		}
	}
	return diags
}

func matchExistingFile(expected string, allFiles []string, fileSet map[string]bool) bool {
	if !strings.ContainsAny(expected, "*?[]{}") {
		return fileSet[expected]
	}
	for _, f := range allFiles {
		if check.MatchGlob(expected, f) {
			return true
		}
	}
	return false
}

func compileCaptureGlob(globExpr string, with map[string]any) (*regexp.Regexp, []string, error) {
	var b strings.Builder
	b.WriteString("^")
	var names []string
	last := 0
	for _, loc := range tokenPlaceholderRe.FindAllStringSubmatchIndex(globExpr, -1) {
		b.WriteString(globLiteralToRegex(globExpr[last:loc[0]]))
		varName := globExpr[loc[2]:loc[3]]
		constraint := ""
		if loc[4] >= 0 && loc[5] >= 0 {
			constraint = globExpr[loc[4]:loc[5]]
		}
		names = append(names, varName)
		if strings.HasPrefix(constraint, "in(") && strings.HasSuffix(constraint, ")") {
			listKey := constraint[3 : len(constraint)-1]
			items := compiler.StringSliceFromAny(with[listKey])
			if len(items) == 0 {
				return nil, nil, fmt.Errorf("empty group list")
			}
			escaped := make([]string, len(items))
			for i, it := range items {
				escaped[i] = regexp.QuoteMeta(it)
			}
			b.WriteString("(" + strings.Join(escaped, "|") + ")")
		} else if constraint != "" {
			b.WriteString("(" + globLiteralToRegex(constraint) + ")")
		} else {
			b.WriteString("([^/]+)")
		}
		last = loc[1]
	}
	b.WriteString(globLiteralToRegex(globExpr[last:]))
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	return re, names, err
}

func globLiteralToRegex(lit string) string {
	var out strings.Builder
	for i := 0; i < len(lit); i++ {
		if lit[i] == '*' {
			if i+1 < len(lit) && lit[i+1] == '*' {
				out.WriteString(".*")
				i++
			} else {
				out.WriteString("[^/]*")
			}
		} else {
			out.WriteString(regexp.QuoteMeta(string(lit[i])))
		}
	}
	return out.String()
}

func nonEmpty(s, fallback string) string {
	if strings.TrimSpace(s) != "" {
		return s
	}
	return fallback
}
