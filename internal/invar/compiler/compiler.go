package compiler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/norastack/invar/internal/invar/fsx"
	"github.com/norastack/invar/internal/invar/tpl"
	"github.com/norastack/invar/pkg/ir"
	"github.com/norastack/invar/pkg/report"
)

// CompileOptions supplies extra PatternPack and ConventionCard sources (built-in + user global).
type CompileOptions struct {
	Catalog      *Catalog
	BuiltinFS    fsx.FS
	Generic      func(map[string]*PatternPack, []ConventionCard) (map[string]*PatternPack, []ConventionCard)
	Now          time.Time
	BuiltinPacks map[string]*PatternPack
	GlobalPacks  map[string]*PatternPack
	BuiltinCards []ConventionCard
	GlobalCards  []ConventionCard
}

// Compile strictly loads and validates all .invar/ contracts from contractFS.
func Compile(contractFS fsx.FS, opts CompileOptions) (*CompiledBundle, error) {
	if opts.Now.IsZero() {
		opts.Now = time.Now().UTC()
	}
	b := &CompiledBundle{
		BaselineSet: make(map[string]struct{}),
		Packs:       make(map[string]*PatternPack),
	}

	// 1. Load .invar/config.yaml
	cfgBytes, err := contractFS.ReadFile(".invar/config.yaml")
	if err != nil {
		return nil, fmt.Errorf("missing or unreadable .invar/config.yaml: %w", err)
	}
	if err := DecodeStrictYAML(".invar/config.yaml", cfgBytes, &b.Config); err != nil {
		return nil, err
	}
	if err := validateHeader(".invar/config.yaml", b.Config.APIVersion, b.Config.Kind, "Config"); err != nil {
		return nil, err
	}
	applyDefaultProfiles(&b.Config)

	// 2. Load .invar/architecture.yaml
	archBytes, err := contractFS.ReadFile(".invar/architecture.yaml")
	if err != nil {
		return nil, fmt.Errorf("missing or unreadable .invar/architecture.yaml: %w", err)
	}
	if err := DecodeStrictYAML(".invar/architecture.yaml", archBytes, &b.Architecture); err != nil {
		return nil, err
	}
	if err := validateHeader(".invar/architecture.yaml", b.Architecture.APIVersion, b.Architecture.Kind, "ArchitectureMap"); err != nil {
		return nil, err
	}
	// Normalize top-level sdkConfinement into externalDependencies.Confined so both forms work identically.
	if len(b.Architecture.Spec.SDKConfinement) > 0 {
		b.Architecture.Spec.ExternalDependencies.Confined = append(
			b.Architecture.Spec.ExternalDependencies.Confined,
			b.Architecture.Spec.SDKConfinement...,
		)
	}
	b.ArchitectureDigest = report.HashBytes(archBytes)
	if err := validateVerifiersAndProfiles(&b.Config, &b.Architecture); err != nil {
		return nil, err
	}

	catalog := opts.Catalog
	if catalog == nil {
		catalog, err = (Resolution{Contracts: contractFS}).Catalog(context.Background(), opts)
		if err != nil {
			return nil, err
		}
	}
	b.ExplicitDependencies = catalog.Explicit
	b.ExplicitVerification = catalog.Explicit
	b.Packs, b.Cards, b.Dependencies = catalog.Packs, catalog.Cards, catalog.Dependencies
	b.PacksDigest = hashPacks(b.Packs)
	if digest := b.DependencyDigest(); digest != "" {
		b.PacksDigest = report.HashBytes([]byte(b.PacksDigest + digest))
	}

	// Validate archetypeBindings against loaded PatternPacks
	for i := range b.Architecture.Spec.ArchetypeBindings {
		bind := &b.Architecture.Spec.ArchetypeBindings[i]
		pack, ok := b.Packs[bind.Uses]
		if !ok {
			return nil, fmt.Errorf(".invar/architecture.yaml: archetypeBinding %q references unknown PatternPack %q", bind.ID, bind.Uses)
		}
		resolvedWith, err := ResolvePackParams(pack.Spec.Params, bind.With)
		if err != nil {
			return nil, fmt.Errorf(".invar/architecture.yaml: archetypeBinding %q (%s): %w", bind.ID, bind.Uses, err)
		}
		bind.With = resolvedWith
	}

	// 4. Load .invar/policies/*.yaml
	policyHash := sha256.New()
	fmt.Fprintf(policyHash, "config:%x\n", sha256.Sum256(cfgBytes))
	seenRuleIDs := make(map[string]string)
	err = contractFS.WalkFiles(".invar/policies", func(relPath string, data []byte) error {
		if !isYAMLFile(relPath) {
			return nil
		}
		var pb PolicyBundle
		if err := DecodeStrictYAML(relPath, data, &pb); err != nil {
			return err
		}
		if err := validateHeader(relPath, pb.APIVersion, pb.Kind, "PolicyBundle"); err != nil {
			return err
		}
		for _, r := range pb.Spec.Rules {
			if r.ID == "" {
				return fmt.Errorf("%s: policy rule missing id", relPath)
			}
			if prev, dup := seenRuleIDs[r.ID]; dup {
				return fmt.Errorf("%s: duplicate rule id %q (already declared in %s)", relPath, r.ID, prev)
			}
			seenRuleIDs[r.ID] = relPath
		}
		b.Policies = append(b.Policies, pb)
		fmt.Fprintf(policyHash, "%s:%x\n", relPath, sha256.Sum256(data))
		return nil
	})
	if err != nil {
		return nil, err
	}

	for _, card := range b.Cards {
		if card.Builtin {
			continue
		}
		raw, _ := yaml.Marshal(card)
		fmt.Fprintf(policyHash, "%s:%s:%x\n", card.Tier, card.Metadata.Name, sha256.Sum256(raw))
	}
	if digest := b.DependencyDigest(); digest != "" {
		fmt.Fprintln(policyHash, digest)
	}

	// 6. Load optional .invar/features.yaml
	if exists, _ := contractFS.Exists(".invar/features.yaml"); exists {
		featBytes, err := contractFS.ReadFile(".invar/features.yaml")
		if err != nil {
			return nil, err
		}
		var fm FeatureMap
		if err := DecodeStrictYAML(".invar/features.yaml", featBytes, &fm); err != nil {
			return nil, err
		}
		if err := validateHeader(".invar/features.yaml", fm.APIVersion, fm.Kind, "FeatureMap"); err != nil {
			return nil, err
		}
		b.Features = &fm
		fmt.Fprintf(policyHash, "features:%x\n", sha256.Sum256(featBytes))
	}

	b.PolicyDigest = "sha256:" + hex.EncodeToString(policyHash.Sum(nil))

	// 7. Load optional .invar/exceptions.yaml
	if exists, _ := contractFS.Exists(".invar/exceptions.yaml"); exists {
		excBytes, err := contractFS.ReadFile(".invar/exceptions.yaml")
		if err != nil {
			return nil, err
		}
		var el ExceptionList
		if err := DecodeStrictYAML(".invar/exceptions.yaml", excBytes, &el); err != nil {
			return nil, err
		}
		if err := validateHeader(".invar/exceptions.yaml", el.APIVersion, el.Kind, "ExceptionList"); err != nil {
			return nil, err
		}
		for _, ex := range el.Spec.Exceptions {
			if ex.ID == "" || ex.RuleID == "" || ex.ApprovedBy == "" || ex.Reason == "" || ex.ExpiresAt == "" {
				return nil, fmt.Errorf(".invar/exceptions.yaml: exception %q must specify id, ruleId, approvedBy, reason, and expiresAt", ex.ID)
			}
			expTime, parseErr := time.Parse(time.RFC3339, ex.ExpiresAt)
			if parseErr != nil {
				return nil, fmt.Errorf(".invar/exceptions.yaml: exception %q has invalid RFC3339 expiresAt %q: %w", ex.ID, ex.ExpiresAt, parseErr)
			}
			b.Exceptions = append(b.Exceptions, ex)
			if opts.Now.After(expTime) {
				b.ExpiredExceptions = append(b.ExpiredExceptions, ex)
			} else {
				b.ActiveExceptions = append(b.ActiveExceptions, ex)
			}
		}
	}

	// 8. Load optional .invar/baseline.json
	if exists, _ := contractFS.Exists(".invar/baseline.json"); exists {
		baseBytes, err := contractFS.ReadFile(".invar/baseline.json")
		if err != nil {
			return nil, err
		}
		var bl Baseline
		dec := json.NewDecoder(bytes.NewReader(baseBytes))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&bl); err != nil {
			return nil, fmt.Errorf(".invar/baseline.json: %w", err)
		}
		for _, entry := range bl.Entries {
			if entry.Fingerprint != "" {
				b.BaselineSet[entry.Fingerprint] = struct{}{}
			}
		}
	}

	return b, nil
}

// LoadPacksFromFS walks rootRel looking for pack.yaml files, accompanying card.md, and references/*.md.
func LoadPacksFromFS(sourceFS fsx.FS, rootRel string) (map[string]*PatternPack, error) {
	packs := make(map[string]*PatternPack)
	err := sourceFS.WalkFiles(rootRel, func(relPath string, data []byte) error {
		if !strings.HasSuffix(relPath, "/pack.yaml") && relPath != "pack.yaml" {
			return nil
		}
		var p PatternPack
		if err := DecodeStrictYAML(relPath, data, &p); err != nil {
			return err
		}
		if err := validateHeader(relPath, p.APIVersion, p.Kind, "PatternPack"); err != nil {
			return err
		}
		if p.Metadata.Name == "" {
			return fmt.Errorf("%s: PatternPack metadata.name is required", relPath)
		}
		dir := strings.TrimSuffix(relPath, "/pack.yaml")
		if dir == relPath {
			dir = ""
		}
		p.SourceDir = dir
		cardName := p.Metadata.CardFile
		if cardName == "" {
			cardName = "card.md"
		}
		cardRel := cardName
		if dir != "" {
			cardRel = dir + "/" + cardName
		}
		if cardBytes, err := sourceFS.ReadFile(cardRel); err == nil {
			p.CardBody = string(cardBytes)
		}
		p.References = make(map[string]string)
		for i := range p.Spec.References {
			ref := &p.Spec.References[i]
			if ref.ID == "" {
				return fmt.Errorf("%s: reference entry missing id", relPath)
			}
			if ref.File != "" {
				refRel := ref.File
				if dir != "" {
					refRel = dir + "/" + strings.TrimPrefix(ref.File, "/")
				}
				refBytes, readErr := sourceFS.ReadFile(refRel)
				if readErr != nil {
					return fmt.Errorf("%s: read reference %q (%s): %w", relPath, ref.ID, refRel, readErr)
				}
				ref.Body = string(refBytes)
			}
			p.References[ref.ID] = ref.Body
		}
		if prev := packs[p.Metadata.Name]; prev != nil {
			return fmt.Errorf("duplicate pack %s in %s and %s", p.Metadata.Name, prev.SourceDir, dir)
		}
		packs[p.Metadata.Name] = &p
		return nil
	})
	return packs, err
}

// LoadCardsFromFS walks rootRel looking for ConventionCard YAML files and resolves any file-backed playbooks.
func LoadCardsFromFS(sourceFS fsx.FS, rootRel, tier string) ([]ConventionCard, error) {
	var cards []ConventionCard
	err := sourceFS.WalkFiles(rootRel, func(relPath string, data []byte) error {
		if !isYAMLFile(relPath) {
			return nil
		}
		var c ConventionCard
		if err := DecodeStrictYAML(relPath, data, &c); err != nil {
			return err
		}
		if err := validateHeader(relPath, c.APIVersion, c.Kind, "ConventionCard"); err != nil {
			return err
		}
		if strings.TrimSpace(c.Metadata.Name) == "" {
			return fmt.Errorf("%s: ConventionCard metadata.name is required", relPath)
		}
		c.Tier = tier
		c.sourceFile = relPath
		c.Builtin = tier == "builtin"

		cardDir := ""
		if idx := strings.LastIndexByte(relPath, '/'); idx >= 0 {
			cardDir = relPath[:idx]
		}
		for i := range c.Spec.Playbooks {
			pb := &c.Spec.Playbooks[i]
			if strings.TrimSpace(pb.ID) == "" {
				return fmt.Errorf("%s: playbook entry missing id", relPath)
			}
			if pb.File != "" {
				pbRel := strings.TrimPrefix(pb.File, "/")
				if cardDir != "" {
					pbRel = cardDir + "/" + pbRel
				}
				var pbBytes []byte
				var readErr error
				if pb.Asset != nil {
					if pb.Body != "" {
						return fmt.Errorf("%s: asset %q must set only one of file and body", relPath, pb.ID)
					}
					pbBytes, readErr = readAssetBody(sourceFS, cardDir, pb.File)
				} else {
					pbBytes, readErr = sourceFS.ReadFile(pbRel)
				}
				if readErr != nil {
					return fmt.Errorf("%s: read playbook %q (%s): %w", relPath, pb.ID, pbRel, readErr)
				}
				pb.Body = string(pbBytes)
			}
		}
		if err := c.ValidateKnowledge(); err != nil {
			return fmt.Errorf("%s: %w", relPath, err)
		}
		cards = append(cards, c)
		return nil
	})
	return cards, err
}

// ResolveVariant validates or defaults the requested scaffold variant.
func (s *PackScaffoldSpec) ResolveVariant(requested string) (string, error) {
	req := strings.TrimSpace(requested)
	if len(s.Variants) == 0 {
		if req != "" {
			return "", fmt.Errorf("pack does not declare variants (got %q)", req)
		}
		return "", nil
	}
	if req == "" {
		if s.DefaultVariant != "" {
			return s.DefaultVariant, nil
		}
		return s.Variants[0].Name, nil
	}
	var allowed []string
	for _, v := range s.Variants {
		allowed = append(allowed, v.Name)
		if v.Name == req {
			return req, nil
		}
	}
	return "", fmt.Errorf("unknown variant %q (available: %s)", req, strings.Join(allowed, ", "))
}

// ResolveAction validates or defaults the requested scaffold lifecycle action.
func (s *PackScaffoldSpec) ResolveAction(requested string) (string, error) {
	req := strings.TrimSpace(requested)
	if len(s.Actions) == 0 {
		if req != "" {
			return "", fmt.Errorf("pack does not declare actions (got %q)", req)
		}
		return "", nil
	}
	if req == "" {
		if s.DefaultAction != "" {
			return s.DefaultAction, nil
		}
		return s.Actions[0].Name, nil
	}
	var allowed []string
	for _, a := range s.Actions {
		allowed = append(allowed, a.Name)
		if a.Name == req {
			return req, nil
		}
	}
	return "", fmt.Errorf("unknown action %q (available: %s)", req, strings.Join(allowed, ", "))
}

// ActiveOutputs filters Outputs matching the resolved variant and action.
func (s *PackScaffoldSpec) ActiveOutputs(variant, action string) []ScaffoldOutput {
	var out []ScaffoldOutput
	for _, item := range s.Outputs {
		if !matchesSelector(item.OnlyVariants, variant) || !matchesSelector(item.OnlyActions, action) {
			continue
		}
		out = append(out, item)
	}
	return out
}

// ActiveSlots filters EditableSlots matching the resolved variant and action.
func (s *PackScaffoldSpec) ActiveSlots(variant, action string) []EditableSlotSpec {
	var out []EditableSlotSpec
	for _, item := range s.EditableSlots {
		if !matchesSelector(item.OnlyVariants, variant) || !matchesSelector(item.OnlyActions, action) {
			continue
		}
		out = append(out, item)
	}
	return out
}

// ActiveWiringPatches filters WiringPatches matching the resolved variant and action.
func (s *PackScaffoldSpec) ActiveWiringPatches(variant, action string) []WiringPatchSpec {
	var out []WiringPatchSpec
	for _, item := range s.WiringPatches {
		if !matchesSelector(item.OnlyVariants, variant) || !matchesSelector(item.OnlyActions, action) {
			continue
		}
		out = append(out, item)
	}
	return out
}

// ActiveWiringSteps returns action-specific wiring steps when defined, else default steps.
func (s *PackScaffoldSpec) ActiveWiringSteps(action string) []string {
	if s.WiringContract == nil {
		return nil
	}
	if action != "" && len(s.WiringContract.ActionSteps) > 0 {
		if steps, ok := s.WiringContract.ActionSteps[action]; ok {
			return steps
		}
	}
	return s.WiringContract.Steps
}

func matchesSelector(allowed []string, actual string) bool {
	if len(allowed) == 0 {
		return true
	}
	for _, item := range allowed {
		if item == actual {
			return true
		}
	}
	return false
}

// ResolvePackParams validates provided parameters against schema and fills default values.
func ResolvePackParams(schema map[string]ParamSchema, provided map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(schema))
	for _, k := range slices.Sorted(maps.Keys(provided)) {
		v := provided[k]
		if _, ok := schema[k]; !ok {
			if len(schema) > 0 {
				return nil, fmt.Errorf("unknown parameter %q", k)
			}
			out[k] = v
		}
	}
	for _, k := range slices.Sorted(maps.Keys(schema)) {
		spec := schema[k]
		val := provided[k]
		if val == nil {
			val = spec.Default
		}
		if val == nil {
			if spec.Required {
				return nil, fmt.Errorf("missing required parameter %q", k)
			}
			continue
		}
		if text, ok := val.(string); ok && slices.Contains(spec.Reserved, text) {
			return nil, fmt.Errorf("parameter %q value %q is reserved", k, text)
		}
		if spec.Pattern != "" {
			text, ok := val.(string)
			matches, err := regexp.MatchString("^(?:"+spec.Pattern+")$", text)
			if err != nil {
				return nil, fmt.Errorf("parameter %q: %w", k, err)
			}
			if !ok || !matches {
				return nil, fmt.Errorf("parameter %q must match %q", k, spec.Pattern)
			}
		}
		out[k] = val
	}
	return out, nil
}

// CompileSemanticRules extracts active language-specific semantic rules from PolicyBundles,
// PatternPack bindings, and ConventionCards for a target language and enforcement phase.
func (b *CompiledBundle) CompileSemanticRules(lang string, maxPhase report.Phase) []ir.SemanticRuleSpec {
	rules, _ := b.semanticRules(lang, nil, maxPhase) // strict binding validation is project-wide
	return rules
}

// ProjectSemanticRules includes explicitly required rules even when a driver
// is missing. Shared catalogs only apply to languages active in this project.
func (b *CompiledBundle) ProjectSemanticRules(enabled map[string]bool, maxPhase report.Phase) ([]ir.SemanticRuleSpec, error) {
	return b.semanticRules("", enabled, maxPhase)
}

func (b *CompiledBundle) semanticRules(lang string, enabled map[string]bool, maxPhase report.Phase) ([]ir.SemanticRuleSpec, error) {
	var out []ir.SemanticRuleSpec

	// 1. PolicyBundle rules
	for _, pb := range b.Policies {
		for _, r := range pb.Spec.Rules {
			status := strings.ToLower(strings.TrimSpace(r.Status))
			if status != "" && status != "active" && status != "shadow" {
				continue
			}
			if lang != "" && !strings.HasPrefix(r.Analyzer, lang+".") {
				continue
			}
			ph := r.Phase
			if ph == "" {
				ph = report.PhasePerEdit
			}
			if !PhaseIncluded(ph, maxPhase) {
				continue
			}
			sev := r.Severity
			if status == "shadow" {
				sev = report.SeverityWarn
			}
			out = append(out, ir.SemanticRuleSpec{
				ID:           r.ID,
				Title:        r.Title,
				Severity:     nonEmpty(sev, report.SeverityError),
				Phase:        ph,
				Analyzer:     r.Analyzer,
				MatchPaths:   r.Match.Paths,
				ExcludePaths: r.Match.ExcludePaths,
				Functions:    r.Match.Functions,
				Params:       r.Params,
				Rationale:    r.Rationale,
				Remediation:  r.Remediation,
			})
		}
	}

	// 2. PatternPack language-specific invariants (e.g. go.struct-tags, go.comment-marker, go.forbidden-import)
	for _, bind := range b.Architecture.Spec.ArchetypeBindings {
		pack := b.Packs[bind.Uses]
		if pack == nil {
			continue
		}
		for _, inv := range pack.Spec.Invariants {
			// Only these pack checks are handled outside of language drivers.
			// Unknown kinds, including misspelled graph rules, must be reported.
			switch inv.Kind {
			case "arch.reachability", "archetype.forbid-files", "archetype.companion-files":
				continue
			}
			if lang != "" && !strings.HasPrefix(inv.Kind, lang+".") {
				continue
			}
			ph := inv.Phase
			if ph == "" {
				ph = report.PhasePerEdit
			}
			if !PhaseIncluded(ph, maxPhase) {
				continue
			}
			var matchPaths, excludePaths []string
			if inv.Match != nil {
				for _, p := range inv.Match.Paths {
					matchPaths = append(matchPaths, ExpandBindingGlob(p, bind.With)...)
				}
				for _, p := range inv.Match.ExcludePaths {
					excludePaths = append(excludePaths, ExpandBindingGlob(p, bind.With)...)
				}
			}
			params := make(map[string]any)
			for k, v := range inv.Params {
				params[k] = v
			}
			if len(inv.ForbidTags) > 0 {
				params["forbidTags"] = inv.ForbidTags
			}
			if len(inv.RequireTags) > 0 {
				params["requireTags"] = inv.RequireTags
			}
			if inv.RequireMarkerRegex != "" {
				params["requireMarkerRegex"] = tpl.ExpandPlaceholders(inv.RequireMarkerRegex, bind.With)
			}
			out = append(out, ir.SemanticRuleSpec{
				ID:           inv.ID,
				Title:        inv.ID,
				Severity:     nonEmpty(inv.Severity, report.SeverityError),
				Phase:        ph,
				Analyzer:     inv.Kind,
				MatchPaths:   matchPaths,
				ExcludePaths: excludePaths,
				Params:       params,
				Rationale:    tpl.ExpandPlaceholders(inv.Rationale, bind.With),
				Remediation:  tpl.ExpandPlaceholders(inv.Remediation, bind.With),
			})
		}
	}

	// 3. ConventionCard hardened rules carrying check: blocks
	for _, card := range b.Cards {
		if card.Builtin && !b.Config.Spec.Governance.EnableBuiltinCardChecks {
			continue
		}
		if lang != "" && card.Metadata.Language != "" && card.Metadata.Language != lang {
			continue
		}
		for _, cr := range card.Spec.Rules {
			if cr.Check == nil || (lang != "" && !strings.HasPrefix(cr.Check.Analyzer, lang+".")) {
				continue
			}
			if lang == "" && (card.Builtin || card.Tier == "global") {
				language, _, _ := strings.Cut(cr.Check.Analyzer, ".")
				if !enabled[language] || (card.Metadata.Language != "" && card.Metadata.Language != language) {
					continue
				}
			}
			ph := cr.Check.Phase
			if ph == "" {
				ph = report.PhasePerEdit
			}
			if !PhaseIncluded(ph, maxPhase) {
				continue
			}
			if lang == "" && card.Metadata.Language != "" && !strings.HasPrefix(cr.Check.Analyzer, card.Metadata.Language+".") {
				return nil, fmt.Errorf("card %q rule %q: analyzer %q does not match language %q", card.Metadata.Name, cr.ID, cr.Check.Analyzer, card.Metadata.Language)
			}
			sev := report.SeverityError
			if strings.EqualFold(cr.Level, "recommended") || strings.EqualFold(cr.Level, "reference") {
				sev = report.SeverityWarn
			}
			matchPaths := cr.Check.Match.Paths
			if len(matchPaths) == 0 {
				matchPaths = card.Spec.Triggers.Paths
			}
			out = append(out, ir.SemanticRuleSpec{
				ID:           cr.ID,
				Title:        cr.Summary,
				Severity:     sev,
				Phase:        ph,
				Analyzer:     cr.Check.Analyzer,
				MatchPaths:   matchPaths,
				ExcludePaths: cr.Check.Match.ExcludePaths,
				Functions:    cr.Check.Match.Functions,
				Params:       cr.Check.Params,
				Rationale:    cr.Summary,
				Remediation:  cr.Remediation,
			})
		}
	}
	// 4. Built-in formal verification trusted-site check when formal.go2lean is enabled
	if (lang == "" || lang == "go") && b.IsFormalGo2LeanEnabled() && PhaseIncluded(report.PhasePerEdit, maxPhase) {
		out = append(out, b.formalLeanTrustedRule())
	}

	return out, nil
}

// IsExempt checks whether d is covered by an active (non-expired) ExceptionEntry.
func (b *CompiledBundle) IsExempt(d report.Diagnostic) bool {
	for _, ex := range b.ActiveExceptions {
		if ex.RuleID != d.RuleID {
			continue
		}
		if ex.Fingerprint != "" && ex.Fingerprint == d.Fingerprint {
			return true
		}
		if ex.Path != "" && ex.Fingerprint == "" && ex.Path == d.Path {
			return true
		}
	}
	return false
}

// IsBaselined reports whether d's fingerprint is frozen in .invar/baseline.json.
func (b *CompiledBundle) IsBaselined(d report.Diagnostic) bool {
	_, ok := b.BaselineSet[d.Fingerprint]
	return ok
}

// ExpandBindingGlob expands "${apisRoot}/{group:in(groups)}/*_types.go" into concrete globs.
func ExpandBindingGlob(pattern string, with map[string]any) []string {
	expanded := tpl.ExpandPlaceholders(pattern, with)
	// Handle {var:in(listParam)} expansion
	start := strings.Index(expanded, "{")
	end := strings.Index(expanded, "}")
	if start >= 0 && end > start {
		expr := expanded[start+1 : end] // e.g. "group:in(groups)"
		if idx := strings.Index(expr, ":in("); idx > 0 && strings.HasSuffix(expr, ")") {
			listKey := expr[idx+4 : len(expr)-1]
			items := StringSliceFromAny(with[listKey])
			if len(items) == 0 {
				return nil
			}
			var res []string
			for _, item := range items {
				replaced := expanded[:start] + item + expanded[end+1:]
				res = append(res, ExpandBindingGlob(replaced, with)...)
			}
			return res
		}
		// Handle {version:v*} -> v*
		if idx := strings.Index(expr, ":"); idx > 0 {
			globPart := expr[idx+1:]
			return ExpandBindingGlob(expanded[:start]+globPart+expanded[end+1:], with)
		}
	}
	return []string{expanded}
}

// StringSliceFromAny converts []string or []any from YAML into []string.
func StringSliceFromAny(v any) []string {
	switch t := v.(type) {
	case []string:
		return t
	case []any:
		var out []string
		for _, elem := range t {
			if s, ok := elem.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case string:
		if t == "" {
			return nil
		}
		return []string{t}
	default:
		return nil
	}
}

// PhaseIncluded reports whether rulePhase should execute when running at targetPhase.
func PhaseIncluded(rulePhase, targetPhase report.Phase) bool {
	rank := func(p report.Phase) int {
		switch p {
		case report.PhasePreWrite:
			return 1
		case report.PhasePerEdit:
			return 2
		default:
			return 3
		}
	}
	return rank(rulePhase) <= rank(targetPhase)
}

// DecodeStrictYAML parses YAML with KnownFields(true), rejecting unknown keys and empty garbage.
func DecodeStrictYAML(filename string, data []byte, out any) error {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(out); err != nil {
		if err == io.EOF {
			return fmt.Errorf("%s: empty YAML document", filename)
		}
		return fmt.Errorf("%s: schema error: %w", filename, err)
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("%s: expected exactly one YAML document", filename)
	}
	return nil
}

func validateHeader(file, apiVer, gotKind, wantKind string) error {
	if apiVer != ExpectedAPIVersion {
		return fmt.Errorf("%s: unsupported apiVersion %q (expected %q)", file, apiVer, ExpectedAPIVersion)
	}
	if gotKind != wantKind {
		return fmt.Errorf("%s: unexpected kind %q (expected %q)", file, gotKind, wantKind)
	}
	return nil
}

func applyDefaultProfiles(cfg *Config) {
	if cfg.Spec.Profiles == nil {
		cfg.Spec.Profiles = make(map[string]ProfileSpec)
	}
	defaults := map[string]ProfileSpec{
		"pre-write": {Timeout: "500ms", Phase: report.PhasePreWrite, Analyzers: []string{"arch.unclaimed", "archetype.forbid-files", "policy.lock"}},
		"edit":      {Timeout: "5s", Phase: report.PhasePerEdit, Analyzers: []string{"arch.*", "suppression.*", "go.*"}},
		"fast":      {Timeout: "15s", Phase: report.PhaseCompletion, Analyzers: []string{"arch.*", "archetype.*", "suppression.*", "go.*"}},
		"task":      {Timeout: "3m", Phase: report.PhaseCompletion, Analyzers: []string{"@fast"}, Verifiers: []string{"codegen.verify", "go.build-affected", "go.test-affected", "feature.affected-fast"}},
		"ci":        {Timeout: "15m", Scope: "full", Phase: report.PhaseCompletion, Analyzers: []string{"@fast"}, Verifiers: []string{"codegen.verify", "go.build-all", "go.test-race", "feature.affected-ci"}},
	}
	for k, def := range defaults {
		existing, ok := cfg.Spec.Profiles[k]
		if !ok {
			cfg.Spec.Profiles[k] = def
			continue
		}
		if existing.Phase == "" {
			existing.Phase = def.Phase
			cfg.Spec.Profiles[k] = existing
		}
	}
}

func hashPacks(packs map[string]*PatternPack) string {
	b, _ := json.Marshal(packs)
	return report.HashBytes(b)
}

func isYAMLFile(p string) bool {
	return strings.HasSuffix(p, ".yaml") || strings.HasSuffix(p, ".yml")
}

func nonEmpty(s, fallback string) string {
	if s != "" {
		return s
	}
	return fallback
}
