# Adapter Contract Layering, Explicit Registration & Package Layout Playbook

## 1. Where Should the Port Contract Live?
- **Same package as consumer/host** (OTel `SpanExporter`, Caddy `Module`, Prometheus `Collector`): default when in-process Go interface, stable vocabulary, released together, and consumer owns the contract.
- **Dedicated `adapter` contract package** (`database/sql/driver`, Kubernetes CRI, `containerd/api`, Nora `internal/runtime/adapter`): justified **only** when vendor-specific event/wire vocabulary would pollute the host domain OR implementations evolve on independent cadences. *"Having N implementations" alone does NOT justify splitting a contract package.*
- **No speculative extension hooks**: never add untyped `Extension{Name, Raw JSON}` escape hatches with zero consumers; keep native vendor JSON confined inside the concrete adapter package until a second adapter proves a real shared shape.

## 2. Registration & Dispatch: Why Explicit Factory Map Beats `init()`
- Use an explicit `map[string]Factory` in the composition root (`cmd/<binary>`):
  1. Validate unknown `kind` names during `resolveInputs` **before** opening stateful journals/DB locks;
  2. Pass typed runtime configuration into `New(...)` and handle constructor `error`s;
  3. Assert `adapter.Describe().Kind == requestedKind` immediately after construction;
  4. Use `CapabilitySet` (`map[Capability]bool`, zero-value = unsupported / fail-closed) rather than growing boolean structs.

## 3. Single Package vs Subpackage Criteria
- **Stay in one package** (`go-sql-driver/mysql` 6.8k LOC, `containerd/cri` 14.4k LOC, `CRI-O` 15.7k LOC): shared central unexported state; splitting would force exporting internal helpers; platform differences handled by `*_linux.go` build tags.
- **Split a subpackage ONLY when**: ① independent registration/discovery identity, ② independently importable by third parties (`pgproto3`), ③ separate transport vs core (`otlptracegrpc`), or ④ distinct wire protocol versions (`tfprotov5`/`v6`).
- **File organization inside one package** (in priority order):
  1. Contract roles: `factory.go`, `connection.go`, `session.go`, `commands.go`
  2. Lifecycle/streams: `observations.go`, `interactions.go`
  3. Wire protocol & mapping: `rpc.go`, `protocol.go`, `convert.go`
  4. Cross-cutting: `errors.go`, `config.go`, `*_linux.go`
