# PatternPack: `cli/kubectl-command`

Scaffolds a production six-layer `kubectl`-style Go CLI with grouped Cobra commands, injected `util.IOStreams` / `util.Factory`, deterministic `0/1/2/3` exit codes, `$PATH` external plugin delegation (`<bin>-<subcmd>`), and marker-anchored `all/all.go` registration:

- **Actions**:
  - `--action=bootstrap-cli`: Generates thin `cmd/<bin>/main.go`, root `${cliRoot}/cmd.go`, shared `${cliRoot}/util/{iostreams,exiterror,factory,registry}.go`, marker-anchored `${cliRoot}/all/all.go`, and starter subcommand.
  - `--action=add-command` (default): Generates a new subcommand package reusing shared `util` and idempotently wires its blank import into `${cliRoot}/all/all.go` via `cli-imports`.
- **Variants**:
  - `--variant=standard` (default): `Complete -> Validate -> Run` with `-o table|json` and `bytes.Buffer` table-driven unit tests.
  - `--variant=streaming`: SSE / `--wait` / `watch` subcommand with Stage 1 liveness gate (`WaitStartTimeout`), `Last-Event-ID` reconnect resume, heartbeat watchdog, graceful TTY cleanup hook, and `httptest` SSE tests.
- **Mechanical Invariants**:
  - **`PACK-CLI-IOSTREAMS`** (`go.stdio-hygiene`): Bans `fmt.Print*`, `os.Stdout`, and `os.Stderr` inside subcommands (excluding tests, `cmd.go`, and `util/iostreams.go`).
  - **`PACK-CLI-NO-EXIT`** (`go.no-panic`): Bans `os.Exit`, `log.Fatal*`, `klog.Fatal*`, and `panic` outside `main()` (allowing `init()` registration).
  - **`PACK-CLI-REACHABLE`**: Ensures every subcommand under `${cliRoot}/*` is reachable from `cmd/<bin>/**`.
