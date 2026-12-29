// Package compiler parses, validates, parameter-expands, and diffs declarative
// .invar/ contracts, PatternPacks, ConventionCards, FeatureMaps, Exceptions, and Baselines.
//
// Architectural Invariant (INV-SELF-002): compiler never imports go/ast, go/types, or go/packages.
package compiler

import "github.com/norastack/invar/pkg/report"

const ExpectedAPIVersion = "invar.dev/v1alpha1"

// Metadata holds standard declarative resource headers.
type Metadata struct {
	Name        string   `yaml:"name,omitempty" json:"name,omitempty"`
	Project     string   `yaml:"project,omitempty" json:"project,omitempty"`
	Title       string   `yaml:"title,omitempty" json:"title,omitempty"`
	Version     string   `yaml:"version,omitempty" json:"version,omitempty"`
	Summary     string   `yaml:"summary,omitempty" json:"summary,omitempty"`
	Language    string   `yaml:"language,omitempty" json:"language,omitempty"`
	Languages   []string `yaml:"languages,omitempty" json:"languages,omitempty"`
	CardFile    string   `yaml:"cardFile,omitempty" json:"cardFile,omitempty"`
	Description string   `yaml:"description,omitempty" json:"description,omitempty"`
}

// Config models .invar/config.yaml.
type Config struct {
	APIVersion string     `yaml:"apiVersion"`
	Kind       string     `yaml:"kind"`
	Metadata   Metadata   `yaml:"metadata"`
	Spec       ConfigSpec `yaml:"spec"`
}

type ConfigSpec struct {
	Drivers    []DriverConfig            `yaml:"drivers"`
	Governance GovernanceConfig          `yaml:"governance"`
	Verifiers  map[string]VerifierConfig `yaml:"verifiers,omitempty"`
	Profiles   map[string]ProfileSpec    `yaml:"profiles"`
}

// CommandArgs accepts either a single executable path string or a string argument slice in YAML.
type CommandArgs []string

// VerifierConfig configures an opt-in configurable verifier (such as "formal.go2lean").
type VerifierConfig struct {
	Enabled bool           `yaml:"enabled,omitempty"`
	Command CommandArgs    `yaml:"command,omitempty"`
	Version string         `yaml:"version,omitempty"`
	Timeout string         `yaml:"timeout,omitempty"`
	Options map[string]any `yaml:"options,omitempty"`
}

type DriverConfig struct {
	Language string         `yaml:"language"`
	Include  []string       `yaml:"include"`
	Command  []string       `yaml:"command,omitempty"`
	Options  map[string]any `yaml:"options,omitempty"`
}

type GovernanceConfig struct {
	TrustedBaseRef           string `yaml:"trustedBaseRef,omitempty"`
	LockPolicyByDefault      bool   `yaml:"lockPolicyByDefault,omitempty"`
	ForbidInlineSuppressions bool   `yaml:"forbidInlineSuppressions,omitempty"`
	EnableBuiltinCardChecks  bool   `yaml:"enableBuiltinCardChecks,omitempty"`
	FailOnWarn               bool   `yaml:"failOnWarn,omitempty"`
	MaxAutoRepairRounds      int    `yaml:"maxAutoRepairRounds,omitempty"`
}

type ProfileSpec struct {
	Timeout   string       `yaml:"timeout,omitempty"`
	Scope     string       `yaml:"scope,omitempty"`
	Phase     report.Phase `yaml:"phase,omitempty"`
	Analyzers []string     `yaml:"analyzers,omitempty"`
	Verifiers []string     `yaml:"verifiers,omitempty"`
}

// ArchitectureMap models .invar/architecture.yaml.
type ArchitectureMap struct {
	APIVersion string           `yaml:"apiVersion"`
	Kind       string           `yaml:"kind"`
	Metadata   Metadata         `yaml:"metadata"`
	Spec       ArchitectureSpec `yaml:"spec"`
}

type ArchitectureSpec struct {
	GlobalInvariants     GlobalInvariants     `yaml:"globalInvariants"`
	ExternalDependencies ExternalDependencies `yaml:"externalDependencies,omitempty"`
	SDKConfinement       []ConfinedDepRule    `yaml:"sdkConfinement,omitempty"`
	ArchetypeBindings    []ArchetypeBinding   `yaml:"archetypeBindings,omitempty"`
	Components           []ComponentSpec      `yaml:"components,omitempty"`
	IsolationGroups      []IsolationGroup     `yaml:"isolationGroups,omitempty"`
}

type GlobalInvariants struct {
	NoDependencyCycles       bool             `yaml:"noDependencyCycles,omitempty"`
	RequireFullUnitOwnership bool             `yaml:"requireFullUnitOwnership,omitempty"`
	RequireDirectDepRegistry bool             `yaml:"requireDirectDepRegistry,omitempty"`
	CompositionRoots         []string         `yaml:"compositionRoots,omitempty"`
	ClaimedPaths             []string         `yaml:"claimedPaths,omitempty"`
	UnclaimedExemptPaths     []string         `yaml:"unclaimedExemptPaths,omitempty"`
	PublicUnits              *PublicUnitsRule `yaml:"publicUnits,omitempty"`
}

type PublicUnitsRule struct {
	Paths         []string `yaml:"paths"`
	ForbidImports []string `yaml:"forbidImports"`
}

type ExternalDependencies struct {
	FoundationalAllowlist []string          `yaml:"foundationalAllowlist,omitempty"`
	AllowedAnywhere       []string          `yaml:"allowedAnywhere,omitempty"`
	Confined              []ConfinedDepRule `yaml:"confined,omitempty"`
}

type ConfinedDepRule struct {
	ID          string   `yaml:"id"`
	Packages    []string `yaml:"packages"`
	AllowIn     []string `yaml:"allowIn"`
	Mode        string   `yaml:"mode,omitempty"` // direct | transitive
	Rationale   string   `yaml:"rationale,omitempty"`
	Remediation string   `yaml:"remediation,omitempty"`
}

type ArchetypeBinding struct {
	ID   string         `yaml:"id,omitempty"`
	Uses string         `yaml:"uses"`
	With map[string]any `yaml:"with,omitempty"`
}

type ComponentSpec struct {
	Name           string              `yaml:"name"`
	Root           string              `yaml:"root"`
	ComposedBy     []string            `yaml:"composedBy,omitempty"`
	Pattern        string              `yaml:"pattern,omitempty"` // hexagonal | layered | flat
	ForbidExternal []string            `yaml:"forbidExternal,omitempty"`
	AllowExternal  []string            `yaml:"allowExternal,omitempty"`
	Rings          map[string]RingSpec `yaml:"rings,omitempty"`
}

// FormalSpec opts a component ring into a formal verification engine.
type FormalSpec struct {
	Engine string `yaml:"engine"`
}

type RingSpec struct {
	Paths                          []string    `yaml:"paths"`
	ExcludePaths                   []string    `yaml:"excludePaths,omitempty"`
	Purity                         string      `yaml:"purity,omitempty"` // stdlib-only | foundational-only | unrestricted
	AllowRings                     []string    `yaml:"allowRings,omitempty"`
	AllowExternal                  []string    `yaml:"allowExternal,omitempty"`
	ForbidExternal                 []string    `yaml:"forbidExternal,omitempty"`
	IsolateSiblings                bool        `yaml:"isolateSiblings,omitempty"`
	RequireReachableFromComposedBy bool        `yaml:"requireReachableFromComposedBy,omitempty"`
	Formal                         *FormalSpec `yaml:"formal,omitempty"`
}

type IsolationGroup struct {
	ID             string   `yaml:"id"`
	Peers          []string `yaml:"peers"`
	ConvergeOnlyIn []string `yaml:"convergeOnlyIn,omitempty"`
	Rationale      string   `yaml:"rationale,omitempty"`
	Remediation    string   `yaml:"remediation,omitempty"`
}

// PolicyBundle models .invar/policies/*.yaml.
type PolicyBundle struct {
	APIVersion string     `yaml:"apiVersion"`
	Kind       string     `yaml:"kind"`
	Metadata   Metadata   `yaml:"metadata"`
	Spec       PolicySpec `yaml:"spec"`
}

type PolicySpec struct {
	Rules []PolicyRule `yaml:"rules"`
}

type PolicyRule struct {
	ID          string            `yaml:"id"`
	Title       string            `yaml:"title"`
	Severity    string            `yaml:"severity,omitempty"`
	Status      string            `yaml:"status,omitempty"` // candidate | shadow | approved | active | deprecated | rejected
	Phase       report.Phase      `yaml:"phase,omitempty"`
	Analyzer    string            `yaml:"analyzer"`
	Match       RuleMatch         `yaml:"match,omitempty"`
	Params      map[string]any    `yaml:"params,omitempty"`
	Rationale   string            `yaml:"rationale,omitempty"`
	Remediation string            `yaml:"remediation,omitempty"`
	Examples    map[string]string `yaml:"examples,omitempty"`
}

type RuleMatch struct {
	Paths        []string `yaml:"paths,omitempty"`
	ExcludePaths []string `yaml:"excludePaths,omitempty"`
	Functions    []string `yaml:"functions,omitempty"`
}

// PatternPack models pack.yaml inside built-in packs/, ~/.invar/packs/, or .invar/packs/.
type PatternPack struct {
	Origin     string            `yaml:"-" json:"origin,omitempty"`
	APIVersion string            `yaml:"apiVersion" json:"apiVersion"`
	Kind       string            `yaml:"kind" json:"kind"`
	Metadata   Metadata          `yaml:"metadata" json:"metadata"`
	Spec       PatternPackSpec   `yaml:"spec" json:"spec"`
	Tier       string            `yaml:"-" json:"tier,omitempty"`
	SourceDir  string            `yaml:"-" json:"-"`
	CardBody   string            `yaml:"-" json:"-"`
	References map[string]string `yaml:"-" json:"-"`
}

type PatternPackSpec struct {
	Params           map[string]ParamSchema `yaml:"params,omitempty" json:"params,omitempty"`
	DecisionContract *DecisionContractSpec  `yaml:"decisionContract,omitempty" json:"decisionContract,omitempty"`
	References       []PackReferenceSpec    `yaml:"references,omitempty" json:"references,omitempty"`
	Scaffold         *PackScaffoldSpec      `yaml:"scaffold,omitempty" json:"scaffold,omitempty"`
	Invariants       []PackInvariant        `yaml:"invariants,omitempty" json:"invariants,omitempty"`
	Verifiers        []PackVerifier         `yaml:"verifiers,omitempty" json:"verifiers,omitempty"`
}

// DecisionContractSpec captures pre-scaffold architectural selection criteria and required facts.
type DecisionContractSpec struct {
	Summary        string               `yaml:"summary,omitempty" json:"summary,omitempty"`
	RequiredFacts  []RequiredFactSpec   `yaml:"requiredFacts,omitempty" json:"requiredFacts,omitempty"`
	SelectionTable []SelectionEntrySpec `yaml:"selectionTable,omitempty" json:"selectionTable,omitempty"`
}

type RequiredFactSpec struct {
	ID             string   `yaml:"id" json:"id"`
	AskWhenMissing string   `yaml:"askWhenMissing" json:"askWhenMissing"`
	Purpose        string   `yaml:"purpose,omitempty" json:"purpose,omitempty"`
	Default        string   `yaml:"default,omitempty" json:"default,omitempty"`
	Options        []string `yaml:"options,omitempty" json:"options,omitempty"`
}

type SelectionEntrySpec struct {
	Condition string `yaml:"condition" json:"condition"`
	Variant   string `yaml:"variant" json:"variant"`
	Notes     string `yaml:"notes,omitempty" json:"notes,omitempty"`
}

// PackReferenceSpec indexes an on-demand reference/playbook inside a PatternPack.
type PackReferenceSpec struct {
	ID         string `yaml:"id" json:"id"`
	Title      string `yaml:"title" json:"title"`
	WhenToRead string `yaml:"whenToRead" json:"whenToRead"`
	File       string `yaml:"file,omitempty" json:"file,omitempty"`
	Body       string `yaml:"body,omitempty" json:"-"`
}

type ParamSchema struct {
	Reserved  []string            `yaml:"reserved,omitempty" json:"reserved,omitempty"`
	Pattern   string              `yaml:"pattern,omitempty" json:"pattern,omitempty"`
	GoModules map[string][]string `yaml:"goModules,omitempty" json:"goModules,omitempty"`
	Type      string              `yaml:"type" json:"type"`
	Required  bool                `yaml:"required,omitempty" json:"required,omitempty"`
	Default   any                 `yaml:"default,omitempty" json:"default,omitempty"`
}

type PackVariantSpec struct {
	RequiresExternalModules bool     `yaml:"requiresExternalModules,omitempty" json:"requiresExternalModules,omitempty"`
	ProtectedPaths          []string `yaml:"protectedPaths,omitempty" json:"protectedPaths,omitempty"`
	WiringSteps             []string `yaml:"wiringSteps,omitempty" json:"wiringSteps,omitempty"`
	Name                    string   `yaml:"name" json:"name"`
	Summary                 string   `yaml:"summary" json:"summary"`
	WhenToUse               string   `yaml:"whenToUse,omitempty" json:"whenToUse,omitempty"`
}

// VariantSpec returns the optional overrides for a resolved variant.
func (s *PackScaffoldSpec) VariantSpec(name string) PackVariantSpec {
	for _, v := range s.Variants {
		if v.Name == name {
			return v
		}
	}
	return PackVariantSpec{}
}

type PackActionSpec struct {
	Name      string `yaml:"name" json:"name"`
	Summary   string `yaml:"summary" json:"summary"`
	WhenToUse string `yaml:"whenToUse,omitempty" json:"whenToUse,omitempty"`
}

type PackScaffoldSpec struct {
	RequiredContent         map[string]string      `yaml:"requiredContent,omitempty" json:"requiredContent,omitempty"`
	RequiredFiles           []string               `yaml:"requiredFiles,omitempty" json:"requiredFiles,omitempty"`
	DefaultVariant          string                 `yaml:"defaultVariant,omitempty" json:"defaultVariant,omitempty"`
	DefaultAction           string                 `yaml:"defaultAction,omitempty" json:"defaultAction,omitempty"`
	RequiresExternalModules bool                   `yaml:"requiresExternalModules,omitempty" json:"requiresExternalModules,omitempty"`
	Variants                []PackVariantSpec      `yaml:"variants,omitempty" json:"variants,omitempty"`
	Actions                 []PackActionSpec       `yaml:"actions,omitempty" json:"actions,omitempty"`
	Params                  map[string]ParamSchema `yaml:"params,omitempty" json:"params,omitempty"`
	Outputs                 []ScaffoldOutput       `yaml:"outputs" json:"outputs"`
	WiringPatches           []WiringPatchSpec      `yaml:"wiringPatches,omitempty" json:"wiringPatches,omitempty"`
	EditableSlots           []EditableSlotSpec     `yaml:"editableSlots,omitempty" json:"editableSlots,omitempty"`
	ProtectedPlumbing       *ProtectedPlumbingSpec `yaml:"protectedPlumbing,omitempty" json:"protectedPlumbing,omitempty"`
	WiringContract          *WiringContractSpec    `yaml:"wiringContract,omitempty" json:"wiringContract,omitempty"`
	NextSteps               []string               `yaml:"nextSteps,omitempty" json:"nextSteps,omitempty"`
}

// WiringPatchSpec declares an idempotent marker-anchored insertion into a Plumbing wiring file.
type WiringPatchSpec struct {
	Required     bool     `yaml:"required,omitempty" json:"required,omitempty"`
	ID           string   `yaml:"id" json:"id"`
	File         string   `yaml:"file" json:"file"`
	Anchor       string   `yaml:"anchor" json:"anchor"`
	Template     string   `yaml:"template,omitempty" json:"template,omitempty"`
	Content      string   `yaml:"content,omitempty" json:"content,omitempty"`
	DedupKey     string   `yaml:"dedupKey,omitempty" json:"dedupKey,omitempty"`
	FallbackStep string   `yaml:"fallbackStep,omitempty" json:"fallbackStep,omitempty"`
	OnlyVariants []string `yaml:"onlyVariants,omitempty" json:"onlyVariants,omitempty"`
	OnlyActions  []string `yaml:"onlyActions,omitempty" json:"onlyActions,omitempty"`
}

type ScaffoldOutput struct {
	Template     string   `yaml:"template" json:"template"`
	To           string   `yaml:"to" json:"to"`
	Role         string   `yaml:"role,omitempty" json:"role,omitempty"` // plumbing | wiring | slot
	SkipIfExists bool     `yaml:"skipIfExists,omitempty" json:"skipIfExists,omitempty"`
	OnlyVariants []string `yaml:"onlyVariants,omitempty" json:"onlyVariants,omitempty"`
	OnlyActions  []string `yaml:"onlyActions,omitempty" json:"onlyActions,omitempty"`
}

type EditableSlotSpec struct {
	ID           string   `yaml:"id" json:"id"`
	Path         string   `yaml:"path" json:"path"`
	Symbols      []string `yaml:"symbols,omitempty" json:"symbols,omitempty"`
	Instruction  string   `yaml:"instruction" json:"instruction"`
	OnlyVariants []string `yaml:"onlyVariants,omitempty" json:"onlyVariants,omitempty"`
	OnlyActions  []string `yaml:"onlyActions,omitempty" json:"onlyActions,omitempty"`
}

type ProtectedPlumbingSpec struct {
	Paths  []string `yaml:"paths" json:"paths"`
	Policy string   `yaml:"policy,omitempty" json:"policy,omitempty"`
}

type WiringContractSpec struct {
	Steps       []string            `yaml:"steps" json:"steps"`
	ActionSteps map[string][]string `yaml:"actionSteps,omitempty" json:"actionSteps,omitempty"`
}

type PackInvariant struct {
	ID                 string            `yaml:"id"`
	Kind               string            `yaml:"kind"` // archetype.companion-files | archetype.forbid-files | arch.reachability | go.struct-tags | go.comment-marker | go.forbidden-import
	Severity           string            `yaml:"severity,omitempty"`
	Phase              report.Phase      `yaml:"phase,omitempty"`
	ForEach            *CompanionForEach `yaml:"forEach,omitempty"`
	RequireFiles       []string          `yaml:"requireFiles,omitempty"`
	Globs              []string          `yaml:"globs,omitempty"`
	Match              *RuleMatch        `yaml:"match,omitempty"`
	ForbidTags         []string          `yaml:"forbidTags,omitempty"`
	RequireTags        []string          `yaml:"requireTags,omitempty"`
	RequireMarkerRegex string            `yaml:"requireMarkerRegex,omitempty"`
	Targets            []string          `yaml:"targets,omitempty"`
	ReachableFrom      any               `yaml:"reachableFrom,omitempty"`
	Params             map[string]any    `yaml:"params,omitempty"`
	Rationale          string            `yaml:"rationale,omitempty"`
	Remediation        string            `yaml:"remediation,omitempty"`
}

type CompanionForEach struct {
	Glob         string   `yaml:"glob"`
	ExcludeNames []string `yaml:"excludeNames,omitempty"`
}

type PackVerifier struct {
	ID       string   `yaml:"id"`
	Profiles []string `yaml:"profiles"`
	Command  []string `yaml:"command"`
	Timeout  string   `yaml:"timeout,omitempty"`
}

// ConventionCard models soft+hard unified coding convention cards and progressive playbooks.
type ConventionCard struct {
	sourceFile string             // Diagnostic location only. Never part of the wire contract.
	APIVersion string             `yaml:"apiVersion" json:"apiVersion"`
	Kind       string             `yaml:"kind" json:"kind"`
	Metadata   Metadata           `yaml:"metadata" json:"metadata"`
	Spec       ConventionCardSpec `yaml:"spec" json:"spec"`
	Tier       string             `yaml:"-" json:"tier,omitempty"`
	Builtin    bool               `yaml:"-" json:"builtin,omitempty"`
}

type ConventionCardSpec struct {
	Triggers  CardTriggers       `yaml:"triggers,omitempty" json:"triggers,omitempty"`
	Playbooks []CardPlaybookSpec `yaml:"playbooks,omitempty" json:"playbooks,omitempty"`
	Rules     []ConventionRule   `yaml:"rules" json:"rules"`
}

// CardPlaybookSpec defines an on-demand architectural deep-dive section attached to a ConventionCard.
type CardPlaybookSpec struct {
	Asset      *KnowledgeAsset `yaml:"asset,omitempty" json:"asset,omitempty"`
	ID         string          `yaml:"id" json:"id"`
	Title      string          `yaml:"title" json:"title"`
	WhenToRead string          `yaml:"whenToRead" json:"whenToRead"`
	File       string          `yaml:"file,omitempty" json:"file,omitempty"`
	Body       string          `yaml:"body,omitempty" json:"-"`
}

type CardTriggers struct {
	Paths   []string `yaml:"paths,omitempty"`
	Imports []string `yaml:"imports,omitempty"`
}

type ConventionRule struct {
	ID          string               `yaml:"id"`
	Level       string               `yaml:"level"` // mandatory | recommended | reference
	Summary     string               `yaml:"summary"`
	Remediation string               `yaml:"remediation,omitempty"`
	GoodExample string               `yaml:"goodExample,omitempty"`
	BadExample  string               `yaml:"badExample,omitempty"`
	Check       *ConventionRuleCheck `yaml:"check,omitempty"`
}

type ConventionRuleCheck struct {
	Analyzer string         `yaml:"analyzer"`
	Phase    report.Phase   `yaml:"phase,omitempty"`
	Match    RuleMatch      `yaml:"match,omitempty"`
	Params   map[string]any `yaml:"params,omitempty"`
}

// FeatureMap models .invar/features.yaml.
type FeatureMap struct {
	APIVersion string         `yaml:"apiVersion"`
	Kind       string         `yaml:"kind"`
	Metadata   Metadata       `yaml:"metadata"`
	Spec       FeatureMapSpec `yaml:"spec"`
}

type FeatureMapSpec struct {
	Features []FeatureEntry `yaml:"features"`
}

type FeatureEntry struct {
	ID          string            `yaml:"id"`
	Title       string            `yaml:"title"`
	Owners      []string          `yaml:"owners"`
	Entrypoints []string          `yaml:"entrypoints,omitempty"`
	Verifiers   []FeatureVerifier `yaml:"verifiers,omitempty"`
	Guidance    string            `yaml:"guidance,omitempty"`
}

type FeatureVerifier struct {
	Profile   string   `yaml:"profile"`
	Command   []string `yaml:"command"`
	Timeout   string   `yaml:"timeout,omitempty"`
	Artifacts []string `yaml:"artifacts,omitempty"`
}

// ExceptionList models .invar/exceptions.yaml.
type ExceptionList struct {
	APIVersion string        `yaml:"apiVersion"`
	Kind       string        `yaml:"kind"`
	Metadata   Metadata      `yaml:"metadata,omitempty"`
	Spec       ExceptionSpec `yaml:"spec"`
}

type ExceptionSpec struct {
	Exceptions []ExceptionEntry `yaml:"exceptions"`
}

type ExceptionEntry struct {
	ID            string `yaml:"id"`
	RuleID        string `yaml:"ruleId"`
	Path          string `yaml:"path,omitempty"`
	Fingerprint   string `yaml:"fingerprint,omitempty"`
	ApprovedBy    string `yaml:"approvedBy"`
	Reason        string `yaml:"reason"`
	ExpiresAt     string `yaml:"expiresAt"` // Mandatory RFC3339 timestamp
	TrackingIssue string `yaml:"trackingIssue,omitempty"`
}

// Baseline models .invar/baseline.json.
type Baseline struct {
	SchemaVersion string          `json:"schemaVersion"`
	GeneratedAt   string          `json:"generatedAt"`
	Entries       []BaselineEntry `json:"entries"`
}

type BaselineEntry struct {
	RuleID      string `json:"ruleId"`
	Path        string `json:"path,omitempty"`
	Fingerprint string `json:"fingerprint"`
}

// CompiledBundle holds all validated, digest-pinned governance contracts for a run.
type CompiledBundle struct {
	ExplicitVerification bool
	ExplicitDependencies bool
	Dependencies         []LockedDependency
	Config               Config
	Architecture         ArchitectureMap
	Policies             []PolicyBundle
	Features             *FeatureMap
	Exceptions           []ExceptionEntry
	ActiveExceptions     []ExceptionEntry
	ExpiredExceptions    []ExceptionEntry
	BaselineSet          map[string]struct{}
	Packs                map[string]*PatternPack
	Cards                []ConventionCard
	ArchitectureDigest   string
	PacksDigest          string
	PolicyDigest         string
}
