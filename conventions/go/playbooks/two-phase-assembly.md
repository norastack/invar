## 1. Resource-Free Phase vs Resource-Owning Phase
Split `NewServer` by **ownership of closable resources** (`kube-apiserver` `CompletedOptions` + `etcd` `StartEtcd`):
1. **Phase 1 (`resolveInputs`, resource-free)**: validate `Config`, read profile/policy/key files, decode YAML strictly, compute digests, validate requested adapter `kind` against known factory keys, construct in-memory credentials. Failure returns `error` directly with zero cleanup.
2. **Phase 2 (`newServer`, resource-owning)**: declare `var cleanups []func()` + named return `(_ *Server, err error)` + a single `defer` **before** acquiring the first resource (journal/Bolt lock, workspace, child process, listener). On `err != nil`, iterate `cleanups` from `len-1` down to `0` (LIFO) without overwriting `err`; on `err == nil`, transfer ownership atomically to `*Server`.

## 2. `cmd/<binary>` & `goutils/pkg/app` Discipline
- Reuse `goutils/pkg/app.NewApp` + `app.NamedFlagSetOptions` (`Flags`, `Complete`, `Validate`, `Config`) for standard services; centralize reusable capability flags in `pkg/options/<capability>.go`.
- Keep `cmd/<binary>/app/server.go`'s `run(opts)` callback thin: map `cfg := opts.Config()`, call `cfg.NewServer(ctx)` -> `server.Run(ctx)`, and wrap errors with `%w`. Never duplicate Cobra `RunE`, `--config`, `--version`, or signal setup already handled by `App`.
