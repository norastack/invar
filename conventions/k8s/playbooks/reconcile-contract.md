## 1. Choose the Minimal Controller Pattern (Never Copy a Universal Skeleton)
Select by responsibility + orthogonal dimensions (reconciliation unit, identity, direct vs delegated effects, cache/remote access, event/clock/poll triggers):
- **Observer/Status**: read primary + referenced objects (`Watches` + `FieldIndexer`), synthesize owned conditions, zero finalizers.
- **Owned-Resource**: deterministic K8s children with `ownerReferences` + `Owns`; let K8s GC handle deletion unless extra accounting exists.
- **Aggregate/Scaler** (pick exact subtype): `count` (`ReplicaSet` expectations), `rollout` (`Deployment` availability/surge budgets), `stateful` (`StatefulSet` ordinal + PVC + ordered readiness), `batch` (`Job` child-tracking finalizer accounting).
- **Scheduled** (`CronJob`): injected `Clock`, missed-window calculation, deterministic child name per schedule, `RequeueAfter`.
- **External Lifecycle** (`Crossplane` / dual-plane): persist finalizer *before* external create; observe-first; guard non-deterministic create with pending marker/token and stop blind retry on `outcome-unknown`; respect read-after-create visibility window; remove finalizer only on `confirmed-absence` (unless contract explicitly specifies `accepted-delete` or `orphan`).
- **Projection/Sink** (`ExternalDNS`): full-set `Snapshot -> Plan -> Owned Apply`; **never treat a failed/partial source read as empty set deletion**.

## 2. Status, Watches & Testing Discipline
- Advance `Status.ObservedGeneration` per the API's observation contract — independently of `Ready` or child convergence.
- Return `nil` error (with watch or `RequeueAfter`) for expected waiting states; return `error` only for transient failures needing rate-limited backoff; stop hot-looping on invalid user spec.
- Attach predicates per input (`builder.WithPredicates`), never via blanket `.WithEventFilter(...)` when watching secondary types.
- Install `FieldIndexer` before manager start for every reverse-lookup `Watches` map function, and log `List` failures inside map functions.
