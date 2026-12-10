# Design: Opt-in `formal.go2lean` Verifier

## Context

- `internal/invar/verifier/verifier.go` dispatches profile verifier IDs through a hard-coded `switch`; unknown IDs fall through silently.
- `pkg/report` (ring `public-contracts/contracts`, `purity: stdlib-only`) has `Status ∈ {PASS, FAIL, INCOMPLETE}`; `Finalize` counts every non-`PASS` verification as failed. `computeEvidenceDigest()` hashes a canonical struct that already embeds `[]VerificationResult`.
- The Go driver (`internal/invar/driver/golang/driver.go`) records only `// +…` comments into `ir.Unit.Markers`.
- `.invar/exceptions.yaml` entries match by `ruleId` + `path`/`fingerprint` and require `expiresAt`.
- Architecture: `verifier` is in ring `invar-core/delivery` (may import `foundation`, `compiler`, `checks`, `drivers`); `os/exec` allowed by `INV-SELF-EXEC-CONFINED`; `go/ast` confined to `internal/invar/driver/golang/**`.

## Goals / Non-Goals

Goals: default-off, fail-closed-once-enabled go2lean scheduling; neutral `SKIP`; trusted-site accounting via existing exception machinery; sealed toolchain evidence; unknown verifier IDs rejected.

Non-Goals: see `proposal.md` (no plugin protocol, no `ProofSummary`, no TLA+/Z3, no `go.mod` changes, not enabled in invar's own CI).

## Decisions

1. **Built-in adapter, not plugin protocol.** Implement in a new file `internal/invar/verifier/formal_go2lean.go` behind the `switch` case `formal.go2lean`. Trade-off: one migration later onto `invar-verifier/v1alpha1` (P1b), in exchange for not blocking on protocol design. The adapter is written against a small internal `go2leanRunner` seam so P1b can swap transport.
2. **Neutral `SKIP` and typed `*int` metrics in the public contract.** Adding `StatusSkip = "SKIP"` to `pkg/report` is additive; `Finalize` gains a third bucket (`verifiersSkipped`, `omitempty`). Top-level `Report.Status` never becomes `SKIP`. `VerificationResult` adds `proofKind`, `metrics` (`*VerificationMetrics` with `*int` pointers so parsed `0` is distinguishable from omitted/unparseable, and `trustedCount: 0` serializes accurately while `metrics == nil` omits the key), and `artifacts`.
3. **Digest stability & non-breaking engine wiring.** New `VerificationResult` fields and `Digests.ToolchainDigest` are `omitempty`; `computeEvidenceDigest()` adds `ToolchainDigest` with `json:",omitempty"`. Reports that never run go2lean hash byte-identically (pinned by a golden digest test). To pass `toolchainDigest` from `verifier` to `pkg/engine` without breaking `VerifierHook` or `verifier.Run`, add `VerifierEvidenceHook` on `engine.Options` and `verifier.RunWithEvidence`, wired in `runtimebundle` and `pack`.
4. **Trusted sites as static diagnostics with shared ring resolution and `_test.go` support.**
   - Extract `LocateComponentRing` (plus `IsFormalRing` and `IsLeanTrustedComment`) into `internal/invar/convention/check` so `graph`, `driver/golang`, and `verifier` share one exact ring-resolution algorithm (respecting most-specific path matching and `excludePaths`).
   - Extend `internal/invar/driver/golang/driver.go` to capture `//lean:` directive comments (exact prefix `//lean:`, no space) into `unit.Markers`. When `includeTests` is false, fast-scan sibling `*_test.go` files (invoking `go/parser.ParseFile(..., parser.ParseComments)` only when bytes contain `//lean:`) so `//lean:trusted` in tests is diagnosed and counted with zero string-literal false positives and without leaking test imports into `pg.Edges`.
   - Synthesize `INV-FORMAL-LEAN-TRUSTED` (analyzer `go.lean-trusted`, phase `per-edit`, registered in `BuiltinRuleCatalog`) in `CompiledBundle.CompileSemanticRules` when go2lean is enabled and at least one ring opts in, gated by `ProfileIncludesAnalyzer(profile, "go.lean-trusted")` (expanding `@profile` aliases). Derive a declaration-anchored `Symbol` (e.g. `lean:trusted:Eval`) so line shifts keep fingerprints stable while distinct sites in the same file get distinct fingerprints. Exceptions/baseline/`INV-NO-ESCAPE-HATCH` apply natively.
5. **Toolchain digest.** `sha256(go2lean_version \n lean_version \n sha256(lake-manifest.json) or "none")`. `go2lean_version` comes from `go2lean version`; `lean_version` comes from `lean --version` (falling back to `lake --version` when `lean` is not separately on `PATH`); `lake-manifest.json` is searched at `options.lakeManifest`, `./lake-manifest.json`, then `./lean/lake-manifest.json` (else literal `"none"`).
6. **Pinned `go2lean` CLI surface (confirmed against `github.com/kitproj/go2lean@v0.5.0`).**
   - `command` accepts either a string slice (`["go", "tool", "go2lean"]` for Go `-tool` workflows, or `["go2lean"]`) or a single executable path scalar string, executed directly via `exec.CommandContext` with no shell.
   - Default subcommands match `kitproj/go2lean@v0.5.0`: version `["version"]` (outputs `v0.5.0`), proof `["check"]` + package dirs (runs `gen`, `lake build`, and `CheckAxioms.lean`, printing `checked <N> theorems, ...`), differential test `["run-diff"]` + package dirs (printing `<dir>: <N> calls, <M> with different results`).
   - Overridable via validated `spec.verifiers.formal.go2lean.options` keys (`proveArgs`, `diffArgs`, `versionArgs`, `lakeManifest`) for custom flags or alternate forks.
   - Lean toolchain version (`lean --version`, falling back to `lake --version`) is probed from the Lake project directory (`lean/` when `lean/lean-toolchain` or `lean/lakefile.toml` exists) so `elan` resolves the project-pinned toolchain.
   - Process-group isolation (`Setpgid: true` + killing `-pid` in `cmd.Cancel`) ensures timed-out `go2lean`/`lake`/`lean` process trees are terminated cleanly. Both proof and `run-diff` steps coordinate through `acquireGoTestGate` (exclusive mode, `nice`, cgroup v2 caps) before starting step timeouts.
   - Metrics parsing (`theoremsProved`, `differentialCases`) is best-effort over `kitproj/go2lean` text summaries or JSON lines and omitted on parse failure; exit codes solely decide `PASS`/`FAIL`.
7. **Validation lives in the compiler.** Built-in and configurable verifier IDs are defined once in `internal/invar/compiler/verifiers.go` and consumed by `verifier` (with a drift-detection unit test asserting parity). Profile-ID allow-list (with Levenshtein edit-distance ≤ 2 suggestions), `spec.verifiers` key/timeout/options allow-list, placement (`pre-write`/`edit`/`fast`/phase), and `formal.engine` validation all run in `compiler.Compile` after `applyDefaultProfiles`. `DiffBundles` also records `formal_verification` ring changes in `ArchDiffReport`.

Applied ConventionCards: `go/error-and-context` (`%w`, ctx first), `go/concurrency-and-safety` (no panic, bounded subprocess lifetime), `go/logging-and-security` (timeouts on external calls), `go/interfaces-and-testing` (stub binary in `t.TempDir()`), `common/git-and-refactoring` (arch diff on contract change). No PatternPack applies (no new component/adapter package).

## Architecture & Data Flow

```mermaid
flowchart TD
    CFG[".invar/config.yaml\nspec.verifiers.formal.go2lean"] --> COMP["compiler\nvalidate IDs, placement, engine"]
    ARCH[".invar/architecture.yaml\nrings.*.formal.engine"] --> COMP
    COMP --> BUNDLE["CompiledBundle"]
    DRV["Go driver\nmarkers: // + and //lean:"] --> PG["ProjectGraph"]
    BUNDLE --> CHK["go.lean-trusted check\nINV-FORMAL-LEAN-TRUSTED"]
    PG --> CHK
    CHK --> EXC["exceptions / baseline"]
    BUNDLE --> VER["verifier: formal.go2lean"]
    PG --> VER
    VER -->|gate off| SKIP["SKIP disabled / no-formal-rings / no-affected"]
    VER -->|toolchain check| TC{"go2lean + lake + version ok?"}
    TC -->|no| FAIL["FAIL"]
    TC -->|yes| RG["resource_gate + execBudget"]
    RG --> PROVE["go2lean check"] -->|ok| DIFF["go2lean run-diff"]
    PROVE -->|fail| FAIL
    DIFF --> RES["VerificationResult\nproofKind=formal, metrics"]
    VER --> TD["Digests.toolchainDigest"]
    RES --> REP["Report.Finalize -> evidenceDigest"]
    TD --> REP
    EXC --> REP
```

## Failure Modes & Edge Cases

| Case | Behavior |
| :--- | :--- |
| Old invar binary reads a config with `spec.verifiers` or `rings.*.formal` | Compilation fails (`DecodeStrictYAML` uses `KnownFields(true)`) — fail-closed, no false green. If only a profile lists `formal.go2lean` without `spec.verifiers`, the old binary skips it silently, which is harmless because the new binary would also `SKIP disabled`. Document minimum invar version in `docs/contracts-and-schemas.md`. |
| `enabled: true` but toolchain absent, task touches no formal ring | `SKIP no-affected-formal-units` — toolchain not required when nothing to prove. |
| go2lean hangs | Step context timeout kills the process tree (existing `runStep` semantics); `FAIL`. |
| Huge proof output | Truncated with existing output-size limit. |
| `//lean:trusted` in a `_test.go` file | Counted and diagnosed like any file in the ring (tests inside a proven ring are in scope). |
| `//lean:trusted` outside opted-in rings | Ignored. |
| `exceptions.yaml` entry expired | Existing behavior: diagnostic becomes blocking again. |
| `lake-manifest.json` absent | Digest uses literal `none`. |
| Downstream consumer switches on `Status` and doesn't know `SKIP` | Only emitted when a profile lists a currently-unrunnable verifier; documented as additive in the contracts doc. |

## Migration & Rollback Plan

- Migration: none required for existing repos. Before release, run `invar policy validate` (new binary) on `invar` and `nora` to confirm no typo'd verifier IDs.
- Rollback: revert the merge commit. Because `DecodeStrictYAML` enforces `KnownFields(true)`, any repo that adopted `spec.verifiers` or `rings.*.formal` MUST remove those keys (and `formal.go2lean` from profiles) before downgrading; repos that never adopted them need no action. `INV-FORMAL-LEAN-TRUSTED` exception entries become inert after rollback.
- Feature kill-switch: set `enabled: false` (or remove from profiles) — zero subprocesses.

## Invar Contract Changes

- Schema (`.invar/config.yaml`, `.invar/architecture.yaml`): additive optional fields `spec.verifiers`, `rings.<r>.formal`.
- Public report contract (`pkg/report`): additive `SKIP`, `verifiersSkipped`, `proofKind`, `metrics`, `artifacts`, `toolchainDigest`.
- invar's own `.invar/`: **no change** (go2lean stays disabled). `invar arch diff origin/main` expected to report no ring/ownership/dependency delta; output attached to the PR.
