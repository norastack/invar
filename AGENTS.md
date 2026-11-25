# Repository Agent Instructions

<!-- BEGIN invar -->
## Invar Architectural Governance (Code evolves. Architecture holds.)

This repository is governed by **Invar** (`.invar/` + `~/.invar/`). Follow the four-stage workflow on every task:

1. **T0 · Before Writing Code**:
   - Call MCP `invar_arch_map` (or `invar arch graph`) on the target directory to inspect ring boundaries, allowed external SDKs, and auto-triggered `ConventionCards`.
   - If a triggered card lists an on-demand `playbook` matching your task (`whenToRead`), expand it via `invar_convention(topic, playbook)` before designing.
   - When adding a new component, adapter, CLI/daemon entrypoint, ComponentConfig, or Kubernetes API/controller, inspect `invar_pattern_explain` (`decisionContract`, `variants`, `actions`), resolve any missing required facts, and scaffold plumbing deterministically via `invar_new` (`invar new <pack> --variant ... --action ...`). Edit inside `fillSlots`; keep `protectedPlumbing` intact.
2. **T1 · Pre-Write Boundary (`invar guard --pre-write <path>`)**:
   - Never create unclaimed shadow packages under `cmd/`, `internal/`, or `pkg/` without registering ownership in `.invar/architecture.yaml`.
3. **T2 · Per-Edit Invariants (`invar check --profile edit --file <path>`)**:
   - Fix ring direction (`INV-ARCH-HEX`), core purity (`INV-ARCH-PURE`), `%w` error wrapping, `no-panic`, and domain semantic diagnostics immediately. Never add inline `//nolint` suppressions (`INV-NO-ESCAPE-HATCH`).
4. **T3 · Task Completion (`invar verify --profile task`)**:
   - Ensure all new adapters/APIs/controllers are wired into `cmd/*` composition roots (`INV-ARCH-ORPHAN`), companion manifests/tests exist, and affected tests pass.
<!-- END invar -->
