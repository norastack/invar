# PatternPack: `k8s/controller` (`v2.1.0`)

Replaces `k8s-controller` and encodes the source-verified invariants from 11 upstream Kubernetes controllers (`ReplicaSet`, `Deployment`, `StatefulSet`, `Job`, `CronJob`, `sample-controller`, `cert-manager`, `Crossplane`, `Cluster API Machine`, `ExternalDNS`, `Karmada`).

## Variant Selection (`--variant`)
- **`observer`**: Synthesizes status from referenced K8s objects (`For` + `Watches` + `FieldIndexer`). Zero finalizers, zero child writes.
- **`owned-resource`**: Reconciles a bounded set of K8s children with controller `ownerReferences` and deterministic names.
- **`external-lifecycle`** (default): Manages external/cross-plane resources with two-step durable finalizer persistence *before* creation, observe-first protocol, `outcome-unknown` protection, and `ProviderRegistry`.
- **`aggregate`**: Reconciles variable child sets (`count`, `rollout`, `stateful`, or `batch` completion accounting) via indexed whole-set snapshots and bounded plans.

## Enforced Hard Rules (`PACK-CTRL-RECONCILER-SAFETY`)
1. **No `time.Sleep`** inside controller functions (use `RequeueAfter`).
2. **Never mutate primary `.Spec`** (API `defaults.go` owns defaults; users own desired `Spec`).
3. **Always persist `.Status` via `.Status().Patch` / `.Status().Update`** (never root `Update`/`Patch`).
4. **No duplicate `Owns(&T{})` + `Watches(&T{}, ...)`** on the same builder chain.
5. **No global `.WithEventFilter(...)`** when `Owns`/`Watches` are present (use `builder.WithPredicates(...)` per input so primary predicates never swallow child events).
6. **Indexed Watch Mappers**: `EnqueueRequestsFromMapFunc` callbacks calling `client.List` must pass `client.MatchingFields` or `client.MatchingLabels`.

Expand `invar pack explain k8s/controller --section controller-patterns` or `--section reconcile-and-testing` for full design playbooks.

## Local framework variant

Use `--variant controlplane-observer` with a single entry directory (`-p entry=plane` by default). Register a status observer with manager.Run. See docs/foundations for the four commands and supported test setup. This path needs a pinned framework workspace and live tests. Keep the default for independent projects.
