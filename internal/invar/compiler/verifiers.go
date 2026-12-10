package compiler

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/norastack/invar/pkg/ir"
	"github.com/norastack/invar/pkg/report"
)

// Canonical verifier IDs (single source of truth consumed by both compiler validation and verifier dispatch).
const (
	VerifierCodegenVerify       = "codegen.verify"
	VerifierGoBuildAffected     = "go.build-affected"
	VerifierGoTestAffected      = "go.test-affected"
	VerifierGoBuildAll          = "go.build-all"
	VerifierGoTestRace          = "go.test-race"
	VerifierFeatureAffectedFast = "feature.affected-fast"
	VerifierFeatureAffectedCI   = "feature.affected-ci"
	VerifierFeatureAll          = "feature.all"
	VerifierFormalGo2Lean       = "formal.go2lean"

	FormalEngineGo2Lean   = "go2lean"
	RuleFormalLeanTrusted = "INV-FORMAL-LEAN-TRUSTED"
)

// BuiltinVerifierIDs returns the non-configurable built-in verifier IDs.
func BuiltinVerifierIDs() []string {
	return []string{
		VerifierCodegenVerify,
		VerifierGoBuildAffected,
		VerifierGoTestAffected,
		VerifierGoBuildAll,
		VerifierGoTestRace,
		VerifierFeatureAffectedFast,
		VerifierFeatureAffectedCI,
		VerifierFeatureAll,
	}
}

// ConfigurableVerifierIDs returns verifier IDs allowed as keys under spec.verifiers.
func ConfigurableVerifierIDs() []string {
	return []string{
		VerifierFormalGo2Lean,
	}
}

// KnownVerifierIDs returns every verifier ID accepted in profiles.<profile>.verifiers.
func KnownVerifierIDs() []string {
	builtins := BuiltinVerifierIDs()
	configurable := ConfigurableVerifierIDs()
	out := make([]string, 0, len(builtins)+len(configurable))
	out = append(out, builtins...)
	out = append(out, configurable...)
	return out
}

// UnmarshalYAML decodes CommandArgs from either a single executable string or a sequence of strings.
func (c *CommandArgs) UnmarshalYAML(value *yaml.Node) error {
	switch value.Kind {
	case yaml.ScalarNode:
		if value.Tag == "!!null" {
			*c = nil
			return nil
		}
		var s string
		if err := value.Decode(&s); err != nil {
			return fmt.Errorf("command must be a string or list of strings: %w", err)
		}
		if strings.TrimSpace(s) == "" {
			return fmt.Errorf("command must not be empty")
		}
		*c = CommandArgs{s}
		return nil
	case yaml.SequenceNode:
		var list []string
		if err := value.Decode(&list); err != nil {
			return fmt.Errorf("command list must contain only strings: %w", err)
		}
		if len(list) > 0 && strings.TrimSpace(list[0]) == "" {
			return fmt.Errorf("command executable (first element) must not be empty")
		}
		*c = CommandArgs(list)
		return nil
	default:
		return fmt.Errorf("command must be a string or list of strings")
	}
}

func validateVerifiersAndProfiles(cfg *Config, arch *ArchitectureMap) error {
	knownList := KnownVerifierIDs()
	knownSet := make(map[string]bool, len(knownList))
	for _, id := range knownList {
		knownSet[id] = true
	}
	configurableList := ConfigurableVerifierIDs()
	configurableSet := make(map[string]bool, len(configurableList))
	for _, id := range configurableList {
		configurableSet[id] = true
	}

	// 1. Validate spec.verifiers keys and values
	verKeys := make([]string, 0, len(cfg.Spec.Verifiers))
	for k := range cfg.Spec.Verifiers {
		verKeys = append(verKeys, k)
	}
	sort.Strings(verKeys)
	for _, key := range verKeys {
		if !configurableSet[key] {
			if sugg, ok := closestVerifierID(key, configurableList, 2); ok {
				return fmt.Errorf(".invar/config.yaml: spec.verifiers key %q is not a configurable verifier (did you mean %q?)", key, sugg)
			}
			return fmt.Errorf(".invar/config.yaml: spec.verifiers key %q is not a configurable verifier (supported: %s)", key, strings.Join(configurableList, ", "))
		}
		vcfg := cfg.Spec.Verifiers[key]
		if strings.TrimSpace(vcfg.Timeout) != "" {
			d, err := time.ParseDuration(strings.TrimSpace(vcfg.Timeout))
			if err != nil || d <= 0 {
				return fmt.Errorf(".invar/config.yaml: spec.verifiers.%s.timeout %q must be a positive Go duration", key, vcfg.Timeout)
			}
		}
		if len(vcfg.Command) > 0 && strings.TrimSpace(vcfg.Command[0]) == "" {
			return fmt.Errorf(".invar/config.yaml: spec.verifiers.%s.command executable must not be empty", key)
		}
		if key == VerifierFormalGo2Lean && len(vcfg.Options) > 0 {
			if err := validateFormalGo2LeanOptions(vcfg.Options); err != nil {
				return fmt.Errorf(".invar/config.yaml: spec.verifiers.%s.options: %w", key, err)
			}
		}
	}

	// 2. Validate profiles.<profile>.verifiers IDs and placement rules (post default-profile merge)
	profNames := make([]string, 0, len(cfg.Spec.Profiles))
	for name := range cfg.Spec.Profiles {
		profNames = append(profNames, name)
	}
	sort.Strings(profNames)
	for _, profName := range profNames {
		prof := cfg.Spec.Profiles[profName]
		for _, vid := range prof.Verifiers {
			if !knownSet[vid] {
				if sugg, ok := closestVerifierID(vid, knownList, 2); ok {
					return fmt.Errorf(".invar/config.yaml: profile %q references unknown verifier %q (did you mean %q?)", profName, vid, sugg)
				}
				return fmt.Errorf(".invar/config.yaml: profile %q references unknown verifier %q", profName, vid)
			}
			if vid == VerifierFormalGo2Lean {
				if profName == "pre-write" || profName == "edit" || profName == "fast" ||
					prof.Phase == report.PhasePreWrite || prof.Phase == report.PhasePerEdit {
					return fmt.Errorf(".invar/config.yaml: profile %q (phase=%q) cannot schedule %q; formal verification is only permitted in completion profiles (e.g. task, ci, release)", profName, prof.Phase, VerifierFormalGo2Lean)
				}
			}
		}
	}

	// 3. Validate ring formal.engine declarations in .invar/architecture.yaml
	for _, comp := range arch.Spec.Components {
		ringNames := make([]string, 0, len(comp.Rings))
		for rn := range comp.Rings {
			ringNames = append(ringNames, rn)
		}
		sort.Strings(ringNames)
		for _, rn := range ringNames {
			rs := comp.Rings[rn]
			if rs.Formal == nil {
				continue
			}
			if rs.Formal.Engine != FormalEngineGo2Lean {
				return fmt.Errorf(".invar/architecture.yaml: component %q ring %q declares unsupported formal.engine %q (supported: %s)", comp.Name, rn, rs.Formal.Engine, FormalEngineGo2Lean)
			}
		}
	}

	return nil
}

func validateFormalGo2LeanOptions(opts map[string]any) error {
	keys := make([]string, 0, len(opts))
	for k := range opts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := opts[k]
		switch k {
		case "proveArgs", "diffArgs", "versionArgs":
			if !isStrictStringList(v) {
				return fmt.Errorf("%q must be a list of non-empty strings", k)
			}
		case "lakeManifest":
			s, ok := v.(string)
			if !ok || strings.TrimSpace(s) == "" {
				return fmt.Errorf("%q must be a non-empty file path string", k)
			}
		default:
			return fmt.Errorf("unknown option %q (supported: proveArgs, diffArgs, versionArgs, lakeManifest)", k)
		}
	}
	return nil
}

func isStrictStringList(v any) bool {
	switch list := v.(type) {
	case []string:
		for _, s := range list {
			if strings.TrimSpace(s) == "" {
				return false
			}
		}
		return len(list) > 0
	case []any:
		if len(list) == 0 {
			return false
		}
		for _, elem := range list {
			s, ok := elem.(string)
			if !ok || strings.TrimSpace(s) == "" {
				return false
			}
		}
		return true
	default:
		return false
	}
}

// FormalGo2LeanConfig returns the configured VerifierConfig for formal.go2lean, if declared.
func (b *CompiledBundle) FormalGo2LeanConfig() (VerifierConfig, bool) {
	if b == nil || b.Config.Spec.Verifiers == nil {
		return VerifierConfig{}, false
	}
	cfg, ok := b.Config.Spec.Verifiers[VerifierFormalGo2Lean]
	return cfg, ok
}

// HasFormalEngineRings reports whether at least one component ring opts into engine.
func (b *CompiledBundle) HasFormalEngineRings(engine string) bool {
	if b == nil {
		return false
	}
	for _, comp := range b.Architecture.Spec.Components {
		for _, rs := range comp.Rings {
			if rs.Formal != nil && rs.Formal.Engine == engine {
				return true
			}
		}
	}
	return false
}

// IsFormalGo2LeanEnabled reports whether formal.go2lean is enabled in config and at least one ring opts in.
func (b *CompiledBundle) IsFormalGo2LeanEnabled() bool {
	vcfg, ok := b.FormalGo2LeanConfig()
	return ok && vcfg.Enabled && b.HasFormalEngineRings(FormalEngineGo2Lean)
}

// ProfileIncludesAnalyzer reports whether profile's analyzer allow-list (expanding @profile references)
// includes the given analyzer ID (supporting exact matches and prefix wildcards such as "go.*").
func (b *CompiledBundle) ProfileIncludesAnalyzer(profile, analyzer string) bool {
	if b == nil {
		return false
	}
	visited := make(map[string]bool)
	return b.profileIncludesAnalyzerRec(profile, analyzer, visited)
}

func (b *CompiledBundle) profileIncludesAnalyzerRec(profile, analyzer string, visited map[string]bool) bool {
	if visited[profile] {
		return false
	}
	visited[profile] = true
	prof, ok := b.Config.Spec.Profiles[profile]
	if !ok {
		return false
	}
	for _, entry := range prof.Analyzers {
		e := strings.TrimSpace(entry)
		if e == "" {
			continue
		}
		if strings.HasPrefix(e, "@") {
			ref := strings.TrimPrefix(e, "@")
			if b.profileIncludesAnalyzerRec(ref, analyzer, visited) {
				return true
			}
			continue
		}
		if matchAnalyzerPattern(e, analyzer) {
			return true
		}
	}
	return false
}

func matchAnalyzerPattern(pattern, analyzer string) bool {
	if pattern == "*" || pattern == analyzer {
		return true
	}
	if strings.HasSuffix(pattern, ".*") {
		prefix := strings.TrimSuffix(pattern, "*")
		return strings.HasPrefix(analyzer, prefix)
	}
	if strings.HasSuffix(pattern, "*") {
		prefix := strings.TrimSuffix(pattern, "*")
		return strings.HasPrefix(analyzer, prefix)
	}
	return false
}

func (b *CompiledBundle) formalLeanTrustedRule() ir.SemanticRuleSpec {
	return ir.SemanticRuleSpec{
		ID:       RuleFormalLeanTrusted,
		Title:    "Forbid unregistered //lean:trusted formal-proof escape hatches",
		Severity: report.SeverityError,
		Phase:    report.PhasePerEdit,
		Analyzer: "go.lean-trusted",
		Params: map[string]any{
			"architecture": &b.Architecture,
			"engine":       FormalEngineGo2Lean,
		},
		Rationale:   "Each //lean:trusted directive assumes a function contract as an unproved Lean axiom, weakening formal verification guarantees.",
		Remediation: "Prove the function without //lean:trusted, or register a time-bounded exception for INV-FORMAL-LEAN-TRUSTED in .invar/exceptions.yaml.",
	}
}

func closestVerifierID(target string, candidates []string, maxDist int) (string, bool) {
	sorted := append([]string(nil), candidates...)
	sort.Strings(sorted)
	best := ""
	bestDist := maxDist + 1
	for _, cand := range sorted {
		d := levenshtein(target, cand)
		if d < bestDist {
			bestDist = d
			best = cand
		}
	}
	if bestDist <= maxDist {
		return best, true
	}
	return "", false
}

func levenshtein(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	if len(ra) == 0 {
		return len(rb)
	}
	if len(rb) == 0 {
		return len(ra)
	}
	prev := make([]int, len(rb)+1)
	curr := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		curr[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			del := prev[j] + 1
			ins := curr[j-1] + 1
			sub := prev[j-1] + cost
			m := del
			if ins < m {
				m = ins
			}
			if sub < m {
				m = sub
			}
			curr[j] = m
		}
		prev, curr = curr, prev
	}
	return prev[len(rb)]
}
