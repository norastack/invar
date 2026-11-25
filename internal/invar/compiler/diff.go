package compiler

import (
	"fmt"
	"sort"
	"strings"

	"github.com/LiangNing7/invar/pkg/report"
)

// DiffBundles computes a concise, human-reviewable ArchDiffReport between base and current contracts.
func DiffBundles(baseRef string, oldB, newB *CompiledBundle) *report.ArchDiffReport {
	out := &report.ArchDiffReport{
		SchemaVersion: report.SchemaVersionV1Alpha1,
		Kind:          "ArchDiffReport",
		BaseRef:       baseRef,
		RiskLevel:     "none",
	}
	if oldB == nil || newB == nil {
		return out
	}

	// 1. Components diff
	oldComps := make(map[string]ComponentSpec)
	for _, c := range oldB.Architecture.Spec.Components {
		oldComps[c.Name] = c
	}
	newComps := make(map[string]ComponentSpec)
	for _, c := range newB.Architecture.Spec.Components {
		newComps[c.Name] = c
	}
	for name, c := range newComps {
		if _, ok := oldComps[name]; !ok {
			out.Changes = append(out.Changes, report.ArchChange{
				Action:   "added",
				Category: "component",
				Subject:  name,
				Detail:   fmt.Sprintf("root=%s pattern=%s composedBy=%v", c.Root, nonEmpty(c.Pattern, "custom"), c.ComposedBy),
			})
		}
	}
	for name, c := range oldComps {
		if _, ok := newComps[name]; !ok {
			out.Changes = append(out.Changes, report.ArchChange{
				Action:   "removed",
				Category: "component",
				Subject:  name,
				Detail:   fmt.Sprintf("root=%s", c.Root),
			})
		}
	}

	// 2. Foundational & Confined external dependencies diff
	oldFound := toSet(oldB.Architecture.Spec.ExternalDependencies.FoundationalAllowlist)
	newFound := toSet(newB.Architecture.Spec.ExternalDependencies.FoundationalAllowlist)
	for pkg := range newFound {
		if _, ok := oldFound[pkg]; !ok {
			out.Changes = append(out.Changes, report.ArchChange{
				Action:   "added",
				Category: "foundational_dependency",
				Subject:  pkg,
				Detail:   "permitted inside domain/application rings",
			})
		}
	}
	oldConf := make(map[string]ConfinedDepRule)
	for _, c := range oldB.Architecture.Spec.ExternalDependencies.Confined {
		oldConf[strings.Join(c.Packages, ",")] = c
	}
	newConf := make(map[string]ConfinedDepRule)
	for _, c := range newB.Architecture.Spec.ExternalDependencies.Confined {
		newConf[strings.Join(c.Packages, ",")] = c
	}
	for k, c := range newConf {
		if _, ok := oldConf[k]; !ok {
			out.Changes = append(out.Changes, report.ArchChange{
				Action:   "added",
				Category: "external_dependency",
				Subject:  k,
				Detail:   fmt.Sprintf("confined to %v", c.AllowIn),
			})
		}
	}
	for k := range oldConf {
		if _, ok := newConf[k]; !ok {
			out.Changes = append(out.Changes, report.ArchChange{
				Action:   "removed",
				Category: "external_dependency",
				Subject:  k,
			})
		}
	}

	// 3. Archetype bindings diff
	oldBind := make(map[string]ArchetypeBinding)
	for _, ab := range oldB.Architecture.Spec.ArchetypeBindings {
		oldBind[ab.Uses+":"+ab.ID] = ab
	}
	newBind := make(map[string]ArchetypeBinding)
	for _, ab := range newB.Architecture.Spec.ArchetypeBindings {
		newBind[ab.Uses+":"+ab.ID] = ab
	}
	for k, ab := range newBind {
		prev, ok := oldBind[k]
		if !ok {
			out.Changes = append(out.Changes, report.ArchChange{
				Action:   "added",
				Category: "archetype_binding",
				Subject:  ab.Uses,
				Detail:   fmt.Sprintf("groups=%v", ab.With["groups"]),
			})
		} else if fmt.Sprint(prev.With["groups"]) != fmt.Sprint(ab.With["groups"]) {
			out.Changes = append(out.Changes, report.ArchChange{
				Action:   "modified",
				Category: "archetype_binding",
				Subject:  ab.Uses,
				Detail:   fmt.Sprintf("groups %v -> %v", prev.With["groups"], ab.With["groups"]),
			})
		}
	}

	// 4. Exceptions diff
	oldExc := make(map[string]ExceptionEntry)
	for _, ex := range oldB.ActiveExceptions {
		oldExc[ex.ID] = ex
	}
	addedExc := 0
	for _, ex := range newB.ActiveExceptions {
		if _, ok := oldExc[ex.ID]; !ok {
			addedExc++
			out.Changes = append(out.Changes, report.ArchChange{
				Action:   "added",
				Category: "exception",
				Subject:  ex.ID,
				Detail:   fmt.Sprintf("rule=%s path=%s approvedBy=%s expires=%s", ex.RuleID, ex.Path, ex.ApprovedBy, ex.ExpiresAt),
			})
		}
	}

	sort.Slice(out.Changes, func(i, j int) bool {
		if out.Changes[i].Category != out.Changes[j].Category {
			return out.Changes[i].Category < out.Changes[j].Category
		}
		return out.Changes[i].Subject < out.Changes[j].Subject
	})

	out.HasChanges = len(out.Changes) > 0 || oldB.ArchitectureDigest != newB.ArchitectureDigest || oldB.PolicyDigest != newB.PolicyDigest
	switch {
	case !out.HasChanges:
		out.RiskLevel = "none"
	case addedExc > 0 || len(newFound) > len(oldFound):
		out.RiskLevel = "high"
	default:
		out.RiskLevel = "medium"
	}

	var md strings.Builder
	md.WriteString("### Invar Architecture Delta\n")
	if !out.HasChanges {
		md.WriteString("- **0 architectural changes** — Architecture holds.\n")
	} else {
		for _, ch := range out.Changes {
			fmt.Fprintf(&md, "- **%s (%s)**: `%s` — %s\n", strings.ToUpper(ch.Action), ch.Category, ch.Subject, ch.Detail)
		}
		if addedExc == 0 {
			md.WriteString("- **Exceptions**: 无新增豁免\n")
		}
	}
	out.MarkdownSummary = strings.TrimSpace(md.String())
	return out
}

func toSet(items []string) map[string]struct{} {
	m := make(map[string]struct{}, len(items))
	for _, s := range items {
		m[s] = struct{}{}
	}
	return m
}
