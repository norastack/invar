package runtimebundle

import (
	"maps"
	"slices"
	"strings"

	"github.com/norastack/invar/internal/invar/compiler"
)

// genericAssets removes legacy integrations from the embedded catalog only.
// Copy the affected slices before filtering, since concurrent requests share the engine.
func genericAssets(packs map[string]*compiler.PatternPack, cards []compiler.ConventionCard) (map[string]*compiler.PatternPack, []compiler.ConventionCard) {
	out := maps.Clone(packs)
	for name, orig := range packs {
		if orig.Spec.Scaffold == nil || (name != "go/cmd-app" && !strings.HasPrefix(name, "k8s/")) {
			continue
		}
		p := *orig
		s := *orig.Spec.Scaffold
		s.Params = maps.Clone(s.Params)
		legacy := func(name string) bool { return name == "controlplane" || name == "controlplane-observer" }
		onlyLegacy := func(names []string) bool { return len(names) == 1 && legacy(names[0]) }
		s.Variants = slices.DeleteFunc(slices.Clone(s.Variants), func(v compiler.PackVariantSpec) bool { return legacy(v.Name) })
		s.Outputs = slices.DeleteFunc(slices.Clone(s.Outputs), func(v compiler.ScaffoldOutput) bool { return onlyLegacy(v.OnlyVariants) })
		s.WiringPatches = slices.DeleteFunc(slices.Clone(s.WiringPatches), func(v compiler.WiringPatchSpec) bool { return onlyLegacy(v.OnlyVariants) })
		s.EditableSlots = slices.DeleteFunc(slices.Clone(s.EditableSlots), func(v compiler.EditableSlotSpec) bool { return onlyLegacy(v.OnlyVariants) })
		delete(s.Params, "entry")
		delete(s.Params, "contractPath")
		if _, ok := s.Params["domain"]; ok {
			s.Params["domain"] = compiler.ParamSchema{Type: "string", Required: true}
		}
		if dc := p.Spec.DecisionContract; dc != nil {
			copy := *dc
			copy.RequiredFacts = slices.DeleteFunc(slices.Clone(dc.RequiredFacts), func(f compiler.RequiredFactSpec) bool {
				return f.ID == "controlplane" || f.ID == "framework_integration"
			})
			p.Spec.DecisionContract = &copy
		}
		p.CardBody, _, _ = strings.Cut(p.CardBody, "## Local framework variant")
		if name == "go/cmd-app" {
			delete(s.Params, "goutils")
			p.CardBody = "Standard-library daemon or one-shot command. Choose the variant and set binary and service."
			p.References = maps.Clone(p.References)
			delete(p.References, "goutils-app-wiring")
			p.Spec.References = slices.DeleteFunc(slices.Clone(p.Spec.References), func(r compiler.PackReferenceSpec) bool { return r.ID == "goutils-app-wiring" })
			s.EditableSlots = slices.Clone(s.EditableSlots)
			for i := range s.EditableSlots {
				s.EditableSlots[i].Instruction = strings.ReplaceAll(s.EditableSlots[i].Instruction, "a goutils one-shot", "a one-shot")
			}
			s.WiringContract = &compiler.WiringContractSpec{Steps: []string{"Keep options resource-free and test rollback, cancellation and exit."}}
		}
		p.Spec.Scaffold = &s
		out[name] = &p
	}
	result := slices.Clone(cards)
	for i := range result {
		if result[i].Metadata.Name != "go/architecture-and-assembly" {
			continue
		}
		spec := &result[i].Spec
		spec.Triggers.Imports = slices.DeleteFunc(slices.Clone(spec.Triggers.Imports), func(s string) bool { return strings.HasSuffix(s, "/goutils/pkg/app") })
		spec.Playbooks = slices.Clone(spec.Playbooks)
		for j, pb := range spec.Playbooks {
			if pb.ID == "two-phase-assembly" {
				spec.Playbooks[j].Body, _, _ = strings.Cut(pb.Body, "## 2.")
			}
		}
	}
	return out, result
}
