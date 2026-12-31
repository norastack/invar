## ADDED Requirements

### Requirement: Current session analysis
The host SHALL use its current session to annotate every discovered entry at onboarding and only pending entries after successful development tests.

#### Scenario: Initial analysis
- **WHEN** a new graph is built without a host model
- **THEN** an explicit pending queue remains with no invented summaries

#### Scenario: Changed implementation
- **WHEN** a reachable implementation changes
- **THEN** affected entries are invalidated while unrelated annotations are retained

### Requirement: Evidence isolation
Invar SHALL reject stale or unsupported results and keep annotations separate from deterministic graph edges.

#### Scenario: Read-only display
- **WHEN** the local Console loads an annotated graph
- **THEN** provenance, confidence, evidence and outstanding coverage are visible without a model request
