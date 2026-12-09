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
	"sync"
	"time"
)

const (
	envGuardHeld = "NORAFLOW_GO_TEST_GUARD_HELD"

	defaultMinAvailMBRace  = 4096
	defaultMinAvailMB      = 2048
	defaultMaxMemPSISome   = 10.0
	defaultMaxMemPSIFull   = 2.0
	defaultMaxLoadRatio    = 0.85
	defaultWaitTimeout     = 300 * time.Second
	defaultPollInterval    = 4 * time.Second
	flockRetryInterval     = 200 * time.Millisecond
	tightHostMemTotalMB    = 16384
	repoWidePkgThreshold   = 10
	defaultCgroupSwapMax   = "2G"
	systemdHelpProbeTimout = 2 * time.Second
)

type hostSnapshot struct {
	memTotalMB  int
	hasMemTotal bool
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
		raw := string(data)
		if mb, ok := parseProcMemTotalMB(raw); ok {
			snap.memTotalMB = mb
			snap.hasMemTotal = true
		}
		if mb, ok := parseProcMemAvailMB(raw); ok {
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
	lockFile        string
	forceMode       string
	minAvailMBRace  int
	minAvailMB      int
	maxMemPSISome   float64
	maxMemPSIFull   float64
	maxLoadRatio    float64
	waitTimeout     time.Duration
	pollInterval    time.Duration
	explicitP       int
	explicitPar     int
	disablePar      bool
	explicitMaxProc int
	disableMaxProc  bool
	explicitGOGC    string
	disableGOGC     bool
	explicitMemLim  string
	disableMemLim   bool
	cgroupDisabled  bool
	cgroupMemHigh   string
	cgroupMemMax    string
	cgroupSwapMax   string
	niceVal         string
}

type gateLease struct {
	heldMode      string
	memTotalMB    int
	hasMemTotal   bool
	memAvailMB    int
	hasMemAvail   bool
	nested        bool
	nestedUpgrade bool
	waited        time.Duration
	release       func()
}

type goCmdMeta struct {
	isRace      bool
	isRepoWide  bool
	hasP        bool
	hasParallel bool
	isHelp      bool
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
		cgroupSwapMax:  defaultCgroupSwapMax,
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
	if v := strings.TrimSpace(getenv("GO_TEST_PARALLEL")); v != "" {
		if isFalsyEnv(v) {
			cfg.disablePar = true
		} else if n, ok := parsePositiveInt(v); ok {
			cfg.explicitPar = n
		}
	}
	if v := strings.TrimSpace(getenv("GO_TEST_GOMAXPROCS")); v != "" {
		if isFalsyEnv(v) {
			cfg.disableMaxProc = true
		} else if n, ok := parsePositiveInt(v); ok {
			cfg.explicitMaxProc = n
		}
	}
	if v := strings.TrimSpace(getenv("GO_TEST_GOGC")); v != "" {
		if isFalsyEnv(v) {
			cfg.disableGOGC = true
		} else {
			cfg.explicitGOGC = v
		}
	}
	if v := strings.TrimSpace(getenv("GO_TEST_GOMEMLIMIT")); v != "" {
		if isFalsyEnv(v) {
			cfg.disableMemLim = true
		} else {
			cfg.explicitMemLim = v
		}
	}
	if v := strings.TrimSpace(getenv("GO_TEST_CGROUP")); v != "" && isFalsyEnv(v) {
		cfg.cgroupDisabled = true
	}
	if v := strings.TrimSpace(getenv("GO_TEST_CGROUP_MEM_HIGH")); v != "" {
		cfg.cgroupMemHigh = v
	}
	if v := strings.TrimSpace(getenv("GO_TEST_CGROUP_MEM_MAX")); v != "" {
		cfg.cgroupMemMax = v
	}
	if v := strings.TrimSpace(getenv("GO_TEST_CGROUP_SWAP_MAX")); v != "" {
		cfg.cgroupSwapMax = v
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

func isGoBuildCommand(cmdArgs []string) bool {
	if len(cmdArgs) < 2 {
		return false
	}
	base := strings.ToLower(filepath.Base(cmdArgs[0]))
	return (base == "go" || base == "go.exe") && cmdArgs[1] == "build"
}

var goTestFlagsWithValue = map[string]bool{
	"-bench": true, "-benchtime": true, "-blockprofile": true, "-blockprofilerate": true,
	"-buildmode": true, "-buildvcs": true, "-compiler": true, "-count": true,
	"-covermode": true, "-coverpkg": true, "-coverprofile": true, "-cpu": true,
	"-cpuprofile": true, "-exec": true, "-fuzz": true, "-fuzzminimizetime": true,
	"-fuzztime": true, "-gcflags": true, "-gocachehash": true, "-installsuffix": true,
	"-ldflags": true, "-list": true, "-memprofile": true, "-memprofilerate": true,
	"-mod": true, "-modfile": true, "-mutexprofile": true, "-mutexprofilefraction": true,
	"-o": true, "-outputdir": true, "-overlay": true, "-pgo": true,
	"-pkgdir": true, "-run": true, "-shuffle": true, "-skip": true, "-tags": true,
	"-timeout": true, "-toolexec": true, "-trace": true, "-vet": true,
}

func parseGoCmdArgs(args []string) goCmdMeta {
	var meta goCmdMeta
	expectVal := false
	pkgCount := 0
	ellipsisCount := 0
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
			meta.isHelp = true
			return meta
		case "-race", "--race", "-race=true", "--race=true", "-race=1", "--race=1":
			meta.isRace = true
		case "-p", "--p":
			meta.hasP = true
			expectVal = true
		case "-parallel", "--parallel":
			meta.hasParallel = true
			expectVal = true
		default:
			if strings.HasPrefix(arg, "-p=") || strings.HasPrefix(arg, "--p=") {
				meta.hasP = true
				continue
			}
			if strings.HasPrefix(arg, "-parallel=") || strings.HasPrefix(arg, "--parallel=") {
				meta.hasParallel = true
				continue
			}
			if goTestFlagsWithValue[arg] {
				expectVal = true
				continue
			}
			if strings.HasPrefix(arg, "-") {
				continue
			}
			pkgCount++
			if arg == "./..." || arg == "..." {
				meta.isRepoWide = true
				ellipsisCount++
			} else if strings.Contains(arg, "...") {
				ellipsisCount++
			}
		}
	}
	if ellipsisCount >= 2 || pkgCount >= repoWidePkgThreshold {
		meta.isRepoWide = true
	}
	return meta
}

func parseProcMemFieldMB(data, prefix string) (int, bool) {
	for _, line := range strings.Split(data, "\n") {
		if !strings.HasPrefix(line, prefix) {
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

func parseProcMemTotalMB(data string) (int, bool) {
	return parseProcMemFieldMB(data, "MemTotal:")
}

func parseProcMemAvailMB(data string) (int, bool) {
	return parseProcMemFieldMB(data, "MemAvailable:")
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

func isTightRAMHost(memTotalMB int) bool {
	return memTotalMB > 0 && memTotalMB <= tightHostMemTotalMB
}

func computeBoundedP(cfg gateConfig, numCPU, memTotalMB, memAvailMB int, isRace, isRepoWide, nestedUpgrade bool) int {
	if cfg.explicitP > 0 {
		return cfg.explicitP
	}
	if numCPU < 1 {
		numCPU = 4
	}
	tightHost := isTightRAMHost(memTotalMB)
	if isRace {
		p := numCPU / 4
		if p < 1 {
			p = 1
		}
		if p > 4 {
			p = 4
		}
		if isRepoWide {
			if tightHost || (memAvailMB > 0 && memAvailMB < 12288) {
				p = 1
			} else if p > 2 {
				p = 2
			}
		} else {
			if (tightHost || (memAvailMB > 0 && memAvailMB < 6144)) && p > 2 {
				p = 2
			}
			if memAvailMB > 0 && memAvailMB < 4608 {
				p = 1
			}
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
	if (tightHost || (memAvailMB > 0 && memAvailMB < 4096)) && p > 4 {
		p = 4
	}
	if isRepoWide {
		if tightHost && p > 3 {
			p = 3
		}
		if memAvailMB > 0 && memAvailMB < 4096 && p > 2 {
			p = 2
		}
	}
	return p
}

func computeBoundedParallel(cfg gateConfig, memTotalMB, memAvailMB int, isRace, isRepoWide bool) int {
	if cfg.disablePar {
		return 0
	}
	if cfg.explicitPar > 0 {
		return cfg.explicitPar
	}
	tightHost := isTightRAMHost(memTotalMB)
	if isRace {
		if isRepoWide || tightHost || (memAvailMB > 0 && memAvailMB < 8192) {
			return 2
		}
		return 4
	}
	if isRepoWide || tightHost {
		return 4
	}
	return 0
}

func injectBoundedFlags(cmdArgs []string, targetP, targetParallel int) []string {
	if len(cmdArgs) < 2 {
		return append([]string(nil), cmdArgs...)
	}
	out := make([]string, 0, len(cmdArgs)+4)
	out = append(out, cmdArgs[0], cmdArgs[1])
	if targetP > 0 {
		out = append(out, "-p", strconv.Itoa(targetP))
	}
	if targetParallel > 0 {
		out = append(out, "-parallel", strconv.Itoa(targetParallel))
	}
	out = append(out, cmdArgs[2:]...)
	return out
}

func applyGoRuntimeEnv(env []string, cfg gateConfig, numCPU, memTotalMB, targetP int, isRace, isRepoWide bool) []string {
	if numCPU < 1 {
		numCPU = 4
	}
	tightHost := isTightRAMHost(memTotalMB)

	if getEnvVar(env, "GOMAXPROCS") == "" && !cfg.disableMaxProc {
		mp := cfg.explicitMaxProc
		if mp <= 0 {
			if isRace || (isRepoWide && tightHost) {
				mp = minInt(numCPU, 4)
			} else if tightHost {
				mp = minInt(numCPU, 6)
			}
		}
		if mp > 0 {
			env = setEnvVar(env, "GOMAXPROCS", strconv.Itoa(mp))
		}
	}

	if getEnvVar(env, "GOGC") == "" && !cfg.disableGOGC {
		gogc := cfg.explicitGOGC
		if gogc == "" && (isRace || isRepoWide) {
			gogc = "50"
		}
		if gogc != "" {
			env = setEnvVar(env, "GOGC", gogc)
		}
	}

	if getEnvVar(env, "GOMEMLIMIT") == "" && !cfg.disableMemLim {
		memLimit := cfg.explicitMemLim
		if memLimit == "" {
			if tightHost {
				if targetP <= 1 {
					memLimit = "3072MiB"
				} else {
					memLimit = "2048MiB"
				}
			} else if isRace || isRepoWide {
				memLimit = "4096MiB"
			}
		}
		if memLimit != "" {
			env = setEnvVar(env, "GOMEMLIMIT", memLimit)
		}
	}

	return env
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func computeCgroupLimits(cfg gateConfig, memTotalMB int) (memHigh, memMax, swapMax string) {
	memHigh = cfg.cgroupMemHigh
	memMax = cfg.cgroupMemMax
	swapMax = cfg.cgroupSwapMax

	if memHigh == "" || memMax == "" {
		if memTotalMB > 0 {
			calcHigh := memTotalMB * 50 / 100
			calcMax := memTotalMB * 65 / 100
			if calcHigh < 1024 {
				calcHigh = 1024
			}
			if calcHigh > 16384 {
				calcHigh = 16384
			}
			if calcMax < 1536 {
				calcMax = 1536
			}
			if calcMax > 24576 {
				calcMax = 24576
			}
			if calcHigh >= calcMax {
				calcHigh = calcMax - 256
			}
			if memHigh == "" {
				memHigh = fmt.Sprintf("%dM", calcHigh)
			}
			if memMax == "" {
				memMax = fmt.Sprintf("%dM", calcMax)
			}
		} else {
			if memHigh == "" {
				memHigh = "4G"
			}
			if memMax == "" {
				memMax = "6G"
			}
		}
	}

	if isFalsyEnv(memHigh) {
		memHigh = ""
	}
	if isFalsyEnv(memMax) {
		memMax = ""
	}
	if isFalsyEnv(swapMax) {
		swapMax = ""
	}
	return memHigh, memMax, swapMax
}

func buildSystemdScopeCommand(systemdRunPath string, expandEnvNo bool, memHigh, memMax, swapMax string, cmdArgs []string) []string {
	out := make([]string, 0, len(cmdArgs)+16)
	out = append(out, systemdRunPath, "--user", "--scope", "--quiet", "--collect", "--same-dir")
	if expandEnvNo {
		out = append(out, "--expand-environment=no")
	}
	if memHigh != "" {
		out = append(out, "-p", "MemoryHigh="+memHigh)
	}
	if memMax != "" {
		out = append(out, "-p", "MemoryMax="+memMax)
	}
	if swapMax != "" {
		out = append(out, "-p", "MemorySwapMax="+swapMax)
	}
	out = append(out, "--")
	out = append(out, cmdArgs...)
	return out
}

var (
	systemdExpandOnce      sync.Once
	systemdExpandSupported bool
)

func probeSystemdExpandEnvFlag(ctx context.Context, systemdRunPath string) bool {
	systemdExpandOnce.Do(func() {
		probeCtx, cancel := context.WithTimeout(ctx, systemdHelpProbeTimout)
		defer cancel()
		out, _ := exec.CommandContext(probeCtx, systemdRunPath, "--help").CombinedOutput()
		systemdExpandSupported = strings.Contains(string(out), "--expand-environment")
	})
	return systemdExpandSupported
}

func withCgroupContainment(ctx context.Context, cmdArgs, env []string, cfg gateConfig, memTotalMB int, isNested bool) ([]string, []string) {
	if runtime.GOOS != "linux" || isNested || cfg.cgroupDisabled || len(cmdArgs) == 0 {
		return cmdArgs, env
	}
	systemdRunPath, err := exec.LookPath("systemd-run")
	if err != nil {
		return cmdArgs, env
	}
	uid := os.Getuid()
	if uid < 0 {
		return cmdArgs, env
	}
	runtimeDir := getEnvVar(env, "XDG_RUNTIME_DIR")
	if runtimeDir == "" {
		cand := fmt.Sprintf("/run/user/%d", uid)
		if info, statErr := os.Stat(filepath.Join(cand, "bus")); statErr == nil && (info.Mode()&os.ModeSocket) != 0 {
			runtimeDir = cand
			env = setEnvVar(env, "XDG_RUNTIME_DIR", runtimeDir)
		}
	}
	if runtimeDir == "" {
		return cmdArgs, env
	}
	if info, statErr := os.Stat(filepath.Join(runtimeDir, "bus")); statErr != nil || (info.Mode()&os.ModeSocket) == 0 {
		return cmdArgs, env
	}
	ctrlPath := fmt.Sprintf("/sys/fs/cgroup/user.slice/user-%d.slice/user@%d.service/cgroup.controllers", uid, uid)
	data, err := os.ReadFile(ctrlPath)
	if err != nil {
		return cmdArgs, env
	}
	hasMemory := false
	for _, field := range strings.Fields(string(data)) {
		if field == "memory" {
			hasMemory = true
			break
		}
	}
	if !hasMemory {
		return cmdArgs, env
	}

	memHigh, memMax, swapMax := computeCgroupLimits(cfg, memTotalMB)
	if memHigh == "" && memMax == "" && swapMax == "" {
		return cmdArgs, env
	}
	expandEnvNo := probeSystemdExpandEnvFlag(ctx, systemdRunPath)
	return buildSystemdScopeCommand(systemdRunPath, expandEnvNo, memHigh, memMax, swapMax, cmdArgs), env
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
			memTotalMB:    snap.memTotalMB,
			hasMemTotal:   snap.hasMemTotal,
			memAvailMB:    snap.memAvailMB,
			hasMemAvail:   snap.hasMemAvail,
			nested:        true,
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
		memTotalMB:  lastSnap.memTotalMB,
		hasMemTotal: lastSnap.hasMemTotal,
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

func getEnvVar(env []string, key string) string {
	prefix := key + "="
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			return strings.TrimPrefix(kv, prefix)
		}
	}
	return ""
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
