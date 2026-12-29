## Decisions

Use the existing workspace layer for Git and Go process execution and the Go driver for module syntax. Compile only manifest-reachable assets into memory. Resolve once per request and retain source identity with each catalog entry. Keep trusted Git inputs separate from candidate source. Use the same staged filesystem for every step of a blueprint.

## Risks and rollback

A manifest does not prove a template is safe to run. Reject provider commands and escaping paths, require consumer review of generated code and separate dependency preparation from editing. Restore the engine, module inputs, declarations, lock, bindings and reviewed generated changes together.
