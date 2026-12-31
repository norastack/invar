## ADDED Requirements

### Requirement: Portable graphs
Invar SHALL derive Go entry points and relationships without project-specific mappings, separate evidence from candidates and support drill-down in both directions.

#### Scenario: New application
- **WHEN** a supported Go application is initialized without views
- **THEN** the saved map contains source-located entry points and an offline interactive graph

#### Scenario: Invalid snapshot
- **WHEN** a required graph input fails digest validation
- **THEN** graph export fails without silently rebuilding sources

### Requirement: Integrated delivery
NoraFlow and the Console SHALL consume immutable, verified graph versions.

#### Scenario: Console exploration
- **WHEN** a registered graph is selected
- **THEN** the Console renders the Invar graph for that version without executing repository HTML or using request-supplied filesystem paths
