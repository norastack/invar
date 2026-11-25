# Seven Controller Entry Patterns & Orthogonal Contract Dimensions

Select by behavioral responsibility, **never** by a `Set` or `Group` Kind suffix. Alongside the primary pattern, record five orthogonal dimensions:
1. **Reconciliation unit**: single object key | shared output key | full set (`manager.Runnable`);
2. **Identity**: interchangeable replicas | stateful ordinal + PVC | external ID;
3. **Effects**: direct SDK/API mutation | delegated K8s child lifecycle (Cluster API Machine style);
4. **Access domain**: local informer cache | uncached `APIReader` (e.g. cache-excluded `Secret`) | remote cluster | external API;
5. **Time model**: event-driven | wall-clock scheduled (injected `clock.Clock`) | drift polling (`RequeueAfter`).

## Pattern Catalog & Upstream Evidence
1. **Observer / Status** (`cert-manager readiness`, Nora `AIWorkload`/`Team`):
   - Reads primary + referenced objects; derives owned conditions; no finalizer when no pre-deletion obligation exists.
2. **Owned-Resource** (`sample-controller`):
   - Creates/patches fixed child roles with `controllerutil.SetControllerReference`; relies on K8s GC unless cross-plane or accounting obligations exist.
3. **Aggregate / Scaler** (choose exact subtype — cardinality equality alone is insufficient!):
   - **Count** (`ReplicaSet`): active set cardinality + expectations across informer lag (with failure rollback & expiry).
   - **Rollout** (`Deployment`): version replacement constrained by `maxUnavailable` and `maxSurge` Ready budgets.
   - **Stateful** (`StatefulSet`): ordinal identity, PVC binding, revision tracking, and ordered/parallel readiness gates (a terminating Pod at ordinal `i` cannot be replaced early!).
   - **Batch / Completion** (`Job`): child-tracking finalizers persist terminal Pod UIDs before Pod disappearance so completions are neither lost nor double-counted.
4. **Scheduled** (`CronJob`):
   - Injected `Clock`, missed-schedule window calculation, deterministic child naming per scheduled timestamp (`AlreadyExists` recovery), `RequeueAfter` until next run.
5. **External Lifecycle** (`Crossplane managed`, Nora `Agent` dual-plane):
   - Persist finalizer *before* external create; observe-first; before non-deterministic create persist a pending marker/idempotency token; if a prior create outcome is unknown (`ExternalCreateIncomplete`), stop blind re-creation and recover identity; respect read-after-create visibility grace windows.
6. **Projection / Sink** (`ExternalDNS`):
   - Full-set `Snapshot -> Plan -> Owned Apply` (often better as `manager.Runnable` than per-object `For`). **Never treat an incomplete/failed source read as an empty snapshot that deletes live records!**
7. **Cross-Cluster / Uncached** (`Karmada execution`):
   - Orthogonal qualifier: wire remote watches to the remote cluster cache, handle remote unavailability independently, never assume cross-cache read-your-writes.
