## Why

Framework templates currently require an engine release. Pack discovery and blueprint rendering disagree with governance when configuration or a late registration fails.

## What Changes

- Add opt-in, selected provider packs and cards, a content lock and an explicit local workspace.
- Share catalog and generation across inspection, CLI, MCP, Blueprint and verification.
- Exercise two independently maintained providers and their combined consumer.

## Non-Goals

No removal of old calls, product rollout, public publishing, external executables in providers or cross-version storage migration.

## Impact

Additive CLI and report fields. Existing legacy repositories retain their selection rules. Trusted verification excludes personal overrides.
