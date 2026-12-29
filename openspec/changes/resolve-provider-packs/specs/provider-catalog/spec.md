## ADDED Requirements

### Requirement: Explicit selection
Invar SHALL use only selected, compatible exports in dependency mode.
#### Scenario: Catalog isolation
- **WHEN** a project selects no exports and indirectly requires an application framework
- **THEN** generic generation uses no framework and does not contact a provider
#### Scenario: Legacy consumers
- **WHEN** there is no dependencies declaration
- **THEN** repository entries still override personal and embedded entries in development

### Requirement: Reliable generation
All generation clients SHALL preflight their entire request with the same catalog and rendering rules.
#### Scenario: Invalid final anchor
- **WHEN** a late step requires an ambiguous registration
- **THEN** preview and apply identify the target and leave every file intact

### Requirement: Reproducible verification
Trusted verification SHALL use the baseline declaration, lock, rules and approved commands.
#### Scenario: Offline use
- **WHEN** a prepared provider is unavailable
- **THEN** generation uses the validated cache and fails on changed contents
#### Scenario: Untrusted commands
- **WHEN** an external pack supplies executable verification steps
- **THEN** preparation and local loading reject the pack before any step runs

### Requirement: Preserve the provider boundary
The catalog SHALL validate external assets before updating a lock. Pack testing SHALL distinguish static checks from execution and never run provider-generated code in its synthetic workspace.
#### Scenario: Provider testing
- **WHEN** a consumer tests an external pack, even one without a requiresExternalModules flag
- **THEN** the result identifies static validation and no generated application or test is run
#### Scenario: Invalid template
- **WHEN** a new provider revision contains malformed template syntax
- **THEN** preparation fails and preserves the last usable lock

### Requirement: Reject ambiguous file ownership
The generator SHALL reject incompatible output claims before writing any part of a blueprint.
#### Scenario: Repeated pack with different inputs
- **WHEN** two instances of a pack propose different content for the same output
- **THEN** generation reports the conflicting file and leaves the workspace intact
#### Scenario: Filesystem boundaries
- **WHEN** a Blueprint service or pack targets a path through a symbolic link
- **THEN** both preview and apply reject the path before flushing files
