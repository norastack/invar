## Context

`invar`'s `internal/invar/verifier` shares `/tmp/noraflow-go-test-<uid>.lock` and environment variables with `noraflow`'s `go-test-guarded` and `go-tool-guarded` wrappers. Both must enforce identical runtime memory containment so neither CLI scripts nor `invar verify` (CLI or MCP) can exhaust WSL2/dev-host RAM and swap.

## Goals / Non-Goals

- **Goals**:
  - Keep peak RAM/swap of `go test -race` and `go build` verifiers strictly bounded inside a delegated user cgroup v2 scope (`MemoryHigh` / `MemoryMax` / `MemorySwapMax`) when supported.
  - Eliminate multi-package `-race` memory stacking on `<= 16 GiB` hosts by defaulting repo-wide `-race` to `-p 1`, `-parallel 2`, `GOMAXPROCS=4`, `GOGC=50`, `GOMEMLIMIT=3072MiB`.
  - Keep unit tests fast, deterministic, and cross-platform by separating pure flag/env/cgroup argument computation from Linux sysfs/systemd probing.
- **Non-Goals**:
  - Requiring `sudo` or root-level systemd slice edits.
  - Changing CI behavior when `CI=true` or `GO_TEST_GUARD=off`.

## Decisions

- **Process-tree hard ceiling via `systemd-run --user --scope`**: Go's `GOMEMLIMIT` applies per Go process and does not account for TSan shadow memory or `go-build` page cache. Wrapping top-level guarded verifier commands with `systemd-run --user --scope --quiet --collect --same-dir [--expand-environment=no] -p MemoryHigh=... -p MemoryMax=... -p MemorySwapMax=... --` puts the entire subprocess tree into a transient user scope (verified on WSL2 with `DelegateControllers=cpu memory pids`) with zero stderr noise and exact exit-code/signal propagation.
- **Nested calls skip cgroup re-wrapping**: When `NORAFLOW_GO_TEST_GUARD_HELD` is already set, the subprocess already lives inside the outer scope; skipping re-wrapping avoids redundant systemd calls and nested scope overhead.
- **Fail-open probing**: Before wrapping, check `systemd-run` binary presence, `/run/user/<uid>/bus` (or `XDG_RUNTIME_DIR/bus`), and `memory` in `/sys/fs/cgroup/user.slice/user-<uid>.slice/user@<uid>.service/cgroup.controllers`. If any check fails (containers, macOS, non-systemd Linux), fall back cleanly to `nice` + Go runtime env + bounded flags.
