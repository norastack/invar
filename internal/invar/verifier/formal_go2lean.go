package verifier

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/norastack/invar/internal/invar/compiler"
	"github.com/norastack/invar/internal/invar/convention/check"
	"github.com/norastack/invar/internal/invar/fsx"
	"github.com/norastack/invar/pkg/ir"
	"github.com/norastack/invar/pkg/report"
)

const (
	defaultFormalGo2LeanTimeout = 5 * time.Minute
	formalProbeTimeout          = 30 * time.Second
	maxFormalCaptureBytes       = 256 * 1024
	maxVerifierOutputBytes      = 4096
)

type go2leanStepOutput struct {
	Command  string
	Output   string
	TimedOut bool
	Timeout  time.Duration
	Err      error
}

// go2leanRunner isolates subprocess execution so a future invar-verifier/v1alpha1 plugin
// protocol can swap transport without changing formal.go2lean gate/scoping/evidence logic.
type go2leanRunner interface {
	LookPath(bin string) (string, error)
	RunStep(ctx context.Context, budget *execBudget, rootDir string, cmdArgs []string, timeout time.Duration, useResourceGate bool) go2leanStepOutput
}

type osGo2LeanRunner struct{}

func (osGo2LeanRunner) LookPath(bin string) (string, error) {
	if bin == "go" {
		resolved := resolveGoBinary()
		return exec.LookPath(resolved)
	}
	return exec.LookPath(bin)
}

func (osGo2LeanRunner) RunStep(parentCtx context.Context, budget *execBudget, rootDir string, cmdArgs []string, timeout time.Duration, useResourceGate bool) go2leanStepOutput {
	displayArgs := append([]string(nil), cmdArgs...)
	if len(displayArgs) == 0 {
		return go2leanStepOutput{Err: errors.New("empty command")}
	}
	execArgs := append([]string(nil), displayArgs...)
	env := fsx.EnvWithGoPath(rootDir)

	if useResourceGate && isGoTestGuardEnabled(os.Getenv) {
		cfg := loadGateConfig(os.Getenv)
		probe := linuxProcProbe{}
		lease, gateErr := acquireGoTestGate(parentCtx, cfg, probe, os.Getenv, true, true)
		if gateErr != nil {
			return go2leanStepOutput{
				Command: strings.Join(displayArgs, " "),
				Output:  gateErr.Error(),
				Err:     gateErr,
			}
		}
		defer lease.release()

		memTotalMB := lease.memTotalMB
		if !lease.hasMemTotal {
			if snap := probe.snapshot(); snap.hasMemTotal {
				memTotalMB = snap.memTotalMB
			}
		}
		env = setEnvVar(env, envGuardHeld, lease.heldMode)
		execArgs = withNiceCommand(displayArgs, cfg.niceVal)
		execArgs, env = withCgroupContainment(parentCtx, execArgs, env, cfg, memTotalMB, lease.nested)
	}

	stepTimeout, ok := budget.stepTimeout(timeout)
	if !ok {
		msg := fmt.Sprintf("verifier execution budget exhausted before running %s", compiler.VerifierFormalGo2Lean)
		return go2leanStepOutput{
			Command: strings.Join(displayArgs, " "),
			Output:  msg,
			Err:     errors.New(msg),
		}
	}

	execStart := time.Now()
	stepCtx, cancel := context.WithTimeout(parentCtx, stepTimeout)
	defer cancel()

	c := exec.CommandContext(stepCtx, execArgs[0], execArgs[1:]...)
	configureProcessGroup(c)
	c.Dir = rootDir
	c.Env = env
	combined := &cappedBuffer{maxBytes: maxFormalCaptureBytes}
	c.Stdout = combined
	c.Stderr = combined

	err := c.Run()
	budget.deduct(time.Since(execStart))

	timedOut := errors.Is(stepCtx.Err(), context.DeadlineExceeded)
	return go2leanStepOutput{
		Command:  strings.Join(displayArgs, " "),
		Output:   strings.TrimSpace(combined.String()),
		TimedOut: timedOut,
		Timeout:  stepTimeout,
		Err:      err,
	}
}

type cappedBuffer struct {
	buf      bytes.Buffer
	maxBytes int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	origLen := len(p)
	if b.maxBytes > 0 {
		remaining := b.maxBytes - b.buf.Len()
		if remaining <= 0 {
			return origLen, nil
		}
		if len(p) > remaining {
			p = p[:remaining]
		}
	}
	_, _ = b.buf.Write(p)
	return origLen, nil
}

func (b *cappedBuffer) String() string {
	return b.buf.String()
}

func runFormalGo2Lean(
	ctx context.Context,
	budget *execBudget,
	rootDir string,
	bundle *compiler.CompiledBundle,
	pg *ir.ProjectGraph,
	pgErr error,
	changedFiles []string,
	fullScope bool,
	runner go2leanRunner,
) (report.VerificationResult, string) {
	start := time.Now()
	if runner == nil {
		runner = osGo2LeanRunner{}
	}

	makeSkip := func(reason string) report.VerificationResult {
		return report.VerificationResult{
			VerifierID: compiler.VerifierFormalGo2Lean,
			Status:     report.StatusSkip,
			ProofKind:  "formal",
			Output:     reason,
			DurationMs: time.Since(start).Milliseconds(),
		}
	}

	// Gate 1: explicit opt-in enabled: true
	vcfg, ok := bundle.FormalGo2LeanConfig()
	if !ok || !vcfg.Enabled {
		return makeSkip("disabled"), ""
	}

	// Gate 2: at least one ring opts into formal.engine: go2lean
	if !bundle.HasFormalEngineRings(compiler.FormalEngineGo2Lean) {
		return makeSkip("no-formal-rings"), ""
	}

	// Fail closed if Go ProjectGraph could not be built while formal.go2lean is activated.
	if pg == nil && pgErr != nil {
		return report.VerificationResult{
			VerifierID: compiler.VerifierFormalGo2Lean,
			Status:     report.StatusFail,
			ProofKind:  "formal",
			Output:     truncateVerifierOutput(fmt.Sprintf("formal.go2lean: failed to build Go package graph for formal scoping: %v", pgErr)),
			DurationMs: time.Since(start).Milliseconds(),
		}, ""
	}

	// Scope check BEFORE toolchain probes so unaffected task diffs SKIP without requiring Lean/go2lean
	targets, affectedRelDirs := computeFormalGo2LeanTargets(rootDir, bundle, pg, changedFiles, fullScope)
	if len(targets) == 0 {
		return makeSkip("no-affected-formal-units"), ""
	}

	trustedCount := countTrustedMarkersInScope(pg, affectedRelDirs)
	baseMetrics := &report.VerificationMetrics{TrustedCount: intPtr(trustedCount)}

	makeFail := func(command, output string, metrics *report.VerificationMetrics, artifacts []string) report.VerificationResult {
		if metrics == nil {
			metrics = baseMetrics
		}
		return report.VerificationResult{
			VerifierID: compiler.VerifierFormalGo2Lean,
			Status:     report.StatusFail,
			ProofKind:  "formal",
			Targets:    targets,
			Command:    command,
			Output:     truncateVerifierOutput(output),
			Metrics:    metrics,
			Artifacts:  artifacts,
			DurationMs: time.Since(start).Milliseconds(),
		}
	}

	stepTimeout := defaultFormalGo2LeanTimeout
	if strings.TrimSpace(vcfg.Timeout) != "" {
		if d, err := time.ParseDuration(strings.TrimSpace(vcfg.Timeout)); err == nil && d > 0 {
			stepTimeout = d
		}
	}
	probeTimeout := formalProbeTimeout
	if stepTimeout < probeTimeout {
		probeTimeout = stepTimeout
	}

	baseCmd := []string{"go2lean"}
	if len(vcfg.Command) > 0 {
		baseCmd = append([]string(nil), vcfg.Command...)
		if baseCmd[0] == "go" {
			baseCmd[0] = resolveGoBinary()
		}
	}

	// Fail-closed toolchain check 1: go2lean executable resolvable
	resolvedGo2Lean, err := runner.LookPath(baseCmd[0])
	if err != nil {
		msg := fmt.Sprintf("formal.go2lean: executable %q not found on PATH (%v); install go2lean, configure spec.verifiers.formal.go2lean.command, or disable formal.go2lean", baseCmd[0], err)
		return makeFail(strings.Join(baseCmd, " "), msg, baseMetrics, nil), ""
	}
	resolvedBase := append([]string{resolvedGo2Lean}, baseCmd[1:]...)

	// Fail-closed toolchain check 2: go2lean version probe & pinned version check
	versionArgs := stringSliceOpt(vcfg.Options, "versionArgs", []string{"version"})
	verCmd := append(append([]string(nil), resolvedBase...), versionArgs...)
	verOut := runner.RunStep(ctx, budget, rootDir, verCmd, probeTimeout, false)
	if verOut.Err != nil {
		msg := fmt.Sprintf("formal.go2lean: failed to query go2lean version (%s): %v", verOut.Command, verOut.Err)
		if verOut.Output != "" {
			msg += "\n" + verOut.Output
		}
		return makeFail(verOut.Command, msg, baseMetrics, nil), ""
	}
	go2leanRawVer := firstNonEmptyLine(verOut.Output)
	if go2leanRawVer == "" {
		return makeFail(verOut.Command, fmt.Sprintf("formal.go2lean: version command (%s) produced empty output", verOut.Command), baseMetrics, nil), ""
	}
	go2leanToken := extractVersionToken(go2leanRawVer)
	if wantVer := strings.TrimSpace(vcfg.Version); wantVer != "" {
		if go2leanToken != wantVer && go2leanRawVer != wantVer {
			msg := fmt.Sprintf("formal.go2lean: version mismatch (expected %q, got %q from %q); install go2lean %s or update spec.verifiers.formal.go2lean.version", wantVer, go2leanToken, go2leanRawVer, wantVer)
			return makeFail(verOut.Command, msg, baseMetrics, nil), ""
		}
	}

	// Fail-closed toolchain check 3: lake executable resolvable
	lakePath, err := runner.LookPath("lake")
	if err != nil {
		msg := fmt.Sprintf("formal.go2lean: Lean toolchain executable \"lake\" not found on PATH (%v); install Lean 4 via elan so \"lake\" is available", err)
		return makeFail("lake --version", msg, baseMetrics, nil), ""
	}

	// Discover Lake project directory & lake-manifest.json before probing Lean version so elan
	// honors project-pinned lean/lean-toolchain when present.
	manifestHash, manifestRel := hashLakeManifest(rootDir, vcfg.Options)
	leanProbeDir := resolveLeanProjectDir(rootDir, manifestRel)

	// Query Lean toolchain version (prefer `lean --version`, fall back to `lake --version`)
	var leanVer string
	if leanPath, leanErr := runner.LookPath("lean"); leanErr == nil {
		leanOut := runner.RunStep(ctx, budget, leanProbeDir, []string{leanPath, "--version"}, probeTimeout, false)
		if leanOut.Err == nil {
			leanVer = firstNonEmptyLine(leanOut.Output)
		}
	}
	if leanVer == "" {
		lakeOut := runner.RunStep(ctx, budget, leanProbeDir, []string{lakePath, "--version"}, probeTimeout, false)
		if lakeOut.Err != nil {
			msg := fmt.Sprintf("formal.go2lean: failed to query Lean/lake version: %v", lakeOut.Err)
			if lakeOut.Output != "" {
				msg += "\n" + lakeOut.Output
			}
			return makeFail(lakeOut.Command, msg, baseMetrics, nil), ""
		}
		leanVer = firstNonEmptyLine(lakeOut.Output)
	}
	if leanVer == "" {
		return makeFail("lake --version", "formal.go2lean: unable to determine Lean toolchain version from lean/lake", baseMetrics, nil), ""
	}

	// Seal toolchain digest over (go2lean version, Lean toolchain version, lake-manifest.json hash or "none")
	var artifacts []string
	if manifestRel != "" {
		artifacts = append(artifacts, manifestRel)
	}
	toolchainDigest := report.HashBytes([]byte(go2leanRawVer + "\n" + leanVer + "\n" + manifestHash))

	// Step 1: Proof step (kitproj/go2lean default subcommand: `check`)
	proveArgs := stringSliceOpt(vcfg.Options, "proveArgs", []string{"check"})
	proveCmd := append(append(append([]string(nil), resolvedBase...), proveArgs...), targets...)
	proveOut := runner.RunStep(ctx, budget, rootDir, proveCmd, stepTimeout, true)
	if proveOut.Err != nil {
		metrics := parseFormalMetrics(proveOut.Output, "", trustedCount)
		outMsg := proveOut.Output
		if proveOut.TimedOut {
			prefix := fmt.Sprintf("formal.go2lean proof step timed out after %s", proveOut.Timeout.Round(time.Millisecond))
			if outMsg != "" {
				outMsg = prefix + "\n" + outMsg
			} else {
				outMsg = prefix
			}
		} else if outMsg == "" {
			outMsg = fmt.Sprintf("formal.go2lean proof step failed: %v", proveOut.Err)
		}
		return makeFail(proveOut.Command, outMsg, metrics, artifacts), toolchainDigest
	}

	// Step 2: Differential test step (`run-diff`)
	diffArgs := stringSliceOpt(vcfg.Options, "diffArgs", []string{"run-diff"})
	diffCmd := append(append(append([]string(nil), resolvedBase...), diffArgs...), targets...)
	diffOut := runner.RunStep(ctx, budget, rootDir, diffCmd, stepTimeout, true)
	metrics := parseFormalMetrics(proveOut.Output, diffOut.Output, trustedCount)
	if diffOut.Err != nil {
		outMsg := diffOut.Output
		if diffOut.TimedOut {
			prefix := fmt.Sprintf("formal.go2lean differential step timed out after %s", diffOut.Timeout.Round(time.Millisecond))
			if outMsg != "" {
				outMsg = prefix + "\n" + outMsg
			} else {
				outMsg = prefix
			}
		} else if outMsg == "" {
			outMsg = fmt.Sprintf("formal.go2lean differential step failed: %v", diffOut.Err)
		}
		return makeFail(diffOut.Command, outMsg, metrics, artifacts), toolchainDigest
	}

	combinedOut := strings.TrimSpace(strings.TrimSpace(proveOut.Output) + "\n" + strings.TrimSpace(diffOut.Output))
	return report.VerificationResult{
		VerifierID: compiler.VerifierFormalGo2Lean,
		Status:     report.StatusPass,
		ProofKind:  "formal",
		Targets:    targets,
		Command:    proveOut.Command + " ; " + diffOut.Command,
		Output:     truncateVerifierOutput(combinedOut),
		Metrics:    metrics,
		Artifacts:  artifacts,
		DurationMs: time.Since(start).Milliseconds(),
	}, toolchainDigest
}

func computeFormalGo2LeanTargets(
	rootDir string,
	bundle *compiler.CompiledBundle,
	pg *ir.ProjectGraph,
	changedFiles []string,
	fullScope bool,
) ([]string, map[string]bool) {
	if pg == nil || !hasGoMod(rootDir) {
		return nil, nil
	}

	formalDirs := make(map[string]bool)
	for _, u := range pg.Units {
		if u.Language == "go" && check.IsFormalRing(&bundle.Architecture, u.RelDir, compiler.FormalEngineGo2Lean) {
			formalDirs[u.RelDir] = true
		}
	}
	if len(formalDirs) == 0 {
		return nil, nil
	}

	selectedDirs := make(map[string]bool)
	if fullScope {
		for d := range formalDirs {
			selectedDirs[d] = true
		}
	} else {
		if len(changedFiles) == 0 {
			return nil, nil
		}
		allAffected := false
		impacted := make(map[string]bool)
		var queue []string
		for _, cf := range changedFiles {
			norm := filepath.ToSlash(cf)
			base := filepath.Base(norm)
			if norm == "go.mod" || norm == "go.sum" || base == "lake-manifest.json" || base == "lean-toolchain" || strings.HasSuffix(norm, ".lean") {
				allAffected = true
				break
			}
			if !strings.HasSuffix(norm, ".go") {
				continue
			}
			dir := filepath.ToSlash(filepath.Dir(norm))
			if !impacted[dir] {
				impacted[dir] = true
				queue = append(queue, dir)
			}
		}
		if allAffected {
			for d := range formalDirs {
				selectedDirs[d] = true
			}
		} else {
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
			for d := range formalDirs {
				if impacted[d] {
					selectedDirs[d] = true
				}
			}
		}
	}

	if len(selectedDirs) == 0 {
		return nil, nil
	}
	targets := make([]string, 0, len(selectedDirs))
	for d := range selectedDirs {
		if d == "." || d == "" {
			targets = append(targets, ".")
		} else {
			targets = append(targets, "./"+d)
		}
	}
	sort.Strings(targets)
	return targets, selectedDirs
}

func countTrustedMarkersInScope(pg *ir.ProjectGraph, scopeRelDirs map[string]bool) int {
	if pg == nil || len(scopeRelDirs) == 0 {
		return 0
	}
	count := 0
	for _, u := range pg.Units {
		if !scopeRelDirs[u.RelDir] {
			continue
		}
		for _, m := range u.Markers {
			if check.IsLeanTrustedComment(m.Text) {
				count++
			}
		}
	}
	return count
}

func hashLakeManifest(rootDir string, opts map[string]any) (string, string) {
	var candidates []string
	if opts != nil {
		if custom, ok := opts["lakeManifest"].(string); ok && strings.TrimSpace(custom) != "" {
			candidates = append(candidates, filepath.ToSlash(strings.TrimSpace(custom)))
		}
	}
	candidates = append(candidates, "lake-manifest.json", "lean/lake-manifest.json")
	for _, rel := range candidates {
		abs := filepath.Join(rootDir, filepath.FromSlash(rel))
		data, err := os.ReadFile(abs)
		if err == nil {
			return report.HashBytes(data), rel
		}
	}
	return "none", ""
}

func resolveLeanProjectDir(rootDir, manifestRel string) string {
	if manifestRel != "" {
		dir := filepath.Dir(filepath.Join(rootDir, filepath.FromSlash(manifestRel)))
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			return dir
		}
	}
	leanSub := filepath.Join(rootDir, "lean")
	for _, marker := range []string{"lean-toolchain", "lakefile.toml", "lakefile.lean"} {
		if _, err := os.Stat(filepath.Join(leanSub, marker)); err == nil {
			return leanSub
		}
	}
	return rootDir
}

func stringSliceOpt(opts map[string]any, key string, fallback []string) []string {
	if opts == nil {
		return append([]string(nil), fallback...)
	}
	if vals := compiler.StringSliceFromAny(opts[key]); len(vals) > 0 {
		return vals
	}
	return append([]string(nil), fallback...)
}

var (
	semverRe          = regexp.MustCompile(`v?[0-9]+\.[0-9]+\.[0-9]+(?:[-+][0-9A-Za-z.-]+)?`)
	theoremsProvedRes = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\bchecked\s+([0-9]+)\s+theorems?\b`),
		regexp.MustCompile(`(?i)\btheorems?[_\s-]*proved\s*[:=]\s*([0-9]+)\b`),
		regexp.MustCompile(`(?i)\bproved\s+([0-9]+)\s+theorems?\b`),
		regexp.MustCompile(`(?i)\b([0-9]+)\s+theorems?\s+proved\b`),
	}
	diffCallsLineRe = regexp.MustCompile(`(?i):\s*([0-9]+)\s+calls,\s*[0-9]+\s+with different results\b`)
	diffCasesRes    = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\bdifferential[_\s-]*cases?\s*[:=]\s*([0-9]+)\b`),
		regexp.MustCompile(`(?i)\bdiff[_\s-]*cases?\s*[:=]\s*([0-9]+)\b`),
		regexp.MustCompile(`(?i)\b([0-9]+)\s+differential\s+cases?\b`),
		regexp.MustCompile(`(?i)\b([0-9]+)\s+diff\s+cases?\b`),
	}
)

func firstNonEmptyLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func extractVersionToken(raw string) string {
	if m := semverRe.FindString(raw); m != "" {
		return m
	}
	return strings.TrimSpace(raw)
}

func parseFormalMetrics(proveOut, diffOut string, trustedCount int) *report.VerificationMetrics {
	m := &report.VerificationMetrics{
		TrustedCount: intPtr(trustedCount),
	}
	if n, ok := parseJSONIntField(proveOut, "theoremsProved", "theorems_proved"); ok {
		m.TheoremsProved = intPtr(n)
	} else if n, ok := parseRegexInt(proveOut, theoremsProvedRes); ok {
		m.TheoremsProved = intPtr(n)
	}

	if n, ok := parseJSONIntField(diffOut, "differentialCases", "differential_cases"); ok {
		m.DifferentialCases = intPtr(n)
	} else if n, ok := parseSumRegexInt(diffOut, diffCallsLineRe); ok {
		m.DifferentialCases = intPtr(n)
	} else if n, ok := parseRegexInt(diffOut, diffCasesRes); ok {
		m.DifferentialCases = intPtr(n)
	}
	return m
}

func parseSumRegexInt(out string, re *regexp.Regexp) (int, bool) {
	total := 0
	matched := false
	for _, line := range strings.Split(out, "\n") {
		if m := re.FindStringSubmatch(line); len(m) >= 2 {
			if n, err := strconv.Atoi(m[1]); err == nil && n >= 0 {
				total += n
				matched = true
			}
		}
	}
	return total, matched
}

func parseJSONIntField(out string, keys ...string) (int, bool) {
	for _, line := range strings.Split(out, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "{") || !strings.HasSuffix(trimmed, "}") {
			continue
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
			continue
		}
		for _, k := range keys {
			if raw, exists := obj[k]; exists {
				if f, ok := raw.(float64); ok && f >= 0 && f == float64(int(f)) {
					return int(f), true
				}
			}
		}
	}
	return 0, false
}

func parseRegexInt(out string, patterns []*regexp.Regexp) (int, bool) {
	for _, re := range patterns {
		if match := re.FindStringSubmatch(out); len(match) >= 2 {
			if n, err := strconv.Atoi(match[1]); err == nil && n >= 0 {
				return n, true
			}
		}
	}
	return 0, false
}

func truncateVerifierOutput(out string) string {
	out = strings.TrimSpace(out)
	if len(out) > maxVerifierOutputBytes {
		return out[:maxVerifierOutputBytes] + "\n... [truncated]"
	}
	return out
}

func intPtr(v int) *int {
	return &v
}
