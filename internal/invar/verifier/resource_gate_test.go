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

func TestResourceGateParseGoTestArgs(t *testing.T) {
	tests := []struct {
		name         string
		args         []string
		wantRace     bool
		wantRepoWide bool
		wantHasP     bool
		wantHelp     bool
	}{
		{
			name:         "race full repo",
			args:         []string{"-race", "-count=1", "./..."},
			wantRace:     true,
			wantRepoWide: true,
		},
		{
			name:     "targeted non-race package",
			args:     []string{"-count=1", "./internal/invar/verifier/..."},
			wantRace: false,
		},
		{
			name:     "explicit -p separate flag",
			args:     []string{"-p", "2", "-race", "./internal/foo/..."},
			wantRace: true,
			wantHasP: true,
		},
		{
			name:     "explicit -p equals flag",
			args:     []string{"--race=true", "-p=3", "./pkg/..."},
			wantRace: true,
			wantHasP: true,
		},
		{
			name:         "flag value ./... is not repo wide",
			args:         []string{"-run", "./...", "./internal/foo/..."},
			wantRepoWide: false,
		},
		{
			name:     "flags after -args are ignored",
			args:     []string{"./internal/foo/...", "-args", "-race", "-p", "1"},
			wantRace: false,
			wantHasP: false,
		},
		{
			name:     "help flag bypasses injection",
			args:     []string{"-help"},
			wantHelp: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			isRace, isRepoWide, hasP, isHelp := parseGoTestArgs(tc.args)
			if isRace != tc.wantRace || isRepoWide != tc.wantRepoWide || hasP != tc.wantHasP || isHelp != tc.wantHelp {
				t.Fatalf("parseGoTestArgs(%v) = (race=%v, repoWide=%v, hasP=%v, help=%v), want (%v, %v, %v, %v)",
					tc.args, isRace, isRepoWide, hasP, isHelp, tc.wantRace, tc.wantRepoWide, tc.wantHasP, tc.wantHelp)
			}
		})
	}
}

func TestResourceGateProcParsers(t *testing.T) {
	meminfo := "MemTotal:       16384000 kB\nMemFree:          350000 kB\nMemAvailable:   10485760 kB\n"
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

func TestResourceGateEvaluatePressureAndBoundedP(t *testing.T) {
	cfg := loadGateConfig(func(string) string { return "" })

	healthy := hostSnapshot{
		memAvailMB:  10240,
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
	// Non-race allows MemAvailable >= 2048 MiB, so only PSI some/full and load1 trip
	nonRaceReasons := evaluateHostPressure(busy, cfg, false)
	if len(nonRaceReasons) != 3 {
		t.Fatalf("expected 3 non-race pressure reasons, got %d: %v", len(nonRaceReasons), nonRaceReasons)
	}

	if got := computeBoundedP(cfg, 16, 10240, true, false); got != 4 {
		t.Fatalf("race normal -p = %d, want 4", got)
	}
	if got := computeBoundedP(cfg, 16, 5120, true, false); got != 2 {
		t.Fatalf("race tight mem -p = %d, want 2", got)
	}
	if got := computeBoundedP(cfg, 16, 10240, false, false); got != 8 {
		t.Fatalf("non-race normal -p = %d, want 8", got)
	}
	if got := computeBoundedP(cfg, 16, 3072, false, false); got != 4 {
		t.Fatalf("non-race tight mem -p = %d, want 4", got)
	}

	injected := injectBoundedP([]string{"/usr/bin/go", "test", "-race", "./..."}, 4)
	want := "/usr/bin/go test -p 4 -race ./..."
	if got := strings.Join(injected, " "); got != want {
		t.Fatalf("injectBoundedP = %q, want %q", got, want)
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
	if ex1.heldMode != "exclusive" {
		ex1.release()
		t.Fatalf("heldMode = %q, want exclusive", ex1.heldMode)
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

	// 4. Nested invocation skips re-lock and avoids deadlock even while lock is held.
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
