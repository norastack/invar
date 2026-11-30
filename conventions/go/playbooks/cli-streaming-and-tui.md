# Playbook: Production Go CLI — Credentials, SSE Streaming, Two-Phase Wait & Bubble Tea TUI

## 1. Credential Hygiene, Trust Boundaries & Outbound Tracing (`GO-CLI-002`)

1. **Never pass secrets in URLs or plain flags**:
   - Tokens in URL query strings leak into proxy access logs, shell history, and crash reports; flags like `--token=xxx` appear in `ps aux`.
   - Always send credentials via `Authorization: Bearer <token>` headers, read one-shot tokens from stdin (`--token-stdin`) or protected files, and never leak short-lived downstream runtime tokens back to human clients.
2. **Explicit local protection tiers**:
   - Label every stored credential profile with its active tier: `os-keychain` (macOS Keychain / Linux Secret Service), `file-0600` (fallback encrypted or atomic-write credential file), or `env-only` (CI ephemeral session, never persisted).
   - When writing `file-0600` credentials or config caches, create parent directories with `0o700`, write to a sibling temp file with `0o600`, `Sync()`, and `os.Rename()` atomically so concurrent CLI invocations never observe torn JSON/YAML.
3. **Propagate W3C `traceparent` & idempotent `clientRequestId`**:
   - Attach a W3C `traceparent` header and `X-Client: <bin>/<version>` on every outbound HTTP request in the shared `Factory` HTTP client.
   - Generate a deterministic or UUIDv7 `clientRequestId` on mutating requests (`POST`/`PUT`/`PATCH`) so transient network failures (5xx / transport resets, never 4xx) retry safely without duplicate execution.

## 2. Two-Phase `--wait`, SSE Resume & Terminal Cleanup (`GO-CLI-003`)

Long-running CLI commands (`run --wait`, `attach`, `watch`) fail in production when they either hang silently forever, miss early events due to subscribe-after-submit races, or leave the user's terminal stuck in raw mode after `Ctrl+C`:

1. **Baseline cursor before write**:
   - Query current state (`preSeq` / latest event ID) *before* submitting a prompt or mutation, then subscribe with `after=preSeq` / `Last-Event-ID`. Subscribing after `POST` races fast completions and drops initial events.
2. **Stage 1 liveness gate (`WaitStartTimeout`, default 5s)**:
   - Waiting indefinitely on an idle HTTP 200 SSE connection hides stalled queues or dead workers. Enforce a bounded Stage 1 timer expecting the first real activity event (`turn.started` / progress frame); SSE `: heartbeat` comments keep TCP alive but do **not** satisfy the Stage 1 liveness gate.
   - On Stage 1 timeout, cancel the stream and return `util.NewExitError(util.ExitTimeout, ..., context.DeadlineExceeded)` (exit code `3`).
3. **Stage 2 heartbeat watchdog + `Last-Event-ID` resume**:
   - Never set `http.Client.Timeout` on an SSE client (it kills healthy long-running streams). Instead, run a per-frame heartbeat watchdog (e.g., 25s) that cancels and reconnects sending `Last-Event-ID: <lastID>` on transient drops.
   - Use bounded line scanning (`bufio.Scanner` with explicit max cap, e.g., 1 MiB) and bounded error-body reads (`io.LimitReader(resp.Body, 4<<10)`) to prevent OOM on malformed payloads.
4. **`Ctrl+C` semantics & guaranteed TTY recovery**:
   - In interactive `attach`, distinguish **local detach** (leave remote task running) from **remote `/interrupt`** (explicit user choice or double `Ctrl+C`).
   - Always register terminal restoration (`term.Restore`, show cursor, exit alt-screen) in a `defer` hook at the top of `Run(ctx)` so cancellation, timeouts, and errors never leave a broken TTY.
   - In non-TTY / CI mode (`!util.IsTerminal(streams.Out)`), never block on interactive prompts; emit actionable short-codes/instructions and exit deterministically (`ExitViolation = 1`).

## 3. Interactive Bubble Tea TUI Architecture (`GO-CLI-004`)

1. **Strict ring confinement (`INV-*-TUI`)**:
   - Confine `github.com/charmbracelet/bubbletea/**`, `bubbles/**`, and `lipgloss/**` in `.invar/architecture.yaml` (`externalDependencies.confined`) strictly to `internal/cli/tui/**` and `internal/cli/cmd/ui/**`. Server binaries must never link terminal UI dependencies.
2. **Non-blocking `Update()` and `View()`**:
   - Never execute HTTP calls, file I/O, or blocking channel waits inside `Update()` or `View()`. Dispatch every network/SSE/disk action via asynchronous `tea.Cmd` functions returning typed `tea.Msg` values.
3. **120ms coalesced frame throttling & inactive suppression**:
   - Token streams can emit 50–200 deltas/sec. Buffer incoming deltas in state and flush screen redraws on a 100–150ms (default 120ms) tick; skip markdown/diff re-rendering for background/inactive sessions until selected.
   - Truncate/ring-buffer scrollback history per session to a fixed line ceiling so multi-hour sessions cannot exhaust terminal memory.
4. **Narrow-screen SSH responsiveness (`width <= 64`)**:
   - Handle `tea.WindowSizeMsg` dynamically. Above 64 columns, render multi-pane desktop layouts; at `width <= 64` (mobile SSH / split tmux panes), collapse into a single-column tabbed view (`[1]List [2]Session [3]Approvals [4]Tasks`) with decorative borders removed to maximize readable columns.
