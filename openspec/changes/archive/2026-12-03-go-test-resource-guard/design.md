## Context
`internal/invar/verifier/verifier.go` executes `go test` directly for `go.test-affected`, `go.test-race`, and FeatureMap verifiers, and `pkg/engine/engine.go` wraps the entire `Check` call under `profSpec.Timeout`. On shared multi-session dev hosts (such as 16 vCPU / 15 GiB RAM WSL2), concurrent `invar_verify` MCP calls and shell `go test -race` runs overlap and cause severe swap thrashing.

## Goals / Non-Goals
- **Goals:**
  - Share the exact lock file (`/tmp/noraflow-go-test-<uid>.lock`), env var contract (`GO_TEST_*`, `NORAFLOW_GO_TEST_GUARD_HELD`), lock tiering (`LOCK_EX` for `-race`/`./...`, `LOCK_SH` for targeted non-race), Linux `/proc` telemetry checks, and dynamic `-p` capping with `noraflow`'s `go-test-guarded`.
  - Keep `internal/invar/verifier` stdlib-only and cross-platform compilable (`//go:build unix` + `//go:build !unix`).
  - Decouple gate waiting time from active execution timeout in `pkg/engine/engine.go` and `internal/invar/verifier/verifier.go`.
  - Update `Makefile` `test` target to prefer `go-test-guarded` with graceful fallback to `$(GO) test`.
- **Non-Goals:**
  - No `.invar/` contract edits or new external dependencies in `go.mod`.
  - No breaking changes to public `pkg/engine` or `pkg/report` types/signatures.

## Decisions
1. **Polling `LOCK_NB` instead of blocking `Flock`:** Calling `syscall.Flock` with `LOCK_NB` inside a `200ms` select loop guarantees immediate `context.Context` cancellation without spawning uninterruptible goroutines (`GO-CONC-001`).
2. **Injectable `hostProbe` interface:** Encapsulating `/proc/meminfo`, `/proc/pressure/memory`, `/proc/loadavg`, and `runtime.NumCPU()` behind a narrow internal interface allows 100% deterministic unit tests (`GO-IFACE-001`, `GO-TEST-001`).
3. **Timeout separation:** `pkg/engine.Check` applies `profSpec.Timeout` to static checks and grants `profDur + verifierGateWaitBudget()` to the verifier context (0 wait budget on CI/opt-out), while `verifier.Run` enforces `profDur` strictly on active command execution duration (excluding queue wait time).
4. **Clean `VerificationResult.Command`:** Prepending `nice -n 10` only to the spawned `exec.Cmd` keeps reported commands concise and deterministic while preventing desktop/IDE starvation.
