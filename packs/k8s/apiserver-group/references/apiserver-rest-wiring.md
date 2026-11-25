# Native `k8s.io/apiserver` Strategy, Storage & Wiring Playbook

## 1. Three-Package Registry Topology
```text
internal/apiserver/registry/<group>/
├── <kind>/
│   ├── doc.go
│   ├── strategy.go          # RESTCreateStrategy + RESTUpdateStrategy + GarbageCollectionDeleteStrategy + StatusStrategy
│   ├── strategy_test.go     # Proves Status/Spec/ObjectMeta isolation & Generation bump
│   └── storage/
│       └── storage.go       # genericregistry.Store + *REST + *StatusREST (shared store, no-op StatusREST.Destroy)
└── rest/
    └── storage_<group>.go   # RESTStorageProvider gated by apiResourceConfigSource.ResourceEnabled(...)
```

## 2. Critical Strategy Rules (`strategy.go`)
1. **Compile-time interface assertions**:
   ```go
   var (
       _ rest.RESTCreateStrategy              = Strategy
       _ rest.RESTUpdateStrategy              = Strategy
       _ rest.GarbageCollectionDeleteStrategy = Strategy
   )
   ```
2. **`DefaultGarbageCollectionPolicy`**: return `rest.DeleteDependents` when `<Kind>` owns child objects via `ownerReferences`, or `rest.OrphanDependents` when it owns none.
3. **`GetResetFields()`**:
   - Main strategy resets `fieldpath.MakePathOrDie("status")`.
   - Status strategy resets both `fieldpath.MakePathOrDie("metadata")` and `fieldpath.MakePathOrDie("spec")`.
4. **`StatusStrategy.PrepareForUpdate`**:
   ```go
   newObj.Spec = oldObj.Spec
   metav1.ResetObjectMetaForStatus(&newObj.ObjectMeta, &oldObj.ObjectMeta)
   ```
   Never hand-copy selected metadata fields; omitting `ResetObjectMetaForStatus` allows callers with `update` on `/status` to mutate labels, annotations, or finalizers!

## 3. Four-Point APIServer Wiring Checklist
1. **Scheme install**: `_ "<module>/pkg/apis/<group>/install"` inside `internal/apiserver/import_known_versions.go`.
2. **Provider registration**: append `<group>rest.RESTStorageProvider{}` to `WithRESTStorageProviders(...)`.
3. **Resource enablement**: inside `<version>Storage(...)`, gate every resource with `apiResourceConfigSource.ResourceEnabled(<group><version>.SchemeGroupVersion.WithResource("<plural>"))` and register both `"<plural>"` and `"<plural>/status"`. Ensure the server's default `APIResourceConfigSource` enables `<group>/<version>` (and add a unit test!).
4. **OpenAPI & Clients**: run codegen (`clientset`, `listers`, `informers`, `applyconfigurations`, `openapi`) and ensure `GetOpenAPIDefinitions` is wired into the apiserver config. When using `TableConvertor`, cast integer counts to `int64(...)` and custom string enums to `string(...)` inside `metav1.TableRow.Cells`.
