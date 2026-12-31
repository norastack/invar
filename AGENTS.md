# Repository Agent Instructions

<!-- BEGIN invar -->
## Invar Architectural Governance (Code evolves. Architecture holds.)

This repository is governed by **Invar** (`.invar/` + `~/.invar/`). Follow the four-stage workflow on every task:

1. **T0 · Before Writing Code**:
   - Before adding Go APIs or helpers, query `invar_code_map` (CLI `invar codemap <name>`) in the last saved map. Check callers, references and interface implementations in both directions, then cross-check the diff, new files and tests. Reuse a match or explain the gap. For onboarding and post-test completion, automatically use the invar-code-map skill in this session to resolve every pending semantic target. Leave CI and development reads read-only.
   - Call MCP `invar_arch_map` (or `invar arch graph`) on the target directory to inspect ring boundaries, allowed external SDKs, and auto-triggered `ConventionCards`.
   - If a triggered card lists an on-demand `playbook` matching your task (`whenToRead`), expand it via `invar_convention(topic, playbook)` before designing.
   - When adding a new component, adapter, CLI/daemon entrypoint, ComponentConfig, or Kubernetes API/controller, inspect `invar_pattern_explain` (`decisionContract`, `variants`, `actions`), resolve any missing required facts, and scaffold plumbing deterministically via `invar_new` (`invar new <pack> --variant ... --action ...`). Edit inside `fillSlots`; keep `protectedPlumbing` intact.
2. **T1 · Pre-Write Boundary (`invar guard --pre-write <path>`)**:
   - Never create unclaimed shadow packages under `cmd/`, `internal/`, or `pkg/` without registering ownership in `.invar/architecture.yaml`.
3. **T2 · Per-Edit Invariants (`invar check --profile edit --file <path>`)**:
   - Fix ring direction (`INV-ARCH-HEX`), core purity (`INV-ARCH-PURE`), `%w` error wrapping, `no-panic`, and domain semantic diagnostics immediately. Never add inline `//nolint` suppressions (`INV-NO-ESCAPE-HATCH`).
4. **T3 · Task Completion (`invar verify --profile task`)**:
   - For an enrolled Go project, after tests pass and within write scope, run `invar codemap update` once. Run `invar codemap check` and review .invar/codemap/ plus docs/codemap/ with the change. In CI or review-only mode, check without writing.
   - Ensure all new adapters/APIs/controllers are wired into `cmd/*` composition roots (`INV-ARCH-ORPHAN`), companion manifests/tests exist, and affected tests pass.
<!-- END invar -->

## Build, Test & Lint

- **Build:** `make build` (outputs `_output/invar`; run `make install` to install to `~/.local/bin/invar`, `make clean` to remove `_output/`).
- **Format & Vet:** `make fmt` (`go fmt ./...`) and `go vet ./...`.
- **Policy & Fast Check:** `make check` (runs `./_output/invar policy validate` and `./_output/invar check --profile fast --scope full`).
- **Convention Lint:** `./_output/invar convention lint`.
- **Tests:** `make test` (`go test -race -count=1 ./...`).
- **Verification Gates (T3 / CI Parity):**
  - Task gate: `./_output/invar verify --profile task --base origin/main` (or `invar verify --profile task --base origin/main`).
  - Local CI parity gate: `./_output/invar verify --profile ci --trusted-policy-ref origin/main`.
- **Toolchain Note:** `Makefile` automatically falls back to `~/.g/go/bin/go` when `go` is not in `PATH`; for direct `go` commands in non-login shells, include `~/.g/go/bin` in `PATH`.

For staged checks, trusted PR impact, main-only full verification and artifact eligibility see [layered verification](docs/guide/layered-verification.md).

## Engineering Workflow (`noraflow` + OpenSpec)

- **Before risk routing or resuming:** Inspect read-only context. Translate ambiguous requests into observable, versioned acceptance criteria. Ask one unresolved decision at a time and wait for explicit confirmation before writing plans, opening worktrees or implementing. Only exact mechanical edits preserving behavior, contracts and permissions may simplify. Honor plan-only scope. Match the confirmed revision before resuming.
- **After confirmation:** Use the production-references playbook for gaps before design. Capture local or upstream tests and failures. Re-align on changed commitments. Verify each ID with fresh evidence and critical negative controls. Escalate independent recurrences and first severe incidents to their owning mechanism.
- **Risk Tiering (`noraflow`):**
  - **L1 Fast** (localized docs, copy, isolated low-risk fixes with no contract change): branch from `origin/main` and run `noraflow-build` → `noraflow-verify` → `noraflow-ship` (no `openspec/changes/` entry required).
  - **L2 Standard** (features, multi-file changes, CLI/MCP/analyzer behavior updates): run `noraflow-start` → `noraflow-spec` (`openspec/changes/<change-id>/` with `proposal.md`, Delta `specs/`, `design.md`, `tasks.md`, passing `openspec validate <change-id> --strict --no-interactive`) → pre-coding approval → `noraflow-build` → `noraflow-verify` → `noraflow-ship`.
  - **L3 High-Risk** (modifying `.invar/` contracts, adding direct dependencies in `go.mod`, or breaking public IR/CLI contracts): require an isolated Git Worktree, `invar arch diff origin/main` review, and CI-parity `invar verify --profile ci --trusted-policy-ref origin/main`.
- **OpenSpec Hygiene:**
  - Inspect specs and active changes with `openspec list --specs` and `openspec list`.
  - Track active `openspec/changes/<change-id>/` on the feature branch; run `openspec archive <change-id> --yes` only after PR review approval.
  - Do not backfill historical specs unless explicitly requested; grow `openspec/specs/` incrementally via new L2/L3 changes.
- **Multi-Workspace / Worktree Invar Calls:**
  - Always pass `workdir="<repo-or-worktree-abs-path>"` to global `invar_*` MCP tools (or `-C <path>` with `invar` CLI).
- **Protected Branches & PR Delivery:**
  - Never commit or push directly to `main` or `develop` (guarded by `githooks/pre-push`).
  - Push a dedicated `feat/*`, `fix/*`, or `chore/*` branch and open a Pull Request against `main` with a `noraflow-verify` Evidence Pack (include `Feishu-PRD: <project>:<table_id>:<record_id>` verbatim when claimed via `noraflow-prd`).

