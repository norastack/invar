# Change: Harden Invar Verifier Runtime Memory & Cgroup Containment

## Why

The initial `verifier-resource-guard` prevented multi-session concurrent `-race` stampedes at launch time, but real-world `invar verify --profile ci` runs on 12 GiB WSL2 developer hosts still spiked to ~11 GiB RAM + >4 GiB swap because:
1. Only pre-launch admission was checked; runtime Go compiler/test parallelism (`-p 3`, unbounded `GOMAXPROCS`, unbounded `-parallel`, default `GOGC=100`, no `GOMEMLIMIT`) and out-of-heap TSan shadow memory / page-cache growth had no runtime ceiling.
2. Multi-pattern (`./cmd/... ./internal/... ./pkg/...`) and expanded package lists (`>= 10` packages) were not recognized as repo-wide invocations.
3. `go.build-all` / `go.build-affected` bypassed the host resource gate entirely.

## What Changes

- **Repo-wide detection**: Recognize multi-wildcard (`>= 2` patterns with `...`) and expanded package lists (`>= 10` positional package args) in addition to literal `./...` / `...`.
- **Guard `go build` verifiers**: Coordinate `go build` (`go.build-all`, `go.build-affected`) through the same host `flock` + pressure gate + bounded `-p` + runtime memory caps (without injecting `go test`-only `-parallel`).
- **Memory-aware `-p` & `-parallel` caps**: On tight-memory hosts (`MemTotal <= 16 GiB`) or `< 12 GiB` available RAM, cap repo-wide `-race` to `-p 1` and inject bounded `-parallel` when omitted.
- **Go runtime env defaults**: Inject `GOMAXPROCS`, `GOGC`, and `GOMEMLIMIT` defaults when unset by the caller, overridable or disableable (`off`) via `GO_TEST_GOMAXPROCS`, `GO_TEST_GOGC`, and `GO_TEST_GOMEMLIMIT`.
- **Cgroup v2 process-tree containment**: On Linux hosts with delegated `systemd-run --user --scope` memory control, bound non-nested verifier subprocesses with dynamic `MemoryHigh` (~50% `MemTotal`), `MemoryMax` (~65% `MemTotal`), and `MemorySwapMax=2G` (configurable via `GO_TEST_CGROUP*`, failing open cleanly when unavailable).

## Impact

- Affected specs: `verifier-resource-guard`
- Affected code: `internal/invar/verifier/resource_gate.go`, `internal/invar/verifier/verifier.go`, `internal/invar/verifier/resource_gate_test.go`
- Backwards compatibility: Full parity with `noraflow/scripts/go-test-guarded.sh`; `CI=true` and `GO_TEST_GUARD=off` continue to bypass all guard overhead; caller-supplied flags and Go env vars are always preserved.
