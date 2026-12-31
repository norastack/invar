# verifier-resource-guard Specification

## Purpose

Coordinate Go builds and tests across Invar and other local sessions to limit concurrent memory use, wait for sufficient host capacity and report resource-related failures.

## Requirements

### Requirement: Cross-Session Go Test Resource Gate
The Invar behavioral verifier SHALL coordinate all `go test` and `go build` invocations (built-in `go.build-affected`, `go.build-all`, `go.test-affected`, `go.test-race`, and FeatureMap `go test`/`go build` verifiers) through a shared cross-session POSIX `flock` file (`/tmp/noraflow-go-test-<uid>.lock` by default) and host resource telemetry gate before launching the subprocess, unless bypassed via `CI=true` or `GO_TEST_GUARD=off`.

#### Scenario: Race or repo-wide go test acquires exclusive lock and waits for host headroom
- **WHEN** `verifier.Run` executes a `go test` command containing `-race`, or a `go test`/`go build` command targeting repo-wide patterns (literal `./...` or `...`, at least 2 wildcard `...` patterns, or at least 10 explicit package arguments) on a non-CI host
- **THEN** the verifier acquires an exclusive lock on the shared lock file, checks Linux `MemAvailable`, memory PSI (`some`/`full`), and `load1` against configured thresholds while holding the lock, and defers launch until headroom is sufficient or `GO_TEST_WAIT_TIMEOUT` elapses

#### Scenario: Targeted non-race go test uses shared lock and allows coexistence
- **WHEN** `verifier.Run` executes a non-race targeted `go test` or `go build` command (such as `./internal/foo/...`) while no exclusive lock is held
- **THEN** the verifier acquires a shared lock so concurrent lightweight unit tests and builds may coexist while still yielding to an active exclusive `-race` or repo-wide run and respecting host resource thresholds

#### Scenario: Nested go test inside an already-guarded process does not deadlock
- **WHEN** `NORAFLOW_GO_TEST_GUARD_HELD` is already set in the environment (for example during nested end-to-end tests invoking `go test`)
- **THEN** the verifier skips re-acquiring the host `flock` and skips cgroup re-wrapping to prevent self-deadlock while still capping `-p`, `-parallel`, and Go runtime memory defaults

### Requirement: Bounded Parallelism and Execution Timeout Decoupling
The Invar behavioral verifier SHALL inject a bounded `-p` flag (and bounded `-parallel` for `go test`) when omitted by the caller, apply bounded Go runtime defaults (`GOMAXPROCS`, `GOGC`, `GOMEMLIMIT`) when unset, and prevent normal host gate queuing time from consuming the per-step active execution timeout.

#### Scenario: Missing -p flag is bounded automatically for race and non-race tests
- **WHEN** a `go test` or `go build` verifier command omits an explicit `-p` flag (or `go test` omits `-parallel`)
- **THEN** the verifier injects `-p 1` for repo-wide `-race` runs on tight-memory hosts (`MemTotal <= 16384 MiB` or `MemAvailable < 12288 MiB`) and bounded `-p` for targeted `-race` and non-race runs, injects bounded `-parallel` for `go test` only (never for `go build`), and preserves any caller-supplied `-p`, `-parallel`, `GOMAXPROCS`, `GOGC`, or `GOMEMLIMIT` unchanged

#### Scenario: CI and opt-out environments execute with zero gate overhead
- **WHEN** `CI=true` or `GO_TEST_GUARD=off` is set in the environment
- **THEN** the verifier skips locking, host resource polling, flag/env injection, cgroup containment, and wait-budget expansion, executing the command directly

### Requirement: Runtime Memory and Cgroup v2 Containment
On Linux hosts where delegated `systemd-run --user --scope` memory control is available, the Invar behavioral verifier SHALL contain top-level guarded `go test` and `go build` subprocess trees inside a transient user cgroup scope with dynamic `MemoryHigh`, `MemoryMax`, and `MemorySwapMax` caps unless disabled via `GO_TEST_CGROUP=off`, and SHALL fall back gracefully when systemd user cgroups are unavailable.

#### Scenario: Top-level guarded command is wrapped with systemd user cgroup limits when available
- **WHEN** a non-nested guarded `go test` or `go build` verifier runs on a Linux host with `systemd-run`, an active user D-Bus socket, and delegated `memory` controller
- **THEN** the verifier launches the command via `systemd-run --user --scope --quiet --collect --same-dir` with `MemoryHigh` (~50% `MemTotal`), `MemoryMax` (~65% `MemTotal`), and `MemorySwapMax` (default `2G`), honoring `GO_TEST_CGROUP_MEM_HIGH`, `GO_TEST_CGROUP_MEM_MAX`, and `GO_TEST_CGROUP_SWAP_MAX` overrides

#### Scenario: Missing systemd user cgroup delegation falls back cleanly without failing verification
- **WHEN** `systemd-run` is unavailable, `GO_TEST_CGROUP=off` is set, or the user cgroup does not have `memory` delegated
- **THEN** the verifier omits cgroup wrapping and still executes the command with flock coordination, bounded flags, Go runtime env defaults, and `nice` priority
