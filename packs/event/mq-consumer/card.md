# PatternPack: `event/mq-consumer`

Scaffolds a runnable, at-least-once, partition-safe event consumer service with an in-process partition-ordered runtime engine and marker-anchored wiring:
1. **Post-Process Offset Commit**: `HandleRecord` runs synchronously and returns `error` *before* `runtime.Engine` commits `offset+1` (eliminating pre-commit data loss and head-of-line skipping on transient failure).
2. **`event_id` Idempotency Gate**: Deduplicates redelivered events via `IdempotencyStore` before applying business side effects.
3. **Explicit Dead-Letter Routing**: Malformed JSON or unknown `EventType` versions route to `DeadLetterSink` instead of stalling the partition or dropping data silently.

## Actions

- `bootstrap-service`: Creates `runtime/broker.go` (in-memory partition-ordered `Broker`, `MemoryIdempotencyStore`, `MemoryDeadLetterSink`, and polling `Engine`), `runtime/wiring.go` (with `// +invar:wiring:*` anchors), the starter topic consumer package, and a full runtime E2E test.
- `add-consumer`: Adds a new topic consumer package and runtime E2E test, and idempotently patches `runtime/wiring.go` via `mq-imports` and `mq-register` anchors.

## Wiring Anchors

`runtime/wiring.go` exposes two marker-bounded anchors:
- `mq-imports`: Consumer package imports.
- `mq-register`: Consumer construction and `eng.Register(<pkg>.TopicName, ...)` calls inside `NewEngine`.
