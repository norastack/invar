// Package report defines the v1alpha1 public diagnostic, architectural diff,
// scaffold output, and cryptographic evidence report protocol for Invar.
//
// Architectural Invariant (INV-SELF-001): pkg/report imports ONLY the Go standard library.
package report

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

const SchemaVersionV1Alpha1 = "invar.dev/v1alpha1"

// Exit codes enforced across all CLI, Hook, and CI gates (Fail-Closed).
const (
	ExitPass       = 0
	ExitViolation  = 1
	ExitIncomplete = 2
	ExitTimeout    = 3
)

// Status summarizes the final run verdict.
type Status string

const (
	StatusPass       Status = "PASS"
	StatusFail       Status = "FAIL"
	StatusIncomplete Status = "INCOMPLETE"
	// StatusSkip is valid only on individual VerificationResult entries, never as top-level Report.Status.
	StatusSkip Status = "SKIP"
)

// Phase classifies when an invariant is enforced in the T0-T3 workflow.
type Phase string

const (
	PhasePreWrite   Phase = "pre-write"
	PhasePerEdit    Phase = "per-edit"
	PhaseCompletion Phase = "completion"
)

// Severity defines whether a finding blocks the gate ("error") or warns ("warn").
const (
	SeverityError = "error"
	SeverityWarn  = "warn"
)

// EvidenceKind records how a diagnostic or verification result was produced.
const (
	EvidenceDeterministicStatic = "deterministic_static"
	EvidenceRuntimeExecution    = "runtime_execution"
)

// Digests holds SHA-256 content digests binding workspace state, active contracts,
// and the resulting verification evidence (e.g. for Nora TeamTask.VerificationDigest).
type Digests struct {
	Dependencies       string   `json:"dependencies,omitempty"`
	Providers          []string `json:"providers,omitempty"`
	InvarVersion       string   `json:"invarVersion"`
	WorkspaceSnapshot  string   `json:"workspaceSnapshot"`
	ArchitectureDigest string   `json:"architectureDigest"`
	PacksDigest        string   `json:"packsDigest,omitempty"`
	PolicyDigest       string   `json:"policyDigest"`
	TrustedPolicyRef   string   `json:"trustedPolicyRef,omitempty"`
	ToolchainDigest    string   `json:"toolchainDigest,omitempty"`
	EvidenceDigest     string   `json:"evidenceDigest"`
}

// Summary aggregates execution counts and wall-clock latency.
type Summary struct {
	UnitsAnalyzed    int   `json:"unitsAnalyzed"`
	RulesEvaluated   int   `json:"rulesEvaluated"`
	Errors           int   `json:"errors"`
	Warnings         int   `json:"warnings"`
	Baselined        int   `json:"baselined"`
	VerifiersPassed  int   `json:"verifiersPassed"`
	VerifiersFailed  int   `json:"verifiersFailed"`
	VerifiersSkipped int   `json:"verifiersSkipped,omitempty"`
	DurationMs       int64 `json:"durationMs"`
}

// Diagnostic represents one actionable architectural or semantic finding.
type Diagnostic struct {
	RuleID       string `json:"ruleId"`
	Severity     string `json:"severity"`
	Phase        Phase  `json:"phase,omitempty"`
	EvidenceKind string `json:"evidenceKind"`
	Language     string `json:"language,omitempty"`
	Component    string `json:"component,omitempty"`
	Unit         string `json:"unit,omitempty"`
	Path         string `json:"path,omitempty"`
	Line         int    `json:"line,omitempty"`
	Column       int    `json:"column,omitempty"`
	Symbol       string `json:"symbol,omitempty"`
	Message      string `json:"message"`
	Rationale    string `json:"rationale,omitempty"`
	Remediation  string `json:"remediation,omitempty"`
	Fingerprint  string `json:"fingerprint"`
	Baselined    bool   `json:"baselined,omitempty"`
}

// ComputeFingerprint generates a line-number-resilient SHA-256 fingerprint for a finding.
func ComputeFingerprint(ruleID, unit, relPath, symbol string) string {
	sum := sha256.Sum256([]byte(ruleID + "\x00" + unit + "\x00" + relPath + "\x00" + symbol))
	return "sha256:" + hex.EncodeToString(sum[:16])
}

// EnsureFingerprint populates d.Fingerprint if empty.
func (d *Diagnostic) EnsureFingerprint() {
	if d.Fingerprint == "" {
		d.Fingerprint = ComputeFingerprint(d.RuleID, d.Unit, d.Path, d.Symbol)
	}
	if d.EvidenceKind == "" {
		d.EvidenceKind = EvidenceDeterministicStatic
	}
	if d.Severity == "" {
		d.Severity = SeverityError
	}
}

// VerificationMetrics holds optional quantitative counts emitted by formal or behavioral verifiers.
// Pointer fields distinguish a parsed zero from an unavailable/unparseable metric (omitted in JSON).
type VerificationMetrics struct {
	TheoremsProved    *int `json:"theoremsProved,omitempty"`
	DifferentialCases *int `json:"differentialCases,omitempty"`
	TrustedCount      *int `json:"trustedCount,omitempty"`
}

// VerificationResult captures the outcome of one behavioral or formal verifier.
type VerificationResult struct {
	VerifierID string               `json:"verifierId"`
	FeatureID  string               `json:"featureId,omitempty"`
	Status     Status               `json:"status"`
	ProofKind  string               `json:"proofKind,omitempty"`
	Targets    []string             `json:"targets,omitempty"`
	Command    string               `json:"command,omitempty"`
	Output     string               `json:"output,omitempty"`
	Metrics    *VerificationMetrics `json:"metrics,omitempty"`
	Artifacts  []string             `json:"artifacts,omitempty"`
	DurationMs int64                `json:"durationMs"`
}

// ArchChange represents one structural delta between base and working .invar/ contracts.
type ArchChange struct {
	Action   string `json:"action"`   // added | removed | modified | unchanged
	Category string `json:"category"` // component | external_dependency | archetype_binding | isolation_group | exception
	Subject  string `json:"subject"`
	Detail   string `json:"detail,omitempty"`
}

// ArchDiffReport summarizes architectural contract changes for human/Feishu CODEOWNERS review.
type ArchDiffReport struct {
	SchemaVersion   string       `json:"schemaVersion,omitempty"`
	Kind            string       `json:"kind,omitempty"`
	BaseRef         string       `json:"baseRef,omitempty"`
	HasChanges      bool         `json:"hasChanges"`
	RiskLevel       string       `json:"riskLevel,omitempty"` // none | low | medium | high
	Changes         []ArchChange `json:"changes,omitempty"`
	MarkdownSummary string       `json:"markdownSummary,omitempty"`
}

// SlotInstruction describes one fill-in-the-blank slot returned by invar new / invar_new.
type SlotInstruction struct {
	ID          string   `json:"id"`
	Path        string   `json:"path"`
	Symbols     []string `json:"symbols,omitempty"`
	Instruction string   `json:"instruction"`
}

// ScaffoldResult is the structured output of invar new <pack>.
type ScaffoldResult struct {
	PlanDigest        string            `json:"planDigest,omitempty"`
	Origin            string            `json:"origin,omitempty"`
	Outputs           map[string]string `json:"outputs,omitempty"`
	Registrations     []string          `json:"registrations,omitempty"`
	Pack              string            `json:"pack"`
	Variant           string            `json:"variant,omitempty"`
	Action            string            `json:"action,omitempty"`
	DryRun            bool              `json:"dryRun,omitempty"`
	CreatedFiles      []string          `json:"createdFiles"`
	PatchedFiles      []string          `json:"patchedFiles,omitempty"`
	SkippedFiles      []string          `json:"skippedFiles,omitempty"`
	FillSlots         []SlotInstruction `json:"fillSlots,omitempty"`
	ProtectedPlumbing []string          `json:"protectedPlumbing,omitempty"`
	WiringChecklist   []string          `json:"wiringChecklist,omitempty"`
	WiringFallbacks   []string          `json:"wiringFallbacks,omitempty"`
}

// Report is the top-level structured output of invar check and invar verify.
type Report struct {
	SchemaVersion    string               `json:"schemaVersion"`
	RunID            string               `json:"runId"`
	Timestamp        string               `json:"timestamp"`
	Profile          string               `json:"profile"`
	Scope            string               `json:"scope"`
	Status           Status               `json:"status"`
	ExitCode         int                  `json:"exitCode"`
	IncompleteReason string               `json:"incompleteReason,omitempty"`
	Digests          Digests              `json:"digests"`
	Summary          Summary              `json:"summary"`
	ArchDiff         *ArchDiffReport      `json:"archDiff,omitempty"`
	AffectedFeatures []string             `json:"affectedFeatures,omitempty"`
	Diagnostics      []Diagnostic         `json:"diagnostics"`
	Verifications    []VerificationResult `json:"verifications,omitempty"`
}

// Finalize sorts diagnostics deterministically, computes summary counts, status,
// exit code, and seals the canonical EvidenceDigest.
func (r *Report) Finalize(failOnWarn bool, duration time.Duration) {
	if r.SchemaVersion == "" {
		r.SchemaVersion = SchemaVersionV1Alpha1
	}
	if r.Timestamp == "" {
		r.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	if r.Diagnostics == nil {
		r.Diagnostics = []Diagnostic{}
	}
	for i := range r.Diagnostics {
		r.Diagnostics[i].EnsureFingerprint()
	}
	sort.Slice(r.Diagnostics, func(i, j int) bool {
		a, b := r.Diagnostics[i], r.Diagnostics[j]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		if a.RuleID != b.RuleID {
			return a.RuleID < b.RuleID
		}
		return a.Message < b.Message
	})

	var errs, warns, baselined int
	for _, d := range r.Diagnostics {
		if d.Baselined {
			baselined++
			continue
		}
		if d.Severity == SeverityWarn {
			warns++
		} else {
			errs++
		}
	}
	var vPass, vFail, vSkip int
	for _, v := range r.Verifications {
		switch v.Status {
		case StatusPass:
			vPass++
		case StatusSkip:
			vSkip++
		default:
			vFail++
		}
	}
	r.Summary.Errors = errs
	r.Summary.Warnings = warns
	r.Summary.Baselined = baselined
	r.Summary.VerifiersPassed = vPass
	r.Summary.VerifiersFailed = vFail
	r.Summary.VerifiersSkipped = vSkip
	r.Summary.DurationMs = duration.Milliseconds()

	if r.Status == StatusIncomplete {
		if r.ExitCode == 0 {
			r.ExitCode = ExitIncomplete
		}
	} else if errs > 0 || vFail > 0 || (failOnWarn && warns > 0) {
		r.Status = StatusFail
		r.ExitCode = ExitViolation
	} else {
		r.Status = StatusPass
		r.ExitCode = ExitPass
	}

	r.Digests.EvidenceDigest = r.computeEvidenceDigest()
	if r.RunID == "" {
		short := r.Digests.EvidenceDigest
		if len(short) > 13 {
			short = short[7:13]
		}
		r.RunID = fmt.Sprintf("inv_%s_%s", time.Now().UTC().Format("20060102T150405Z"), short)
	}
}

func (r *Report) computeEvidenceDigest() string {
	type canonical struct {
		Status          Status               `json:"status"`
		Profile         string               `json:"profile"`
		Scope           string               `json:"scope"`
		Snapshot        string               `json:"snapshot"`
		ArchDigest      string               `json:"archDigest"`
		PacksDigest     string               `json:"packsDigest"`
		PolicyDigest    string               `json:"policyDigest"`
		TrustedRef      string               `json:"trustedRef"`
		ToolchainDigest string               `json:"toolchainDigest,omitempty"`
		Diagnostics     []Diagnostic         `json:"diagnostics"`
		Verifications   []VerificationResult `json:"verifications"`
	}
	payload, _ := json.Marshal(canonical{
		Status:          r.Status,
		Profile:         r.Profile,
		Scope:           r.Scope,
		Snapshot:        r.Digests.WorkspaceSnapshot,
		ArchDigest:      r.Digests.ArchitectureDigest,
		PacksDigest:     r.Digests.PacksDigest,
		PolicyDigest:    r.Digests.PolicyDigest,
		TrustedRef:      r.Digests.TrustedPolicyRef,
		ToolchainDigest: r.Digests.ToolchainDigest,
		Diagnostics:     r.Diagnostics,
		Verifications:   r.Verifications,
	})
	sum := sha256.Sum256(payload)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// HashBytes returns a canonical "sha256:<hex>" string.
func HashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}
