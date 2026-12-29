package card_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/norastack/invar/conventions"
	"github.com/norastack/invar/internal/invar/compiler"
	"github.com/norastack/invar/internal/invar/convention/card"
	"github.com/norastack/invar/internal/invar/fsx"
	"github.com/norastack/invar/pkg/report"
)

func TestKnowledgeDiscovery(t *testing.T) {
	cards, err := conventions.LoadBuiltin()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cards {
		if c.Metadata.Name != "common/release-motion" {
			continue
		}
		if errs := card.LintCards(cards, nil); len(errs) > 0 {
			t.Fatal(errs)
		}
		index, err := json.Marshal(card.MatchCards(cards, []string{"web/index.html"}, nil))
		if err != nil {
			t.Fatal(err)
		}
		for name, text := range map[string]string{
			"overview": card.RenderOverview(cards), "card": card.RenderCard(c), "T0": string(index),
		} {
			for _, keyword := range []string{"release-model", "release-demo", "Reference", "Demo", "Validated", "javascript"} {
				if !strings.Contains(text, keyword) || strings.Contains(text, "<!doctype") {
					t.Errorf("%s must index %q without the demo body", name, keyword)
				}
			}
		}
		demo, err := card.RenderPlaybook(c, "release-demo")
		if err != nil {
			t.Fatal(err)
		}
		for _, keyword := range []string{"release-motion.html", "release-motion.test.js", "static=unsupported", "runtime=not-run", "release-model@", "<!doctype html>"} {
			if !strings.Contains(demo, keyword) {
				t.Errorf("demo missing %q", keyword)
			}
		}
		return
	}
	t.Fatal("release-motion concept missing from embedded catalog")
}

func TestKnowledgeMaturityAndReference(t *testing.T) {
	const yaml = `apiVersion: invar.dev/v1alpha1
kind: ConventionCard
metadata: {name: common/decay, title: Motion}
spec:
  playbooks:
    - id: model
      title: Model
      whenToRead: Compare curves
      body: math
      asset:
        kind: Reference
        domain: frontend
        origin: third-party
        source: example.org/paper
        version: v2
        maintainer: team
        limits: positive time
        maturity: Reviewed
        review: validated assumptions
        license: read only
    - id: example
      title: Motion
      whenToRead: Compare drag to easing
      body: test
      asset:
        kind: Demo
        domain: frontend
        language: javascript
        runtime: browser
        origin: original
        source: local
        version: v1
        maintainer: team
        limits: no bounce
        maturity: Validated
        review: checked implementation
        license: MIT
        reference: {id: model, version: v2}
        evidence:
          version: v1
          bodySHA256: %s
          environment: node
          command: node test.js
          expected: stops
          actual: stopped
          status: PASS
`
	base := fmt.Sprintf(yaml, report.HashBytes([]byte("test")))
	bookmark := strings.Replace(strings.Split(base, "        evidence:")[0], "maturity: Validated", "maturity: Candidate\n        hypothesis: improves control", 1)
	retired := strings.Replace(base, "maturity: Reviewed", "maturity: Deprecated\n        deprecatedReason: outdated\n        replacement: v3", 1)
	for _, tc := range []struct{ name, input, want string }{
		{"valid", base, ""},
		{"candidate", bookmark, ""},
		{"reusable", strings.Replace(base, "Validated", "Reusable\n        regression: replay", 1), ""},
		{"deprecated", strings.Replace(base, "Validated", "Deprecated\n        deprecatedReason: superseded\n        replacement: see v2", 1), ""},
		{"missing runtime", strings.Replace(base, "runtime: browser", "runtime: ''", 1), "runtime"},
		{"escaping path", strings.Replace(base, "body: test", "file: ../other.md", 1), "relative asset file"},
		{"missing body file", strings.Replace(base, "body: test", "file: missing.md", 1), "missing.md"},
		{"orphan", strings.Replace(base, "id: model,", "id: vanished,", 1), "vanished"},
		{"duplicate", strings.Replace(base, "id: example", "id: MODEL", 1), "duplicate"},
		{"mismatched link", strings.Replace(base, "id: model, version: v2", "id: model, version: v3", 1), "v3"},
		{"deprecated target", retired, "Deprecated"},
		{"incomplete deprecation", strings.Replace(retired, "replacement: v3", "replacement: ''", 1), "replacement"},
		{"bookmark promotion", strings.Replace(bookmark, "Candidate", "Validated", 1), "evidence"},
		{"no review", strings.Replace(base, "review: checked implementation", "review: ''", 1), "review"},
		{"wrong evidence version", strings.Replace(base, "          version: v1", "          version: v0", 1), "evidence"},
		{"changed source", strings.Replace(base, "body: test", "body: changed", 1), "bodySHA256"},
		{"failed", strings.Replace(base, "status: PASS", "status: FAIL", 1), "evidence"},
		{"missing regression", strings.Replace(base, "Validated", "Reusable", 1), "regression"},
		{"invalid origin", strings.Replace(base, "origin: original", "origin: unaudited", 1), "origin"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mem := fsx.NewMemFS()
			if err := mem.WriteFile("motion.yaml", []byte(tc.input), 0o644); err != nil {
				t.Fatal(err)
			}
			got, err := compiler.LoadCardsFromFS(mem, "", "repo")
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "motion.yaml") || strings.Contains(err.Error(), "schema error") {
					t.Fatalf("want located %q diagnostic, got %v", tc.want, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.name != "valid" && !strings.Contains(strings.ToLower(card.RenderCard(got[0])), tc.name) {
				t.Errorf("missing maturity %s in asset index", tc.name)
			}
		})
	}
}

func TestKnowledgeCatalogConflict(t *testing.T) {
	const entry = `apiVersion: invar.dev/v1alpha1
kind: ConventionCard
metadata: {name: motion, title: Motion}
spec:
  playbooks:
    - id: model
      title: Model
      whenToRead: Compare curves
      body: math
      asset: {kind: Reference, domain: frontend, origin: original, source: local, version: v1, maintainer: me, limits: offline, maturity: Candidate, hypothesis: test}
`
	for _, tc := range []struct {
		name, second        string
		crossTier, conflict bool
	}{
		{"same tier", "motion", false, true},
		{"case alias", "Motion", false, true},
		{"cross tier alias", "Motion", true, true},
		{"exact override", "motion", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mem := fsx.NewMemFS()
			first := ".invar/conventions/one.yaml"
			if tc.crossTier {
				first = "builtin/one.yaml"
			}
			if err := mem.WriteFile(first, []byte(entry), 0o644); err != nil {
				t.Fatal(err)
			}
			other := strings.Replace(entry, "name: motion", "name: "+tc.second, 1)
			if err := mem.WriteFile(".invar/conventions/two.yaml", []byte(other), 0o644); err != nil {
				t.Fatal(err)
			}
			builtin, err := compiler.LoadCardsFromFS(mem, "builtin", "builtin")
			if err != nil {
				t.Fatal(err)
			}
			res := compiler.Resolution{Contracts: mem, Isolated: true}
			catalog, err := res.Catalog(t.Context(), compiler.CompileOptions{BuiltinCards: builtin})
			if tc.conflict {
				if err == nil || !strings.Contains(err.Error(), "one.yaml") || !strings.Contains(err.Error(), "two.yaml") {
					t.Errorf("want both conflicting locations, got %v", err)
				}
			} else if err != nil || len(catalog.Cards) != 1 || catalog.Cards[0].Tier != "repo" {
				t.Errorf("exact override failed: %v, %v", catalog, err)
			}
		})
	}
}
