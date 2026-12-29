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
