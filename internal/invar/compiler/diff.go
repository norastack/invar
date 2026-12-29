package compiler

import (
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/norastack/invar/pkg/report"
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

	if oldB.ExplicitDependencies != newB.ExplicitDependencies {
		detail := "legacy catalog -> declared providers"
		if !newB.ExplicitDependencies {
			detail = "declared providers -> legacy catalog"
		}
		out.Changes = append(out.Changes, report.ArchChange{Action: "changed", Category: "dependency", Subject: DeclarationFile, Detail: detail})
	}
	previous := map[string]LockedDependency{}
	for _, entry := range oldB.Dependencies {
		previous[entry.Name] = entry
	}
	for _, entry := range newB.Dependencies {
		old, found := previous[entry.Name]
		delete(previous, entry.Name)
		if reflect.DeepEqual(old, entry) {
			continue
		}
		action := "added"
		detail := entry.Origin()
		if found {
			action = "changed"
			detail = old.Origin() + " -> " + detail
		}
		detail += fmt.Sprintf(" packs=%v conventions=%v assets=%v", entry.Packs, entry.Conventions, entry.Changes(old))
		out.Changes = append(out.Changes, report.ArchChange{Action: action, Category: "dependency", Subject: entry.Name, Detail: detail})
	}
	for name, entry := range previous {
		out.Changes = append(out.Changes, report.ArchChange{Action: "removed", Category: "dependency", Subject: name, Detail: entry.Origin()})
	}
	// Report changed approval inputs without printing their command arguments.
	if !reflect.DeepEqual(oldB.Config.Spec, newB.Config.Spec) {
		out.Changes = append(out.Changes, report.ArchChange{Action: "modified", Category: "verification", Subject: ".invar/config.yaml", Detail: "review driver, profile and verifier settings"})
	}
	if !reflect.DeepEqual(oldB.Features, newB.Features) {
		out.Changes = append(out.Changes, report.ArchChange{Action: "modified", Category: "verification", Subject: ".invar/features.yaml", Detail: "review feature ownership and verification commands"})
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

	// 1b. Ring formal verification engine changes across persisting components
	for name, newComp := range newComps {
		oldComp, ok := oldComps[name]
		if !ok {
			continue
		}
		ringSet := make(map[string]struct{}, len(oldComp.Rings)+len(newComp.Rings))
		for rn := range oldComp.Rings {
			ringSet[rn] = struct{}{}
		}
		for rn := range newComp.Rings {
			ringSet[rn] = struct{}{}
		}
		for rn := range ringSet {
			var oldEng, newEng string
			if rs, exists := oldComp.Rings[rn]; exists && rs.Formal != nil {
				oldEng = rs.Formal.Engine
			}
			if rs, exists := newComp.Rings[rn]; exists && rs.Formal != nil {
				newEng = rs.Formal.Engine
			}
			if oldEng == newEng {
				continue
			}
			switch {
			case oldEng == "" && newEng != "":
				out.Changes = append(out.Changes, report.ArchChange{
					Action:   "added",
					Category: "formal_verification",
					Subject:  name + "." + rn,
					Detail:   fmt.Sprintf("formal.engine=%s", newEng),
				})
			case oldEng != "" && newEng == "":
				out.Changes = append(out.Changes, report.ArchChange{
					Action:   "removed",
					Category: "formal_verification",
					Subject:  name + "." + rn,
					Detail:   fmt.Sprintf("formal.engine=%s", oldEng),
				})
			default:
				out.Changes = append(out.Changes, report.ArchChange{
					Action:   "modified",
					Category: "formal_verification",
					Subject:  name + "." + rn,
					Detail:   fmt.Sprintf("formal.engine %s -> %s", oldEng, newEng),
				})
			}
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
		} else if !reflect.DeepEqual(prev.With, ab.With) {
			out.Changes = append(out.Changes, report.ArchChange{
				Action:   "modified",
				Category: "archetype_binding",
				Subject:  ab.Uses,
				Detail:   fmt.Sprintf("binding %s parameters changed", ab.ID),
			})
		}
	}

	for key, ab := range oldBind {
		if _, ok := newBind[key]; !ok {
			out.Changes = append(out.Changes, report.ArchChange{Action: "removed", Category: "archetype_binding", Subject: ab.Uses, Detail: "binding " + ab.ID})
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
		if out.Changes[i].Subject != out.Changes[j].Subject {
			return out.Changes[i].Subject < out.Changes[j].Subject
		}
		return out.Changes[i].Action+out.Changes[i].Detail < out.Changes[j].Action+out.Changes[j].Detail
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
