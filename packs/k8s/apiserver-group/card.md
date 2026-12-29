# PatternPack: `k8s/apiserver-group` (`v2.1.0`)

Replaces separate `k8s-crd-api` and `k8s-apiserver-rest` workflows with one unified, machine-governed Hub-and-Spoke API + Aggregated APIServer REST storage pack.

## When to Use
Choose **`k8s/apiserver-group`** (`<group>.<domain>`, e.g. `agent.nora.io`, `ai.nora.io`, `knowledge.nora.io`) when the resource is served by a compiled-in **Aggregated APIServer**:
- Needs Hub-and-Spoke internal/versioned types, custom validation, `/status` or `/scale` subresources, custom etcd storage, or protocol-shielded serialization.
- **Do NOT** use for host-cluster CRDs (`*.k8s.<domain>` -> use `k8s/native-crd-group`) or controller-manager config files (use `k8s/component-config`).

## Actions (`bootstrap-group` vs `add-kind`)
- **`--action=bootstrap-group`** (default): New `<group>` + first `<Kind>`. Creates Hub/Spoke group headers, `register.go`, `defaults.go`, `validation/`, `fuzzer/`, `install/roundtrip_test.go`, `<kind>/strategy.go`, `<kind>/storage/storage.go`, and `<group>/rest/storage_<group>.go`.
- **`--action=add-kind`**: Existing `<group>`, new `<Kind>`. Generates only Kind-scoped files and outputs exact wiring steps to extend existing `register.go` and `rest/storage_<group>.go` without overwriting group plumbing.

## Non-Negotiable Invariants
1. **Hub vs Spoke Separation**: Internal Hub (`pkg/apis/<group>/*_types.go`) has **zero** `json`/`protobuf` tags; external Spoke (`<version>/*_types.go`) has explicit `json` tags and pointerizes optional scalars that carry defaults.
2. **Status & Metadata Isolation (`PACK-APISERVER-STRATEGY-ISOLATION`)**:
   - Main `PrepareForCreate`: clears `Status`, sets `Generation = 1`.
   - Main `PrepareForUpdate`: preserves `old.Status`, increments `Generation` on `Spec` change.
   - `StatusStrategy.PrepareForUpdate`: preserves `old.Spec` AND calls `ResetObjectMetaForStatus(&newObj.ObjectMeta, &oldObj.ObjectMeta)` so `/status` callers cannot tamper with labels, annotations, finalizers, or ownerReferences.
   - `GetResetFields`: main resets `"status"`; status resets `"metadata"` and `"spec"`.
3. **Codegen & Doc Integrity**: Never hand-write `zz_generated.*` (`PACK-APISERVER-GENERATED-HEADER`). Every exported API type, constant, function, and struct field begins its doc comment with its exact identifier (`PACK-APISERVER-EXPORTED-DOCS`).

Expand `invar pack explain k8s/apiserver-group --section crd-api-design` or `--section apiserver-rest-wiring` for full `k8s.io/apimachinery` and `k8s.io/apiserver` production idioms.

## Local framework variant

Use `--variant controlplane` with a single entry directory (`-p entry=plane` by default). Register a cluster-scoped single-version group and storage resources. See docs/foundations for the four commands and supported test setup. This path needs a pinned framework workspace and live tests. Keep the default for independent projects.
