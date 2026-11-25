# PatternPack: `service/http-resource`

Scaffolds a clean `Handler -> Biz -> Store` vertical resource slice without coupling to private application frameworks.

## Architectural Guarantees

- **`PACK-HTTP-NO-STORE-BYPASS`**: `handler/**` cannot import `store/**` directly; all business rules stay centralized in `biz/**`.
- **`PACK-HTTP-BIZ-PURE-TRANSPORT`**: `biz/**` stays free of `net/http` and `grpc` transport concerns.
- **`PACK-HTTP-REACHABLE`**: Ensures every resource handler and biz slice is wired into `cmd/<webserver>`.
