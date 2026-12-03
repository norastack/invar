# Proposal: Host Resource-Aware Go Test Gate in Invar Verifier

## Problem
When multiple parallel developer or AI sessions run `invar verify` (via CLI or MCP `invar_verify`) or `make test` simultaneously on a shared host, unconstrained `go test -race` invocations spawn `GOMAXPROCS`-wide compilations and ThreadSanitizer binaries in parallel, exhausting RAM and triggering severe swap thrashing.

## Goal
Embed a deterministic, cross-session host resource gate inside `internal/invar/verifier` that shares the exact POSIX `flock` protocol with `noraflow`'s `go-test-guarded` wrapper, bounds `-p` parallelism, defers execution until host memory/PSI/load headroom is healthy, decouples queue waiting from active verifier execution timeouts, and wires `Makefile` `test` target to prefer `go-test-guarded`.

## Non-Goals
- Modifying `.invar/` architecture or policy contracts (`architecture.yaml`, `config.yaml`, `features.yaml`).
- Adding new direct third-party dependencies to `go.mod`.
- Altering CI behavior (`CI=true` bypasses the local host gate with zero overhead).
- Changing `pkg/engine` or `pkg/report` public function signatures.
