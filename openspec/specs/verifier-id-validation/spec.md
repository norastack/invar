# verifier-id-validation Specification

## Purpose

Reject unknown verifier IDs and unsupported configuration keys during contract compilation so that a misspelled verifier cannot silently skip a required check.

## Requirements

### Requirement: Profile Verifier IDs Must Be Known
The system SHALL fail contract compilation when any `profiles.<profile>.verifiers` entry (after default-profile merging) is not a known verifier ID. Known IDs are the built-ins `codegen.verify`, `go.build-affected`, `go.test-affected`, `go.build-all`, `go.test-race`, `feature.affected-fast`, `feature.affected-ci`, `feature.all`, plus the configurable `formal.go2lean`.

#### Scenario: Error message content
- **WHEN** compilation fails because of an unknown verifier ID
- **THEN** the error SHALL name the profile and the unknown ID, and SHOULD suggest the closest known ID when the edit distance is at most 2

#### Scenario: Typo in a profile verifier ID
- **WHEN** `profiles.ci.verifiers` contains `go.test-rcae`
- **THEN** compilation SHALL fail with an error naming profile `ci`, the unknown ID `go.test-rcae`, and the suggestion `go.test-race`, and `invar verify` SHALL exit non-zero without running any verifier

#### Scenario: Only known IDs
- **WHEN** every profile lists only built-in IDs or `formal.go2lean`
- **THEN** compilation SHALL succeed

#### Scenario: Existing default profiles
- **WHEN** a repository relies on the built-in default `task` and `ci` profiles
- **THEN** compilation SHALL succeed unchanged

### Requirement: Configured Verifier Keys Must Be Configurable
The system SHALL fail contract compilation when `spec.verifiers` in `.invar/config.yaml` contains a key that is not a configurable verifier ID.

#### Scenario: Unknown configured verifier key
- **WHEN** `spec.verifiers` contains a key `formal.tlc`
- **THEN** compilation SHALL fail with an error stating that `formal.tlc` is not a configurable verifier
