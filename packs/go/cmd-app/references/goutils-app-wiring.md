# `LiangNing7/goutils` App, `NamedFlagSets` & `pkg/options` Wiring Playbook

## 1. Canonical Directory Responsibilities
```text
cmd/<binary>/
├── main.go               # _ "go.uber.org/automaxprocs" + app.NewApp().Run()
└── app/
    ├── server.go         # Explicit NewApp(...) + named run(opts) callback
    ├── config.go         # Optional: ONLY when config path/env/strictness differs from goutils default
    └── options/
        └── options.go    # ServerOptions + var _ app.NamedFlagSetOptions = (*ServerOptions)(nil)
pkg/options/
└── <capability>.go       # Reusable option groups (AddFlags, Validate []error); never imports cmd/ or internal/
```

## 2. Fixed `app/server.go` & `main.go` Style
- **`main.go`**: always blank-import root `_ "go.uber.org/automaxprocs"`. Even if `goutils/pkg/app` also imports it, Go runs package `init()` at most once and respects explicit `GOMAXPROCS`.
- **`NewApp()`**: construct `opts := options.NewServerOptions()`, assign `application := app.NewApp(name, shortDesc, app.WithDescription(commandDesc), app.WithOptions(opts), app.WithDefaultValidArgs(), app.WithRunFuncWithContext(run(opts)))`, apply any custom config adapter, then `return application`. Do not wrap in `newApp(runFunc)` test indirections or duplicate `--config` / `--version` / signal handling.
- **`run(opts)`**: maps `cfg := opts.Config()`, calls `server, err := cfg.NewServer(ctx)` (or existing `service.Run(ctx, cfg)`), wraps errors with `%w`, and never re-runs `BindPFlags`, `Unmarshal`, `Complete`, `Validate`, or `log.Init`.
- **Flat-to-Grouped Flag Migration**: when grouping flags on an existing binary, preserve legacy flag names, YAML keys (`mapstructure:",squash"`), and env var bindings so existing deployments never silently drop config values.

## v1.3.0 lifecycle

The flat example uses `app.FlagSetOptions`. Use `app.NamedFlagSetOptions` for sections. A reusable `pkg/options.IOptions` group has variadic prefixes and returns []error. Delegate AddFlags from the outer options and combine validation with errors.Join. It cannot serve as the app options directly.

- Use `WithRunFuncWithContext` for the daemon. Bind `--listen` with a matching mapstructure key. Test flags over environment over YAML over defaults. Validate decoded input because file read errors alone may be ignored.
- For a single task, use only `WithRunFunc` and `WithSilence`. Return errors with %w. Keep stdout for command results.
- Run() owns signal handling, logging and process exit. Release resources in the callback. Exercise process-global config and version flags in separate processes.
