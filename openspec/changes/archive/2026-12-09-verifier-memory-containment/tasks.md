## 1. Resource Gate Hardening
- [x] 1.1 Extend `hostSnapshot`, `gateConfig`, and `parseGoCmdArgs` in `internal/invar/verifier/resource_gate.go` for `MemTotal`, expanded/multi-ellipsis repo-wide detection, `-parallel`, Go runtime env knobs, and cgroup config.
- [x] 1.2 Add `isGoBuildCommand`, memory-aware `computeBoundedP`, `computeBoundedParallel`, `injectBoundedFlags`, `applyGoRuntimeEnv`, and fail-open `systemd-run --user --scope` cgroup containment helper.
- [x] 1.3 Wire `go test` and `go build` verifiers in `internal/invar/verifier/verifier.go` through the hardened resource gate, runtime env defaults, and cgroup wrapper.

## 2. Testing & Verification
- [x] 2.1 Update and expand unit tests in `internal/invar/verifier/resource_gate_test.go` covering expanded/multi-ellipsis repo-wide detection, tight-host `-race` `-p 1`, `-parallel` injection, `go build` guarding, runtime env defaults/overrides, and cgroup argument computation.
- [x] 2.2 Run `invar check --profile edit`, `make fmt`, `go vet ./...`, `make install`, `make check`, `make test`, and `./_output/invar verify --profile task --base origin/main` (all passed with `evidence=sha256:2f727db9364489bf5a949a84b452f228fb21858916dfd15e18b3db05d36c4c7b`).
