# PatternPack: `k8s/component-config` (`v1.1.0`)

Replaces `k8s-controller-config` with machine-enforced two-level controller-manager ComponentConfig (`shared` and `domain` variants).

## Core Architectural Rules
1. **Config Schema, Never Served**: ComponentConfig never enters `pkg/apis/**`, never registers REST storage, and never imports `k8s.io/apiserver/**` (`PACK-COMPCFG-NOT-SERVED`).
2. **Two Decoupled Levels (`shared` vs `domain`)**:
   - `shared` (`internal/controller/apis/config/`): cross-cutting generic knobs (leader election, bind addresses, sync period, controllers list) + locally mirrored domain blocks.
   - `domain` (`internal/controller/<group>/apis/config/`): domain-specific knobs + one nested block per controller.
   - **Never cross-import config groups** (`PACK-COMPCFG-NO-CROSS-GROUP-IMPORT`): `conversion-gen` emits broken stubs across config groups; mirror domain fields locally in `shared` instead.
3. **Internal ⇄ `v1beta1` Pair**:
   - Internal `types.go`: zero `json` tags (`PACK-COMPCFG-INTERNAL-NO-JSON`).
   - External `v1beta1/types.go`: explicit `json` tags (`PACK-COMPCFG-VERSIONED-JSON`) and pointerized optional scalars so explicit `0`/`false`/`""` survive `latest.Default()`.

## Local framework variant

Use `--variant controlplane` with a single entry directory (`-p entry=plane` by default). Map the endpoint and client scheme to framework options. See docs/foundations for the four commands and supported test setup. This path needs a pinned framework workspace and live tests. Keep the default for independent projects.
