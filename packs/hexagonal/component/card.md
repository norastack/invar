# PatternPack: `hexagonal/component`

## When to Use
Use `hexagonal/component` when creating a new bounded context under `internal/<component>/` whose core domain logic must stay 100% decoupled from ORMs, HTTP/gRPC transports, message brokers, and external cloud SDKs.

## Ring Dependency Law
`domain (stdlib-only) <- service (application) <- {adapter/*, store/*} <- cmd/<binary>`

## Slot vs Plumbing Contract
- **Plumbing (`doc.go`)**: Declares the bounded context contract.
- **Editable Slots (`domain.go`, `ports.go`, `service/service.go`)**: Fill domain types, narrow consumer-owned interfaces, and orchestration methods. Never import `gorm`, `net/http` routers, or third-party SDKs inside `domain.go`.
