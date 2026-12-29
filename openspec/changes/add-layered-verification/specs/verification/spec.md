## ADDED Requirements

### Requirement: Confirm intent before researching missing behavior
The workflow SHALL expose the production reference playbook via CLI and MCP after acceptance alignment.

#### Scenario: Failure path lacks local coverage
- **WHEN** an approved behavior has no local precedent for recovery
- **THEN** T0.5 explains how to verify upstream versions, tests and fixes and define a local counterexample, with offline limits

### Requirement: Separate index and candidate checks
Pre-commit MUST only inspect index bytes. PR verification MUST use trusted policy and both graphs under a shared 300 second limit.

#### Scenario: Partial stage
- **WHEN** a malformed staged file has an unstaged repair
- **THEN** reject the staged file and preserve the repair

#### Scenario: Dependency moved
- **WHEN** a file moves between packages
- **THEN** include surviving old consumers, new consumers, matching features and embedded inputs with reasons

#### Scenario: Unknown scope or late result
- **WHEN** a baseline, mapping or required result is missing, stale or timed out
- **THEN** deny approval and report the reason

### Requirement: Independent main records
Each push to main SHALL validate its own revision and only a successful run with matching artifact may grant eligibility.

#### Scenario: Regression on main
- **WHEN** a combination fails or lacks evidence
- **THEN** bar ordinary merges until a newer green main, allow only verified and approved recovery changes for recorded failures and preserve previously verified artifacts

#### Scenario: Release mismatch
- **WHEN** the bytes or revision differ from the successful main record
- **THEN** reject release eligibility
