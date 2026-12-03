## 1. Resource Gate Core & Cross-Platform Flock
- [x] 1.1 [TDD] Add `internal/invar/verifier/resource_gate_test.go` covering arg parsing, `/proc` telemetry parsing, pressure evaluation, dynamic `-p` capping, `flock` exclusion/sharing, nested deadlock prevention, and CI bypass — verify: `go-test-guarded ./internal/invar/verifier/... -run TestResourceGate -v`
- [x] 1.2 [TDD] Implement `internal/invar/verifier/flock_unix.go`, `internal/invar/verifier/flock_other.go`, and `internal/invar/verifier/resource_gate.go` to make all resource gate unit tests pass — verify: `go-test-guarded ./internal/invar/verifier/... -run TestResourceGate -v`

## 2. Verifier, Engine Timeout Decoupling & Makefile Wiring
- [x] 2.1 [TDD] Integrate resource gate and active execution budget tracking into `internal/invar/verifier/verifier.go` and `pkg/engine/engine.go`, plus unit tests in `pkg/engine/` — verify: `go-test-guarded ./internal/invar/verifier/... ./pkg/engine/... -run "TestResourceGate|TestVerifierGate" -v`
- [x] 2.2 [Evidence] Update `Makefile` `test` target to prefer `go-test-guarded` (fallback to `$(GO) test`) — verify: `make build && make check`

## 3. Full Verification
- [x] 3.1 [Verify] Run `openspec validate go-test-resource-guard --strict --no-interactive`, `invar check --profile edit`, `go-test-guarded -race -count=1 ./...`, and `invar verify --profile task --base origin/main`
