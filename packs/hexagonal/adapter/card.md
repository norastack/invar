# PatternPack: `hexagonal/adapter` (`v2.0.0`)

Governs concrete Hexagonal adapters (`internal/<component>/adapter/<provider>/`) using source-verified Go ecosystem patterns (`database/sql/driver`, OpenTelemetry, Caddy, containerd, CRI-O, Terraform).

## Core Architectural Rules
1. **Explicit Factory Map, Zero `init()` (`PACK-HEX-ADAPTER-NO-INIT`)**: Never register adapters via `func init()` + blank imports (constructors cannot take runtime config, missing blank imports compile silently, and global state breaks test isolation). Validate requested `kind` in the resource-free startup phase and verify `Describe().Kind` after construction.
2. **Compile-Time Contract Assertion (`PACK-HEX-ADAPTER-IFACE-ASSERT`)**: Declare `var _ Port = (*Adapter)(nil)` in the adapter package.
3. **Single-Package Implementation**: Keep an adapter in one Go package split by role/lifecycle (`factory.go`, `connection.go`, `protocol.go`, `errors.go`). Code size (even 10k+ lines) is not a reason to split subpackages.
4. **SDK Confinement & Reachability**: Confine vendor SDKs to this directory in `.invar/architecture.yaml` and wire into `cmd/<binary>` (`PACK-HEX-ADAPTER-REACHABLE`).
