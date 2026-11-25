# ComponentConfig Two-Level Architecture & Zero-Value Preservation

## 1. Shared vs Domain Level Decoupling
- **Why two levels never import each other**: Kubernetes `conversion-gen` cannot generate conversions for nested struct fields imported from another config group. Furthermore, embedding a generic block while referencing domain types creates an import cycle.
- **Solution**: Keep `internal/controller/<group>/apis/config/` completely decoupled from `internal/controller/apis/config/`. When the single-binary controller-manager config file carries `<group>` knobs, declare a small local mirror struct inside `internal/controller/apis/config/types.go` (+ `v1beta1/types.go`, `v1beta1/defaults.go`, `validation/validation.go`) and copy values in the options layer.

## 2. Optional Scalar Pointerization & Defaulting
- Any optional scalar whose Go zero value (`0`, `false`, `""`) is a valid user choice **must be a pointer in `v1beta1/types.go`** (including in the shared config's local mirror!).
- In `v1beta1/defaults.go` (`SetDefaults_*` -> `RecommendedDefault*`), default **only when `ptr == nil`**.
- Reconcilers and manager wiring never apply ad-hoc defaults; `latest.Default()` (or `scheme.Scheme.Default`) is the single source of defaults.

## 3. Startup Validation & Test Matrix
- Run `validation.Validate*` both when decoding a config file and on the final flag/options-assembled `ComponentConfig` before starting any controller.
- Required tests:
  1. Unset optional fields receive `RecommendedDefault*` values;
  2. Explicit zero values (`false`, `0`) survive decode -> default -> convert;
  3. Out-of-range values (e.g. `Concurrency <= 0`) fail `Validate` with exact field path;
  4. Domain knobs propagate end-to-end through the options layer into the reconciler's nested block.
