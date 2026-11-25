# Reconcile Contract, Finalizer Obligations, Status Ownership & Test Matrix

## 1. `ObservedGeneration` vs `Progressing` vs `Ready`
- `status.observedGeneration` is an **API observation/processing acknowledgement**, NOT a synonym for `Ready` or full convergence (`StatefulSet` stamps `ObservedGeneration` while Pods are still rolling out; `AIWorkload` stamps `ObservedGeneration` when a referenced `Secret` is observed `NotFound`).
- Withhold `ObservedGeneration` advancement when a transient read/API failure prevented evaluating the current spec generation.
- Return `nil` error (with watch or `RequeueAfter`) for expected waiting states; return non-nil `error` only for transient failures needing exponential backoff; stop hot-looping on terminal invalid user specs.

## 2. Finalizer Obligations & Deletion Completion Guarantees
- Finalizers protect **any concrete pre-disappearance obligation** — both external/cross-plane resource cleanup AND durable completion accounting (`Job` tracking).
- Explicitly state the API's deletion completion contract:
  1. **`confirmed-absence`** (default for new external resources): remove finalizer only after observation confirms the external resource is gone (`NotFound`); an accepted async delete request is progress, not absence!
  2. **`accounting`**: persist terminal child identity/counters first, then release finalizer.
  3. **`accepted-delete` / `orphan`**: allowed only when explicitly declared in the API contract (e.g. `Karmada` preserve/exit policy).

## 3. Watches, Predicates & Condition Ownership
- Apply predicates per input (`builder.WithPredicates(...)` on `For`, `Owns`, `Watches`), never via a blanket `.WithEventFilter(...)` when secondary types differ from primary metadata.
- Install `mgr.GetFieldIndexer().IndexField(...)` before manager start for every reverse-reference `Watches` lookup, and log `List` errors inside map functions (a silent `return nil` stalls waiting primaries forever).
- Never use retryable `GenerateName` unless created children can be deterministically rediscovered before another `Create`.
- Declare owned condition types; preserve conditions owned by other controllers on conflict-safe status patches; update `LastTransitionTime` only when condition `Status` changes.

## 4. Behavioral Test Matrix
- Do not rely on `fake.Client` to prove Informer cache lag, status subresource isolation, SSA ownership, or optimistic locking (`ResourceVersion` conflict) — use `envtest` or integration tests for those!
- Always test: ① idempotent re-reconcile (no duplicate children/external creates), ② finalizer retained when cleanup/accounting fails and removed once confirmed absent, ③ `ObservedGeneration` vs `Ready` during waiting/partial progress, ④ stale conflict retry without clobbering peer conditions.
