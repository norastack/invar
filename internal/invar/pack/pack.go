// Package pack implements three-tier PatternPack discovery (built-in, ~/.invar/packs,
// .invar/packs), slot-based scaffolding (`invar new`), custom pack initialization,
// and Generator-Gate Isomorphism testing (`invar pack test`).
package pack

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/norastack/invar/internal/invar/compiler"
	"github.com/norastack/invar/internal/invar/driver/golang"
	"github.com/norastack/invar/internal/invar/fsx"
	"github.com/norastack/invar/internal/invar/runtimebundle"
	"github.com/norastack/invar/internal/invar/tpl"
	"github.com/norastack/invar/internal/invar/verifier"
	"github.com/norastack/invar/pkg/engine"
	"github.com/norastack/invar/pkg/report"
)

// Entry binds a compiled PatternPack to its origin tier and backing template FS.
type Entry struct {
	Name   string                `json:"name"`
	Tier   string                `json:"tier"` // builtin | global | repo
	Pack   *compiler.PatternPack `json:"pack"`
	PackFS fsx.FS                `json:"-"`
}

// ResolveCatalog loads PatternPacks across builtin -> ~/.invar/packs -> .invar/packs.
func ResolveCatalog(workDir string) ([]Entry, map[string]Entry, error) {
	merged := make(map[string]Entry)

	catalog, err := runtimebundle.NewDefaultEngine().Browse(context.Background(), workDir)
	if err != nil {
		return nil, nil, err
	}
	for name, p := range catalog.Packs {
		merged[name] = Entry{Name: name, Tier: p.Tier, Pack: p, PackFS: catalog.Sources[name]}
	}
	names := make([]string, 0, len(merged))
	for n := range merged {
		names = append(names, n)
	}
	sort.Strings(names)
	list := make([]Entry, 0, len(names))
	for _, n := range names {
		list = append(list, merged[n])
	}
	return list, merged, nil
}

// ScaffoldOptions parameterizes variant-aware and action-aware PatternPack scaffolding.
type ScaffoldOptions struct {
	ExpectedPlan string
	Variant      string
	Action       string
	Params       map[string]any
	Force        bool
	DryRun       bool
}

// Scaffold renders a PatternPack's templates into workDir using default variant/action.
func Scaffold(workDir, packName string, providedParams map[string]any, force, dryRun bool) (*report.ScaffoldResult, error) {
	return ScaffoldWithOptions(workDir, packName, ScaffoldOptions{
		Params: providedParams,
		Force:  force,
		DryRun: dryRun,
	})
}

// ScaffoldWithOptions renders a PatternPack's templates for a specific variant and lifecycle action
// into workDir (or an in-memory overlay on dryRun) and returns structured Slot/Plumbing/Wiring instructions.
func ScaffoldWithOptions(workDir, packName string, opts ScaffoldOptions) (*report.ScaffoldResult, error) {
	plan, err := NewPlan(workDir, opts.Force, opts.DryRun)
	if err != nil {
		return nil, err
	}
	result, err := plan.Stage(packName, opts)
	if err != nil {
		return nil, err
	}
	if opts.ExpectedPlan != "" && result.PlanDigest != opts.ExpectedPlan {
		return nil, fmt.Errorf("scaffold inputs or outputs changed, review a fresh --dry-run")
	}
	if err := plan.Flush(); err != nil {
		return nil, err
	}
	return result, nil
}

// Stage validates and renders one step without writing to the workspace.
func (plan *Plan) Stage(packName string, opts ScaffoldOptions) (*report.ScaffoldResult, error) {
	opts.DryRun = plan.DryRun
	entry, ok := plan.catalog[packName]
	if !ok {
		return nil, fmt.Errorf("unknown PatternPack %q (run `invar pack list` to inspect available packs)", packName)
	}
	p := entry.Pack
	if p.Spec.Scaffold == nil {
		return nil, fmt.Errorf("PatternPack %q is invariant-only and does not define a scaffold section", packName)
	}

	variant, err := p.Spec.Scaffold.ResolveVariant(opts.Variant)
	if err != nil {
		return nil, fmt.Errorf("pack %q: %w", packName, err)
	}
	action, err := p.Spec.Scaffold.ResolveAction(opts.Action)
	if err != nil {
		return nil, fmt.Errorf("pack %q: %w", packName, err)
	}

	wsFS := plan.FS
	external := entry.Tier == "dependency" || entry.Tier == "workspace"
	// Auto-populate modulePath from workspace go.mod when accepted by scaffold params and omitted by caller
	mergedInput := make(map[string]any, len(opts.Params)+4)
	if _, acceptsMod := p.Spec.Scaffold.Params["modulePath"]; acceptsMod {
		if modPath := detectGoModulePath(wsFS); modPath != "" {
			mergedInput["modulePath"] = modPath
		}
	}
	for k, v := range opts.Params {
		mergedInput[k] = v
	}

	params, err := compiler.ResolvePackParams(p.Spec.Scaffold.Params, mergedInput)
	if err != nil {
		return nil, fmt.Errorf("pack %q scaffold parameters: %w", packName, err)
	}
	var dependencySteps []string
	paramNames := slices.Sorted(maps.Keys(p.Spec.Scaffold.Params))
	for _, name := range paramNames {
		schema := p.Spec.Scaffold.Params[name]
		if len(schema.GoModules) == 0 {
			continue
		}
		data, readErr := wsFS.ReadFile("go.mod")
		if readErr != nil && !os.IsNotExist(readErr) {
			return nil, fmt.Errorf("read go.mod: %w", readErr)
		}
		choice, _ := params[name].(string)
		selected, step, selectErr := golang.SelectModule(data, schema.GoModules, choice, opts.DryRun)
		if selectErr != nil {
			return nil, fmt.Errorf("pack %q parameter %s: %w", packName, name, selectErr)
		}
		params[name] = selected
		if step != "" {
			dependencySteps = append(dependencySteps, step)
		}
	}
	sort.Strings(dependencySteps)
	if variant != "" {
		params["variant"] = variant
	}
	if action != "" {
		params["action"] = action
	}

	for _, key := range paramNames {
		schema := p.Spec.Scaffold.Params[key]
		value, present := params[key]
		if !present {
			continue
		}
		text, isString := value.(string)
		switch schema.Type {
		case "go_package":
			if err := golang.CheckPackageName(tpl.ToFlatLower(text)); err != nil {
				return nil, fmt.Errorf("%s parameter %s: %w", packName, key, err)
			}
		case "go_import":
			if err := golang.CheckImportPath(text); err != nil {
				return nil, fmt.Errorf("%s parameter %s: %w", packName, key, err)
			}
		case "string", "path", "pascal_ident":
			if external && !isString {
				return nil, fmt.Errorf("%s parameter %s must be a string", packName, key)
			}
		}
		if schema.Required && strings.TrimSpace(fmt.Sprint(value)) == "" {
			return nil, fmt.Errorf("%s: empty required parameter %s", packName, key)
		}
	}
	for _, file := range p.Spec.Scaffold.RequiredFiles {
		dest := tpl.ExpandPlaceholders(file, params)
		if err := plan.claim(dest, "", "", external); err != nil {
			return nil, err
		}
		if _, err := wsFS.ReadFile(dest); err != nil {
			return nil, fmt.Errorf("%s: missing prerequisite %s: %w", packName, dest, err)
		}
	}
	fm := fsx.NewFileManager(wsFS, plan.Force && !external, false)
	outputs := map[string]string{}
	var registrations []string
	var created, patched, skipped, fallbacks []string
	patchedSet := make(map[string]bool)

	for _, out := range p.Spec.Scaffold.ActiveOutputs(variant, action) {
		tplRel := out.Template
		if p.SourceDir != "" {
			tplRel = path.Join(p.SourceDir, out.Template)
		}
		tplBytes, err := entry.PackFS.ReadFile(tplRel)
		if err != nil {
			return nil, fmt.Errorf("read pack template %q: %w", tplRel, err)
		}
		rendered, err := tpl.Render(tplRel, string(tplBytes), params)
		if err != nil {
			return nil, err
		}
		destRel := tpl.ExpandPlaceholders(out.To, params)
		if err := plan.propose(destRel, packName, rendered, external); err != nil {
			return nil, err
		}
		if _, ok := outputs[destRel]; ok {
			return nil, fmt.Errorf("%s: duplicate output %s", packName, destRel)
		}
		outputs[destRel] = report.HashBytes(rendered)
		op, err := fm.WriteManaged(destRel, rendered, out.SkipIfExists)
		if err != nil {
			return nil, err
		}
		switch op {
		case fsx.OpCreated, fsx.OpUpdated:
			created = append(created, destRel)
		case fsx.OpSkipped, fsx.OpUnchanged:
			skipped = append(skipped, destRel)
		}
	}

	// Check shared entry identity before patching any registration block.
	for _, file := range slices.Sorted(maps.Keys(p.Spec.Scaffold.RequiredContent)) {
		expected := p.Spec.Scaffold.RequiredContent[file]
		dest := tpl.ExpandPlaceholders(file, params)
		if err := plan.claim(dest, "", "", external); err != nil {
			return nil, err
		}
		raw, err := wsFS.ReadFile(dest)
		if err != nil {
			return nil, fmt.Errorf("%s: expected entry %s: %w", packName, dest, err)
		}
		token := tpl.ExpandPlaceholders(expected, params)
		if token == "" || !bytes.Contains(raw, []byte(token)) {
			return nil, fmt.Errorf("%s: %s does not contain %q, select the matching entry", packName, dest, token)
		}
	}
	for _, wp := range p.Spec.Scaffold.ActiveWiringPatches(variant, action) {
		destRel := tpl.ExpandPlaceholders(wp.File, params)
		anchor := tpl.ExpandPlaceholders(wp.Anchor, params)
		dedupKey := tpl.ExpandPlaceholders(wp.DedupKey, params)
		if err := plan.claim(destRel, anchor, packName, external); err != nil {
			return nil, err
		}
		registrations = append(registrations, destRel+":"+anchor)

		var snippetBytes []byte
		if wp.Template != "" {
			tplRel := wp.Template
			if p.SourceDir != "" {
				tplRel = path.Join(p.SourceDir, wp.Template)
			}
			rawTpl, err := entry.PackFS.ReadFile(tplRel)
			if err != nil {
				return nil, fmt.Errorf("read wiring patch template %q: %w", tplRel, err)
			}
			snippetBytes, err = tpl.Render(tplRel, string(rawTpl), params)
			if err != nil {
				return nil, err
			}
		} else {
			var err error
			snippetBytes, err = tpl.Render("wiring:"+wp.ID, wp.Content, params)
			if err != nil {
				return nil, err
			}
		}

		if wp.Required && len(bytes.TrimSpace(snippetBytes)) == 0 {
			return nil, fmt.Errorf("%s: required wiring %q at %s rendered an empty registration", destRel, wp.ID, anchor)
		}
		outcome, err := fm.PatchAnchor(destRel, anchor, dedupKey, string(snippetBytes))
		if err != nil {
			return nil, fmt.Errorf("apply wiring patch %q on %s: %w", wp.ID, destRel, err)
		}
		switch outcome {
		case fsx.PatchApplied:
			if !patchedSet[destRel] {
				patchedSet[destRel] = true
				patched = append(patched, destRel)
			}
		case fsx.PatchMissingFile, fsx.PatchMissingAnchor:
			if wp.Required {
				return nil, fmt.Errorf("%s: missing required wiring anchor %q (%s): restore one begin/end pair in the selected entry and retry --dry-run", destRel, anchor, outcome)
			}
			step := tpl.ExpandPlaceholders(wp.FallbackStep, params)
			if strings.TrimSpace(step) == "" {
				step = fmt.Sprintf("Manually wire anchor %q into %s (%s)", anchor, destRel, outcome)
			}
			fallbacks = append(fallbacks, step)
		}
	}

	for _, file := range patched {
		data, err := wsFS.ReadFile(file)
		if err != nil {
			return nil, err
		}
		outputs[file] = report.HashBytes(data)
	}
	res := &report.ScaffoldResult{
		Origin:          p.Origin,
		Outputs:         outputs,
		Registrations:   registrations,
		Pack:            packName,
		Variant:         variant,
		Action:          action,
		CreatedFiles:    nonNilSlice(created),
		PatchedFiles:    patched,
		SkippedFiles:    skipped,
		WiringFallbacks: fallbacks,
		WiringChecklist: dependencySteps,
	}
	for _, slot := range p.Spec.Scaffold.ActiveSlots(variant, action) {
		var syms []string
		for _, s := range slot.Symbols {
			syms = append(syms, tpl.ExpandPlaceholders(s, params))
		}
		res.FillSlots = append(res.FillSlots, report.SlotInstruction{
			ID:          slot.ID,
			Path:        tpl.ExpandPlaceholders(slot.Path, params),
			Symbols:     syms,
			Instruction: tpl.ExpandPlaceholders(slot.Instruction, params),
		})
	}
	v := p.Spec.Scaffold.VariantSpec(variant)
	paths := v.ProtectedPaths
	if paths == nil && p.Spec.Scaffold.ProtectedPlumbing != nil {
		paths = p.Spec.Scaffold.ProtectedPlumbing.Paths
	}
	for _, pp := range paths {
		res.ProtectedPlumbing = append(res.ProtectedPlumbing, tpl.ExpandPlaceholders(pp, params))
	}
	steps := v.WiringSteps
	if steps == nil {
		steps = p.Spec.Scaffold.ActiveWiringSteps(action)
	}
	for _, st := range steps {
		res.WiringChecklist = append(res.WiringChecklist, tpl.ExpandPlaceholders(st, params))
	}
	for _, fb := range fallbacks {
		res.WiringChecklist = append(res.WiringChecklist, fb)
	}
	res.PlanDigest, err = plan.digest(res)
	res.DryRun = opts.DryRun
	return res, err
}

// InitCustomPack creates a starter custom PatternPack under .invar/packs/<name>/.
func InitCustomPack(workDir, packName string, force, dryRun bool) ([]fsx.FileOp, error) {
	return InitCustomPackAt(workDir, packName, false, force, dryRun)
}

// InitCustomPackAt creates a starter custom PatternPack under .invar/packs/<name>/ or ~/.invar/packs/<name>/ when global is true.
func InitCustomPackAt(workDir, packName string, global, force, dryRun bool) ([]fsx.FileOp, error) {
	var rootDir, base string
	if global {
		rootDir = fsx.GlobalHomeDir()
		if rootDir == "" {
			return nil, fmt.Errorf("unable to resolve global Invar home directory")
		}
		if err := os.MkdirAll(rootDir, 0o755); err != nil && !dryRun {
			return nil, fmt.Errorf("mkdir global home %s: %w", rootDir, err)
		}
		base = path.Join("packs", packName)
	} else {
		rootDir = workDir
		base = path.Join(".invar/packs", packName)
	}
	wsFS, err := fsx.NewOsFS(rootDir)
	if err != nil {
		return nil, err
	}
	fm := fsx.NewFileManager(wsFS, force, dryRun)

	packYAML := fmt.Sprintf(`apiVersion: invar.dev/v1alpha1
kind: PatternPack
metadata:
  name: %s
  version: 0.1.0
  summary: "Custom repository PatternPack for %s"
  languages: [go]
  cardFile: card.md
spec:
  params:
    targetRoot: { type: path, default: "internal/custom" }
  scaffold:
    params:
      name:       { type: string, required: true }
      targetRoot: { type: path, default: "internal/custom" }
    outputs:
      - template: templates/module.go.tmpl
        to: "${targetRoot}/${name_lower}/${name_snake}.go"
        role: slot
    editableSlots:
      - id: SLOT-MAIN
        path: "${targetRoot}/${name_lower}/${name_snake}.go"
        symbols: ["Handler"]
        instruction: "Implement custom module logic inside Handler"
  invariants: []
`, packName, packName)

	cardMD := fmt.Sprintf("# PatternPack: `%s`\n\nDescribe when Agents should select `%s` and what invariants apply.\n", packName, packName)
	tmplBody := "package {{ .name_lower }}\n\n// Handler implements {{ .name_pascal }}.\ntype Handler struct{}\n"

	if _, err := fm.WriteManaged(path.Join(base, "pack.yaml"), []byte(packYAML), false); err != nil {
		return nil, err
	}
	if _, err := fm.WriteManaged(path.Join(base, "card.md"), []byte(cardMD), false); err != nil {
		return nil, err
	}
	if _, err := fm.WriteManaged(path.Join(base, "templates/module.go.tmpl"), []byte(tmplBody), false); err != nil {
		return nil, err
	}
	return fm.Ops(), nil
}

// TestResult records the Generator-Gate Isomorphism test outcome for one PatternPack.
type TestResult struct {
	Pack         string   `json:"pack"`
	Tier         string   `json:"tier"`
	Status       string   `json:"status"`
	CreatedFiles []string `json:"createdFiles,omitempty"`
	NotRun       []string `json:"notRun,omitempty"`
	Error        string   `json:"error,omitempty"`
}

// TestPack runs synthetic checks for built-in and authored packs. External
// providers receive a STATIC result based on catalog validation only.
func TestPack(ctx context.Context, entry Entry) TestResult {
	// The provider loader already validated all referenced templates and
	// wiring syntax. Only the consumer can authorize execution of generated code.
	if entry.Tier == "workspace" || entry.Tier == "dependency" || entry.Pack.Tier == "workspace" || entry.Pack.Tier == "dependency" {
		return TestResult{Pack: entry.Name, Tier: entry.Tier, Status: "STATIC"}
	}
	if entry.Pack.Spec.Scaffold != nil && len(entry.Pack.Spec.Scaffold.Variants) > 0 {
		var allCreated, notRun []string
		seen := make(map[string]bool)
		for _, v := range entry.Pack.Spec.Scaffold.Variants {
			res := testPackVariant(ctx, entry, v.Name)
			if res.Status != "PASS" {
				res.Error = fmt.Sprintf("variant %q failed:\n%s", v.Name, res.Error)
				return res
			}
			for _, limit := range res.NotRun {
				notRun = append(notRun, v.Name+": "+limit)
			}
			for _, cf := range res.CreatedFiles {
				if !seen[cf] {
					seen[cf] = true
					allCreated = append(allCreated, cf)
				}
			}
		}
		return TestResult{Pack: entry.Name, Tier: entry.Tier, Status: "PASS", CreatedFiles: allCreated, NotRun: notRun}
	}
	return testPackVariant(ctx, entry, "")
}

func testPackVariant(ctx context.Context, entry Entry, variant string) TestResult {
	tmpDir, err := os.MkdirTemp("", "invar-pack-test-*")
	if err != nil {
		return TestResult{Pack: entry.Name, Tier: entry.Tier, Status: "FAIL", Error: err.Error()}
	}
	defer os.RemoveAll(tmpDir)

	modPath := "example.com/packtest"
	if err := os.WriteFile(filepath.Join(tmpDir, "go.mod"), []byte("module "+modPath+"\n\ngo 1.24\n"), 0o644); err != nil {
		return TestResult{Pack: entry.Name, Tier: entry.Tier, Status: "FAIL", Error: err.Error()}
	}

	// Use the already selected entry. Re-reading its YAML here would lose
	// generic-mode filtering and allow personal overrides in a synthetic module.
	generate := func(opts ScaffoldOptions) (*report.ScaffoldResult, error) {
		plan, err := newPlan(tmpDir, map[string]Entry{entry.Name: entry}, opts.Force, false)
		if err != nil {
			return nil, err
		}
		res, err := plan.Stage(entry.Name, opts)
		if err != nil {
			return nil, err
		}
		return res, plan.Flush()
	}
	builtinMap := map[string]*compiler.PatternPack{entry.Name: entry.Pack}
	scaffoldParams, bindingWith, rootImports := syntheticFixtureForPack(entry.Pack, variant, modPath)

	var created []string
	initialAction := ""
	if entry.Name == "cli/kubectl-command" {
		initialAction = "bootstrap-cli"
	}
	if entry.Pack.Spec.Scaffold != nil {
		scafRes, scafErr := generate(ScaffoldOptions{
			Variant: variant,
			Action:  initialAction,
			Params:  scaffoldParams,
			Force:   true,
		})
		if scafErr != nil {
			return TestResult{Pack: entry.Name, Tier: entry.Tier, Status: "FAIL", Error: fmt.Sprintf("scaffold failed: %v", scafErr)}
		}
		created = append(created, scafRes.CreatedFiles...)

		// Also verify incremental add-command action & idempotent wiring for cli/kubectl-command
		if entry.Name == "cli/kubectl-command" {
			if len(scafRes.WiringFallbacks) > 0 {
				return TestResult{Pack: entry.Name, Tier: entry.Tier, Status: "FAIL", CreatedFiles: scafRes.CreatedFiles, Error: fmt.Sprintf("unexpected wiring fallbacks on bootstrap-cli: %v", scafRes.WiringFallbacks)}
			}
			addParams := make(map[string]any, len(scaffoldParams))
			for k, v := range scaffoldParams {
				addParams[k] = v
			}
			addParams["name"] = "list-items"
			addRes, addErr := generate(ScaffoldOptions{
				Variant: variant,
				Action:  "add-command",
				Params:  addParams,
			})
			if addErr != nil {
				return TestResult{Pack: entry.Name, Tier: entry.Tier, Status: "FAIL", CreatedFiles: created, Error: fmt.Sprintf("add-command scaffold failed: %v", addErr)}
			}
			if len(addRes.WiringFallbacks) > 0 {
				return TestResult{Pack: entry.Name, Tier: entry.Tier, Status: "FAIL", CreatedFiles: created, Error: fmt.Sprintf("add-command produced wiring fallbacks: %v", addRes.WiringFallbacks)}
			}
			if len(addRes.PatchedFiles) == 0 {
				return TestResult{Pack: entry.Name, Tier: entry.Tier, Status: "FAIL", CreatedFiles: created, Error: "expected add-command to patch all/all.go via cli-imports anchor"}
			}
			created = append(created, addRes.CreatedFiles...)

			addRes2, addErr2 := generate(ScaffoldOptions{
				Variant: variant,
				Action:  "add-command",
				Params:  addParams,
			})
			if addErr2 != nil {
				return TestResult{Pack: entry.Name, Tier: entry.Tier, Status: "FAIL", CreatedFiles: created, Error: fmt.Sprintf("idempotent add-command failed: %v", addErr2)}
			}
			if len(addRes2.PatchedFiles) != 0 {
				return TestResult{Pack: entry.Name, Tier: entry.Tier, Status: "FAIL", CreatedFiles: created, Error: fmt.Sprintf("add-command wiringPatches not idempotent: patched=%v", addRes2.PatchedFiles)}
			}
		}
	}

	// Write synthetic composition root cmd/testroot/main.go wiring generated packages so reachability passes
	var mainBuf bytes.Buffer
	mainBuf.WriteString("package main\n\n")
	for _, imp := range rootImports {
		fmt.Fprintf(&mainBuf, "import _ %q\n", imp)
	}
	mainBuf.WriteString("\nfunc main() {}\n")
	if err := os.MkdirAll(filepath.Join(tmpDir, "cmd/testroot"), 0o755); err != nil {
		return TestResult{Pack: entry.Name, Tier: entry.Tier, Status: "FAIL", Error: err.Error()}
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "cmd/testroot/main.go"), mainBuf.Bytes(), 0o644); err != nil {
		return TestResult{Pack: entry.Name, Tier: entry.Tier, Status: "FAIL", Error: err.Error()}
	}

	cfgYAML := `apiVersion: invar.dev/v1alpha1
kind: Config
metadata:
  project: packtest
spec:
  drivers:
    - language: go
      include: ["./..."]
    - language: manifest
      include: ["manifests/**", "pkg/api/**/*.proto"]
  governance:
    forbidInlineSuppressions: true
`
	archYAML := buildSyntheticArchYAML(entry.Name, bindingWith)
	if err := os.MkdirAll(filepath.Join(tmpDir, ".invar"), 0o755); err != nil {
		return TestResult{Pack: entry.Name, Tier: entry.Tier, Status: "FAIL", Error: err.Error()}
	}
	for name, body := range map[string]string{"config.yaml": cfgYAML, "architecture.yaml": archYAML} {
		if err := os.WriteFile(filepath.Join(tmpDir, ".invar", name), []byte(body), 0644); err != nil {
			return TestResult{Pack: entry.Name, Tier: entry.Tier, Status: "FAIL", Error: err.Error()}
		}
	}

	// Packs whose generated code depends on external Go modules (e.g. gRPC, controller-runtime)
	// cannot compile against an empty bare go.mod offline; verify template rendering, idempotent
	// wiringPatches re-execution, and manifest/edit-phase invariants here while real builds/tests
	// run in the dedicated integration suite.
	if entry.Pack.Spec.Scaffold != nil && (entry.Pack.Spec.Scaffold.RequiresExternalModules || entry.Pack.Spec.Scaffold.VariantSpec(variant).RequiresExternalModules) {
		if len(entry.Pack.Spec.Scaffold.WiringPatches) > 0 {
			res2, err2 := generate(ScaffoldOptions{
				Variant: variant,
				Action:  initialAction,
				Params:  scaffoldParams,
			})
			if err2 != nil {
				return TestResult{Pack: entry.Name, Tier: entry.Tier, Status: "FAIL", CreatedFiles: created, Error: fmt.Sprintf("idempotent re-scaffold failed: %v", err2)}
			}
			if len(res2.PatchedFiles) > 0 {
				return TestResult{Pack: entry.Name, Tier: entry.Tier, Status: "FAIL", CreatedFiles: created, Error: fmt.Sprintf("wiringPatches not idempotent on re-run: patched=%v", res2.PatchedFiles)}
			}
		}
		cfgManifestOnly := `apiVersion: invar.dev/v1alpha1
kind: Config
metadata:
  project: packtest
spec:
  drivers:
    - language: manifest
      include: ["manifests/**", "pkg/api/**/*.proto"]
  governance:
    forbidInlineSuppressions: true
`
		if err := os.WriteFile(filepath.Join(tmpDir, ".invar/config.yaml"), []byte(cfgManifestOnly), 0644); err != nil {
			return TestResult{Pack: entry.Name, Tier: entry.Tier, Status: "FAIL", Error: err.Error()}
		}
		// Scope only this offline fixture to its manifest driver. Keep the
		// selected pack and all real projects' required checks intact.
		fixture := *entry.Pack
		fixture.Spec.Invariants = slices.DeleteFunc(slices.Clone(fixture.Spec.Invariants), func(inv compiler.PackInvariant) bool {
			return strings.HasPrefix(inv.Kind, "go.")
		})
		builtinMap[entry.Name] = &fixture
		eng := engine.New(engine.Options{Isolated: true, BuiltinPacks: builtinMap})
		rep := eng.Check(ctx, engine.CheckRequest{
			WorkspaceDir: tmpDir,
			Profile:      "edit",
			Scope:        "full",
			RunVerifiers: false,
		})
		if rep.ExitCode != report.ExitPass {
			return TestResult{
				Pack:         entry.Name,
				Tier:         entry.Tier,
				Status:       "FAIL",
				CreatedFiles: created,
				Error:        report.FormatText(rep),
			}
		}
		return TestResult{
			Pack: entry.Name, Tier: entry.Tier, Status: "PASS", CreatedFiles: created,
			NotRun: []string{"Go analysis, build, tests and completion checks (external modules required)"},
		}
	}

	eng := engine.New(engine.Options{Isolated: true,
		BuiltinPacks:             builtinMap,
		RunVerifiers:             verifier.Run,
		RunVerifiersWithEvidence: verifier.RunWithEvidence,
	})
	rep := eng.Check(ctx, engine.CheckRequest{
		WorkspaceDir: tmpDir,
		Profile:      "ci",
		Scope:        "full",
		RunVerifiers: true,
	})
	if rep.ExitCode != report.ExitPass {
		return TestResult{
			Pack:         entry.Name,
			Tier:         entry.Tier,
			Status:       "FAIL",
			CreatedFiles: created,
			Error:        report.FormatText(rep),
		}
	}
	return TestResult{Pack: entry.Name, Tier: entry.Tier, Status: "PASS", CreatedFiles: created}
}

func syntheticFixtureForPack(p *compiler.PatternPack, variant, modPath string) (map[string]any, map[string]any, []string) {
	switch p.Metadata.Name {
	case "hexagonal/component":
		return map[string]any{
			"component":  "billing",
			"entity":     "Invoice",
			"modulePath": modPath,
		}, map[string]any{
			"components":          []string{"billing"},
			"internalRoot":        "internal",
			"mustBeReachableFrom": []string{"cmd/testroot"},
		}, []string{modPath + "/internal/billing/service"}

	case "hexagonal/adapter":
		return map[string]any{
			"component":  "channel",
			"provider":   "telegram",
			"modulePath": modPath,
		}, map[string]any{
			"adapterDirs":         []string{"internal/channel/adapter/*"},
			"mustBeReachableFrom": []string{"cmd/testroot"},
		}, []string{modPath + "/internal/channel/adapter/telegram"}

	case "go/cmd-app":
		return map[string]any{
			"binary":       "demo-server",
			"service":      "demo",
			"cmdRoot":      "cmd",
			"internalRoot": "internal",
			"modulePath":   modPath,
		}, map[string]any{
			"cmdRoot":             "cmd",
			"internalRoot":        "internal",
			"mustBeReachableFrom": []string{"cmd/testroot"},
		}, []string{
			modPath + "/cmd/demo-server/app",
			modPath + "/internal/demo",
		}

	case "k8s/apiserver-group":
		return map[string]any{
			"group":      "agent",
			"version":    "v1alpha1",
			"kind":       "AgentSession",
			"domain":     "example.org",
			"modulePath": modPath,
		}, map[string]any{
			"groups":              []string{"agent"},
			"apisRoot":            "pkg/apis",
			"registryRoot":        "internal/apiserver/registry",
			"groupDomainPattern":  `[a-z0-9]+\.example\.org`,
			"mustBeReachableFrom": []string{"cmd/testroot"},
		}, []string{
			modPath + "/pkg/apis/agent/install",
			modPath + "/pkg/apis/agent/v1alpha1",
			modPath + "/internal/apiserver/registry/agent/rest",
		}

	case "k8s/component-config":
		imp := modPath + "/internal/controller/agent/apis/config/latest"
		if variant == "shared" {
			imp = modPath + "/internal/controller/apis/config/latest"
		}
		return map[string]any{
			"group":          "agent",
			"domain":         "example.org",
			"controllerRoot": "internal/controller",
			"modulePath":     modPath,
		}, map[string]any{
			"groups":              []string{"agent"},
			"controllerRoot":      "internal/controller",
			"mustBeReachableFrom": []string{"cmd/testroot"},
		}, []string{imp}

	case "k8s/e2e-spec":
		return map[string]any{
			"group":      "agent",
			"kind":       "AgentSession",
			"e2eRoot":    "test/e2e",
			"modulePath": modPath,
		}, map[string]any{
			"e2eRoot": "test/e2e",
		}, []string{
			modPath + "/test/e2e",
		}

	case "k8s/native-crd-group":
		return map[string]any{
			"group":      "sandbox",
			"version":    "v1alpha1",
			"kind":       "WarmPool",
			"domain":     "k8s.example.org",
			"modulePath": modPath,
		}, map[string]any{
			"groups":              []string{"sandbox"},
			"apisRoot":            "pkg/apis",
			"crdManifestDir":      "manifests/crd",
			"rbacManifestDir":     "manifests/rbac",
			"groupDomainPattern":  `[a-z0-9]+\.k8s\.example\.org`,
			"mustBeReachableFrom": []string{"cmd/testroot"},
		}, []string{
			modPath + "/pkg/apis/sandbox/v1alpha1",
			modPath + "/internal/controller/sandbox/warmpool",
		}

	case "k8s/controller":
		return map[string]any{
			"group":          "agent",
			"kind":           "Sandbox",
			"domain":         "example.org",
			"controllerRoot": "internal/controller",
			"modulePath":     modPath,
		}, map[string]any{
			"groups":              []string{"agent"},
			"controllerRoot":      "internal/controller",
			"mustBeReachableFrom": []string{"cmd/testroot"},
		}, []string{
			modPath + "/internal/controller/agent/sandbox",
		}

	case "service/http-resource":
		return map[string]any{
			"kind":        "Article",
			"serviceRoot": "internal/apiserver",
			"modulePath":  modPath,
		}, map[string]any{
			"serviceRoot":         "internal/apiserver",
			"mustBeReachableFrom": []string{"cmd/testroot"},
		}, []string{
			modPath + "/internal/apiserver/handler",
			modPath + "/internal/apiserver/store",
		}

	case "service/gin-resource":
		return map[string]any{
			"kind":        "Order",
			"serviceRoot": "internal/ordersvc",
			"modulePath":  modPath,
		}, map[string]any{
			"serviceRoot":         "internal/ordersvc",
			"mustBeReachableFrom": []string{"cmd/testroot"},
		}, []string{
			modPath + "/internal/ordersvc/server",
		}

	case "service/echo-resource":
		return map[string]any{
			"kind":        "Order",
			"serviceRoot": "internal/ordersvc",
			"modulePath":  modPath,
		}, map[string]any{
			"serviceRoot":         "internal/ordersvc",
			"mustBeReachableFrom": []string{"cmd/testroot"},
		}, []string{
			modPath + "/internal/ordersvc/server",
		}

	case "service/grpc-resource":
		return map[string]any{
			"kind":        "Order",
			"serviceRoot": "internal/ordersvc",
			"protoRoot":   "pkg/api",
			"apiPackage":  "ordersvc",
			"apiVersion":  "v1",
			"modulePath":  modPath,
		}, map[string]any{
			"serviceRoot":         "internal/ordersvc",
			"protoRoot":           "pkg/api",
			"apiPackage":          "ordersvc",
			"apiVersion":          "v1",
			"mustBeReachableFrom": []string{"cmd/testroot"},
		}, []string{
			modPath + "/internal/ordersvc/server",
		}

	case "service/kratos-resource":
		return map[string]any{
			"kind":        "Order",
			"serviceRoot": "internal/ordersvc",
			"protoRoot":   "pkg/api",
			"apiPackage":  "ordersvc",
			"apiVersion":  "v1",
			"modulePath":  modPath,
		}, map[string]any{
			"serviceRoot":         "internal/ordersvc",
			"protoRoot":           "pkg/api",
			"apiPackage":          "ordersvc",
			"apiVersion":          "v1",
			"mustBeReachableFrom": []string{"cmd/testroot"},
		}, []string{
			modPath + "/internal/ordersvc/server",
		}

	case "worker/async-job":
		return map[string]any{
			"kind":       "SyncRepo",
			"workerRoot": "internal/jobserver",
			"modulePath": modPath,
		}, map[string]any{
			"workerRoot":          "internal/jobserver",
			"mustBeReachableFrom": []string{"cmd/testroot"},
		}, []string{
			modPath + "/internal/jobserver/runtime",
		}

	case "event/mq-consumer":
		return map[string]any{
			"kind":       "Comment",
			"mqRoot":     "internal/mqserver",
			"modulePath": modPath,
		}, map[string]any{
			"mqRoot":              "internal/mqserver",
			"mustBeReachableFrom": []string{"cmd/testroot"},
		}, []string{
			modPath + "/internal/mqserver/runtime",
		}

	case "cli/kubectl-command":
		return map[string]any{
			"name":       "get-profile",
			"binary":     "testctl",
			"cmdRoot":    "cmd",
			"cliRoot":    "internal/cli/cmd",
			"group":      "core",
			"modulePath": modPath,
		}, map[string]any{
			"cliRoot":             "internal/cli/cmd",
			"mustBeReachableFrom": []string{"cmd/testroot", "cmd/testctl"},
		}, []string{
			modPath + "/internal/cli/cmd",
			modPath + "/internal/cli/cmd/all",
			modPath + "/internal/cli/cmd/util",
		}

	case "mcp/tool-namespace":
		return map[string]any{
			"namespace":  "release",
			"tool":       "get_status",
			"mcpRoot":    "internal/mcp",
			"modulePath": modPath,
		}, map[string]any{
			"mcpRoot":             "internal/mcp",
			"mustBeReachableFrom": []string{"cmd/testroot"},
		}, []string{
			modPath + "/internal/mcp/tool/release",
		}
	}

	// Generic fallback for custom user-authored packs
	scafParams := make(map[string]any)
	if p.Spec.Scaffold != nil {
		for k, sch := range p.Spec.Scaffold.Params {
			if sch.Default != nil {
				scafParams[k] = sch.Default
			} else if sch.Required {
				scafParams[k] = "sample"
			}
		}
	}
	bindWith := make(map[string]any)
	for k, sch := range p.Spec.Params {
		if sch.Default != nil {
			bindWith[k] = sch.Default
		} else if sch.Required {
			if strings.Contains(sch.Type, "list") {
				bindWith[k] = []string{"sample"}
			} else {
				bindWith[k] = ".*"
			}
		}
	}
	return scafParams, bindWith, nil
}

func buildSyntheticArchYAML(packName string, with map[string]any) string {
	var b bytes.Buffer
	b.WriteString(`apiVersion: invar.dev/v1alpha1
kind: ArchitectureMap
metadata:
  name: packtest-arch
spec:
  globalInvariants:
    noDependencyCycles: true
    requireFullUnitOwnership: false
    compositionRoots: ["cmd/**"]
  archetypeBindings:
    - id: test-binding
      uses: ` + packName + "\n")
	if len(with) > 0 {
		b.WriteString("      with:\n")
		keys := make([]string, 0, len(with))
		for k := range with {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			switch v := with[k].(type) {
			case string:
				fmt.Fprintf(&b, "        %s: %q\n", k, v)
			case []string:
				fmt.Fprintf(&b, "        %s: [", k)
				for i, item := range v {
					if i > 0 {
						b.WriteString(", ")
					}
					fmt.Fprintf(&b, "%q", item)
				}
				b.WriteString("]\n")
			}
		}
	}
	return b.String()
}

func detectGoModulePath(wsFS fsx.FS) string {
	data, err := wsFS.ReadFile("go.mod")
	if err != nil {
		return ""
	}
	return golang.ModulePath(data)
}

func nonNilSlice(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
