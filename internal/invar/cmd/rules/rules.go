// Package rules implements `invar rules list` and `invar rules explain <id>`,
// surfacing both built-in structural invariants and active repository/card rules.
package rules

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	cmdutil "github.com/norastack/invar/internal/invar/cmd/util"
	"github.com/norastack/invar/internal/invar/workspace"
	"github.com/norastack/invar/pkg/report"
)

func init() {
	cmdutil.Register(cmdutil.GroupInspect, NewCommand)
}

// RuleDescriptor summarizes one built-in or user-declared invariant rule.
type RuleDescriptor struct {
	ID          string            `json:"id"`
	Title       string            `json:"title"`
	Severity    string            `json:"severity"`
	Phase       report.Phase      `json:"phase"`
	Analyzer    string            `json:"analyzer"`
	Source      string            `json:"source"`
	Rationale   string            `json:"rationale,omitempty"`
	Remediation string            `json:"remediation,omitempty"`
	Examples    map[string]string `json:"examples,omitempty"`
}

// BuiltinRuleCatalog lists built-in structural and governance rule IDs.
func BuiltinRuleCatalog() []RuleDescriptor {
	return []RuleDescriptor{
		{
			ID:          "INV-POLICY-LOCKED",
			Title:       "Forbid modifying .invar/ when --lock-policy is active",
			Severity:    report.SeverityError,
			Phase:       report.PhasePreWrite,
			Analyzer:    "policy.lock",
			Source:      "builtin",
			Rationale:   "Prevents Agents from weakening architectural contracts, baselines, or exceptions to bypass gates.",
			Remediation: "Revert modifications to .invar/; if an architectural change is intentional, propose it explicitly via invar arch diff.",
		},
		{
			ID:          "INV-NO-ESCAPE-HATCH",
			Title:       "Forbid unauthorized inline lint/type suppressions (//nolint, @ts-ignore, # type: ignore)",
			Severity:    report.SeverityError,
			Phase:       report.PhasePerEdit,
			Analyzer:    "suppression.inline",
			Source:      "builtin",
			Rationale:   "Inline suppressions allow Agents to silence invariants directly in source files.",
			Remediation: "Fix the underlying violation or register a time-bounded entry in .invar/exceptions.yaml.",
		},
		{
			ID:          "INV-FORMAL-LEAN-TRUSTED",
			Title:       "Forbid unregistered //lean:trusted formal-proof escape hatches in go2lean rings",
			Severity:    report.SeverityError,
			Phase:       report.PhasePerEdit,
			Analyzer:    "go.lean-trusted",
			Source:      "builtin",
			Rationale:   "Each //lean:trusted directive assumes a function contract as an unproved Lean axiom, weakening formal proof guarantees.",
			Remediation: "Prove the function without //lean:trusted, or register a time-bounded approval entry in .invar/exceptions.yaml.",
		},
		{
			ID:          "INV-ARCH-UNCLAIMED",
			Title:       "100% Unit Ownership across cmd/, internal/, and pkg/",
			Severity:    report.SeverityError,
			Phase:       report.PhasePreWrite,
			Analyzer:    "arch.unclaimed",
			Source:      "builtin",
			Rationale:   "Unclaimed shadow directories (e.g. internal/common2 or internal/tmphelper) escape component ring governance.",
			Remediation: "Place code in an existing declared component/ring or register the new component in .invar/architecture.yaml.",
		},
		{
			ID:          "INV-ARCH-ORPHAN",
			Title:       "Composition-root reachability for declared adapters, stores, and APIs",
			Severity:    report.SeverityError,
			Phase:       report.PhaseCompletion,
			Analyzer:    "arch.reachability",
			Source:      "builtin",
			Rationale:   "Catches hallucinated 'write-and-forget' packages that pass unit tests in isolation but are never wired into cmd/*.",
			Remediation: "Wire the package into the component's composition root / server / scheme registration.",
		},
		{
			ID:          "INV-ARCH-UNDECLARED-DEP",
			Title:       "Direct external dependency registry and SDK confinement",
			Severity:    report.SeverityError,
			Phase:       report.PhasePerEdit,
			Analyzer:    "arch.external-deps",
			Source:      "builtin",
			Rationale:   "Prevents ad-hoc third-party library sprawl and confines heavy infrastructure SDKs to designated adapter layers.",
			Remediation: "Use an approved foundational library or register the new dependency in .invar/architecture.yaml externalDependencies.",
		},
		{
			ID:          "INV-ARCH-PURE",
			Title:       "Core ring external dependency purity (stdlib-only / foundational-only)",
			Severity:    report.SeverityError,
			Phase:       report.PhasePerEdit,
			Analyzer:    "arch.purity",
			Source:      "builtin",
			Rationale:   "Keeps domain entities and business use-cases free from ORM, HTTP, cloud SDK, and transport leakage.",
			Remediation: "Define an interface port in the core ring and implement the external SDK call inside an outer adapter ring.",
		},
		{
			ID:          "INV-ARCH-HEX",
			Title:       "Hexagonal ring dependency direction",
			Severity:    report.SeverityError,
			Phase:       report.PhasePerEdit,
			Analyzer:    "arch.hexagonal",
			Source:      "builtin",
			Rationale:   "Dependencies must point strictly inward toward domain/core rings.",
			Remediation: "Invert the dependency via a port interface in an inner ring.",
		},
		{
			ID:          "INV-ARCH-ISO",
			Title:       "Sibling and peer isolation group boundary",
			Severity:    report.SeverityError,
			Phase:       report.PhasePerEdit,
			Analyzer:    "arch.isolation",
			Source:      "builtin",
			Rationale:   "Prevents lateral coupling across isolated peers (e.g. control-plane vs data-plane or sibling adapters).",
			Remediation: "Converge peer packages only inside declared convergeOnlyIn composition packages.",
		},
		{
			ID:          "INV-ARCH-CYCLE",
			Title:       "Zero package/unit dependency cycles",
			Severity:    report.SeverityError,
			Phase:       report.PhasePerEdit,
			Analyzer:    "arch.cycles",
			Source:      "builtin",
			Rationale:   "Cyclic dependencies destroy modularity and incremental build boundaries.",
			Remediation: "Extract shared contracts/types into a lower-level leaf package.",
		},
		{
			ID:          "INV-ARCH-ROOT",
			Title:       "Composition roots (cmd/**) must never be imported",
			Severity:    report.SeverityError,
			Phase:       report.PhasePerEdit,
			Analyzer:    "arch.composition-roots",
			Source:      "builtin",
			Rationale:   "cmd/** binaries are top-level wiring roots, not reusable libraries.",
			Remediation: "Move shared logic into internal/** or pkg/**.",
		},
		{
			ID:          "INV-ARCH-PKG",
			Title:       "Public units (pkg/**) must not import cmd/** or internal/**",
			Severity:    report.SeverityError,
			Phase:       report.PhasePerEdit,
			Analyzer:    "arch.public-units",
			Source:      "builtin",
			Rationale:   "Public contract packages must remain cleanly consumable without internal implementation coupling.",
			Remediation: "Keep internal implementation details inside internal/**.",
		},
		{
			ID:          "INV-PACK-FORBIDDEN-FILE",
			Title:       "Forbid files violating PatternPack structural topology",
			Severity:    report.SeverityError,
			Phase:       report.PhasePreWrite,
			Analyzer:    "archetype.forbid-files",
			Source:      "pattern-pack",
			Rationale:   "Prevents PatternPack drift (e.g. adding Hub conversion files to a single-version native CRD group).",
			Remediation: "Use the matching PatternPack (`invar pack explain <pack>`) or place files only in allowed locations.",
		},
		{
			ID:          "INV-PACK-COMPANION-MISSING",
			Title:       "Require mandatory PatternPack companion plumbing files",
			Severity:    report.SeverityError,
			Phase:       report.PhaseCompletion,
			Analyzer:    "archetype.companion-files",
			Source:      "pattern-pack",
			Rationale:   "Ensures generated APIs/components retain all required registration, conversion, and manifest files.",
			Remediation: "Scaffold via `invar new <pack>` or generate missing companion files.",
		},
	}
}

// CollectAllRules merges built-in catalog entries with workspace policies, PatternPacks, and ConventionCards.
func CollectAllRules(f cmdutil.Factory) []RuleDescriptor {
	byID := make(map[string]RuleDescriptor)
	for _, r := range BuiltinRuleCatalog() {
		byID[r.ID] = r
	}

	ctx := context.Background()
	wsInfo, err := workspace.Discover(ctx, f.WorkDir(), "")
	if err == nil {
		if bundle, _, loadErr := f.Engine().LoadBundle(ctx, wsInfo.RootDir, ""); loadErr == nil {
			for _, pb := range bundle.Policies {
				for _, r := range pb.Spec.Rules {
					byID[r.ID] = RuleDescriptor{
						ID:          r.ID,
						Title:       r.Title,
						Severity:    nonEmpty(r.Severity, report.SeverityError),
						Phase:       nonEmptyPhase(r.Phase, report.PhasePerEdit),
						Analyzer:    r.Analyzer,
						Source:      "policy:" + pb.Metadata.Name,
						Rationale:   r.Rationale,
						Remediation: r.Remediation,
						Examples:    r.Examples,
					}
				}
			}
			for _, pack := range bundle.Packs {
				for _, inv := range pack.Spec.Invariants {
					byID[inv.ID] = RuleDescriptor{
						ID:          inv.ID,
						Title:       fmt.Sprintf("[%s] %s", pack.Metadata.Name, inv.Kind),
						Severity:    nonEmpty(inv.Severity, report.SeverityError),
						Phase:       nonEmptyPhase(inv.Phase, report.PhaseCompletion),
						Analyzer:    inv.Kind,
						Source:      "pack:" + pack.Metadata.Name,
						Rationale:   inv.Rationale,
						Remediation: inv.Remediation,
					}
				}
			}
			for _, card := range bundle.Cards {
				for _, cr := range card.Spec.Rules {
					if cr.Check == nil {
						continue
					}
					byID[cr.ID] = RuleDescriptor{
						ID:          cr.ID,
						Title:       cr.Summary,
						Severity:    report.SeverityError,
						Phase:       nonEmptyPhase(cr.Check.Phase, report.PhasePerEdit),
						Analyzer:    cr.Check.Analyzer,
						Source:      "card:" + card.Metadata.Name,
						Rationale:   cr.Summary,
						Remediation: cr.Remediation,
						Examples: map[string]string{
							"good": cr.GoodExample,
							"bad":  cr.BadExample,
						},
					}
				}
			}
		}
	}

	keys := make([]string, 0, len(byID))
	for k := range byID {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]RuleDescriptor, 0, len(keys))
	for _, k := range keys {
		out = append(out, byID[k])
	}
	return out
}

// NewCommand constructs `invar rules`.
func NewCommand(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "rules",
		Short: "List and explain built-in and workspace invariant rules",
	}
	cmd.AddCommand(
		newListCmd(f, ioStreams),
		newExplainCmd(f, ioStreams),
	)
	return cmd
}

func newListCmd(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List all active built-in, policy, PatternPack, and ConventionCard rules",
		RunE: func(cmd *cobra.Command, args []string) error {
			all := CollectAllRules(f)
			if output == "json" {
				enc := json.NewEncoder(ioStreams.Out)
				enc.SetIndent("", "  ")
				return enc.Encode(all)
			}
			for _, r := range all {
				fmt.Fprintf(ioStreams.Out, "%-28s %-10s %-18s %s\n", r.ID, r.Phase, r.Source, r.Title)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "text", "Output format (text | json)")
	return cmd
}

func newExplainCmd(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:   "explain <rule-id>",
		Short: "Show detailed rationale, remediation, and examples for a rule ID",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target := strings.TrimSpace(args[0])
			for _, r := range CollectAllRules(f) {
				if strings.EqualFold(r.ID, target) {
					if output == "json" {
						enc := json.NewEncoder(ioStreams.Out)
						enc.SetIndent("", "  ")
						return enc.Encode(r)
					}
					fmt.Fprintf(ioStreams.Out, "Rule:        %s\n", r.ID)
					fmt.Fprintf(ioStreams.Out, "Title:       %s\n", r.Title)
					fmt.Fprintf(ioStreams.Out, "Severity:    %s\n", r.Severity)
					fmt.Fprintf(ioStreams.Out, "Phase:       %s\n", r.Phase)
					fmt.Fprintf(ioStreams.Out, "Analyzer:    %s\n", r.Analyzer)
					fmt.Fprintf(ioStreams.Out, "Source:      %s\n", r.Source)
					if r.Rationale != "" {
						fmt.Fprintf(ioStreams.Out, "Rationale:   %s\n", r.Rationale)
					}
					if r.Remediation != "" {
						fmt.Fprintf(ioStreams.Out, "Remediation: %s\n", r.Remediation)
					}
					if good := strings.TrimSpace(r.Examples["good"]); good != "" {
						fmt.Fprintf(ioStreams.Out, "\nGood Example:\n%s\n", good)
					}
					if bad := strings.TrimSpace(r.Examples["bad"]); bad != "" {
						fmt.Fprintf(ioStreams.Out, "\nBad Example:\n%s\n", bad)
					}
					return nil
				}
			}
			return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: fmt.Sprintf("unknown rule ID %q", target)}
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "text", "Output format (text | json)")
	return cmd
}

func nonEmpty(v, fallback string) string {
	if v != "" {
		return v
	}
	return fallback
}

func nonEmptyPhase(p, fallback report.Phase) report.Phase {
	if p != "" {
		return p
	}
	return fallback
}
