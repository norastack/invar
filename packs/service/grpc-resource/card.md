# PatternPack: `service/grpc-resource`

## Purpose

Provides a complete, runnable proto-first gRPC service slice following strict unidirectional layering:

```
cmd/<binary> -> server (gRPC + interceptors + wiring) -> handler -> biz -> model <- store
```

## Actions

- `bootstrap-service`: Creates `server/grpc.go`, `server/interceptors.go`, `server/wiring.go` (with `// +invar:wiring:*` anchors), plus the starter `.proto`, `model`, `store`, `biz`, `handler`, and live loopback RPC test.
- `add-rpc`: Adds an independent resource `.proto` (`service <Kind>Service`), `model`, `store`, `biz`, `handler`, and live loopback RPC test, and idempotently patches `server/wiring.go` via `wiringPatches`.

## Key Invariants

1. `PACK-GRPC-NO-STORE-BYPASS`: `handler/**` cannot import `store/**`.
2. `PACK-GRPC-BIZ-PURE-TRANSPORT`: `biz/**` cannot import `google.golang.org/grpc/**`, `net/http`, or `github.com/go-kratos/**`.
3. `PACK-GRPC-PROTO-SYNTAX` & `PACK-GRPC-PROTO-COMPANIONS`: `.proto` files require `proto3`, `option go_package`, and matching `*.pb.go` / `*_grpc.pb.go` bindings.
4. `PACK-GRPC-REACHABLE`: `server`, `handler`, and `biz/*` must remain reachable from the composition root (`cmd/<binary>`).
