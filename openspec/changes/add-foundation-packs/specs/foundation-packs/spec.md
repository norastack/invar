## ADDED Requirements

### Requirement: Respect consumer module selection
The generator SHALL keep undeclared libraries optional, honor explicit generic mode, and diagnose conflicting paths or unsupported versions before writing.

#### Scenario: Standalone Go command
- **WHEN** neither library is required
- **THEN** daemon and one-shot templates build with the standard library alone

#### Scenario: Selected dependency
- **WHEN** the consumer requires the supported goutils module
- **THEN** both commands use that path, the daemon stops cleanly on termination, and a one-shot command runs once and propagates failures

#### Scenario: Migration
- **WHEN** both module paths occur or a version is unverified
- **THEN** generation explains how to select a tested combination and leaves the workspace intact

### Requirement: Assemble and exercise a control plane
The packs SHALL separate API and manager registration from consumer-owned schema, validation, status and reconciliation, with executable checks for each registration.

#### Scenario: Working resource
- **WHEN** the consumer supplies Sample behavior and runs against temporary etcd
- **THEN** discovery, validation, persistence across restart, convergence, stable writes and deletion are checked

#### Scenario: Omitted registration
- **WHEN** either registration argument is removed from a buildable entry
- **THEN** an executable check identifies the affected entry and passes after restoration

### Requirement: Preserve consumer work
Repeat scaffolding SHALL preserve developer slots by default and avoid duplicate registration.

#### Scenario: Ambiguous wiring
- **WHEN** a required wiring marker is missing or ambiguous
- **THEN** preview and application identify the file and remedy without damaging the original
