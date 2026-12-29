package pack_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/norastack/invar/internal/invar/pack"
)

func TestBuiltinPacksGeneratorGateIsomorphism(t *testing.T) {
	entries, _, err := pack.ResolveCatalog("")
	if err != nil {
		t.Fatalf("ResolveCatalog failed: %v", err)
	}
	if len(entries) < 10 {
		t.Fatalf("expected at least 10 built-in PatternPacks, got %d", len(entries))
	}

	ctx := context.Background()
	for _, entry := range entries {
		if entry.Tier != "builtin" {
			continue
		}
		t.Run(entry.Name, func(t *testing.T) {
			before, err := json.Marshal(entry.Pack.Spec.Invariants)
			if err != nil {
				t.Fatal(err)
			}
			res := pack.TestPack(ctx, entry)
			after, err := json.Marshal(entry.Pack.Spec.Invariants)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatalf("fixture changed the original invariants of %s", entry.Name)
			}
			if sc := entry.Pack.Spec.Scaffold; sc != nil {
				partial := sc.RequiresExternalModules
				for _, variant := range sc.Variants {
					partial = partial || variant.RequiresExternalModules
				}
				if partial != (len(res.NotRun) > 0) {
					t.Fatalf("%s: unexpected offline test limits: %v", entry.Name, res.NotRun)
				}
			}
			if res.Status != "PASS" {
				t.Fatalf("Generator-Gate Isomorphism failed for %s:\n%s", entry.Name, res.Error)
			}
			if len(res.CreatedFiles) == 0 {
				t.Fatalf("expected created files for %s", entry.Name)
			}
		})
	}
}

func TestScaffoldSlotsDryRunAndSkipIfExists(t *testing.T) {
	tmp := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmp, "go.mod"), []byte("module example.com/nora\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Dry-run leaves disk clean while returning full ScaffoldResult
	dryRes, err := pack.Scaffold(tmp, "k8s/native-crd-group", map[string]any{
		"group": "sandbox",
		"kind":  "WarmPool",
	}, false, true)
	if err != nil {
		t.Fatalf("dry-run Scaffold failed: %v", err)
	}
	if !dryRes.DryRun || len(dryRes.CreatedFiles) != 8 || len(dryRes.FillSlots) != 3 {
		t.Fatalf("unexpected dry-run result: %+v", dryRes)
	}
	if _, statErr := os.Stat(filepath.Join(tmp, "pkg/apis/sandbox/v1alpha1/warm_pool_types.go")); !os.IsNotExist(statErr) {
		t.Fatalf("dry-run must not write files to disk")
	}

	// 2. Real scaffold creates files; second scaffold with another kind skips doc.go/register.go (skipIfExists: true)
	res1, err := pack.Scaffold(tmp, "k8s/native-crd-group", map[string]any{
		"group": "sandbox",
		"kind":  "WarmPool",
	}, false, false)
	if err != nil {
		t.Fatalf("Scaffold 1 failed: %v", err)
	}
	if len(res1.CreatedFiles) != 8 {
		t.Fatalf("expected 8 created files, got %v", res1.CreatedFiles)
	}

	res2, err := pack.Scaffold(tmp, "k8s/native-crd-group", map[string]any{
		"group": "sandbox",
		"kind":  "SandboxClaim",
	}, false, false)
	if err != nil {
		t.Fatalf("Scaffold 2 failed: %v", err)
	}
	if len(res2.SkippedFiles) < 2 {
		t.Fatalf("expected doc.go and register.go to be skipped on second resource in same group, got skipped=%v", res2.SkippedFiles)
	}

	// 3. Custom repo-local pack init & discovery
	if _, err := pack.InitCustomPack(tmp, "custom/worker", false, false); err != nil {
		t.Fatalf("InitCustomPack failed: %v", err)
	}
	_, catalog, err := pack.ResolveCatalog(tmp)
	if err != nil {
		t.Fatal(err)
	}
	if entry, ok := catalog["custom/worker"]; !ok || entry.Tier != "repo" {
		t.Fatalf("expected repo-local pack custom/worker in catalog, got %+v", entry)
	}
}

func TestGlobalPackVariantsActionsReferencesAndMultiVariantIsomorphism(t *testing.T) {
	globalHome := t.TempDir()
	t.Setenv("INVAR_HOME", globalHome)

	packDir := filepath.Join(globalHome, "packs/custom/multi")
	if err := os.MkdirAll(filepath.Join(packDir, "templates"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(packDir, "references"), 0o755); err != nil {
		t.Fatal(err)
	}
	packYAML := `apiVersion: invar.dev/v1alpha1
kind: PatternPack
metadata:
  name: custom/multi
  version: 0.2.0
  summary: "Multi-variant and multi-action pack test"
  languages: [go]
  cardFile: card.md
spec:
  params:
    root: { type: path, default: "internal/multi" }
  decisionContract:
    summary: "Select minimal variant before scaffolding."
    requiredFacts:
      - id: mode
        askWhenMissing: "Does this module own external resources?"
        default: "lite"
    selectionTable:
      - condition: "Read-only observer"
        variant: "lite"
      - condition: "External resource lifecycle"
        variant: "full"
  references:
    - id: contract
      title: "Deep Contract Reference"
      whenToRead: "Read when implementing full external lifecycle"
      file: references/contract.md
  scaffold:
    defaultVariant: lite
    defaultAction: bootstrap
    variants:
      - name: lite
        summary: "Minimal single-file module"
      - name: full
        summary: "Module with external provider companion"
    actions:
      - name: bootstrap
        summary: "Bootstrap package and module"
      - name: add-item
        summary: "Add item into existing package"
    params:
      name:       { type: string, required: true }
      root:       { type: path, default: "internal/multi" }
      modulePath: { type: string, default: "example.com/test" }
    outputs:
      - template: templates/doc.go.tmpl
        to: "${root}/${name_lower}/doc.go"
        role: plumbing
        onlyActions: [bootstrap]
      - template: templates/module.go.tmpl
        to: "${root}/${name_lower}/${name_snake}.go"
        role: slot
      - template: templates/provider.go.tmpl
        to: "${root}/${name_lower}/provider.go"
        role: slot
        onlyVariants: [full]
    editableSlots:
      - id: SLOT-CORE
        path: "${root}/${name_lower}/${name_snake}.go"
        symbols: ["Module"]
        instruction: "Implement core logic"
      - id: SLOT-PROVIDER
        path: "${root}/${name_lower}/provider.go"
        symbols: ["Provider"]
        instruction: "Implement external provider"
        onlyVariants: [full]
    wiringContract:
      steps:
        - "Wire bootstrap package into cmd"
      actionSteps:
        add-item:
          - "Append item to existing registry"
  invariants: []
`
	if err := os.WriteFile(filepath.Join(packDir, "pack.yaml"), []byte(packYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(packDir, "card.md"), []byte("# Custom Multi Pack\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(packDir, "references/contract.md"), []byte("## Full Reference Playbook\nDetails here.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(packDir, "templates/doc.go.tmpl"), []byte("package {{ .name_lower }}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(packDir, "templates/module.go.tmpl"), []byte("package {{ .name_lower }}\n\n// Variant={{ .variant }} Action={{ .action }}\ntype Module struct{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(packDir, "templates/provider.go.tmpl"), []byte("package {{ .name_lower }}\n\ntype Provider interface{ Run() error }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, catalog, err := pack.ResolveCatalog("")
	if err != nil {
		t.Fatalf("ResolveCatalog failed: %v", err)
	}
	entry, ok := catalog["custom/multi"]
	if !ok || entry.Tier != "global" {
		t.Fatalf("expected global custom/multi pack, got %+v", entry)
	}
	if entry.Pack.References["contract"] == "" {
		t.Fatalf("expected reference 'contract' body loaded")
	}

	// Verify multi-variant TestPack tests BOTH 'lite' and 'full' variants cleanly
	testRes := pack.TestPack(context.Background(), entry)
	if testRes.Status != "PASS" {
		t.Fatalf("multi-variant TestPack failed: %s", testRes.Error)
	}

	// Verify variant=lite omits provider.go while action=add-item omits doc.go and uses actionSteps
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "go.mod"), []byte("module example.com/ws\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	scafLite, err := pack.ScaffoldWithOptions(ws, "custom/multi", pack.ScaffoldOptions{
		Variant: "lite",
		Action:  "add-item",
		Params:  map[string]any{"name": "Alpha"},
	})
	if err != nil {
		t.Fatalf("ScaffoldWithOptions(lite, add-item) failed: %v", err)
	}
	if len(scafLite.CreatedFiles) != 1 || scafLite.CreatedFiles[0] != "internal/multi/alpha/alpha.go" {
		t.Fatalf("expected only alpha.go for (lite, add-item), got %v", scafLite.CreatedFiles)
	}
	if len(scafLite.FillSlots) != 1 || len(scafLite.WiringChecklist) != 1 || scafLite.WiringChecklist[0] != "Append item to existing registry" {
		t.Fatalf("unexpected slots/wiring for (lite, add-item): %+v", scafLite)
	}
}
