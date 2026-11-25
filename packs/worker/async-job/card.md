# PatternPack: `worker/async-job`

Scaffolds a state-driven async job watcher (`Pending -> Running -> Succeeded/Failed`), eliminating the two classic `jobserver` traps:
1. **No Unbounded Full-Table Scan**: Queries only `Pending` records up to `BatchSize` whose `RetryCount < MaxRetries`.
2. **No Silent Dead Watcher**: `PACK-JOB-REACHABLE` fails `T3` if a watcher is left unregistered or commented out in `all.go`.
