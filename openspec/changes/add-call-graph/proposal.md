## Why

The previous viewer requires a project-specific alias table and source anchors. A generic graph must work on the existing offline Go snapshot with no business path definitions.

## What Changes

- AC1 Discover entry points and produce a stable, queryable graph with locations and confidence.
- AC2 Render interactive upstream and downstream paths offline and in the local Console.
- AC3 Support explicit version selection and comparison without exposing arbitrary workspace paths.
- AC4 Test two projects with no curated paths. Keep the completion-only update and read-only CI.

## Impact

Invar Go index, CLI, MCP, embedded HTML, NoraFlow guidance and local NoraStack Console integration. No deployment, governance schema changes or model calls.
