# verifier-resource-guard Specification

## Purpose

TBD - created by archiving change go-test-resource-guard. Update Purpose after archive.

## Requirements

### Requirement: Cross-Session Go Test Resource Gate
The Invar behavioral verifier SHALL coordinate all `go test` invocations (built-in `go.test-affected`, `go.test-race`, and FeatureMap `go test` verifiers) through a shared cross-session POSIX `flock` file (`/tmp/noraflow-go-test-<uid>.lock` by default) and host resource telemetry gate before launching the subprocess, unless bypassed via `CI=true` or `GO_TEST_GUARD=off`.

#### Scenario: Race or repo-wide go test acquires exclusive lock and waits for host headroom
- **WHEN** `verifier.Run` executes a `go test` command containing `-race` (or targeting `./...`) on a non-CI host
- **THEN** the verifier acquires an exclusive lock on the shared lock file, checks Linux `MemAvailable`, memory PSI (`some`/`full`), and `load1` against configured thresholds while holding the lock, and defers launch until headroom is sufficient or `GO_TEST_WAIT_TIMEOUT` elapses

#### Scenario: Targeted non-race go test uses shared lock and allows coexistence
- **WHEN** `verifier.Run` executes a non-race targeted `go test` command (such as `./internal/foo/...`) while no exclusive lock is held
- **THEN** the verifier acquires a shared lock so concurrent lightweight unit tests may coexist while still yielding to an active exclusive `-race` run and respecting host resource thresholds

#### Scenario: Nested go test inside an already-guarded process does not deadlock
- **WHEN** `NORAFLOW_GO_TEST_GUARD_HELD` is already set in the environment (for example during nested end-to-end tests invoking `go test`)
- **THEN** the verifier skips re-acquiring the host `flock` to prevent self-deadlock while still capping `-p` parallelism

### Requirement: Bounded Parallelism and Execution Timeout Decoupling
The Invar behavioral verifier SHALL inject a bounded `-p` flag when the caller omits `-p`, and SHALL prevent normal host gate queuing time from consuming the per-step active execution timeout.

#### Scenario: Missing -p flag is bounded automatically for race and non-race tests
- **WHEN** a `go test` verifier command omits an explicit `-p` flag
- **THEN** the verifier injects `-p` capped at `min(4, max(1, nproc/4))` for `-race` runs (dropping to at most `2` when `MemAvailable < 6144 MiB`) and `min(8, max(2, nproc/2))` for non-race runs (dropping to at most `4` when `MemAvailable < 4096 MiB`), while preserving any caller-supplied `-p` unchanged

#### Scenario: CI and opt-out environments execute with zero gate overhead
- **WHEN** `CI=true` or `GO_TEST_GUARD=off` is set in the environment
- **THEN** the verifier skips locking, host resource polling, `-p` injection, and wait-budget expansion, executing `go test` directly
