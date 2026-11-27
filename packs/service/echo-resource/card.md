# PatternPack: `service/echo-resource`

## Purpose

Provides a complete, runnable Echo v4 HTTP REST vertical resource slice following strict unidirectional layering:

```
cmd/<binary> -> server (Echo + middleware + probes + wiring) -> handler -> biz -> model <- store
```

## Actions

- `bootstrap-service`: Creates `server/http.go` (clean `echo.New()` bootstrap with hidden banner/port, `/healthz`, `/readyz`, graceful shutdown), `server/middleware.go` (request ID, structured `slog` request logging, panic recovery), `server/wiring.go` (with `// +invar:wiring:*` anchors), plus the starter `model`, `store`, `biz`, `handler`, and live loopback HTTP round-trip test.
- `add-resource`: Adds an independent REST resource `model`, `store`, `biz`, Echo `handler` (`POST/GET/LIST/DELETE /api/v1/<plural>`), and live loopback HTTP round-trip test, and idempotently patches `server/wiring.go` via `wiringPatches`.

## Key Invariants

1. `PACK-ECHO-NO-STORE-BYPASS`: `handler/**` cannot import `store/**`.
2. `PACK-ECHO-BIZ-PURE-TRANSPORT`: `biz/**` cannot import `net/http`, `github.com/gin-gonic/**`, `github.com/labstack/echo/**`, `google.golang.org/grpc/**`, or `github.com/go-kratos/**`.
3. `PACK-ECHO-REACHABLE`: `server`, `handler`, and `biz/*` must remain reachable from the composition root (`cmd/<binary>`).
