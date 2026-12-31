// Package engine provides the unified deterministic governance engine shared by
// the Invar CLI, IDE/Git Hooks, MCP server, and embedded platform callers.
package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/norastack/invar/internal/invar/compiler"
	"github.com/norastack/invar/internal/invar/convention/check"
	"github.com/norastack/invar/internal/invar/convention/check/archetype"
	"github.com/norastack/invar/internal/invar/convention/check/graph"
	"github.com/norastack/invar/internal/invar/driver/external"
	"github.com/norastack/invar/internal/invar/driver/golang"
	"github.com/norastack/invar/internal/invar/driver/manifest"
	"github.com/norastack/invar/internal/invar/fsx"
	"github.com/norastack/invar/internal/invar/version"
	"github.com/norastack/invar/internal/invar/workspace"
	"github.com/norastack/invar/pkg/ir"
	"github.com/norastack/invar/pkg/report"
)

// VerifierHook allows Phase 1 behavioral verifiers (build, test, codegen, feature drivers)
// to execute within Check/Verify runs cleanly.
type VerifierHook func(ctx context.Context, rootDir string, bundle *compiler.CompiledBundle, wsInfo *workspace.Info, profile string) ([]report.VerificationResult, []string, error)

// VerifierEvidenceHook extends VerifierHook with an optional toolchainDigest sealed by formal verifiers.
type VerifierEvidenceHook func(ctx context.Context, rootDir string, bundle *compiler.CompiledBundle, wsInfo *workspace.Info, profile string) ([]report.VerificationResult, []string, string, error)

// Options configures built-in/global PatternPacks, ConventionCards, and Verifiers.
type Options struct {
	// Isolated excludes personal catalog layers from synthetic fixtures and repository diffs.
	Isolated                 bool
	AssetError               error
	BuiltinFS                fsx.FS
	Generic                  func(map[string]*compiler.PatternPack, []compiler.ConventionCard) (map[string]*compiler.PatternPack, []compiler.ConventionCard)
	BuiltinPacks             map[string]*compiler.PatternPack
	BuiltinCards             []compiler.ConventionCard
	RunVerifiers             VerifierHook
	RunVerifiersWithEvidence VerifierEvidenceHook
}

// Engine coordinates contract compilation, IR extraction, invariant evaluation, and verification.
type Engine struct {
	opts Options
}

// New constructs an Engine with optional built-in assets and verifier runner.
func New(opts Options) *Engine {
	return &Engine{opts: opts}
}

// CheckRequest parameterizes a single governance check or verification run.
type CheckRequest struct {
	WorkspaceDir     string
	Profile          string   // pre-write | edit | fast | task | ci | release
	Scope            string   // diff | full
	BaseRef          string   // e.g. origin/main
	TrustedPolicyRef string   // e.g. origin/main or HEAD
	LockPolicy       bool     // Block if .invar/** was modified in working tree
	PreWriteTarget   string   // Non-empty for T1 invar guard --pre-write <path>
	TargetFiles      []string // Non-empty for T2 invar check --profile edit --file <path>
	RunVerifiers     bool     // True for invar verify
}

// LoadBundle compiles .invar/ from workspace disk or from TrustedPolicyRef when specified.
func (e *Engine) LoadBundle(ctx context.Context, rootDir, trustedPolicyRef string) (*compiler.CompiledBundle, fsx.FS, error) {
	return e.load(ctx, rootDir, trustedPolicyRef, trustedPolicyRef != "")
}

func (e *Engine) load(ctx context.Context, rootDir, trustedPolicyRef string, formal bool) (*compiler.CompiledBundle, fsx.FS, error) {
	wsFS, err := fsx.NewOsFS(rootDir)
	if err != nil {
		return nil, nil, err
	}

	var contractFS fsx.FS = wsFS
	if trustedPolicyRef != "" {
		gitMemFS, gitErr := workspace.LoadGitSubtreeFS(ctx, rootDir, trustedPolicyRef, ".invar")
		if gitErr != nil {
			return nil, nil, fmt.Errorf("load trusted policy from %q: %w", trustedPolicyRef, gitErr)
		}
		contractFS = gitMemFS
	}

	catalog, err := e.catalog(ctx, wsFS.Root(), contractFS, formal)
	if err != nil {
		return nil, nil, err
	}
	bundle, err := compiler.Compile(contractFS, compiler.CompileOptions{Catalog: catalog})
	if err != nil {
		return nil, nil, err
	}
	bundle.ExplicitVerification = bundle.ExplicitVerification || formal
	return bundle, wsFS, nil
}

// Check executes static invariants (and behavioral verifiers when RunVerifiers is true),
// always returning a finalized Report (even on incomplete/configuration errors, Fail-Closed).
func (e *Engine) Check(ctx context.Context, req CheckRequest) *report.Report {
	start := time.Now()
	profile := nonEmpty(req.Profile, "fast")
	scope := nonEmpty(req.Scope, "full")

	rep := &report.Report{
		SchemaVersion: report.SchemaVersionV1Alpha1,
		Profile:       profile,
		Scope:         scope,
		Digests: report.Digests{
			InvarVersion:     version.String(),
			TrustedPolicyRef: req.TrustedPolicyRef,
		},
	}

	wsInfo, err := workspace.Discover(ctx, nonEmpty(req.WorkspaceDir, "."), req.BaseRef)
	if err != nil {
		rep.Status = report.StatusIncomplete
		rep.ExitCode = report.ExitIncomplete
		rep.IncompleteReason = err.Error()
		rep.Finalize(false, time.Since(start))
		return rep
	}
	rep.Digests.WorkspaceSnapshot = wsInfo.SnapshotDigest

	bundle, wsFS, err := e.load(ctx, wsInfo.RootDir, req.TrustedPolicyRef, req.TrustedPolicyRef != "" || profile == "ci" || profile == "release")
	if err != nil {
		rep.Status = report.StatusIncomplete
		rep.ExitCode = classifyErrExit(ctx, err)
		rep.IncompleteReason = err.Error()
		rep.Finalize(false, time.Since(start))
		return rep
	}
	rep.Digests.ArchitectureDigest = bundle.ArchitectureDigest
	rep.Digests.PacksDigest = bundle.PacksDigest
	rep.Digests.Dependencies = bundle.DependencyDigest()
	for _, l := range bundle.Dependencies {
		rep.Digests.Providers = append(rep.Digests.Providers, l.Origin())
	}
	rep.Digests.PolicyDigest = bundle.PolicyDigest

	profSpec, ok := bundle.Config.Spec.Profiles[profile]
	if !ok {
		rep.Status = report.StatusIncomplete
		rep.ExitCode = report.ExitIncomplete
		rep.IncompleteReason = fmt.Sprintf("unknown profile %q in .invar/config.yaml", profile)
		rep.Finalize(bundle.Config.Spec.Governance.FailOnWarn, time.Since(start))
		return rep
	}
	callerCtx := ctx
	var profDur time.Duration
	if profSpec.Timeout != "" {
		if dur, parseErr := time.ParseDuration(profSpec.Timeout); parseErr == nil && dur > 0 {
			profDur = dur
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(callerCtx, dur)
			defer cancel()
		}
	}

	// Fast path: T1 Pre-Write Guard (<10ms, zero compiler invocation)
	if profile == "pre-write" || req.PreWriteTarget != "" {
		relTarget := toRelPath(wsInfo.RootDir, req.PreWriteTarget)
		rep.Diagnostics = check.EvaluatePreWrite(bundle, relTarget, req.LockPolicy)
		rep.Finalize(bundle.Config.Spec.Governance.FailOnWarn, time.Since(start))
		return rep
	}

	var allDiags []report.Diagnostic

	// Policy Lock Check (--lock-policy)
	if req.LockPolicy && wsInfo.InvarModified && req.TrustedPolicyRef == "" {
		for _, modFile := range wsInfo.ModifiedInvarList {
			allDiags = append(allDiags, report.Diagnostic{
				RuleID:      "INV-POLICY-LOCKED",
				Severity:    report.SeverityError,
				Phase:       report.PhasePreWrite,
				Path:        modFile,
				Symbol:      modFile,
				Message:     fmt.Sprintf("Contract file %q was modified while --lock-policy is active", modFile),
				Rationale:   "锁策略模式禁止任务期间私自修改 .invar/ 规则、基线或例外。",
				Remediation: "还原对 .invar/ 的改动；若属于合法架构演进，请取消 --lock-policy 并提交 invar arch diff 供审批。",
			})
		}
	}

	phase := profSpec.Phase
	if phase == "" {
		phase = report.PhaseCompletion
	}

	// Determine target files for incremental edit mode
	var targetFiles []string
	for _, tf := range req.TargetFiles {
		targetFiles = append(targetFiles, toRelPath(wsInfo.RootDir, tf))
	}

	drivers := make([]ir.LanguageDriver, len(bundle.Config.Spec.Drivers))
	for i, cfg := range bundle.Config.Spec.Drivers {
		drivers[i] = resolveDriver(cfg)
	}
	byLanguage, unsupported, err := semanticChecks(bundle, profile, phase, targetFiles, drivers)
	rep.Diagnostics = append(rep.Diagnostics, unsupported...)
	if err != nil {
		rep.Status = report.StatusIncomplete
		rep.ExitCode = report.ExitIncomplete
		rep.IncompleteReason = err.Error()
		rep.Finalize(bundle.Config.Spec.Governance.FailOnWarn, time.Since(start))
		return rep
	}

	// Build unified ProjectGraph across configured drivers
	combinedGraph := ir.NewProjectGraph("multi", wsInfo.RootDir)
	for i, drvCfg := range bundle.Config.Spec.Drivers {
		drv := drivers[i]
		pg, drvErr := drv.BuildGraph(ctx, ir.BuildOptions{
			RootDir:     wsInfo.RootDir,
			Include:     drvCfg.Include,
			TargetFiles: targetFiles,
			Options:     drvCfg.Options,
		})
		if drvErr != nil {
			rep.Status = report.StatusIncomplete
			rep.ExitCode = classifyErrExit(ctx, drvErr)
			rep.IncompleteReason = fmt.Sprintf("driver %q failed: %v", drvCfg.Language, drvErr)
			rep.Finalize(bundle.Config.Spec.Governance.FailOnWarn, time.Since(start))
			return rep
		}
		if combinedGraph.Language == "multi" && len(bundle.Config.Spec.Drivers) == 1 {
			combinedGraph.Language = pg.Language
		}
		combinedGraph.Merge(pg)

		// Run language-specific semantic checks (e.g. Go types/AST rules)
		semRules := byLanguage[drv.Language()]
		if _, graphOnly := drv.(*external.Driver); graphOnly {
			semRules = nil // A different driver for this language may provide checks.
		}
		rep.Summary.RulesEvaluated += len(semRules)
		if len(semRules) > 0 {
			semDiags, semErr := drv.RunSemanticChecks(ctx, ir.SemanticCheckRequest{
				RootDir:     wsInfo.RootDir,
				Graph:       pg,
				TargetFiles: targetFiles,
				Rules:       semRules,
			})
			if semErr != nil {
				rep.Status = report.StatusIncomplete
				rep.ExitCode = classifyErrExit(ctx, semErr)
				rep.IncompleteReason = fmt.Sprintf("semantic checks (%s) failed: %v", drvCfg.Language, semErr)
				rep.Finalize(bundle.Config.Spec.Governance.FailOnWarn, time.Since(start))
				return rep
			}
			allDiags = append(allDiags, semDiags...)
		}
	}
	rep.Summary.UnitsAnalyzed = len(combinedGraph.Units)

	// Evaluate universal graph invariants
	graphDiags := graph.Evaluate(bundle, combinedGraph, phase)
	allDiags = append(allDiags, graphDiags...)

	// Evaluate archetype file invariants & inline escape-hatch bans
	archDiags, archErr := archetype.Evaluate(bundle, wsFS, combinedGraph, phase)
	if archErr != nil {
		rep.Status = report.StatusIncomplete
		rep.ExitCode = classifyErrExit(ctx, archErr)
		rep.IncompleteReason = archErr.Error()
		rep.Finalize(bundle.Config.Spec.Governance.FailOnWarn, time.Since(start))
		return rep
	}
	allDiags = append(allDiags, archDiags...)

	// Filter diff-scoped diagnostics if Scope == "diff" (while still keeping graph-wide structural breaks touching changed files)
	if scope == "diff" && len(targetFiles) == 0 && len(wsInfo.ChangedFiles) > 0 && !wsInfo.InvarModified {
		changedMap := make(map[string]bool, len(wsInfo.ChangedFiles))
		changedDirs := make(map[string]bool, len(wsInfo.ChangedFiles))
		for _, cf := range wsInfo.ChangedFiles {
			changedMap[cf] = true
			changedDirs[filepath.ToSlash(filepath.Dir(cf))] = true
		}
		var scoped []report.Diagnostic
		for _, d := range allDiags {
			if d.Path == "" || d.Path == "go.mod" || changedMap[d.Path] || changedDirs[filepath.ToSlash(filepath.Dir(d.Path))] {
				scoped = append(scoped, d)
			}
		}
		allDiags = scoped
	}

	// Apply active exceptions and frozen baseline
	for _, d := range allDiags {
		d.EnsureFingerprint()
		if bundle.IsExempt(d) {
			continue
		}
		if bundle.IsBaselined(d) {
			d.Baselined = true
		}
		rep.Diagnostics = append(rep.Diagnostics, d)
	}

	// Run behavioral verifiers when requested (invar verify).
	// When the local go-test resource gate is active, grant additional queue-wait
	// headroom so polite cross-session waiting does not falsely trigger profile timeout
	// while verifier.Run still bounds active execution to profDur.
	timeoutCheckCtx := ctx
	if req.RunVerifiers && (e.opts.RunVerifiersWithEvidence != nil || e.opts.RunVerifiers != nil) {
		verifyCtx := ctx
		if profDur > 0 {
			if waitBudget := verifierGateWaitBudget(os.Getenv); waitBudget > 0 {
				var verifyCancel context.CancelFunc
				verifyCtx, verifyCancel = context.WithTimeout(callerCtx, profDur+waitBudget)
				defer verifyCancel()
			}
		}
		timeoutCheckCtx = verifyCtx
		var (
			vResults        []report.VerificationResult
			affectedFeats   []string
			toolchainDigest string
			vErr            error
		)
		if e.opts.RunVerifiersWithEvidence != nil {
			vResults, affectedFeats, toolchainDigest, vErr = e.opts.RunVerifiersWithEvidence(verifyCtx, wsInfo.RootDir, bundle, wsInfo, profile)
		} else {
			vResults, affectedFeats, vErr = e.opts.RunVerifiers(verifyCtx, wsInfo.RootDir, bundle, wsInfo, profile)
		}
		rep.Verifications = vResults
		rep.AffectedFeatures = affectedFeats
		if toolchainDigest != "" {
			rep.Digests.ToolchainDigest = toolchainDigest
		}
		if vErr != nil {
			rep.Status = report.StatusIncomplete
			rep.ExitCode = classifyErrExit(verifyCtx, vErr)
			rep.IncompleteReason = vErr.Error()
		}
	}

	// Validate enrolled snapshots only at the final CI boundary. In particular
	// task verification must be able to pass before the single map update.
	if req.RunVerifiers && profile == "ci" {
		if result := verifyCodeMap(timeoutCheckCtx, wsInfo); result != nil {
			rep.Verifications = append(rep.Verifications, *result)
		}
	}

	// Attach ArchDiff when baseRef is present and .invar/ changed
	baseRef := nonEmpty(req.BaseRef, bundle.Config.Spec.Governance.TrustedBaseRef)
	if baseRef == "" && wsInfo.HeadCommit != "" {
		baseRef = "HEAD"
	}
	if baseRef != "" && wsInfo.InvarModified {
		if diffRep, diffErr := e.ArchDiff(timeoutCheckCtx, wsInfo.RootDir, baseRef); diffErr == nil {
			rep.ArchDiff = diffRep
		}
	}

	if errors.Is(timeoutCheckCtx.Err(), context.DeadlineExceeded) || errors.Is(timeoutCheckCtx.Err(), context.Canceled) {
		rep.Status = report.StatusIncomplete
		rep.ExitCode = report.ExitTimeout
		rep.IncompleteReason = timeoutCheckCtx.Err().Error()
	}

	rep.Finalize(bundle.Config.Spec.Governance.FailOnWarn, time.Since(start))
	return rep
}

// ArchDiff compares baseRef's .invar/ contracts against the current workspace .invar/ contracts.
func (e *Engine) ArchDiff(ctx context.Context, startDir, baseRef string) (*report.ArchDiffReport, error) {
	wsInfo, err := workspace.Discover(ctx, nonEmpty(startDir, "."), baseRef)
	if err != nil {
		return nil, err
	}
	if baseRef == "" {
		baseRef = "HEAD"
	}
	// Personal rules have no counterpart in a Git snapshot. Do not let
	// them create a spurious delta or modify the shared engine.
	current := *e
	current.opts.Isolated = true
	newB, _, err := current.LoadBundle(ctx, wsInfo.RootDir, "")
	if err != nil {
		return nil, fmt.Errorf("compile workspace .invar/: %w", err)
	}
	oldFiles, oldErr := workspace.LoadGitSubtreeFS(ctx, wsInfo.RootDir, baseRef, ".invar")
	if oldErr != nil {
		if !errors.Is(oldErr, workspace.ErrNoSubtree) {
			return nil, fmt.Errorf("compile baseline %q: %w", baseRef, oldErr)
		}
		// Newly initialized .invar/ not yet in baseRef
		emptyOld := &compiler.CompiledBundle{Packs: newB.Packs}
		return compiler.DiffBundles(baseRef, emptyOld, newB), nil
	}
	// Compare each revision to its own module snapshot. This path never
	// authorizes running verification against a mismatched candidate go.mod.
	baseline := compiler.Resolution{Contracts: oldFiles, Trusted: true, Isolated: true, Inspect: golang.ModuleInput}
	oldCatalog, err := baseline.Catalog(ctx, e.assets())
	if err != nil {
		return nil, fmt.Errorf("load baseline %q: %w", baseRef, err)
	}
	oldB, err := compiler.Compile(oldFiles, compiler.CompileOptions{Catalog: oldCatalog})
	if err != nil {
		return nil, fmt.Errorf("compile baseline %q: %w", baseRef, err)
	}
	return compiler.DiffBundles(baseRef, oldB, newB), nil
}

// BuildFullGraph loads the full workspace ProjectGraph and CompiledBundle for visualization/inspection.
func (e *Engine) BuildFullGraph(ctx context.Context, startDir string) (*ir.ProjectGraph, *compiler.CompiledBundle, string, error) {
	wsInfo, err := workspace.Discover(ctx, nonEmpty(startDir, "."), "")
	if err != nil {
		return nil, nil, "", err
	}
	bundle, _, err := e.LoadBundle(ctx, wsInfo.RootDir, "")
	if err != nil {
		return nil, nil, "", err
	}
	combined := ir.NewProjectGraph("multi", wsInfo.RootDir)
	for _, drvCfg := range bundle.Config.Spec.Drivers {
		drv := resolveDriver(drvCfg)
		pg, err := drv.BuildGraph(ctx, ir.BuildOptions{
			RootDir: wsInfo.RootDir,
			Include: drvCfg.Include,
			Options: drvCfg.Options,
		})
		if err != nil {
			return nil, nil, "", err
		}
		combined.Merge(pg)
	}
	return combined, bundle, wsInfo.RootDir, nil
}

// semanticChecks resolves requirements before launching drivers. An external
// build_graph provider has no semantic-check protocol, even with a Go alias.
func semanticChecks(b *compiler.CompiledBundle, profile string, phase report.Phase, targets []string, drivers []ir.LanguageDriver) (map[string][]ir.SemanticRuleSpec, []report.Diagnostic, error) {
	enabled := map[string]bool{}
	supported := map[string]bool{}
	for _, drv := range drivers {
		enabled[drv.Language()] = true
		var names []string
		switch drv.(type) {
		case *golang.Driver:
			names = golang.SupportedAnalyzers()
		case *manifest.Driver:
			names = manifest.SupportedAnalyzers()
		}
		for _, name := range names {
			supported[name] = true
		}
	}
	rules, err := b.ProjectSemanticRules(enabled, phase)
	if err != nil {
		return nil, nil, err
	}
	var unsupported []report.Diagnostic
	byLanguage := map[string][]ir.SemanticRuleSpec{}
	for _, r := range rules {
		if r.Analyzer == "go.lean-trusted" && !b.ProfileIncludesAnalyzer(profile, r.Analyzer) {
			continue
		}
		if !supported[r.Analyzer] {
			if len(targets) > 0 && !slices.ContainsFunc(targets, func(path string) bool {
				return (len(r.MatchPaths) == 0 || check.MatchAnyGlob(r.MatchPaths, path)) && !check.MatchAnyGlob(r.ExcludePaths, path)
			}) {
				continue
			}
			if r.Severity == report.SeverityWarn && !b.Config.Spec.Governance.FailOnWarn {
				unsupported = append(unsupported, report.Diagnostic{
					RuleID: r.ID, Severity: report.SeverityWarn, Phase: r.Phase, Symbol: r.Analyzer,
					Message: fmt.Sprintf("analyzer %q unsupported by configured drivers (not run)", r.Analyzer),
				})
				continue
			}
			return nil, unsupported, fmt.Errorf("rule %q: required analyzer %q unsupported by configured drivers", r.ID, r.Analyzer)
		}
		language, _, _ := strings.Cut(r.Analyzer, ".")
		byLanguage[language] = append(byLanguage[language], r)
	}
	return byLanguage, unsupported, nil
}

func resolveDriver(cfg compiler.DriverConfig) ir.LanguageDriver {
	if len(cfg.Command) > 0 {
		return external.New(cfg.Language, cfg.Command)
	}
	switch cfg.Language {
	case "go", "golang":
		return golang.New()
	case "manifest", "yaml", "k8s":
		return manifest.New()
	default:
		return external.New(cfg.Language, nil)
	}
}

func (e *Engine) assets() compiler.CompileOptions {
	return compiler.CompileOptions{
		BuiltinPacks: e.opts.BuiltinPacks,
		BuiltinFS:    e.opts.BuiltinFS,
		BuiltinCards: e.opts.BuiltinCards,
		Generic:      e.opts.Generic,
	}
}

// Dependencies validates conflicts against the same embedded and repository
// entries used during generation before allowing the lock to change.
func (e *Engine) Dependencies(ctx context.Context, r compiler.Resolution) (compiler.DependencyLock, error) {
	if e.opts.AssetError != nil {
		return compiler.DependencyLock{}, e.opts.AssetError
	}
	r.Inspect = golang.ModuleInput
	return r.Dependencies(ctx, e.assets())
}

func (e *Engine) catalog(ctx context.Context, root string, contracts fsx.FS, trusted bool) (*compiler.Catalog, error) {
	if e.opts.AssetError != nil {
		return nil, e.opts.AssetError
	}
	return (compiler.Resolution{Root: root, Contracts: contracts, Inspect: golang.ModuleInput, Trusted: trusted, Isolated: e.opts.Isolated}).Catalog(ctx, e.assets())
}

// Browse works in an ungoverned Go module too. A partial governance
// configuration is a configuration error, never a reason to switch catalogs.
func (e *Engine) Browse(ctx context.Context, dir string) (*compiler.Catalog, error) {
	if dir == "" {
		return e.catalog(ctx, ".", fsx.NewMemFS(), false)
	}
	root, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	root = workspace.Root(root)
	disk, err := fsx.NewOsFS(root)
	if err != nil {
		return nil, err
	}
	c, err := e.catalog(ctx, root, disk, false)
	if err != nil {
		return nil, err
	}
	for _, file := range []string{".invar/config.yaml", ".invar/architecture.yaml"} {
		exists, err := disk.Exists(file)
		if err != nil {
			return nil, err
		}
		if exists {
			bundle, err := compiler.Compile(disk, compiler.CompileOptions{Catalog: c})
			if err != nil {
				return nil, err
			}
			c.Policies = bundle.Policies
			break
		}
	}
	return c, nil
}

func toRelPath(rootDir, p string) string {
	if p == "" {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.ToSlash(p)
	}
	rel, err := filepath.Rel(rootDir, abs)
	if err != nil || strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(p)
	}
	return filepath.ToSlash(rel)
}

func classifyErrExit(ctx context.Context, err error) int {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(ctx.Err(), context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return report.ExitTimeout
	}
	return report.ExitIncomplete
}

func nonEmpty(s, fallback string) string {
	if strings.TrimSpace(s) != "" {
		return s
	}
	return fallback
}

func verifierGateWaitBudget(getenv func(string) string) time.Duration {
	switch strings.ToLower(strings.TrimSpace(getenv("CI"))) {
	case "1", "true", "yes", "on":
		return 0
	}
	switch strings.ToLower(strings.TrimSpace(getenv("GO_TEST_GUARD"))) {
	case "0", "false", "no", "off":
		return 0
	}
	raw := strings.TrimSpace(getenv("GO_TEST_WAIT_TIMEOUT"))
	if raw == "" {
		return 300 * time.Second
	}
	if secs, err := strconv.Atoi(raw); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if d, err := time.ParseDuration(raw); err == nil && d > 0 {
		return d
	}
	return 300 * time.Second
}
