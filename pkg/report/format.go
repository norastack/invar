package report

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// Write renders the report into w using the requested format ("text", "json", or "sarif").
func Write(w io.Writer, r *Report, format string) error {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "text":
		_, err := io.WriteString(w, FormatText(r))
		return err
	case "json":
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(r)
	case "sarif":
		return writeSARIF(w, r)
	default:
		return fmt.Errorf("unsupported output format %q (expected text, json, or sarif)", format)
	}
}

// FormatText renders an Agent-friendly, high-signal diagnostic card view.
func FormatText(r *Report) string {
	var b bytes.Buffer
	fmt.Fprintf(&b, "Invar [%s] profile=%s scope=%s (%dms)\n", r.Status, r.Profile, r.Scope, r.Summary.DurationMs)
	if r.IncompleteReason != "" {
		fmt.Fprintf(&b, "  Incomplete Reason: %s\n", r.IncompleteReason)
	}

	activeCount := 0
	for _, d := range r.Diagnostics {
		if d.Baselined {
			continue
		}
		activeCount++
		loc := d.Path
		if loc == "" {
			loc = d.Unit
		}
		if d.Line > 0 {
			if d.Column > 0 {
				loc = fmt.Sprintf("%s:%d:%d", loc, d.Line, d.Column)
			} else {
				loc = fmt.Sprintf("%s:%d", loc, d.Line)
			}
		}
		fmt.Fprintf(&b, "\n[%s] %s (%s) at %s\n", strings.ToUpper(d.Severity), d.RuleID, nonEmpty(string(d.Phase), "check"), loc)
		fmt.Fprintf(&b, "  Problem:     %s\n", d.Message)
		if d.Rationale != "" {
			fmt.Fprintf(&b, "  Why:         %s\n", d.Rationale)
		}
		if d.Remediation != "" {
			fmt.Fprintf(&b, "  How to fix:  %s\n", d.Remediation)
		}
	}

	if len(r.Verifications) > 0 {
		fmt.Fprintf(&b, "\nVerifications:\n")
		for _, v := range r.Verifications {
			feat := ""
			if v.FeatureID != "" {
				feat = " [" + v.FeatureID + "]"
			}
			fmt.Fprintf(&b, "  - [%s] %s%s (%dms)\n", v.Status, v.VerifierID, feat, v.DurationMs)
			if v.Status != StatusPass && v.Output != "" {
				for _, line := range strings.Split(strings.TrimSpace(v.Output), "\n") {
					fmt.Fprintf(&b, "      %s\n", line)
				}
			}
		}
	}

	if r.Summary.VerifiersSkipped > 0 {
		fmt.Fprintf(&b, "\nSummary: units=%d errors=%d warnings=%d baselined=%d skipped=%d evidence=%s\n",
			r.Summary.UnitsAnalyzed, r.Summary.Errors, r.Summary.Warnings, r.Summary.Baselined, r.Summary.VerifiersSkipped, r.Digests.EvidenceDigest)
	} else {
		fmt.Fprintf(&b, "\nSummary: units=%d errors=%d warnings=%d baselined=%d evidence=%s\n",
			r.Summary.UnitsAnalyzed, r.Summary.Errors, r.Summary.Warnings, r.Summary.Baselined, r.Digests.EvidenceDigest)
	}
	if activeCount == 0 && r.Status == StatusPass {
		fmt.Fprintf(&b, "Architecture holds.\n")
	}
	return b.String()
}

func writeSARIF(w io.Writer, r *Report) error {
	type sarifLocation struct {
		PhysicalLocation map[string]any `json:"physicalLocation"`
	}
	type sarifResult struct {
		RuleID    string          `json:"ruleId"`
		Level     string          `json:"level"`
		Message   map[string]any  `json:"message"`
		Locations []sarifLocation `json:"locations,omitempty"`
	}
	results := make([]sarifResult, 0, len(r.Diagnostics))
	for _, d := range r.Diagnostics {
		if d.Baselined {
			continue
		}
		lvl := "error"
		if d.Severity == SeverityWarn {
			lvl = "warning"
		}
		msg := d.Message
		if d.Remediation != "" {
			msg += " | Remediation: " + d.Remediation
		}
		res := sarifResult{
			RuleID:  d.RuleID,
			Level:   lvl,
			Message: map[string]any{"text": msg},
		}
		if d.Path != "" {
			region := map[string]any{"startLine": maxInt(d.Line, 1)}
			if d.Column > 0 {
				region["startColumn"] = d.Column
			}
			res.Locations = []sarifLocation{{
				PhysicalLocation: map[string]any{
					"artifactLocation": map[string]any{"uri": d.Path},
					"region":           region,
				},
			}}
		}
		results = append(results, res)
	}
	doc := map[string]any{
		"version": "2.1.0",
		"$schema": "https://json.schemastore.org/sarif-2.1.0.json",
		"runs": []any{
			map[string]any{
				"tool": map[string]any{
					"driver": map[string]any{
						"name":           "invar",
						"version":        r.Digests.InvarVersion,
						"informationUri": "https://github.com/norastack/invar",
					},
				},
				"results": results,
			},
		},
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(doc)
}

func nonEmpty(v, fallback string) string {
	if v != "" {
		return v
	}
	return fallback
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
