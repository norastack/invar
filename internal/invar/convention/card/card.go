// Package card provides 3-tier ConventionCard catalog resolution, smart path + import
// trigger matching, progressive Playbook disclosure, custom card authoring, and card linting.
package card

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path"
	"strings"

	"github.com/norastack/invar/internal/invar/compiler"
	"github.com/norastack/invar/internal/invar/convention/check"
	"github.com/norastack/invar/internal/invar/fsx"
)

// PlaybookIndex exposes lightweight metadata for an on-demand architectural Playbook at T0
// without injecting its full Markdown body into initial context.
type PlaybookIndex struct {
	Asset      *AssetIndex `json:"asset,omitempty"`
	ID         string      `json:"id"`
	Title      string      `json:"title"`
	WhenToRead string      `json:"whenToRead"`
}

// AssetIndex omits evidence, commands and bodies until requested.
type AssetIndex struct {
	Kind      string `json:"kind"`
	Domain    string `json:"domain"`
	Language  string `json:"language,omitempty"`
	Framework string `json:"framework,omitempty"`
	Runtime   string `json:"runtime,omitempty"`
	Version   string `json:"version"`
	Maturity  string `json:"maturity"`
}

func indexAsset(a *compiler.KnowledgeAsset) *AssetIndex {
	if a == nil {
		return nil
	}
	return &AssetIndex{
		Kind: a.Kind, Domain: a.Domain, Language: a.Language, Framework: a.Framework,
		Runtime: a.Runtime, Version: a.Version, Maturity: a.Maturity,
	}
}

// TriggeredSummary represents a matched ConventionCard surfaced by invar_arch_map.
type TriggeredSummary struct {
	Name       string          `json:"name"`
	Tier       string          `json:"tier,omitempty"`
	Title      string          `json:"title"`
	Summary    string          `json:"summary,omitempty"`
	MatchedWhy string          `json:"matchedWhy"`
	HardRules  []string        `json:"hardRules,omitempty"`
	SoftRules  []string        `json:"softRules,omitempty"`
	Playbooks  []PlaybookIndex `json:"playbooks,omitempty"`
}

// ResolveCatalog loads and merges ConventionCards across builtin -> global ($INVAR_HOME / ~/.invar) -> repo (.invar/conventions).
func ResolveCatalog(workDir string, builtin []compiler.ConventionCard) ([]compiler.ConventionCard, error) {
	disk, err := fsx.NewOsFS(workDir)
	if err != nil {
		return nil, err
	}
	cat, err := (compiler.Resolution{Root: disk.Root(), Contracts: disk}).Catalog(context.Background(), compiler.CompileOptions{BuiltinCards: builtin})
	if err != nil {
		return nil, err
	}
	return cat.Cards, nil
}

// MatchCards evaluates targetPaths and importedPackages against each ConventionCard's triggers.
func MatchCards(cards []compiler.ConventionCard, targetPaths, importedPackages []string) []TriggeredSummary {
	var out []TriggeredSummary
	for _, c := range cards {
		var reasons []string
		if len(targetPaths) == 0 && len(importedPackages) == 0 {
			reasons = append(reasons, "workspace-default")
		} else {
			for _, tp := range targetPaths {
				if check.MatchAnyGlob(c.Spec.Triggers.Paths, tp) || check.MatchAnyGlob(c.Spec.Triggers.Paths, tp+"/file.go") {
					reasons = append(reasons, "path:"+tp)
					break
				}
			}
			for _, imp := range importedPackages {
				if check.MatchAnyGlob(c.Spec.Triggers.Imports, imp) {
					reasons = append(reasons, "import:"+imp)
					break
				}
			}
		}
		if len(reasons) == 0 {
			continue
		}
		var hard, soft []string
		for _, r := range c.Spec.Rules {
			if r.Check != nil {
				hard = append(hard, r.ID)
			} else {
				soft = append(soft, r.ID)
			}
		}
		var pbs []PlaybookIndex
		for _, pb := range c.Spec.Playbooks {
			pbs = append(pbs, PlaybookIndex{
				Asset:      indexAsset(pb.Asset),
				ID:         pb.ID,
				Title:      pb.Title,
				WhenToRead: pb.WhenToRead,
			})
		}
		out = append(out, TriggeredSummary{
			Name:       c.Metadata.Name,
			Tier:       nonEmptyTier(c),
			Title:      c.Metadata.Title,
			Summary:    c.Metadata.Summary,
			MatchedWhy: strings.Join(reasons, ", "),
			HardRules:  hard,
			SoftRules:  soft,
			Playbooks:  pbs,
		})
	}
	return out
}

// RenderOverview formats a concise index of all loaded ConventionCards.
func RenderOverview(cards []compiler.ConventionCard) string {
	var b bytes.Buffer
	b.WriteString("# Invar Convention Cards Overview\n\n")
	for _, c := range cards {
		hardCount := 0
		for _, r := range c.Spec.Rules {
			if r.Check != nil {
				hardCount++
			}
		}
		pbSuffix := ""
		if len(c.Spec.Playbooks) > 0 {
			ids := make([]string, 0, len(c.Spec.Playbooks))
			for _, pb := range c.Spec.Playbooks {
				ids = append(ids, pb.ID+assetLabel(pb.Asset))
			}
			pbSuffix = fmt.Sprintf(", playbooks: [%s]", strings.Join(ids, ", "))
		}
		fmt.Fprintf(&b, "- **%s** [%s] — %s (%d rules, %d check bindings%s)\n",
			c.Metadata.Name, nonEmptyTier(c), c.Metadata.Title, len(c.Spec.Rules), hardCount, pbSuffix)
		if c.Metadata.Summary != "" {
			fmt.Fprintf(&b, "  %s\n", c.Metadata.Summary)
		}
	}
	return b.String()
}

func assetLabel(a *compiler.KnowledgeAsset) string {
	if a == nil {
		return ""
	}
	scope := []string{a.Domain}
	for _, value := range []string{a.Language, a.Framework, a.Runtime} {
		if value != "" {
			scope = append(scope, value)
		}
	}
	return fmt.Sprintf("@%s (%s, %s, %s)", a.Version, a.Kind, strings.Join(scope, "/"), a.Maturity)
}

// RenderCard formats a single ConventionCard into Markdown for Agents and humans,
// listing on-demand Playbook indices without dumping full Playbook bodies.
func RenderCard(c compiler.ConventionCard) string {
	var b bytes.Buffer
	fmt.Fprintf(&b, "# %s [%s] — %s\n\n", c.Metadata.Name, nonEmptyTier(c), c.Metadata.Title)
	if c.Metadata.Summary != "" {
		fmt.Fprintf(&b, "%s\n\n", c.Metadata.Summary)
	}
	for _, r := range c.Spec.Rules {
		badge := "GUIDANCE"
		if r.Check != nil {
			badge = fmt.Sprintf("CHECK:%s", r.Check.Analyzer)
		}
		fmt.Fprintf(&b, "## [%s] %s (%s)\n", r.ID, strings.ToUpper(r.Level), badge)
		fmt.Fprintf(&b, "- **Rule**: %s\n", r.Summary)
		if r.Remediation != "" {
			fmt.Fprintf(&b, "- **Remediation**: %s\n", r.Remediation)
		}
		if strings.TrimSpace(r.GoodExample) != "" {
			fmt.Fprintf(&b, "\n```go\n// Good:\n%s```\n", ensureTrailingNewline(r.GoodExample))
		}
		if strings.TrimSpace(r.BadExample) != "" {
			fmt.Fprintf(&b, "\n```go\n// Bad:\n%s```\n", ensureTrailingNewline(r.BadExample))
		}
		b.WriteString("\n")
	}
	if len(c.Spec.Playbooks) > 0 {
		b.WriteString("## On-Demand Architectural Playbooks\n\n")
		for _, pb := range c.Spec.Playbooks {
			fmt.Fprintf(&b, "- **`%s`** — %s\n  - *When to read*: %s\n  - *Expand*: `invar convention %s --playbook %s` (or MCP `invar_convention(topic=%q, playbook=%q)`)\n",
				pb.ID, pb.Title+assetLabel(pb.Asset), pb.WhenToRead, c.Metadata.Name, pb.ID, c.Metadata.Name, pb.ID)
			if pb.Asset != nil {
				fmt.Fprintf(&b, "  - %s · %s · %s\n", pb.Asset.Origin, pb.Asset.Source, pb.Asset.Limits)
			}
		}
		b.WriteString("\n")
	}
	return b.String()
}

// RenderPlaybook returns the full Markdown body of a requested Playbook on a ConventionCard.
func RenderPlaybook(c compiler.ConventionCard, playbookID string) (string, error) {
	var available []string
	for _, pb := range c.Spec.Playbooks {
		available = append(available, pb.ID)
		if strings.EqualFold(pb.ID, playbookID) {
			var b bytes.Buffer
			fmt.Fprintf(&b, "# Playbook: %s / %s — %s\n\n", c.Metadata.Name, pb.ID, pb.Title)
			if pb.WhenToRead != "" {
				fmt.Fprintf(&b, "> **When to apply**: %s\n\n", pb.WhenToRead)
			}
			if a := pb.Asset; a != nil {
				fmt.Fprintf(&b, "%s%s — %s · %s\n\n", pb.ID, assetLabel(a), a.Origin, a.Source)
				if pb.File != "" {
					fmt.Fprintf(&b, "File: %s\n\n", pb.File)
				}
				fmt.Fprintf(&b, "Maintainer: %s · Limits: %s\n\n", a.Maintainer, a.Limits)
				b.WriteString("Knowledge only: explain=available retrieve=available generate=unsupported static=unsupported runtime=not-run\n\n")
				if ref := a.Reference; ref != nil {
					fmt.Fprintf(&b, "Reference: %s@%s\n\n", ref.ID, ref.Version)
				}
				for _, item := range [][2]string{
					{"Hypothesis", a.Hypothesis}, {"Review", a.Review}, {"License", a.License},
					{"Regression", a.Regression}, {"Deprecated", a.DeprecatedReason}, {"Replacement", a.Replacement},
				} {
					if item[1] != "" {
						fmt.Fprintf(&b, "%s: %s\n\n", item[0], item[1])
					}
				}
				if e := a.Evidence; e != nil {
					fmt.Fprintf(&b, "Recorded evidence (%s, %s, %s) · %s\n\nCommand: %s\n\nExpected: %s\n\nActual: %s\n\n",
						e.Status, e.Version, e.Environment, e.BodySHA256, e.Command, e.Expected, e.Actual)
				}
			}
			if pb.Asset != nil && pb.Asset.Kind == "Demo" {
				// Indent every line so Markdown viewers display the source as data.
				b.WriteString("    " + strings.ReplaceAll(pb.Body, "\n", "\n    "))
			} else {
				b.WriteString(strings.TrimSpace(pb.Body))
			}
			b.WriteString("\n")
			return b.String(), nil
		}
	}
	if len(available) == 0 {
		return "", fmt.Errorf("convention card %q does not define any playbooks", c.Metadata.Name)
	}
	return "", fmt.Errorf("unknown playbook %q on card %q (available: %s)", playbookID, c.Metadata.Name, strings.Join(available, ", "))
}

// InitCustomCard scaffolds a starter ConventionCard + companion playbook into .invar/conventions or ~/.invar/conventions.
func InitCustomCard(workDir, cardName string, global, force, dryRun bool) ([]fsx.FileOp, error) {
	cleanName := strings.Trim(strings.TrimSpace(cardName), "/")
	if cleanName == "" {
		return nil, fmt.Errorf("card name must not be empty")
	}
	var rootDir, baseRel string
	if global {
		rootDir = fsx.GlobalHomeDir()
		if rootDir == "" {
			return nil, fmt.Errorf("unable to resolve global Invar home directory")
		}
		if err := os.MkdirAll(rootDir, 0o755); err != nil && !dryRun {
			return nil, fmt.Errorf("mkdir global home %s: %w", rootDir, err)
		}
		baseRel = "conventions"
	} else {
		rootDir = workDir
		baseRel = ".invar/conventions"
	}
	targetFS, err := fsx.NewOsFS(rootDir)
	if err != nil {
		return nil, err
	}
	fm := fsx.NewFileManager(targetFS, force, dryRun)

	yamlRel := path.Join(baseRel, cleanName+".yaml")
	pbRel := path.Join("playbooks", path.Base(cleanName)+"-deep-dive.md")
	fullPBRel := path.Join(path.Dir(yamlRel), pbRel)
	rulePrefix := strings.ToUpper(strings.NewReplacer("/", "-", "_", "-").Replace(cleanName))

	cardYAML := fmt.Sprintf(`apiVersion: invar.dev/v1alpha1
kind: ConventionCard
metadata:
  name: %s
  title: "Custom Architectural Convention: %s"
  language: go
  summary: "Describe core architectural invariants and when to expand companion playbooks."
spec:
  triggers:
    paths: ["internal/**/*.go", "cmd/**/*.go"]
  playbooks:
    - id: deep-dive
      title: "%s Design & Trade-Off Playbook"
      whenToRead: "Read before designing or refactoring subsystems governed by %s"
      file: %s
  rules:
    - id: %s-001
      level: mandatory
      summary: "State the crisp architectural invariant enforced or guided here."
      remediation: "Explain the concrete fix when violated."
`, cleanName, cleanName, cleanName, cleanName, pbRel, rulePrefix)

	pbMarkdown := fmt.Sprintf(`## Decision Criteria

1. State when this pattern applies and when a simpler design should be chosen instead.
2. Document concrete invariants, failure recovery paths, and anti-patterns for %s.
`, cleanName)

	if _, err := fm.WriteManaged(yamlRel, []byte(cardYAML), false); err != nil {
		return nil, err
	}
	if _, err := fm.WriteManaged(fullPBRel, []byte(pbMarkdown), false); err != nil {
		return nil, err
	}
	return fm.Ops(), nil
}

// LintCards validates structural integrity, unique rule/playbook IDs, valid levels,
// non-empty playbook bodies, and optional analyzer registration across loaded cards.
func LintCards(cards []compiler.ConventionCard, knownAnalyzers map[string]bool) []string {
	var errs []string
	seenCards := make(map[string]bool)
	seenRules := make(map[string]string)

	for _, c := range cards {
		name := strings.TrimSpace(c.Metadata.Name)
		if name == "" {
			errs = append(errs, "ConventionCard missing metadata.name")
			continue
		}
		if seenCards[name] {
			errs = append(errs, fmt.Sprintf("card %q: duplicate card entry after catalog merge", name))
		}
		seenCards[name] = true
		if err := c.ValidateKnowledge(); err != nil {
			errs = append(errs, fmt.Sprintf("card %q: %v", name, err))
		}

		if strings.TrimSpace(c.Metadata.Title) == "" {
			errs = append(errs, fmt.Sprintf("card %q: missing metadata.title", name))
		}
		if len(c.Spec.Rules) == 0 && len(c.Spec.Playbooks) == 0 {
			errs = append(errs, fmt.Sprintf("card %q: must declare at least one rule or playbook", name))
		}

		seenPBs := make(map[string]bool)
		for _, pb := range c.Spec.Playbooks {
			if pb.ID == "" {
				errs = append(errs, fmt.Sprintf("card %q: playbook missing id", name))
				continue
			}
			if seenPBs[pb.ID] {
				errs = append(errs, fmt.Sprintf("card %q: duplicate playbook id %q", name, pb.ID))
			}
			seenPBs[pb.ID] = true
			if strings.TrimSpace(pb.Title) == "" || strings.TrimSpace(pb.WhenToRead) == "" {
				errs = append(errs, fmt.Sprintf("card %q playbook %q: title and whenToRead are required", name, pb.ID))
			}
			if strings.TrimSpace(pb.Body) == "" {
				errs = append(errs, fmt.Sprintf("card %q playbook %q: empty body", name, pb.ID))
			}
		}

		for _, r := range c.Spec.Rules {
			if strings.TrimSpace(r.ID) == "" {
				errs = append(errs, fmt.Sprintf("card %q: rule missing id", name))
				continue
			}
			if prevCard, dup := seenRules[r.ID]; dup {
				errs = append(errs, fmt.Sprintf("card %q: duplicate rule id %q (already declared in card %q)", name, r.ID, prevCard))
			}
			seenRules[r.ID] = name

			lvl := strings.ToLower(strings.TrimSpace(r.Level))
			switch lvl {
			case "mandatory", "recommended", "reference":
			default:
				errs = append(errs, fmt.Sprintf("card %q rule %q: invalid level %q (expected mandatory|recommended|reference)", name, r.ID, r.Level))
			}
			if strings.TrimSpace(r.Summary) == "" {
				errs = append(errs, fmt.Sprintf("card %q rule %q: summary is required", name, r.ID))
			}
			if r.Check != nil {
				an := strings.TrimSpace(r.Check.Analyzer)
				if an == "" {
					errs = append(errs, fmt.Sprintf("card %q rule %q: check.analyzer is required", name, r.ID))
				} else if len(knownAnalyzers) > 0 && !knownAnalyzers[an] {
					errs = append(errs, fmt.Sprintf("card %q rule %q: unknown check.analyzer %q", name, r.ID, an))
				}
			}
		}
	}
	return errs
}

func nonEmptyTier(c compiler.ConventionCard) string {
	if c.Tier != "" {
		return c.Tier
	}
	if c.Builtin {
		return "builtin"
	}
	return "repo"
}

func ensureTrailingNewline(s string) string {
	if strings.HasSuffix(s, "\n") {
		return s
	}
	return s + "\n"
}
