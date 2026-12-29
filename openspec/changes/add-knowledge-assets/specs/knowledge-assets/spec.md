## ADDED Requirements

### Requirement: Discoverable knowledge
A ConventionCard SHALL support optional, versioned Reference and Demo records with applicability and evidence, available through existing convention access without executing content.

#### Scenario: Offline frontend
- **WHEN** a consumer requests the release-motion concept and its example
- **THEN** they can distinguish drag mapping from release easing and inspect the parameter, provenance, limits and evidence
- **AND** the example preserves dragging, decelerates without overshoot and can be interrupted

#### Scenario: Stale link
- **WHEN** a reference is missing, ambiguous or points to a different version
- **THEN** loading or linting identifies the problematic record

### Requirement: Honest maturity and capability
Knowledge retrieval MUST NOT imply generation, static analysis or runtime validation. Records SHALL carry maturity-specific support for their claims.

#### Scenario: Missing required checks
- **WHEN** a required check lacks a suitable analyzer or driver
- **THEN** verification cannot pass and knowledge remains readable

#### Scenario: Bookmark
- **WHEN** a candidate is saved without revision-specific evidence
- **THEN** it cannot claim validated or reusable maturity

### Requirement: Preserve existing assets
Old cards and Go generation and validation paths SHALL remain usable without migration.

#### Scenario: Existing project
- **WHEN** a Go project reads legacy cards and generates a known pack
- **THEN** it needs no new knowledge fields, framework or dependency
