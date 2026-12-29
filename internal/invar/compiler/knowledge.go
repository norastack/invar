package compiler

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/norastack/invar/internal/invar/fsx"
	"github.com/norastack/invar/pkg/report"
)

// KnowledgeAsset extends a playbook. Its parent card is the concept and the
// playbook's ID, title, applicability and body remain the single source of truth.
type KnowledgeAsset struct {
	Kind             string          `yaml:"kind" json:"kind"`
	Domain           string          `yaml:"domain" json:"domain"`
	Language         string          `yaml:"language,omitempty" json:"language,omitempty"`
	Framework        string          `yaml:"framework,omitempty" json:"framework,omitempty"`
	Runtime          string          `yaml:"runtime,omitempty" json:"runtime,omitempty"`
	Origin           string          `yaml:"origin" json:"origin"`
	Source           string          `yaml:"source" json:"source"`
	Version          string          `yaml:"version" json:"version"`
	Maintainer       string          `yaml:"maintainer" json:"maintainer"`
	Limits           string          `yaml:"limits" json:"limits"`
	Maturity         string          `yaml:"maturity" json:"maturity"`
	Hypothesis       string          `yaml:"hypothesis,omitempty" json:"hypothesis,omitempty"`
	Review           string          `yaml:"review,omitempty" json:"review,omitempty"`
	License          string          `yaml:"license,omitempty" json:"license,omitempty"`
	Regression       string          `yaml:"regression,omitempty" json:"regression,omitempty"`
	DeprecatedReason string          `yaml:"deprecatedReason,omitempty" json:"deprecatedReason,omitempty"`
	Replacement      string          `yaml:"replacement,omitempty" json:"replacement,omitempty"`
	Reference        *AssetReference `yaml:"reference,omitempty" json:"reference,omitempty"`
	Evidence         *AssetEvidence  `yaml:"evidence,omitempty" json:"evidence,omitempty"`
}

type AssetReference struct {
	ID      string `yaml:"id" json:"id"`
	Version string `yaml:"version" json:"version"`
}

type AssetEvidence struct {
	Version     string `yaml:"version" json:"version"`
	BodySHA256  string `yaml:"bodySHA256" json:"bodySHA256"`
	Environment string `yaml:"environment" json:"environment"`
	Command     string `yaml:"command" json:"command"`
	Expected    string `yaml:"expected" json:"expected"`
	Actual      string `yaml:"actual" json:"actual"`
	Status      string `yaml:"status" json:"status"`
}

// File-backed assets may not reference absolute paths, sibling cards or files
// outside the card directory through symlinks. Never execute a body or command.
func readAssetBody(src fsx.FS, dir, file string) ([]byte, error) {
	if !validRelative(file) {
		return nil, fmt.Errorf("expected a relative asset file, got %q", file)
	}
	if disk, ok := src.(*fsx.OsFS); ok {
		root, err := os.OpenRoot(filepath.Join(disk.Root(), filepath.FromSlash(dir)))
		if err != nil {
			return nil, err
		}
		defer root.Close()
		return root.ReadFile(filepath.FromSlash(file))
	}
	return src.ReadFile(filepath.ToSlash(filepath.Join(dir, file)))
}

func (c ConventionCard) hasAssets() bool {
	return slices.ContainsFunc(c.Spec.Playbooks, func(p CardPlaybookSpec) bool { return p.Asset != nil })
}

// ValidateKnowledge checks references within a single concept so a repo override
// cannot silently borrow an asset from another tier. Old playbooks need no fields.
func (c ConventionCard) ValidateKnowledge() error {
	for i, p := range c.Spec.Playbooks {
		a := p.Asset
		if a == nil {
			continue
		}
		for j, other := range c.Spec.Playbooks {
			if i != j && strings.EqualFold(p.ID, other.ID) {
				return fmt.Errorf("duplicate playbook %q", p.ID)
			}
		}
		if err := a.validate(p); err != nil {
			return fmt.Errorf("asset %q: %w", p.ID, err)
		}
	}
	for _, p := range c.Spec.Playbooks {
		a := p.Asset
		if a == nil || a.Reference == nil {
			continue
		}
		ref := a.Reference
		var target *KnowledgeAsset
		for _, other := range c.Spec.Playbooks {
			if strings.EqualFold(other.ID, ref.ID) {
				target = other.Asset
				break
			}
		}
		if a.Kind != "Demo" || target == nil || target.Kind != "Reference" || target.Version != ref.Version {
			return fmt.Errorf("asset %q: expected a Demo pointing to Reference %s@%s on this card", p.ID, ref.ID, ref.Version)
		}
		if a.Maturity != "Deprecated" && target.Maturity == "Deprecated" {
			return fmt.Errorf("asset %q: Reference %s@%s is Deprecated", p.ID, ref.ID, ref.Version)
		}
	}
	return nil
}

func (a KnowledgeAsset) validate(p CardPlaybookSpec) error {
	if !present(p.ID, p.Title, p.WhenToRead, p.Body, a.Domain, a.Source, a.Version, a.Maintainer, a.Limits) {
		return fmt.Errorf("require id, title, whenToRead, body, domain, source, version, maintainer and limits")
	}
	if a.Origin != "original" && a.Origin != "third-party" {
		return fmt.Errorf("origin must be original or third-party")
	}
	switch a.Kind {
	case "Reference":
	case "Demo":
		if !present(a.Language, a.Runtime) || a.Reference == nil {
			return fmt.Errorf("Demo requires language, runtime and a versioned reference")
		}
	default:
		return fmt.Errorf("kind must be Reference or Demo")
	}
	switch a.Maturity {
	case "Candidate":
		if !present(a.Hypothesis) {
			return fmt.Errorf("Candidate requires hypothesis")
		}
	case "Reviewed", "Validated", "Reusable":
		if !present(a.Review, a.License) {
			return fmt.Errorf("review and license are required")
		}
		if a.Maturity != "Reviewed" && (a.Evidence == nil || a.Evidence.Status != "PASS") {
			return fmt.Errorf("PASS evidence required for %s", a.Maturity)
		}
		if a.Maturity == "Reusable" && !present(a.Regression) {
			return fmt.Errorf("Reusable requires regression")
		}
	case "Deprecated":
		if !present(a.DeprecatedReason, a.Replacement) {
			return fmt.Errorf("Deprecated requires deprecatedReason and replacement")
		}
	default:
		return fmt.Errorf("unknown maturity %q", a.Maturity)
	}
	if e := a.Evidence; e != nil {
		if e.Version != a.Version || !present(e.Environment, e.Command, e.Expected, e.Actual) || (e.Status != "PASS" && e.Status != "FAIL") {
			return fmt.Errorf("incomplete or wrong-version evidence for %s", a.Version)
		}
		if e.BodySHA256 != report.HashBytes([]byte(p.Body)) {
			return fmt.Errorf("evidence bodySHA256 differs from asset body")
		}
	}
	return nil
}

func present(values ...string) bool {
	for _, s := range values {
		if strings.TrimSpace(s) == "" {
			return false
		}
	}
	return true
}
