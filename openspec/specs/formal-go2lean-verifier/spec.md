# formal-go2lean-verifier Specification

## Purpose

Define when Invar can run optional Go-to-Lean verification and how it reports proof results, differential execution, trusted sites and toolchain evidence.

## Requirements

### Requirement: Default-Off Triple-Gate Activation
The system SHALL execute the `formal.go2lean` verifier only when all three conditions hold: (1) `.invar/config.yaml` sets `spec.verifiers.formal.go2lean.enabled: true` (an absent entry or absent `enabled` field SHALL be treated as `false`); (2) at least one ring in `.invar/architecture.yaml` declares `formal.engine: go2lean`; (3) the active profile lists `formal.go2lean` in `profiles.<profile>.verifiers`.

#### Scenario: Repository without any go2lean configuration
- **WHEN** a repository has no `spec.verifiers.formal.go2lean` entry and no profile lists `formal.go2lean`
- **THEN** `invar verify` SHALL NOT invoke any `go2lean` or `lake` process, SHALL NOT emit any go2lean-related diagnostic, and SHALL NOT include a `formal.go2lean` entry in `verifications`

#### Scenario: Listed in profile but disabled
- **WHEN** a profile lists `formal.go2lean` and `spec.verifiers.formal.go2lean.enabled` is `false` or absent
- **THEN** the verification result for `formal.go2lean` SHALL be `SKIP` with output reason `disabled` and no subprocess SHALL be started

#### Scenario: Enabled but no ring opted in
- **WHEN** `formal.go2lean` is enabled and listed in the active profile but no ring declares `formal.engine: go2lean`
- **THEN** the result SHALL be `SKIP` with output reason `no-formal-rings`

### Requirement: Neutral SKIP Verification Status
The public report contract SHALL define a verification status `SKIP`, valid only on individual `verifications[]` entries and never as the top-level report `status`. During report finalization, `SKIP` results SHALL count neither as passed nor as failed, SHALL be counted in `summary.verifiersSkipped` (omitted when zero), and SHALL NOT by themselves change the report status or exit code. Every `SKIP` result SHALL carry a non-empty reason in `output`.

#### Scenario: Report with one PASS and one SKIP
- **WHEN** a report contains one `PASS` verification and one `SKIP` verification and no error diagnostics
- **THEN** the report `status` SHALL be `PASS`, exit code SHALL be `0`, `summary.verifiersPassed` SHALL be `1`, `summary.verifiersFailed` SHALL be `0`, and `summary.verifiersSkipped` SHALL be `1`

#### Scenario: Reports without SKIP are unchanged
- **WHEN** a report contains no `SKIP` verification
- **THEN** its JSON serialization SHALL NOT contain a `verifiersSkipped` field

### Requirement: Profile and Engine Placement Validation
The system SHALL reject, at contract compilation time, any configuration that lists `formal.go2lean` in a profile named `pre-write`, `edit`, or `fast`, or in any profile whose `phase` is `pre-write` or `per-edit`. The system SHALL reject any ring `formal.engine` value other than `go2lean`.

#### Scenario: go2lean listed in the edit profile
- **WHEN** `.invar/config.yaml` lists `formal.go2lean` under `profiles.edit.verifiers`
- **THEN** compilation SHALL fail with an error naming the profile `edit` and the verifier `formal.go2lean`, and no check or verification SHALL run

#### Scenario: Unsupported formal engine
- **WHEN** a ring declares `formal.engine: tlc`
- **THEN** compilation SHALL fail with an error naming the ring and the unsupported engine `tlc`

### Requirement: Fail-Closed Toolchain Checks
When `formal.go2lean` is activated, the system SHALL verify before any proof step that the configured `go2lean` command and the `lake` executable are resolvable and that the reported `go2lean` version equals the configured `version` (when `version` is set). Any failure SHALL produce a `FAIL` result with a remediation message; it SHALL NOT be downgraded to `SKIP` or `PASS`.

#### Scenario: go2lean binary missing
- **WHEN** `formal.go2lean` is activated, affected units exist, and the configured `go2lean` command cannot be resolved on `PATH`
- **THEN** the result SHALL be `FAIL` with output stating the missing executable and the overall report status SHALL be failing

#### Scenario: Version mismatch
- **WHEN** the configured `version` is `v0.3.0` and `go2lean` reports version `v0.2.9`
- **THEN** the result SHALL be `FAIL` with output stating both the expected and actual versions

#### Scenario: lake missing
- **WHEN** `go2lean` resolves but `lake` cannot be resolved on `PATH`
- **THEN** the result SHALL be `FAIL` with output stating that the Lean `lake` toolchain is missing

### Requirement: Diff-Scoped and Full-Scope Execution
In profiles with partial scope (e.g. `task`), the system SHALL run `formal.go2lean` only on Go packages inside opted-in rings that are changed or are reverse dependents of changed files, using the existing affected-package computation. In full-scope profiles (`scope: full`, `ci`, `release`), the system SHALL run on all Go packages inside opted-in rings.

#### Scenario: Task change does not touch any opted-in ring
- **WHEN** profile `task` runs, `formal.go2lean` is activated, and no changed file maps to (or reverse-depends into) an opted-in ring
- **THEN** the result SHALL be `SKIP` with output reason `no-affected-formal-units`, and toolchain checks SHALL NOT be required

#### Scenario: CI runs all opted-in rings
- **WHEN** profile `ci` runs with `formal.go2lean` activated
- **THEN** every Go package in every opted-in ring SHALL be passed to `go2lean` regardless of the diff

### Requirement: Proof Then Differential Execution
For activated and affected units, the system SHALL run the go2lean proof step first and the go2lean differential-test step (`run-diff`) second. The result SHALL be `PASS` only when both steps exit with code 0. When the proof step fails, the differential step SHALL NOT run. Each step SHALL be bounded by `min(configured timeout (default 5m), remaining profile budget)`, executed without a shell, and coordinated through the existing verifier host resource gate.

#### Scenario: Proof step fails
- **WHEN** the proof step exits non-zero
- **THEN** the result SHALL be `FAIL`, the differential step SHALL NOT be executed, and the truncated proof output SHALL be included in the result

#### Scenario: Differential step fails
- **WHEN** the proof step passes and `run-diff` exits non-zero
- **THEN** the result SHALL be `FAIL` with the truncated `run-diff` output included

#### Scenario: Timeout
- **WHEN** a step exceeds its effective timeout
- **THEN** the step process tree SHALL be terminated and the result SHALL be `FAIL` with a timeout message

### Requirement: Trusted-Site Escape-Hatch Accounting
When `formal.go2lean` is enabled and at least one ring opts in, the system SHALL report each `//lean:trusted` directive in a Go file inside an opted-in ring as an `error` diagnostic with rule ID `INV-FORMAL-LEAN-TRUSTED` in every profile whose analyzers include `go.*`. Only `.invar/exceptions.yaml` entries SHALL suppress it; inline suppression comments SHALL NOT.

#### Scenario: Unregistered trusted site
- **WHEN** `internal/policy/domain/eval.go` in an opted-in ring contains `//lean:trusted` and no matching exception exists
- **THEN** `invar check --profile edit --file internal/policy/domain/eval.go` SHALL report `INV-FORMAL-LEAN-TRUSTED` at that file and line and exit non-zero

#### Scenario: Registered trusted site
- **WHEN** the same site is covered by a non-expired exception entry with `ruleId: INV-FORMAL-LEAN-TRUSTED`
- **THEN** no blocking diagnostic SHALL be reported for that site

#### Scenario: Inline suppression attempt
- **WHEN** a `//nolint` or equivalent inline suppression is placed next to a `//lean:trusted` site
- **THEN** `INV-FORMAL-LEAN-TRUSTED` SHALL still be reported

#### Scenario: go2lean disabled
- **WHEN** `formal.go2lean` is not enabled
- **THEN** `//lean:trusted` comments SHALL NOT produce any diagnostic

### Requirement: Trusted-Site Metric
The `formal.go2lean` verification result SHALL record the total number of `//lean:trusted` sites in its scope as `metrics.trustedCount`, including sites covered by exceptions.

#### Scenario: Count includes excepted sites
- **WHEN** the verifier scope contains three `//lean:trusted` sites, two of which are covered by exceptions
- **THEN** `metrics.trustedCount` SHALL be `3`

### Requirement: Formal Result Metadata
The `formal.go2lean` verification result SHALL set `proofKind` to `formal`. It SHALL include `metrics.theoremsProved` and `metrics.differentialCases` when derivable from go2lean output, and SHALL omit any metric that cannot be parsed without changing the PASS/FAIL outcome.

#### Scenario: Proof kind is recorded
- **WHEN** the verifier produces a `PASS` or `FAIL` result
- **THEN** the result SHALL contain `proofKind: formal`

#### Scenario: Unparseable metrics
- **WHEN** both go2lean steps exit 0 but their output cannot be parsed for theorem counts
- **THEN** the result SHALL be `PASS` and `metrics.theoremsProved` SHALL be omitted

### Requirement: Sealed Toolchain Evidence
When the verifier executes, `digests.toolchainDigest` SHALL be a SHA-256 over the go2lean version, the Lean toolchain version, and the `lake-manifest.json` content hash (or `none`), and SHALL be part of the evidence digest. When the verifier does not execute, reports SHALL serialize and hash exactly as before this change.

#### Scenario: Evidence digest stability when unused
- **WHEN** a repository without go2lean configuration runs `invar verify` with an identical workspace before and after upgrading
- **THEN** the `evidenceDigest` values SHALL be identical

#### Scenario: Toolchain change alters the digest
- **WHEN** two otherwise identical runs differ only in the installed Lean toolchain version
- **THEN** their `toolchainDigest` and `evidenceDigest` values SHALL differ
