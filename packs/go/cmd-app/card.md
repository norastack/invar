# PatternPack: `go/cmd-app` (`v1.1.0`)

Replaces `go-cmd-app` and codifies the **Two-Phase Server Assembly** (`CompletedOptions` + `etcd`/`Wire` LIFO unwind) and **Four-Layer Stateful Shutdown** patterns.

## Key Invariants
1. **Thin `cmd/` Boundary**: `cmd/<binary>/main.go` -> `app.NewApp()` -> `Options{Complete -> Validate -> Config}` -> `cfg.NewServer(ctx)` -> `server.Run(ctx)`. Never embed business loops in `cmd/`.
2. **`automaxprocs` Root Import (`PACK-CMD-AUTOMAXPROCS`)**: Blank-import `_ "go.uber.org/automaxprocs"`, **never** `_ "go.uber.org/automaxprocs/maxprocs"`.
3. **Resource-Free Options (`PACK-CMD-OPTIONS-PURE`)**: `Options` may read config files, decode strictly, and validate cross-field rules, but must **never** spawn goroutines, open listeners/locks, or start child processes.
4. **LIFO Unwind Rollback**: Once `newServer` acquires its first closable resource (DB/journal lock, listener, child process), push `func() { _ = res.Close() }` onto `cleanups []func()` guarded by a named-return `defer` that unwinds in reverse order when `err != nil` and transfers ownership atomically when `err == nil`.

Expand `invar pack explain go/cmd-app --section goutils-app-wiring` or `--section two-phase-assembly-and-shutdown` for full templates and shutdown ordering.

## Module selection

`-p goutils=auto` uses the go.mod requirement for github.com/LiangNing7/goutils v1.3.0. Select that path explicitly to require a match. No requirement renders the standard-library entry. Use `-p goutils=generic` to opt out. Resolve competing paths, replacements and untested versions before enabling integration. github.com/norastack/goutils is reserved for `--dry-run` only. Always inspect the final Go build list and re-test after dependency changes.
