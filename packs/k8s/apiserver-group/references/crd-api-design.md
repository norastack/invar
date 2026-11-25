# Hub-and-Spoke API Types, Pointerized Defaults & Validation

## 1. Rule Placement Matrix

| Constraint | Required Location |
| --- | --- |
| OpenAPI schema documentation (`+optional`, enum, min/max, listType) | External `<version>/*_types.go` markers |
| Runtime create/update rejection, immutability, cross-field checks | Internal `pkg/apis/<group>/validation/` (`field.ErrorList`) |
| Status phase bounds, condition uniqueness, `ObservedGeneration <= Generation` | Internal `Validate<Kind>StatusUpdate` |
| Wire defaults (`SetDefaults_*`) | External `pkg/apis/<group>/<version>/defaults.go` (permanent file, even if empty) |

Markers never replace runtime validation; declare both when a rule must appear in OpenAPI and be enforced by the APIServer.

## 2. Optional Scalars & Defaulting
- When `0`, `false`, or `""` is a valid explicit user choice and "unset" must receive a non-zero default, **use a pointer in `<version>/*_types.go`** (e.g. `*int32`, `*bool`).
- In `SetDefaults_<Kind>`, default only when `nil`; never clobber an explicit zero value.
- Internal Hub types consume concrete values after defaulting + conversion when unset vs zero no longer needs distinction.

## 3. Validation Contract (`k8s.io/apimachinery/pkg/util/validation/field`)
- `Validate<Kind>`: call `apimachineryvalidation.ValidateObjectMeta(&obj.ObjectMeta, namespaceScoped, ValidateName, field.NewPath("metadata"))` + `Validate<Kind>Spec(&obj.Spec, field.NewPath("spec"))`.
- `Validate<Kind>Update`: call `ValidateObjectMetaUpdate(&obj.ObjectMeta, &old.ObjectMeta, field.NewPath("metadata"))` + `Validate<Kind>SpecUpdate(&obj.Spec, &old.Spec, field.NewPath("spec"))`.
- `Validate<Kind>StatusUpdate`: call `ValidateObjectMetaUpdate` + `Validate<Kind>Status` (verify `ObservedGeneration >= 0 && ObservedGeneration <= obj.Generation`, valid `Phase`, unique condition `Type` keys).

## 4. Exported Documentation Discipline (`go.exported-doc`)
- Every exported type, function, method, constant, and variable needs its own doc comment starting with its exact Go identifier (`// FooSpec defines ...`).
- Every named exported struct field needs a semantic comment (`// Replicas is the desired pod count.`).
- Never hand-edit `zz_generated.deepcopy.go`, `zz_generated.conversion.go`, `zz_generated.defaults.go`, `generated.pb.go`, or `types_swagger_doc_generated.go`.
