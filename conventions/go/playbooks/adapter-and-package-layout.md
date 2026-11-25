## 1. Three Evidence-Backed Package Decisions (`database/sql`, OTel, Caddy, containerd, CRI-O, Terraform)
1. **Contract Package Placement**:
   - Keep the Port interface in the consuming host/domain package by default.
   - Extract a separate `adapter` contract subpackage **only** when vendor-specific event/protocol vocabulary would pollute the host domain or release cadences diverge — **never** merely because `N > 1` implementations exist.
2. **Explicit Factory Map Over `init()`**:
   - Avoid `func init()` + blank imports: constructors need runtime config and return `error`, missing blank imports compile silently, and global registries break parallel test isolation.
   - Validate the requested `kind` in the resource-free startup phase, construct via `factories[kind](cfg)`, and assert `impl.Describe().Kind == kind`.
3. **Single Package Split by Role (Never by Line Count)**:
   - Keep each concrete adapter in a single Go package (`factory.go`, `connection.go`, `session.go`, `observations.go`, `rpc.go`, `protocol.go`, `errors.go`) even at 5k–15k LOC.
   - Split a subpackage **only** for independent registration identity, standalone third-party import, transport-vs-core separation, or distinct wire protocol versions.
   - Always include `var _ Port = (*Adapter)(nil)` compile-time interface assertions, and reject zero-consumer speculative `Extension` fields.
