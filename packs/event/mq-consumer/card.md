# PatternPack: `event/mq-consumer`

Scaffolds an at-least-once, partition-safe event consumer that fixes the three classic Kafka/MQ pitfalls:
1. **Post-Process Offset Commit**: `HandleRecord` runs synchronously and returns `error` *before* the partition engine commits offsets (eliminating pre-commit data loss).
2. **`event_id` Idempotency Gate**: Deduplicates redelivered events via `IdempotencyStore` before applying business side effects.
3. **Explicit Dead-Letter Routing**: Malformed JSON or unknown `EventType` versions route to `DeadLetterSink` instead of silently dropping data.
