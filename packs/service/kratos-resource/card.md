# PatternPack: `service/kratos-resource`

## Purpose

Provides a complete, runnable Go Kratos v2 dual-protocol (HTTP REST + gRPC) service slice aligned with Nora's `na-usercenter` and `na-context` architecture:

```
cmd/<binary> -> server (Kratos Bundle + HTTP/gRPC + Middleware + Wiring) -> service -> biz -> model <- store
```

## Actions

- `bootstrap-service`: Creates `server/{server,middleware,wiring}.go`, `third_party/protobuf/google/api/{annotations,http}.proto`, plus the starter HTTP+gRPC `.proto`, `model`, `store`, `biz`, `service`, and dual-protocol test.
- `add-rpc`: Adds an independent resource `.proto` (with `option (google.api.http)` bindings), `model`, `store`, `biz`, `service`, and dual-protocol test, and idempotently patches `server/wiring.go` to mount both gRPC and HTTP handlers.

## Key Invariants

1. `PACK-KRATOS-NO-STORE-BYPASS`: `service/**` cannot import `store/**`.
2. `PACK-KRATOS-BIZ-PURE-TRANSPORT`: `biz/**` cannot import `github.com/go-kratos/**`, `google.golang.org/grpc/**`, or `net/http`.
3. `PACK-KRATOS-PROTO-SYNTAX` & `PACK-KRATOS-PROTO-COMPANIONS`: `.proto` files require `proto3`, `option go_package`, and matching `*.pb.go`, `*_grpc.pb.go`, and `*_http.pb.go` bindings.
4. `PACK-KRATOS-REACHABLE`: `server`, `service`, and `biz/*` must remain reachable from the composition root (`cmd/<binary>`).
