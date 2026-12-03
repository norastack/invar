package verifier

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	envGuardHeld = "NORAFLOW_GO_TEST_GUARD_HELD"

	defaultMinAvailMBRace = 4096
	defaultMinAvailMB     = 2048
	defaultMaxMemPSISome  = 10.0
	defaultMaxMemPSIFull  = 2.0
	defaultMaxLoadRatio   = 0.85
	defaultWaitTimeout    = 300 * time.Second
	defaultPollInterval   = 4 * time.Second
	flockRetryInterval    = 200 * time.Millisecond
)

type hostSnapshot struct {
	memAvailMB  int
	hasMemAvail bool
	psiSome     float64
	psiFull     float64
	hasPSI      bool
	load1       float64
	hasLoad1    bool
	numCPU      int
}

type hostProbe interface {
	snapshot() hostSnapshot
}

type linuxProcProbe struct{}

func (linuxProcProbe) snapshot() hostSnapshot {
	snap := hostSnapshot{numCPU: runtime.NumCPU()}
	if snap.numCPU < 1 {
		snap.numCPU = 4
	}
	if data, err := os.ReadFile("/proc/meminfo"); err == nil {
		if mb, ok := parseProcMemAvailMB(string(data)); ok {
			snap.memAvailMB = mb
			snap.hasMemAvail = true
		}
	}
	if data, err := os.ReadFile("/proc/pressure/memory"); err == nil {
		if some, full, ok := parseProcMemPSI(string(data)); ok {
			snap.psiSome = some
			snap.psiFull = full
			snap.hasPSI = true
		}
	}
	if data, err := os.ReadFile("/proc/loadavg"); err == nil {
		if load1, ok := parseProcLoad1(string(data)); ok {
			snap.load1 = load1
			snap.hasLoad1 = true
		}
	}
	return snap
}

type gateConfig struct {
	lockFile       string
	forceMode      string
	minAvailMBRace int
	minAvailMB     int
	maxMemPSISome  float64
	maxMemPSIFull  float64
	maxLoadRatio   float64
	waitTimeout    time.Duration
	pollInterval   time.Duration
	explicitP      int
	niceVal        string
}

type gateLease struct {
	heldMode      string
	memAvailMB    int
	hasMemAvail   bool
	nestedUpgrade bool
	waited        time.Duration
	release       func()
}

func isTruthyEnv(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func isFalsyEnv(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "0", "false", "no", "off":
		return true
	default:
		return false
	}
}

func isGoTestGuardEnabled(getenv func(string) string) bool {
	if isTruthyEnv(getenv("CI")) {
		return false
	}
	if v := getenv("GO_TEST_GUARD"); strings.TrimSpace(v) != "" && isFalsyEnv(v) {
		return false
	}
	return true
}

func loadGateConfig(getenv func(string) string) gateConfig {
	cfg := gateConfig{
		lockFile:       defaultLockFilePath(),
		minAvailMBRace: defaultMinAvailMBRace,
		minAvailMB:     defaultMinAvailMB,
		maxMemPSISome:  defaultMaxMemPSISome,
		maxMemPSIFull:  defaultMaxMemPSIFull,
		maxLoadRatio:   defaultMaxLoadRatio,
		waitTimeout:    defaultWaitTimeout,
		pollInterval:   defaultPollInterval,
		niceVal:        "10",
	}
	if v := strings.TrimSpace(getenv("GO_TEST_LOCK_FILE")); v != "" {
		cfg.lockFile = v
	}
	if v := strings.ToLower(strings.TrimSpace(getenv("GO_TEST_GUARD_MODE"))); v == "exclusive" || v == "shared" {
		cfg.forceMode = v
	}
	if n, ok := parsePositiveInt(getenv("GO_TEST_MIN_AVAIL_MB_RACE")); ok {
		cfg.minAvailMBRace = n
	}
	if n, ok := parsePositiveInt(getenv("GO_TEST_MIN_AVAIL_MB")); ok {
		cfg.minAvailMB = n
	}
	if f, ok := parsePositiveFloat(getenv("GO_TEST_MAX_MEM_PSI_SOME")); ok {
		cfg.maxMemPSISome = f
	}
	if f, ok := parsePositiveFloat(getenv("GO_TEST_MAX_MEM_PSI_FULL")); ok {
		cfg.maxMemPSIFull = f
	}
	if f, ok := parsePositiveFloat(getenv("GO_TEST_MAX_LOAD_RATIO")); ok {
		cfg.maxLoadRatio = f
	}
	if d, ok := parseSecondsOrDuration(getenv("GO_TEST_WAIT_TIMEOUT")); ok {
		cfg.waitTimeout = d
	}
	if d, ok := parseSecondsOrDuration(getenv("GO_TEST_POLL_INTERVAL")); ok {
		cfg.pollInterval = d
	}
	if n, ok := parsePositiveInt(getenv("GO_TEST_P")); ok {
		cfg.explicitP = n
	}
	if v := strings.TrimSpace(getenv("GO_TEST_NICE")); v != "" {
		cfg.niceVal = v
	}
	return cfg
}

func parsePositiveInt(raw string) (int, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

func parsePositiveFloat(raw string) (float64, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f <= 0 {
		return 0, false
	}
	return f, true
}

func parseSecondsOrDuration(raw string) (time.Duration, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	if secs, err := strconv.Atoi(s); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second, true
	}
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return d, true
	}
	return 0, false
}

func isGoTestCommand(cmdArgs []string) bool {
	if len(cmdArgs) < 2 {
		return false
	}
	base := strings.ToLower(filepath.Base(cmdArgs[0]))
	return (base == "go" || base == "go.exe") && cmdArgs[1] == "test"
}

var goTestFlagsWithValue = map[string]bool{
	"-bench": true, "-benchtime": true, "-blockprofile": true, "-blockprofilerate": true,
	"-buildmode": true, "-buildvcs": true, "-compiler": true, "-count": true,
	"-covermode": true, "-coverpkg": true, "-coverprofile": true, "-cpu": true,
	"-cpuprofile": true, "-exec": true, "-fuzz": true, "-fuzzminimizetime": true,
	"-fuzztime": true, "-gcflags": true, "-gocachehash": true, "-installsuffix": true,
	"-ldflags": true, "-list": true, "-memprofile": true, "-memprofilerate": true,
	"-mod": true, "-modfile": true, "-mutexprofile": true, "-mutexprofilefraction": true,
	"-o": true, "-outputdir": true, "-overlay": true, "-parallel": true, "-pgo": true,
	"-pkgdir": true, "-run": true, "-shuffle": true, "-skip": true, "-tags": true,
	"-timeout": true, "-toolexec": true, "-trace": true, "-vet": true,
}

func parseGoTestArgs(args []string) (isRace, isRepoWide, hasP, isHelp bool) {
	expectVal := false
	for _, arg := range args {
		if expectVal {
			expectVal = false
			continue
		}
		if arg == "--" || arg == "-args" {
			break
		}
		switch arg {
		case "-h", "-help", "--help":
			isHelp = true
			return isRace, isRepoWide, hasP, isHelp
		case "-race", "--race", "-race=true", "--race=true", "-race=1", "--race=1":
			isRace = true
		case "-p", "--p":
			hasP = true
			expectVal = true
		default:
			if strings.HasPrefix(arg, "-p=") || strings.HasPrefix(arg, "--p=") {
				hasP = true
				continue
			}
			if goTestFlagsWithValue[arg] {
				expectVal = true
				continue
			}
			if strings.HasPrefix(arg, "-") {
				continue
			}
			if arg == "./..." || arg == "..." {
				isRepoWide = true
			}
		}
	}
	return isRace, isRepoWide, hasP, isHelp
}

func parseProcMemAvailMB(data string) (int, bool) {
	for _, line := range strings.Split(data, "\n") {
		if !strings.HasPrefix(line, "MemAvailable:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return 0, false
		}
		kb, err := strconv.Atoi(fields[1])
		if err != nil {
			return 0, false
		}
		return kb / 1024, true
	}
	return 0, false
}

func parseProcMemPSI(data string) (someAvg10, fullAvg10 float64, ok bool) {
	var hasSome, hasFull bool
	for _, line := range strings.Split(data, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		kind := fields[0]
		if kind != "some" && kind != "full" {
			continue
		}
		for _, tok := range fields[1:] {
			if !strings.HasPrefix(tok, "avg10=") {
				continue
			}
			val, err := strconv.ParseFloat(strings.TrimPrefix(tok, "avg10="), 64)
			if err != nil {
				continue
			}
			if kind == "some" {
				someAvg10 = val
				hasSome = true
			} else {
				fullAvg10 = val
				hasFull = true
			}
		}
	}
	return someAvg10, fullAvg10, hasSome || hasFull
}

func parseProcLoad1(data string) (float64, bool) {
	fields := strings.Fields(data)
	if len(fields) == 0 {
		return 0, false
	}
	v, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func evaluateHostPressure(snap hostSnapshot, cfg gateConfig, isRace bool) []string {
	var reasons []string
	minMem := cfg.minAvailMB
	if isRace {
		minMem = cfg.minAvailMBRace
	}
	if snap.hasMemAvail && snap.memAvailMB < minMem {
		reasons = append(reasons, fmt.Sprintf("MemAvail=%dMiB<%dMiB", snap.memAvailMB, minMem))
	}
	if snap.hasPSI {
		if snap.psiSome >= cfg.maxMemPSISome {
			reasons = append(reasons, fmt.Sprintf("memPSI_some=%.2f%%>=%.1f%%", snap.psiSome, cfg.maxMemPSISome))
		}
		if snap.psiFull >= cfg.maxMemPSIFull {
			reasons = append(reasons, fmt.Sprintf("memPSI_full=%.2f%%>=%.1f%%", snap.psiFull, cfg.maxMemPSIFull))
		}
	}
	if snap.hasLoad1 && snap.numCPU > 0 {
		maxLoad := float64(snap.numCPU) * cfg.maxLoadRatio
		if snap.load1 > maxLoad {
			reasons = append(reasons, fmt.Sprintf("load1=%.2f>%.2f", snap.load1, maxLoad))
		}
	}
	return reasons
}

func computeBoundedP(cfg gateConfig, numCPU, memAvailMB int, isRace, nestedUpgrade bool) int {
	if cfg.explicitP > 0 {
		return cfg.explicitP
	}
	if numCPU < 1 {
		numCPU = 4
	}
	if isRace {
		p := numCPU / 4
		if p < 1 {
			p = 1
		}
		if p > 4 {
			p = 4
		}
		if memAvailMB > 0 && memAvailMB < 6144 && p > 2 {
			p = 2
		}
		if nestedUpgrade && p > 2 {
			p = 2
		}
		return p
	}
	p := numCPU / 2
	if p < 2 {
		p = 2
	}
	if p > 8 {
		p = 8
	}
	if memAvailMB > 0 && memAvailMB < 4096 && p > 4 {
		p = 4
	}
	return p
}

func injectBoundedP(cmdArgs []string, targetP int) []string {
	if len(cmdArgs) < 2 || targetP <= 0 {
		return append([]string(nil), cmdArgs...)
	}
	out := make([]string, 0, len(cmdArgs)+2)
	out = append(out, cmdArgs[0], cmdArgs[1], "-p", strconv.Itoa(targetP))
	out = append(out, cmdArgs[2:]...)
	return out
}

func acquireGoTestGate(ctx context.Context, cfg gateConfig, probe hostProbe, getenv func(string) string, isRace, isRepoWide bool) (gateLease, error) {
	lockMode := "shared"
	if isRace || isRepoWide {
		lockMode = "exclusive"
	}
	if cfg.forceMode == "exclusive" || cfg.forceMode == "shared" {
		lockMode = cfg.forceMode
	}

	// Prevent self-deadlock when invoked inside an already-guarded process tree.
	if held := strings.TrimSpace(getenv(envGuardHeld)); held != "" {
		snap := probe.snapshot()
		nestedUpgrade := held == "shared" && lockMode == "exclusive"
		return gateLease{
			heldMode:      held,
			memAvailMB:    snap.memAvailMB,
			hasMemAvail:   snap.hasMemAvail,
			nestedUpgrade: nestedUpgrade,
			release:       func() {},
		}, nil
	}

	if err := os.MkdirAll(filepath.Dir(cfg.lockFile), 0o755); err != nil {
		return gateLease{}, fmt.Errorf("[go-test-guard] prepare lock dir %s: %w", cfg.lockFile, err)
	}
	lockFile, err := os.OpenFile(cfg.lockFile, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return gateLease{}, fmt.Errorf("[go-test-guard] open lock file %s: %w", cfg.lockFile, err)
	}

	releaseFile := func() {
		unlockFlockFile(lockFile)
		_ = lockFile.Close()
	}

	start := time.Now()
	deadline := start.Add(cfg.waitTimeout)
	exclusive := lockMode == "exclusive"

	// 1. Acquire cross-session POSIX flock (poll LOCK_NB so ctx cancellation is immediate).
	for {
		acquired, lockErr := tryFlockFile(lockFile, exclusive)
		if lockErr != nil {
			_ = lockFile.Close()
			return gateLease{}, fmt.Errorf("[go-test-guard] acquire %s lock: %w", lockMode, lockErr)
		}
		if acquired {
			break
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			_ = lockFile.Close()
			return gateLease{}, fmt.Errorf("[go-test-guard] timed out after %s waiting for host go-test %s lock (%s)",
				cfg.waitTimeout.Round(time.Second), lockMode, cfg.lockFile)
		}
		sleepFor := flockRetryInterval
		if remaining < sleepFor {
			sleepFor = remaining
		}
		if err := sleepWithContext(ctx, sleepFor); err != nil {
			_ = lockFile.Close()
			return gateLease{}, fmt.Errorf("[go-test-guard] cancelled while waiting for %s lock: %w", lockMode, err)
		}
	}

	// 2. Check host memory/PSI/load headroom while holding lock (eliminates TOCTOU stampedes).
	var lastSnap hostSnapshot
	for {
		lastSnap = probe.snapshot()
		reasons := evaluateHostPressure(lastSnap, cfg, isRace)
		if len(reasons) == 0 {
			break
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			releaseFile()
			return gateLease{}, fmt.Errorf("[go-test-guard] timed out after %s waiting for host resources (%s): %s",
				time.Since(start).Round(time.Millisecond), lockMode, strings.Join(reasons, ", "))
		}
		sleepFor := jitteredPoll(cfg.pollInterval)
		if remaining < sleepFor {
			sleepFor = remaining
		}
		if err := sleepWithContext(ctx, sleepFor); err != nil {
			releaseFile()
			return gateLease{}, fmt.Errorf("[go-test-guard] cancelled while waiting for host resources (%s): %w",
				strings.Join(reasons, ", "), err)
		}
	}

	return gateLease{
		heldMode:    lockMode,
		memAvailMB:  lastSnap.memAvailMB,
		hasMemAvail: lastSnap.hasMemAvail,
		waited:      time.Since(start),
		release:     releaseFile,
	}, nil
}

func jitteredPoll(base time.Duration) time.Duration {
	if base <= 0 {
		base = defaultPollInterval
	}
	if base < time.Second {
		return base
	}
	// +/- 25% bounded jitter (4s -> 3..5s)
	spread := base / 4
	if spread <= 0 {
		return base
	}
	delta := time.Duration(rand.Int63n(int64(2*spread)+1)) - spread
	out := base + delta
	if out < 50*time.Millisecond {
		return 50 * time.Millisecond
	}
	return out
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func withNiceCommand(cmdArgs []string, niceVal string) []string {
	if runtime.GOOS == "windows" || len(cmdArgs) == 0 {
		return cmdArgs
	}
	val := strings.TrimSpace(niceVal)
	if val == "" || strings.EqualFold(val, "off") {
		return cmdArgs
	}
	nicePath, err := exec.LookPath("nice")
	if err != nil {
		return cmdArgs
	}
	out := make([]string, 0, len(cmdArgs)+3)
	out = append(out, nicePath, "-n", val)
	out = append(out, cmdArgs...)
	return out
}

func setEnvVar(env []string, key, val string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	replaced := false
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			if !replaced {
				out = append(out, prefix+val)
				replaced = true
			}
			continue
		}
		out = append(out, kv)
	}
	if !replaced {
		out = append(out, prefix+val)
	}
	return out
}
