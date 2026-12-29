## Context

G1 r1 defines two callbacks and C1 r1 defines variadic Group and Controller registration with distinct client/server schemes.

## Decisions

Use Go driver parsing and pack-owned module policy. Keep the current no-dependency templates. Use existing actions and marker patches to compose consumer files in a selected entry. Check required anchors before writing. Keep markers separate from fill slots. Use the reference black-box contracts in disposable independent modules, pin source revisions and capture tool versions and output. Run registration counterexamples independently of import checks.

## Risks and rollback

A module declaration alone cannot prove the resolved build list. Record both, limit migration to preview, and exercise the published path outside any workspace. Restore the baseline tool and regenerate into new directories to compare. Never reset handwritten consumers. No storage migration is exercised.
