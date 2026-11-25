# PatternPack: `cli/kubectl-command`

Scaffolds a `kubectl`-style CLI subcommand structured around `Complete -> Validate -> Run` and `IOStreams`:
- **`PACK-CLI-IOSTREAMS`** (`go.stdio-hygiene`): Bans `fmt.Print*`, `os.Stdout`, and `os.Stderr` inside subcommands.
- **`PACK-CLI-NO-EXIT`** (`go.no-panic`): Bans `os.Exit` and `panic` outside `main()`.
- **`PACK-CLI-REACHABLE`**: Prevents forgotten `all.go` / root command registrations.
