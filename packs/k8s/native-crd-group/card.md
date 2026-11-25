# PatternPack: `k8s/native-crd-group`

## When to Use (Antrea / Karmada Dual-Mode Selection)
Choose **`k8s/native-crd-group`** (`<group>.k8s.<domain>`, e.g. `sandbox.k8s.nora.io`, `infra.k8s.nora.io`) when the resource belongs to **Control Plane B (Host Kubernetes Native CRDs)**:
- Reconciled against a standard Kubernetes cluster via `CustomResourceDefinition` YAML + controller-runtime / client-go informers (e.g. Pod sandboxes, WarmPools, network policies).
- **Do NOT** create unversioned `pkg/apis/<group>/*_types.go` Hub files or `internal/apiserver/registry/<group>/` strategies (`PACK-CRD-NO-INTERNAL-HUB`).

## Key Invariants
1. **Subdomain Convention**: `doc.go` must declare `// +groupName=<group>.k8s.<domain>` (`PACK-CRD-DOMAIN-SUFFIX`).
2. **No Internal Hub**: Only versioned `pkg/apis/<group>/<version>/*_types.go` files exist (`PACK-CRD-NO-INTERNAL-HUB`).
3. **Companion CRD Manifest**: Every `<kind>_types.go` must have `${crdManifestDir}/*_<kind_plural>.yaml` (`PACK-CRD-MANIFEST-EXISTS`).
4. **Controller Wiring**: Must be reachable from the target controller binary (`PACK-CRD-REACHABLE`).
