package report_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/norastack/invar/pkg/report"
)

func intPtr(v int) *int { return &v }

func TestFinalizeNeutralSkipStatus(t *testing.T) {
	rep := &report.Report{
		Profile: "task",
		Scope:   "diff",
		Verifications: []report.VerificationResult{
			{VerifierID: "go.build-affected", Status: report.StatusPass, DurationMs: 12},
			{VerifierID: "formal.go2lean", Status: report.StatusSkip, Output: "disabled", DurationMs: 0},
		},
	}
	rep.Finalize(false, 25*time.Millisecond)

	if rep.Status != report.StatusPass {
		t.Fatalf("expected StatusPass with PASS+SKIP verifiers, got %s", rep.Status)
	}
	if rep.ExitCode != report.ExitPass {
		t.Fatalf("expected ExitPass (0), got %d", rep.ExitCode)
	}
	if rep.Summary.VerifiersPassed != 1 || rep.Summary.VerifiersFailed != 0 || rep.Summary.VerifiersSkipped != 1 {
		t.Fatalf("unexpected verifier summary counts: %+v", rep.Summary)
	}

	raw, err := json.Marshal(rep)
	if err != nil {
		t.Fatalf("json marshal failed: %v", err)
	}
	if !strings.Contains(string(raw), `"verifiersSkipped":1`) {
		t.Fatalf("expected verifiersSkipped in JSON when > 0, got: %s", string(raw))
	}

	// Top-level Report.Status must NEVER stay StatusSkip.
	repSkipTop := &report.Report{
		Profile: "task",
		Scope:   "diff",
		Status:  report.StatusSkip,
		Verifications: []report.VerificationResult{
			{VerifierID: "formal.go2lean", Status: report.StatusSkip, Output: "disabled"},
		},
	}
	repSkipTop.Finalize(false, 5*time.Millisecond)
	if repSkipTop.Status != report.StatusPass || repSkipTop.ExitCode != report.ExitPass {
		t.Fatalf("top-level report status must never be SKIP, got status=%s exit=%d", repSkipTop.Status, repSkipTop.ExitCode)
	}

	// SKIP + FAIL still fails overall.
	repWithFail := &report.Report{
		Profile: "task",
		Scope:   "diff",
		Verifications: []report.VerificationResult{
			{VerifierID: "formal.go2lean", Status: report.StatusSkip, Output: "no-affected-formal-units"},
			{VerifierID: "go.test-affected", Status: report.StatusFail, Output: "FAIL"},
		},
	}
	repWithFail.Finalize(false, 5*time.Millisecond)
	if repWithFail.Status != report.StatusFail || repWithFail.ExitCode != report.ExitViolation {
		t.Fatalf("expected StatusFail on SKIP+FAIL, got status=%s exit=%d", repWithFail.Status, repWithFail.ExitCode)
	}
	if repWithFail.Summary.VerifiersSkipped != 1 || repWithFail.Summary.VerifiersFailed != 1 {
		t.Fatalf("unexpected summary for SKIP+FAIL: %+v", repWithFail.Summary)
	}
}

func TestReportWithoutSkipAndFormalFieldsOmitsAdditiveJSONKeys(t *testing.T) {
	rep := &report.Report{
		Profile: "task",
		Scope:   "diff",
		Digests: report.Digests{
			InvarVersion:       "v0.1.0",
			WorkspaceSnapshot:  "sha256:snap",
			ArchitectureDigest: "sha256:arch",
			PacksDigest:        "sha256:packs",
			PolicyDigest:       "sha256:policy",
			TrustedPolicyRef:   "origin/main",
		},
		Verifications: []report.VerificationResult{
			{VerifierID: "go.build-affected", Status: report.StatusPass, DurationMs: 42},
		},
	}
	rep.Finalize(false, 50*time.Millisecond)

	const wantGoldenDigest = "sha256:87965078dbef4e0da71a9e217e408740a302ba6c3a142f7567aa529e0d088522"
	if rep.Digests.EvidenceDigest != wantGoldenDigest {
		t.Fatalf("evidenceDigest drifted when unused!\ngot:  %s\nwant: %s", rep.Digests.EvidenceDigest, wantGoldenDigest)
	}

	raw, err := json.Marshal(rep)
	if err != nil {
		t.Fatalf("json marshal failed: %v", err)
	}
	s := string(raw)
	for _, forbidden := range []string{`"verifiersSkipped"`, `"proofKind"`, `"metrics"`, `"artifacts"`, `"toolchainDigest"`} {
		if strings.Contains(s, forbidden) {
			t.Fatalf("expected unused additive field %s to be omitted from JSON, got: %s", forbidden, s)
		}
	}
}

func TestVerificationMetricsAndToolchainDigestSensitivity(t *testing.T) {
	makeReport := func(tcDigest string, metrics *report.VerificationMetrics) *report.Report {
		rep := &report.Report{
			Profile: "ci",
			Scope:   "full",
			Digests: report.Digests{
				WorkspaceSnapshot:  "sha256:snap",
				ArchitectureDigest: "sha256:arch",
				PacksDigest:        "sha256:packs",
				PolicyDigest:       "sha256:policy",
				ToolchainDigest:    tcDigest,
			},
			Verifications: []report.VerificationResult{
				{
					VerifierID: "formal.go2lean",
					Status:     report.StatusPass,
					ProofKind:  "formal",
					Metrics:    metrics,
					Artifacts:  []string{"lean/lake-manifest.json"},
					DurationMs: 100,
				},
			},
		}
		rep.Finalize(false, 100*time.Millisecond)
		return rep
	}

	r1 := makeReport("sha256:tc-v1", &report.VerificationMetrics{
		TrustedCount: intPtr(0),
	})
	r2 := makeReport("sha256:tc-v2", &report.VerificationMetrics{
		TrustedCount: intPtr(0),
	})
	if r1.Digests.EvidenceDigest == r2.Digests.EvidenceDigest {
		t.Fatalf("expected different toolchainDigest to yield different evidenceDigest")
	}

	raw1, err := json.Marshal(r1)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	s1 := string(raw1)
	if !strings.Contains(s1, `"proofKind":"formal"`) ||
		!strings.Contains(s1, `"trustedCount":0`) ||
		!strings.Contains(s1, `"toolchainDigest":"sha256:tc-v1"`) ||
		!strings.Contains(s1, `"artifacts":["lean/lake-manifest.json"]`) {
		t.Fatalf("missing expected formal fields in JSON: %s", s1)
	}
	if strings.Contains(s1, `"theoremsProved"`) || strings.Contains(s1, `"differentialCases"`) {
		t.Fatalf("nil optional metrics should be omitted from JSON: %s", s1)
	}

	r3 := makeReport("sha256:tc-v1", &report.VerificationMetrics{
		TheoremsProved:    intPtr(7),
		DifferentialCases: intPtr(128),
		TrustedCount:      intPtr(3),
	})
	raw3, err := json.Marshal(r3)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	s3 := string(raw3)
	if !strings.Contains(s3, `"theoremsProved":7`) || !strings.Contains(s3, `"differentialCases":128`) || !strings.Contains(s3, `"trustedCount":3`) {
		t.Fatalf("missing populated metrics in JSON: %s", s3)
	}
}

func TestFormatTextIncludesSkipReasonAndCount(t *testing.T) {
	rep := &report.Report{
		Profile: "task",
		Scope:   "diff",
		Verifications: []report.VerificationResult{
			{VerifierID: "formal.go2lean", Status: report.StatusSkip, ProofKind: "formal", Output: "disabled"},
		},
	}
	rep.Finalize(false, 10*time.Millisecond)
	txt := report.FormatText(rep)
	if !strings.Contains(txt, "[SKIP] formal.go2lean") || !strings.Contains(txt, "disabled") {
		t.Fatalf("expected FormatText to render SKIP status and reason, got:\n%s", txt)
	}
	if !strings.Contains(txt, "skipped=1") {
		t.Fatalf("expected FormatText summary to show skipped=1 when > 0, got:\n%s", txt)
	}
}
