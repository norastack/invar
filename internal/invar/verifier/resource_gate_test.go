package verifier

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type stubHostProbe struct {
	mu    sync.Mutex
	snaps []hostSnapshot
	idx   int
}

func (s *stubHostProbe) snapshot() hostSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.snaps) == 0 {
		return hostSnapshot{numCPU: 16}
	}
	if s.idx >= len(s.snaps) {
		return s.snaps[len(s.snaps)-1]
	}
	snap := s.snaps[s.idx]
	s.idx++
	return snap
}

func TestResourceGateParseGoCmdArgs(t *testing.T) {
	tests := []struct {
		name            string
		args            []string
		wantRace        bool
		wantRepoWide    bool
		wantHasP        bool
		wantHasParallel bool
		wantHelp        bool
	}{
		{
			name:         "race full repo",
			args:         []string{"-race", "-count=1", "./..."},
			wantRace:     true,
			wantRepoWide: true,
		},
		{
			name:         "multi-ellipsis invar verify patterns are repo wide",
			args:         []string{"-race", "-count=1", "./cmd/...", "./internal/...", "./pkg/..."},
			wantRace:     true,
			wantRepoWide: true,
		},
		{
			name:         "expanded 10+ explicit packages are repo wide",
			args:         []string{"p1", "p2", "p3", "p4", "p5", "p6", "p7", "p8", "p9", "p10"},
			wantRepoWide: true,
		},
		{
			name:     "targeted non-race package",
			args:     []string{"-count=1", "./internal/invar/verifier/..."},
			wantRace: false,
		},
		{
			name:            "explicit -p and -parallel separate flags",
			args:            []string{"-p", "2", "-parallel", "3", "-race", "./internal/foo/..."},
			wantRace:        true,
			wantHasP:        true,
			wantHasParallel: true,
		},
		{
			name:            "explicit -p and -parallel equals flags",
			args:            []string{"--race=true", "-p=3", "--parallel=2", "./pkg/..."},
			wantRace:        true,
			wantHasP:        true,
			wantHasParallel: true,
		},
		{
			name:         "flag value ./... is not repo wide",
			args:         []string{"-run", "./...", "./internal/foo/..."},
			wantRepoWide: false,
		},
		{
			name:            "flags after -args are ignored",
			args:            []string{"./internal/foo/...", "-args", "-race", "-p", "1", "-parallel", "1"},
			wantRace:        false,
			wantHasP:        false,
			wantHasParallel: false,
		},
		{
			name:     "help flag bypasses injection",
			args:     []string{"-help"},
			wantHelp: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := parseGoCmdArgs(tc.args)
			if got.isRace != tc.wantRace || got.isRepoWide != tc.wantRepoWide || got.hasP != tc.wantHasP || got.hasParallel != tc.wantHasParallel || got.isHelp != tc.wantHelp {
				t.Fatalf("parseGoCmdArgs(%v) = %+v, want (race=%v, repoWide=%v, hasP=%v, hasParallel=%v, help=%v)",
					tc.args, got, tc.wantRace, tc.wantRepoWide, tc.wantHasP, tc.wantHasParallel, tc.wantHelp)
			}
		})
	}
}

func TestResourceGateProcParsers(t *testing.T) {
	meminfo := "MemTotal:       12249864 kB\nMemFree:          350000 kB\nMemAvailable:   10485760 kB\n"
	total, ok := parseProcMemTotalMB(meminfo)
	if !ok || total != 11962 {
		t.Fatalf("parseProcMemTotalMB = (%d, %v), want (11962, true)", total, ok)
	}
	avail, ok := parseProcMemAvailMB(meminfo)
	if !ok || avail != 10240 {
		t.Fatalf("parseProcMemAvailMB = (%d, %v), want (10240, true)", avail, ok)
	}

	psi := "some avg10=12.34 avg60=5.00 avg300=1.20 total=1234\nfull avg10=1.50 avg60=0.40 avg300=0.10 total=567\n"
	some, full, ok := parseProcMemPSI(psi)
	if !ok || some != 12.34 || full != 1.50 {
		t.Fatalf("parseProcMemPSI = (%.2f, %.2f, %v), want (12.34, 1.50, true)", some, full, ok)
	}

	load1, ok := parseProcLoad1("4.25 3.10 2.05 2/412 9876\n")
	if !ok || load1 != 4.25 {
		t.Fatalf("parseProcLoad1 = (%.2f, %v), want (4.25, true)", load1, ok)
	}
}

func TestResourceGateEvaluatePressureAndBoundedFlags(t *testing.T) {
	cfg := loadGateConfig(func(string) string { return "" })

	healthy := hostSnapshot{
		memTotalMB:  32768,
		hasMemTotal: true,
		memAvailMB:  20480,
		hasMemAvail: true,
		psiSome:     1.5,
		psiFull:     0.1,
		hasPSI:      true,
		load1:       4.0,
		hasLoad1:    true,
		numCPU:      16,
	}
	if reasons := evaluateHostPressure(healthy, cfg, true); len(reasons) != 0 {
		t.Fatalf("expected healthy host, got reasons: %v", reasons)
	}

	busy := hostSnapshot{
		memTotalMB:  12288,
		hasMemTotal: true,
		memAvailMB:  3072,
		hasMemAvail: true,
		psiSome:     14.2,
		psiFull:     3.5,
		hasPSI:      true,
		load1:       15.0,
		hasLoad1:    true,
		numCPU:      16,
	}
	reasons := evaluateHostPressure(busy, cfg, true)
	if len(reasons) != 4 {
		t.Fatalf("expected 4 pressure reasons, got %d: %v", len(reasons), reasons)
	}
	// Non-race allows MemAvailable >= 2048 MiB, so only PSI some/full and load1 trip.
	nonRaceReasons := evaluateHostPressure(busy, cfg, false)
	if len(nonRaceReasons) != 3 {
		t.Fatalf("expected 3 non-race pressure reasons, got %d: %v", len(nonRaceReasons), nonRaceReasons)
	}

	// Spacious 32 GiB workstation (16 CPU, 24 GiB avail):
	if got := computeBoundedP(cfg, 16, 32768, 24576, true, false, false); got != 4 {
		t.Fatalf("32GiB targeted race -p = %d, want 4", got)
	}
	if got := computeBoundedP(cfg, 16, 32768, 24576, true, true, false); got != 2 {
		t.Fatalf("32GiB repo-wide race -p = %d, want 2", got)
	}
	if got := computeBoundedP(cfg, 16, 32768, 24576, false, false, false); got != 8 {
		t.Fatalf("32GiB targeted non-race -p = %d, want 8", got)
	}

	// Tight 12 GiB WSL2 host (12 CPU, 11962 MiB total, 9000 MiB avail):
	if got := computeBoundedP(cfg, 12, 11962, 9000, true, true, false); got != 1 {
		t.Fatalf("12GiB repo-wide race -p = %d, want 1", got)
	}
	if got := computeBoundedP(cfg, 12, 11962, 9000, true, false, false); got != 2 {
		t.Fatalf("12GiB targeted race -p = %d, want 2", got)
	}
	if got := computeBoundedP(cfg, 12, 11962, 9000, false, true, false); got != 3 {
		t.Fatalf("12GiB repo-wide non-race -p = %d, want 3", got)
	}
	if got := computeBoundedP(cfg, 12, 11962, 9000, false, false, false); got != 4 {
		t.Fatalf("12GiB targeted non-race -p = %d, want 4", got)
	}
	if got := computeBoundedP(cfg, 16, 32768, 3072, false, true, false); got != 2 {
		t.Fatalf("tight avail repo-wide non-race -p = %d, want 2", got)
	}

	// Parallel bounds:
	if got := computeBoundedParallel(cfg, 11962, 9000, true, true); got != 2 {
		t.Fatalf("12GiB repo-wide race -parallel = %d, want 2", got)
	}
	if got := computeBoundedParallel(cfg, 32768, 24576, true, false); got != 4 {
		t.Fatalf("32GiB targeted race -parallel = %d, want 4", got)
	}
	if got := computeBoundedParallel(cfg, 11962, 9000, false, false); got != 4 {
		t.Fatalf("12GiB non-race -parallel = %d, want 4", got)
	}
	if got := computeBoundedParallel(cfg, 32768, 24576, false, false); got != 0 {
		t.Fatalf("32GiB targeted non-race -parallel = %d, want 0 (unmodified)", got)
	}

	injectedTest := injectBoundedFlags([]string{"/usr/bin/go", "test", "-race", "./..."}, 1, 2)
	if got, want := strings.Join(injectedTest, " "), "/usr/bin/go test -p 1 -parallel 2 -race ./..."; got != want {
		t.Fatalf("injectBoundedFlags(test) = %q, want %q", got, want)
	}
	injectedBuild := injectBoundedFlags([]string{"/usr/bin/go", "build", "./..."}, 3, 0)
	if got, want := strings.Join(injectedBuild, " "), "/usr/bin/go build -p 3 ./..."; got != want {
		t.Fatalf("injectBoundedFlags(build) = %q, want %q", got, want)
	}
}

func TestResourceGateRuntimeEnvAndCgroupComputation(t *testing.T) {
	cfg := loadGateConfig(func(string) string { return "" })

	// 12 GiB host repo-wide race (-p 1) injects GOMAXPROCS=4, GOGC=50, GOMEMLIMIT=3072MiB.
	env := applyGoRuntimeEnv([]string{"PATH=/usr/bin"}, cfg, 12, 11962, 1, true, true)
	if got := getEnvVar(env, "GOMAXPROCS"); got != "4" {
		t.Fatalf("GOMAXPROCS = %q, want 4", got)
	}
	if got := getEnvVar(env, "GOGC"); got != "50" {
		t.Fatalf("GOGC = %q, want 50", got)
	}
	if got := getEnvVar(env, "GOMEMLIMIT"); got != "3072MiB" {
		t.Fatalf("GOMEMLIMIT = %q, want 3072MiB", got)
	}

	// Pre-existing caller env vars are preserved untouched.
	callerEnv := []string{"GOMAXPROCS=2", "GOGC=100", "GOMEMLIMIT=5GiB"}
	preserved := applyGoRuntimeEnv(callerEnv, cfg, 12, 11962, 1, true, true)
	if getEnvVar(preserved, "GOMAXPROCS") != "2" || getEnvVar(preserved, "GOGC") != "100" || getEnvVar(preserved, "GOMEMLIMIT") != "5GiB" {
		t.Fatalf("caller env vars were not preserved: %v", preserved)
	}

	// Opt-out env overrides suppress injection.
	offCfg := loadGateConfig(func(k string) string {
		switch k {
		case "GO_TEST_GOMAXPROCS", "GO_TEST_GOGC", "GO_TEST_GOMEMLIMIT", "GO_TEST_PARALLEL", "GO_TEST_CGROUP_SWAP_MAX":
			return "off"
		default:
			return ""
		}
	})
	optOutEnv := applyGoRuntimeEnv([]string{"PATH=/usr/bin"}, offCfg, 12, 11962, 1, true, true)
	if getEnvVar(optOutEnv, "GOMAXPROCS") != "" || getEnvVar(optOutEnv, "GOGC") != "" || getEnvVar(optOutEnv, "GOMEMLIMIT") != "" {
		t.Fatalf("expected runtime env opt-out to leave vars unset: %v", optOutEnv)
	}
	if got := computeBoundedParallel(offCfg, 11962, 9000, true, true); got != 0 {
		t.Fatalf("GO_TEST_PARALLEL=off yielded %d, want 0", got)
	}

	// Dynamic cgroup limits on 12 GiB WSL2 (11962 MiB): 50% = 5981M, 65% = 7775M, swap = 2G.
	high, maxLim, swap := computeCgroupLimits(cfg, 11962)
	if high != "5981M" || maxLim != "7775M" || swap != "2G" {
		t.Fatalf("computeCgroupLimits(11962) = (%q, %q, %q), want (5981M, 7775M, 2G)", high, maxLim, swap)
	}
	_, _, offSwap := computeCgroupLimits(offCfg, 11962)
	if offSwap != "" {
		t.Fatalf("GO_TEST_CGROUP_SWAP_MAX=off yielded %q, want empty", offSwap)
	}

	scoped := buildSystemdScopeCommand("/usr/bin/systemd-run", true, high, maxLim, swap, []string{"/usr/bin/nice", "-n", "10", "/usr/bin/go", "test", "./..."})
	wantScoped := "/usr/bin/systemd-run --user --scope --quiet --collect --same-dir --expand-environment=no -p MemoryHigh=5981M -p MemoryMax=7775M -p MemorySwapMax=2G -- /usr/bin/nice -n 10 /usr/bin/go test ./..."
	if got := strings.Join(scoped, " "); got != wantScoped {
		t.Fatalf("buildSystemdScopeCommand = %q, want %q", got, wantScoped)
	}
}

func TestResourceGateBypassEnv(t *testing.T) {
	if isGoTestGuardEnabled(func(k string) string {
		if k == "CI" {
			return "true"
		}
		return ""
	}) {
		t.Fatal("expected CI=true to disable resource guard")
	}
	if isGoTestGuardEnabled(func(k string) string {
		if k == "GO_TEST_GUARD" {
			return "off"
		}
		return ""
	}) {
		t.Fatal("expected GO_TEST_GUARD=off to disable resource guard")
	}
	if !isGoTestGuardEnabled(func(string) string { return "" }) {
		t.Fatal("expected resource guard enabled by default")
	}
}

func TestResourceGateLockExclusionAndResourceWait(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "gate.lock")
	cfg := loadGateConfig(func(string) string { return "" })
	cfg.lockFile = lockPath
	cfg.waitTimeout = 2 * time.Second
	cfg.pollInterval = 20 * time.Millisecond

	healthyProbe := &stubHostProbe{
		snaps: []hostSnapshot{{
			memTotalMB: 12288, hasMemTotal: true,
			memAvailMB: 8192, hasMemAvail: true,
			psiSome: 0.5, psiFull: 0.0, hasPSI: true,
			load1: 2.0, hasLoad1: true, numCPU: 16,
		}},
	}
	emptyEnv := func(string) string { return "" }

	// 1. Two shared leases can coexist simultaneously.
	sh1, err := acquireGoTestGate(context.Background(), cfg, healthyProbe, emptyEnv, false, false)
	if err != nil {
		t.Fatalf("first shared acquire failed: %v", err)
	}
	sh2, err := acquireGoTestGate(context.Background(), cfg, healthyProbe, emptyEnv, false, false)
	if err != nil {
		sh1.release()
		t.Fatalf("second shared acquire failed: %v", err)
	}
	sh1.release()
	sh2.release()

	// 2. Exclusive lease blocks a second exclusive lease until released.
	ex1, err := acquireGoTestGate(context.Background(), cfg, healthyProbe, emptyEnv, true, true)
	if err != nil {
		t.Fatalf("first exclusive acquire failed: %v", err)
	}
	if ex1.heldMode != "exclusive" || ex1.nested {
		ex1.release()
		t.Fatalf("heldMode=%q nested=%v, want exclusive/false", ex1.heldMode, ex1.nested)
	}

	acquiredCh := make(chan gateLease, 1)
	errCh := make(chan error, 1)
	go func() {
		l, e := acquireGoTestGate(context.Background(), cfg, healthyProbe, emptyEnv, true, true)
		if e != nil {
			errCh <- e
			return
		}
		acquiredCh <- l
	}()

	select {
	case l := <-acquiredCh:
		l.release()
		ex1.release()
		t.Fatal("second exclusive lease acquired while first was still held")
	case err := <-errCh:
		ex1.release()
		t.Fatalf("unexpected error waiting for lock: %v", err)
	case <-time.After(120 * time.Millisecond):
		// Expected: blocked until ex1 releases.
	}

	ex1.release()
	select {
	case ex2 := <-acquiredCh:
		ex2.release()
	case err := <-errCh:
		t.Fatalf("second exclusive acquire failed after release: %v", err)
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("second exclusive lease did not unblock after first released")
	}

	// 3. Resource deferral waits until memory recovers on a subsequent poll.
	recoveringProbe := &stubHostProbe{
		snaps: []hostSnapshot{
			{memAvailMB: 1024, hasMemAvail: true, numCPU: 16},
			{memAvailMB: 8192, hasMemAvail: true, numCPU: 16},
		},
	}
	lease, err := acquireGoTestGate(context.Background(), cfg, recoveringProbe, emptyEnv, true, false)
	if err != nil {
		t.Fatalf("expected recovery acquire to succeed, got: %v", err)
	}
	lease.release()

	// 4. Nested invocation skips re-lock and marks nested=true to skip cgroup re-wrap.
	exHeld, err := acquireGoTestGate(context.Background(), cfg, healthyProbe, emptyEnv, true, true)
	if err != nil {
		t.Fatalf("outer exclusive acquire failed: %v", err)
	}
	defer exHeld.release()

	nestedEnv := func(k string) string {
		if k == envGuardHeld {
			return "exclusive"
		}
		return ""
	}
	nested, err := acquireGoTestGate(context.Background(), cfg, healthyProbe, nestedEnv, true, true)
	if err != nil {
		t.Fatalf("nested acquire should not deadlock or fail: %v", err)
	}
	if !nested.nested {
		nested.release()
		t.Fatal("expected nested lease to set nested=true")
	}
	nested.release()

	// 5. Persistent memory pressure times out cleanly with actionable reason.
	lowMemProbe := &stubHostProbe{
		snaps: []hostSnapshot{{memAvailMB: 512, hasMemAvail: true, numCPU: 16}},
	}
	shortCfg := cfg
	shortCfg.waitTimeout = 80 * time.Millisecond
	shortCfg.pollInterval = 20 * time.Millisecond
	shortCfg.lockFile = filepath.Join(t.TempDir(), "timeout.lock")
	if _, err := acquireGoTestGate(context.Background(), shortCfg, lowMemProbe, emptyEnv, true, false); err == nil {
		t.Fatal("expected timeout error under sustained low memory")
	} else if !strings.Contains(err.Error(), "MemAvail=512MiB") {
		t.Fatalf("timeout error missing telemetry details: %v", err)
	}
}

func TestResourceGateRunCmdSetsGuardEnv(t *testing.T) {
	// Ensure nested-guard env helper replaces existing keys cleanly.
	env := setEnvVar([]string{"PATH=/bin", envGuardHeld + "=shared"}, envGuardHeld, "exclusive")
	count := 0
	for _, kv := range env {
		if strings.HasPrefix(kv, envGuardHeld+"=") {
			count++
			if kv != envGuardHeld+"=exclusive" {
				t.Fatalf("unexpected env entry: %s", kv)
			}
		}
	}
	if count != 1 {
		t.Fatalf("expected 1 %s entry, got %d", envGuardHeld, count)
	}
	if !isGoTestCommand([]string{"/usr/local/go/bin/go", "test", "./..."}) {
		t.Fatal("expected go test command to be detected")
	}
	if isGoTestCommand([]string{"/usr/local/go/bin/go", "build", "./..."}) {
		t.Fatal("go build must not be detected as go test")
	}
	if !isGoBuildCommand([]string{"/usr/local/go/bin/go", "build", "./..."}) {
		t.Fatal("expected go build command to be detected")
	}
	if isGoBuildCommand([]string{"/usr/local/go/bin/go", "test", "./..."}) {
		t.Fatal("go test must not be detected as go build")
	}

	// Verify active execution budget deducts only active runtime and enforces exhaustion.
	b := newExecBudget("10s")
	if d, ok := b.stepTimeout(2 * time.Minute); !ok || d != 10*time.Second {
		t.Fatalf("stepTimeout capped to budget = (%s, %v), want (10s, true)", d, ok)
	}
	b.deduct(4 * time.Second)
	if d, ok := b.stepTimeout(2 * time.Second); !ok || d != 2*time.Second {
		t.Fatalf("stepTimeout smaller than remaining = (%s, %v), want (2s, true)", d, ok)
	}
	b.deduct(6 * time.Second)
	if _, ok := b.stepTimeout(time.Second); ok {
		t.Fatal("expected exhausted budget to return ok=false")
	}
	_ = os.Stderr
}
