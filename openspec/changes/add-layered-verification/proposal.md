## Why
PR runs both the entire race suite and CI verification. A later push can cancel an earlier main run. Current diff checks also read unstaged changes.

## What Changes
Provide T0.5 research guidance, staged checks, trusted impact selection, distinct PR and main runs and an artifact eligibility check.

## Capabilities
### New Capabilities
- verification

## Impact
Local generated hooks, CLI, verifier and CI for Invar. No live branch settings, dependency changes, external installations or deployment. Existing edit, fast and task interfaces remain available.
