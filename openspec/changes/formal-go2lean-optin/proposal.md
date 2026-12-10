# Change: Opt-in `formal.go2lean` Verifier (Default Off)

## Why

`invar` already isolates pure `domain` rings (`purity: stdlib-only | foundational-only`), which is exactly the boundary where Go → Lean 4 formal proofs are tractable. `go2lean` provides contract markers (`//lean:requires`, `//lean:ensures`), auto-generated safety properties (no panic / out-of-bounds / divide-by-zero), and Go↔Lean differential testing (`run-diff`), so `invar` only needs to *schedule* it and *seal* its evidence — not implement proofs.

The toolchain (Lean 4 + `lake` + `go2lean`) is heavy and its maturity is not yet proven in our repos, so the integration MUST be strictly opt-in, default off, and fail-closed once enabled (no silent "green" when the toolchain is missing).

While auditing `internal/invar/verifier/verifier.go`, we also found that unknown verifier IDs listed in a profile are **silently skipped**. A typo such as `formal.go2leen` would produce a passing report with zero proof — this change closes that gap.

## What Changes

- **New built-in verifier `formal.go2lean`** (in `internal/invar/verifier/`), invoked via `exec.CommandContext` with no shell, sharing `execBudget` and `resource_gate.go` (flock + cgroup v2 caps).
- **Triple opt-in gate** — the verifier executes only when ALL hold:
  1. `.invar/config.yaml` `spec.verifiers.formal.go2lean.enabled: true` (absent ⇒ `false`);
  2. at least one ring declares `formal: {engine: go2lean}` in `.invar/architecture.yaml`;
  3. the active profile lists `formal.go2lean` in `profiles.<p>.verifiers`.
- **Explicit status semantics**:
  | Condition | Result |
  | :--- | :--- |
  | Not enabled (gate 1 false) and not listed in the profile | not executed, no diagnostic, absent from report |
  | Listed in a profile but `enabled: false` | `SKIP` with reason `disabled` |
  | Enabled, but `go2lean` / `lake` missing or version ≠ pinned `version` | `FAIL` (never silently skipped) |
  | Enabled, no changed file maps to an opted-in ring (task scope) | `SKIP` with reason `no-affected-formal-units` |
  | Enabled and affected | run proof step, then `run-diff` step; `PASS` only if both pass |
- **Scope**: `task` runs only on opted-in rings touched by the diff (incl. reverse deps via existing FeatureMap/graph scoping); `ci` / `release` run on all opted-in rings. Listing `formal.go2lean` under `fast`, `edit`, or `pre-write` profiles is a **compile error**.
- **Escape-hatch accounting for `//lean:trusted`**: when go2lean is enabled, every `//lean:trusted` in an opted-in ring becomes a static `INV-FORMAL-LEAN-TRUSTED` error diagnostic (cheap marker scan, so it already fires at `edit`/`fast`), suppressible only via `.invar/exceptions.yaml` (aligned with `INV-NO-ESCAPE-HATCH`); the verifier additionally reports the total in `metrics.trustedCount`.
- **Report schema (additive, all `omitempty`, `invar.dev/v1alpha1` compatible)**:
  - `VerificationResult` gains `proofKind` (`"formal"` for this verifier), `metrics` (`theoremsProved`, `differentialCases`, `trustedCount`), and `artifacts`.
  - New verification status `SKIP` (per-result only; `Finalize` currently treats every non-`PASS` result as failed, so `SKIP` must be neutral) and `Summary.verifiersSkipped` (`omitempty`).
  - `Digests` gains `toolchainDigest` = hash of {`go2lean` version, Lean toolchain version, `lake-manifest.json` hash}; included in `computeEvidenceDigest()` with `omitempty` so existing reports' digests are byte-identical when the verifier is not used.
- **Config schema (additive)**: `ConfigSpec.Verifiers map[string]VerifierConfig` (`enabled`, `command`, `version`, `timeout` default `5m`, `options`) and `RingSpec.Formal *FormalSpec` (`engine: go2lean`).
- **Unknown verifier IDs become a compile error** in `.invar/config.yaml` profiles (built-in IDs + configured `spec.verifiers` keys are the allow-list).

## Non-Goals

- Generic external verifier plugin protocol (`invar-verifier/v1alpha1`) — tracked separately (P1b); `formal.go2lean` will migrate onto it later.
- `ProofSummary` aggregation and `requireProofKindsByProfile` gating — tracked in P1a; this change only adds per-result `proofKind`.
- TLA+ (`formal.tlc`), Z3 (`formal.z3`), mutation testing, `go.determinism`.
- Parsing or validating `//lean:*` contract semantics inside `invar` (go2lean owns that); `invar` only counts `//lean:trusted` sites.
- Vendoring, installing, or bootstrapping Lean / `go2lean`; no new direct dependency in `go.mod`; `CGO_ENABLED=0` preserved.
- Enabling `formal.go2lean` in `invar`'s own CI (CI runners have no Lean toolchain).

## Capabilities

### New Capabilities
- `formal-go2lean-verifier`: opt-in, default-off Go→Lean proof + differential-test verifier with triple gate, fail-closed toolchain checks, `//lean:trusted` accounting, and sealed toolchain evidence.
- `verifier-id-validation`: profiles may only reference built-in or explicitly configured verifier IDs; unknown IDs fail compilation.

### Modified Capabilities
- (none — `verifier-resource-guard` behavior is reused unchanged)

## Impact

- Code / Modules:
  - `pkg/report/report.go` (additive fields; public contract — stdlib-only preserved)
  - `internal/invar/compiler/types.go`, `internal/invar/compiler/compiler.go` (schema + validation)
  - `internal/invar/verifier/` (new `formal_go2lean.go` + tests using a stub `go2lean` binary)
  - `docs/contracts-and-schemas.md`
- Invar FeatureMap: touches verifier and compiler features; **`.invar/` contract schema extended** ⇒ L3. No new `go.mod` dependency. `invar arch diff origin/main` expected to show no ring/ownership changes.
- Compatibility: existing `.invar/` repos unaffected (all fields optional, verifier absent by default). Behavior change: repos with a **typo'd verifier ID** in a profile will now fail compilation instead of silently passing — intended.
- Performance: zero cost when disabled; T1/T2 untouched.

## Resolved Decisions (Gate 1, 2026-12-10)

1. **Dogfood target**: `formal.go2lean` stays disabled in `invar`'s own `.invar/config.yaml`; CI verifies behavior via stub-binary unit tests; the PR evidence pack attaches one **manual** real run on one small pure package.
2. **Unknown-ID strictness**: hard compile error immediately (no warning transition). Before release, run the new `invar policy validate` against downstream repos (e.g. `nora`) to confirm no typo'd IDs.
3. **`go2lean` CLI surface**: confirmed against a pinned release during implementation (task 1.1); if no machine-readable output exists, `metrics` are best-effort parsed and omitted on parse failure — PASS/FAIL is decided by exit codes only.

## Open Questions

- (none)
