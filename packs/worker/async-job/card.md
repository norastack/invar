# PatternPack: `worker/async-job`

Scaffolds a runnable, state-driven async job watcher service (`Pending -> Succeeded/Failed`) with a polling `runtime.Runner` engine and marker-anchored wiring, eliminating the two classic `jobserver` traps:
1. **No Unbounded Full-Table Scan**: Queries only `Pending` records up to `BatchSize` whose `RetryCount < MaxRetries`, executed with bounded `Concurrency`.
2. **No Silent Dead Watcher**: `PACK-JOB-REACHABLE` fails `T3` if a watcher is left unregistered or commented out in `runtime/wiring.go`.

## Actions

- `bootstrap-service`: Creates `runtime/runner.go` (`Runner` and `RunnerConfig`), `runtime/wiring.go` (with `// +invar:wiring:*` anchors), the starter watcher package (including a thread-safe `MemoryJobStore`), and a full runtime E2E test.
- `add-watcher`: Adds a new watcher package and runtime E2E test, and idempotently patches `runtime/wiring.go` via `job-imports` and `job-register` anchors.

## Wiring Anchors

`runtime/wiring.go` exposes two marker-bounded anchors:
- `job-imports`: Watcher package imports.
- `job-register`: Watcher construction and `r.Register("<kind>", ...)` calls inside `NewRunner`.
