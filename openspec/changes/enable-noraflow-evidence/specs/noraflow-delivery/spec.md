## ADDED Requirements

### Requirement: Pinned verification
Invar SHALL run NoraFlow evidence for pull requests targeting main and for main pushes using separately pinned policy and graph checkouts.

#### Scenario: Candidate verification
- **WHEN** the candidate has a current delivery receipt, complete task evidence and matching saved graph
- **THEN** the job verifies the candidate in read-only mode alongside the existing CI

#### Scenario: Invalid input
- **WHEN** a required revision is absent, a receipt is stale, or a required snapshot file is missing
- **THEN** the check fails without generating replacement evidence or invoking a model
