// Package verifier executes bounded-timeout behavioral verification commands
// (`codegen.verify`, `go.build-*`, `go.test-*`, and `FeatureMap` verifiers).
//
// Architectural Invariant (INV-SELF-004): sanctioned subprocess execution package.
package verifier

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/norastack/invar/internal/invar/compiler"
	"github.com/norastack/invar/internal/invar/driver/golang"
	"github.com/norastack/invar/internal/invar/feature"
	"github.com/norastack/invar/internal/invar/fsx"
	"github.com/norastack/invar/internal/invar/workspace"
	"github.com/norastack/invar/pkg/ir"
	"github.com/norastack/invar/pkg/report"
)

const defaultStepTimeout = 2 * time.Minute

type execBudget struct {
	limited   bool
	remaining time.Duration
}

func newExecBudget(timeoutSpec string) *execBudget {
	if strings.TrimSpace(timeoutSpec) == "" {
		return &execBudget{}
	}
	if d, err := time.ParseDuration(timeoutSpec); err == nil && d > 0 {
		return &execBudget{limited: true, remaining: d}
	}
	return &execBudget{}
}

func (b *execBudget) stepTimeout(requested time.Duration) (time.Duration, bool) {
	if b == nil || !b.limited {
		return requested, true
	}
	if b.remaining <= 0 {
		return 0, false
	}
	if requested <= 0 || b.remaining < requested {
		return b.remaining, true
	}
	return requested, true
}

// Cold full-suite builds can exceed the PR deadline. Keep the configured
// CI deadline shared with other verifiers and preserve the bounded fallback.
func (b *execBudget) raceLimit(profile string) time.Duration {
	if profile == "ci" && b != nil && b.limited {
		return b.remaining
	}
	return 5 * time.Minute
}

func (b *execBudget) deduct(d time.Duration) {
	if b == nil || !b.limited || d <= 0 {
		return
	}
	b.remaining -= d
	if b.remaining < 0 {
		b.remaining = 0
	}
}

// SupportedVerifierIDs returns all verifier IDs dispatched by Run/RunWithEvidence.
func SupportedVerifierIDs() []string {
	return []string{
		compiler.VerifierCodegenVerify,
		compiler.VerifierGoBuildAffected,
		compiler.VerifierGoTestAffected,
		compiler.VerifierGoBuildAll,
		compiler.VerifierGoTestRace,
		compiler.VerifierFeatureAffectedFast,
		compiler.VerifierFeatureAffectedCI,
		compiler.VerifierFeatureAll,
		compiler.VerifierFormalGo2Lean,
	}
}

// Run executes all verifiers configured for `profile` in bundle.Config.Spec.Profiles[profile].
func Run(ctx context.Context, rootDir string, bundle *compiler.CompiledBundle, wsInfo *workspace.Info, profile string) ([]report.VerificationResult, []string, error) {
	results, affectedIDs, _, err := RunWithEvidence(ctx, rootDir, bundle, wsInfo, profile)
	return results, affectedIDs, err
}

// RunWithEvidence executes all verifiers configured for `profile` and also returns
// an optional toolchainDigest sealed by active formal verifiers (empty when unused).
func RunWithEvidence(ctx context.Context, rootDir string, bundle *compiler.CompiledBundle, wsInfo *workspace.Info, profile string) ([]report.VerificationResult, []string, string, error) {
	profSpec, ok := bundle.Config.Spec.Profiles[profile]
	if !ok || len(profSpec.Verifiers) == 0 {
		return nil, nil, "", nil
	}
	budget := newExecBudget(profSpec.Timeout)

	// Build Go graph once if needed for reverse-dependency test/feature/formal scoping
	var pg *ir.ProjectGraph
	var pgErr error
	var goInclude []string
	for _, drv := range bundle.Config.Spec.Drivers {
		if drv.Language == "go" || drv.Language == "golang" {
			goInclude = drv.Include
			pg, pgErr = golang.New().BuildGraph(ctx, ir.BuildOptions{RootDir: rootDir, Include: drv.Include})
			break
		}
	}

	fullScope := profSpec.Scope == "full" || profile == "ci" || profile == "release"
	affected := profileFeatures(bundle, pg, wsInfo.ChangedFiles, fullScope)
	affectedIDs := make([]string, 0, len(affected))
	for _, af := range affected {
		affectedIDs = append(affectedIDs, af.Feature.ID)
	}

	goBin := resolveGoBinary()
	allGoPkgs := goPatternsFromInclude(goInclude)
	affectedPkgs := computeAffectedGoPackages(rootDir, pg, wsInfo.ChangedFiles, fullScope, allGoPkgs)

	var results []report.VerificationResult
	var toolchainDigest string
	var raceDirs, unitDirs []string
	var tested []string
	for _, vid := range profSpec.Verifiers {
		switch vid {
		case compiler.VerifierCodegenVerify:
			for _, step := range resolveCodegenVerifiers(rootDir, bundle, profile) {
				results = append(results, runCmd(ctx, budget, rootDir, step.id, "", nil, step.cmdArgs, step.timeout))
			}

		case compiler.VerifierGoBuildAffected:
			if len(affectedPkgs) > 0 {
				args := append([]string{goBin, "build"}, affectedPkgs...)
				results = append(results, runCmd(ctx, budget, rootDir, vid, "", affectedPkgs, args, defaultStepTimeout))
			}

		case compiler.VerifierGoTestAffected:
			if len(affectedPkgs) > 0 {
				args := append([]string{goBin, "test", "-count=1"}, affectedPkgs...)
				// The affected set can include slow integration packages. Keep the
				// profile-wide budget instead of truncating it at the default step cap.
				limit := defaultStepTimeout
				if budget.limited {
					limit = budget.remaining
				}
				results = append(results, runCmd(ctx, budget, rootDir, vid, "", affectedPkgs, args, limit))
				if results[len(results)-1].Status == report.StatusPass {
					tested = affectedPkgs
					if len(affected) > 0 {
						unitDirs = testDirectories(ctx, rootDir, false)
					}
				}
			}

		case compiler.VerifierGoBuildAll:
			if hasGoMod(rootDir) {
				args := append([]string{goBin, "build"}, allGoPkgs...)
				results = append(results, runCmd(ctx, budget, rootDir, vid, "", allGoPkgs, args, defaultStepTimeout))
			}

		case compiler.VerifierGoTestRace:
			if hasGoMod(rootDir) {
				args := append([]string{goBin, "test", "-race", "-count=1"}, allGoPkgs...)
				results = append(results, runCmd(ctx, budget, rootDir, vid, "", allGoPkgs, args, budget.raceLimit(profile)))
				if len(allGoPkgs) == 1 && allGoPkgs[0] == "./..." && pgErr == nil && results[len(results)-1].Status == report.StatusPass {
					if len(affected) > 0 {
						raceDirs = testDirectories(ctx, rootDir, true)
					}
				}
			}

		case compiler.VerifierFeatureAffectedFast:
			results = append(results, runFeatureVerifiers(ctx, budget, rootDir, withoutCoveredTests(affected, unitDirs, tested, false), []string{"fast", "task"})...)

		case compiler.VerifierFeatureAffectedCI:
			results = append(results, runFeatureVerifiers(ctx, budget, rootDir, withoutCoveredTests(affected, raceDirs, allGoPkgs, true), []string{"fast", "task", "ci"})...)

		case compiler.VerifierFeatureAll:
			allFeats := feature.AnalyzeAffected(bundle, pg, nil, true)
			results = append(results, runFeatureVerifiers(ctx, budget, rootDir, allFeats, []string{"fast", "task", "ci", "release"})...)

		case compiler.VerifierFormalGo2Lean:
			res, tcDigest := runFormalGo2Lean(ctx, budget, rootDir, bundle, pg, pgErr, wsInfo.ChangedFiles, fullScope, osGo2LeanRunner{})
			results = append(results, res)
			if tcDigest != "" {
				toolchainDigest = tcDigest
			}

		default:
			results = append(results, report.VerificationResult{
				VerifierID: vid,
				Status:     report.StatusFail,
				Output:     fmt.Sprintf("unknown verifier ID %q", vid),
			})
		}
	}

	return results, affectedIDs, toolchainDigest, nil
}

func profileFeatures(bundle *compiler.CompiledBundle, pg *ir.ProjectGraph, files []string, full bool) []feature.AffectedFeature {
	if full {
		files = nil
	}
	return feature.AnalyzeAffected(bundle, pg, files, full)
}

func runFeatureVerifiers(ctx context.Context, budget *execBudget, rootDir string, affected []feature.AffectedFeature, allowedProfiles []string) []report.VerificationResult {
	allow := make(map[string]bool, len(allowedProfiles))
	for _, p := range allowedProfiles {
		allow[p] = true
	}
	var out []report.VerificationResult
	for _, af := range affected {
		for _, fv := range af.Feature.Verifiers {
			if !allow[fv.Profile] || len(fv.Command) == 0 {
				continue
			}
			timeout := defaultStepTimeout
			if fv.Timeout != "" {
				if d, err := time.ParseDuration(fv.Timeout); err == nil && d > 0 {
					timeout = d
				}
			}
			cmdArgs := append([]string(nil), fv.Command...)
			if cmdArgs[0] == "go" {
				cmdArgs[0] = resolveGoBinary()
			}
			out = append(out, runCmd(ctx, budget, rootDir, "feature:"+af.Feature.ID+":"+fv.Profile, af.Feature.ID, af.Feature.Owners, cmdArgs, timeout))
		}
	}
	return out
}

type codegenVerifyStep struct {
	id      string
	cmdArgs []string
	timeout time.Duration
}

func resolveCodegenVerifiers(rootDir string, bundle *compiler.CompiledBundle, profile string) []codegenVerifyStep {
	var steps []codegenVerifyStep
	seenCmd := make(map[string]bool)
	addStep := func(id string, cmdArgs []string, timeout time.Duration) {
		key := strings.Join(cmdArgs, "\x00")
		if key == "" || seenCmd[key] {
			return
		}
		seenCmd[key] = true
		steps = append(steps, codegenVerifyStep{
			id:      id,
			cmdArgs: cmdArgs,
			timeout: timeout,
		})
	}

	// 1. Collect all bound PatternPack verifiers for codegen.verify
	for _, bind := range bundle.Architecture.Spec.ArchetypeBindings {
		p := bundle.Packs[bind.Uses]
		if p == nil || p.Tier == "dependency" || p.Tier == "workspace" {
			continue
		}
		for _, pv := range p.Spec.Verifiers {
			if pv.ID == "codegen.verify" && len(pv.Command) > 0 && containsProfile(pv.Profiles, profile) {
				dur := defaultStepTimeout
				if pv.Timeout != "" {
					if d, err := time.ParseDuration(pv.Timeout); err == nil && d > 0 {
						dur = d
					}
				}
				addStep("codegen.verify", pv.Command, dur)
			}
		}
	}

	// A candidate Makefile must not add a command to a trusted or explicit
	// configuration. The consumer can approve its own feature verifier.
	if bundle.ExplicitVerification {
		return steps
	}
	// 2. Discover standard Makefile codegen verification targets when not already scheduled
	if data, err := os.ReadFile(filepath.Join(rootDir, "Makefile")); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "verify-codegen:") {
				addStep("codegen.verify", []string{"make", "verify-codegen"}, defaultStepTimeout)
			} else if strings.HasPrefix(line, "verify-proto:") {
				addStep("codegen.verify:proto", []string{"make", "verify-proto"}, defaultStepTimeout)
			}
		}
	}
	return steps
}

func goPatternsFromInclude(include []string) []string {
	if len(include) == 0 {
		return []string{"./..."}
	}
	var out []string
	seen := make(map[string]bool, len(include))
	for _, inc := range include {
		trimmed := strings.TrimSpace(inc)
		if trimmed == "" || trimmed == "./..." || trimmed == "**" || trimmed == "**/*" {
			return []string{"./..."}
		}
		trimmed = strings.TrimPrefix(trimmed, "./")
		var pat string
		switch {
		case strings.HasSuffix(trimmed, "/**"):
			pat = "./" + strings.TrimSuffix(trimmed, "/**") + "/..."
		case strings.HasSuffix(trimmed, "/..."):
			pat = "./" + trimmed
		default:
			pat = "./" + strings.TrimSuffix(trimmed, "/") + "/..."
		}
		if !seen[pat] {
			seen[pat] = true
			out = append(out, pat)
		}
	}
	if len(out) == 0 {
		return []string{"./..."}
	}
	return out
}

func computeAffectedGoPackages(rootDir string, pg *ir.ProjectGraph, changedFiles []string, fullScope bool, allGoPkgs []string) []string {
	if !hasGoMod(rootDir) {
		return nil
	}
	if fullScope || len(changedFiles) == 0 {
		return allGoPkgs
	}
	impacted := make(map[string]bool)
	var queue []string
	for _, cf := range changedFiles {
		norm := filepath.ToSlash(cf)
		if !strings.HasSuffix(norm, ".go") && norm != "go.mod" && norm != "go.sum" {
			continue
		}
		if norm == "go.mod" || norm == "go.sum" {
			return allGoPkgs
		}
		dir := filepath.ToSlash(filepath.Dir(norm))
		impacted[dir] = true
		queue = append(queue, dir)
	}
	if pg != nil {
		revAdj := make(map[string][]string)
		for _, e := range pg.Edges {
			if !e.IsExternal && !e.IsStdlib && e.FromRelDir != "" && e.ToRelDir != "" {
				revAdj[e.ToRelDir] = append(revAdj[e.ToRelDir], e.FromRelDir)
			}
		}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for _, dep := range revAdj[cur] {
				if !impacted[dep] {
					impacted[dep] = true
					queue = append(queue, dep)
				}
			}
		}
	}
	if len(impacted) == 0 {
		return nil
	}
	out := make([]string, 0, len(impacted))
	for d := range impacted {
		if d == "." || d == "" {
			out = append(out, ".")
		} else {
			out = append(out, "./"+d)
		}
	}
	sort.Strings(out)
	return out
}

func runCmd(parentCtx context.Context, budget *execBudget, rootDir, verifierID, featureID string, targets, cmdArgs []string, timeout time.Duration) report.VerificationResult {
	start := time.Now()
	displayArgs := append([]string(nil), cmdArgs...)
	execArgs := displayArgs
	env := fsx.EnvWithGoPath(rootDir)

	// Coordinate all `go test` and `go build` verifiers with the shared cross-session host resource gate
	// before starting the active execution timeout so polite queuing never causes false timeouts.
	isGoTest := isGoTestCommand(cmdArgs)
	isGoBuild := !isGoTest && isGoBuildCommand(cmdArgs)
	if (isGoTest || isGoBuild) && isGoTestGuardEnabled(os.Getenv) {
		meta := parseGoCmdArgs(cmdArgs[2:])
		if !meta.isHelp {
			cfg := loadGateConfig(os.Getenv)
			probe := linuxProcProbe{}
			lease, gateErr := acquireGoTestGate(parentCtx, cfg, probe, os.Getenv, meta.isRace, meta.isRepoWide)
			if gateErr != nil {
				return report.VerificationResult{
					VerifierID: verifierID,
					FeatureID:  featureID,
					Status:     report.StatusFail,
					Targets:    targets,
					Command:    strings.Join(displayArgs, " "),
					Output:     gateErr.Error(),
					DurationMs: time.Since(start).Milliseconds(),
				}
			}
			defer lease.release()

			snap := probe.snapshot()
			memTotalMB := lease.memTotalMB
			if !lease.hasMemTotal && snap.hasMemTotal {
				memTotalMB = snap.memTotalMB
			}
			memAvailMB := lease.memAvailMB
			if !lease.hasMemAvail && snap.hasMemAvail {
				memAvailMB = snap.memAvailMB
			}

			targetP := computeBoundedP(cfg, snap.numCPU, memTotalMB, memAvailMB, meta.isRace, meta.isRepoWide, lease.nestedUpgrade)
			injectP := 0
			if !meta.hasP {
				injectP = targetP
			}
			injectParallel := 0
			if isGoTest && !meta.hasParallel {
				injectParallel = computeBoundedParallel(cfg, memTotalMB, memAvailMB, meta.isRace, meta.isRepoWide)
			}
			displayArgs = injectBoundedFlags(displayArgs, injectP, injectParallel)

			env = applyGoRuntimeEnv(env, cfg, snap.numCPU, memTotalMB, targetP, meta.isRace, meta.isRepoWide)
			env = setEnvVar(env, envGuardHeld, lease.heldMode)
			execArgs = withNiceCommand(displayArgs, cfg.niceVal)
			execArgs, env = withCgroupContainment(parentCtx, execArgs, env, cfg, memTotalMB, lease.nested)
		}
	}

	stepTimeout, ok := budget.stepTimeout(timeout)
	if !ok {
		return report.VerificationResult{
			VerifierID: verifierID,
			FeatureID:  featureID,
			Status:     report.StatusFail,
			Targets:    targets,
			Command:    strings.Join(displayArgs, " "),
			Output:     fmt.Sprintf("verifier execution budget exhausted before running %s", verifierID),
			DurationMs: time.Since(start).Milliseconds(),
		}
	}

	execStart := time.Now()
	stepCtx, cancel := context.WithTimeout(parentCtx, stepTimeout)
	defer cancel()

	c := exec.CommandContext(stepCtx, execArgs[0], execArgs[1:]...)
	configureProcessGroup(c)
	c.Dir = rootDir
	c.Env = env
	var combined bytes.Buffer
	c.Stdout = &combined
	c.Stderr = &combined

	err := c.Run()
	budget.deduct(time.Since(execStart))

	status := report.StatusPass
	if err != nil || stepCtx.Err() != nil {
		status = report.StatusFail
		if stepCtx.Err() != nil {
			combined.WriteString("\n" + stepCtx.Err().Error())
		} else if combined.Len() == 0 {
			combined.WriteString(err.Error())
		}
	}
	outStr := strings.TrimSpace(combined.String())
	if len(outStr) > 4096 {
		outStr = outStr[:4096] + "\n... [truncated]"
	}
	return report.VerificationResult{
		VerifierID: verifierID,
		FeatureID:  featureID,
		Status:     status,
		Targets:    targets,
		Command:    strings.Join(displayArgs, " "),
		Output:     outStr,
		DurationMs: time.Since(start).Milliseconds(),
	}
}

func resolveGoBinary() string {
	return fsx.ResolveGoBin()
}

func hasGoMod(rootDir string) bool {
	_, err := os.Stat(filepath.Join(rootDir, "go.mod"))
	return err == nil
}

func containsProfile(list []string, target string) bool {
	if len(list) == 0 {
		return true
	}
	for _, p := range list {
		if p == target {
			return true
		}
	}
	return false
}
