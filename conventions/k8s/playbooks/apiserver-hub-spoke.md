## 1. Hub-and-Spoke & Defaulting/Validation Division
- **Internal Hub (`pkg/apis/<group>/*_types.go`)**: canonical in-memory structs with **zero** `json`/`protobuf` tags. Runtime `validation/` operates exclusively on internal Hub types (`ValidateObjectMeta`, `Validate<Kind>Spec`, `Validate<Kind>StatusUpdate`).
- **External Spoke (`pkg/apis/<group>/<version>/*_types.go`)**: wire types with `json` tags. Optional scalars where `0`/`false`/`""` is a valid user choice **must be pointers** so `SetDefaults_*` in `<version>/defaults.go` defaults only `nil`.
- **Documentation & Codegen**: every exported symbol's doc comment begins with its exact identifier; every struct field has a semantic comment; `zz_generated.*` files are never hand-edited.

## 2. Three-Layer APIServer REST Registry
1. **`<kind>/strategy.go`**: implements `RESTCreateStrategy`, `RESTUpdateStrategy`, `GarbageCollectionDeleteStrategy`, `GetResetFields()` (`"status"` on main, `"metadata"`+`"spec"` on status), and `StatusStrategy.PrepareForUpdate` calling `metav1.ResetObjectMetaForStatus(&newObj.ObjectMeta, &oldObj.ObjectMeta)`.
2. **`<kind>/storage/storage.go`**: binds `genericregistry.Store` for `*REST` and `*StatusREST` (sharing the underlying store; `StatusREST.Destroy()` is a no-op).
3. **`rest/storage_<group>.go`**: `RESTStorageProvider` gating `"<plural>"` and `"<plural>/status"` behind `apiResourceConfigSource.ResourceEnabled(...)`.
4. **APIServer Entrypoint**: wire `_ "<module>/pkg/apis/<group>/install"` in `import_known_versions.go`, append `<group>rest.RESTStorageProvider{}` to `WithRESTStorageProviders`, enable `<group>/<version>` in default `APIResourceConfigSource`, and wire centralized `GetOpenAPIDefinitions`.
