# PatternPack: `k8s/e2e-spec` (`v1.1.0`)

Replaces `k8s-e2e` with black-box control-plane E2E scaffolding and anti-flake static gates.

## Hard Rules
1. **Black-Box Boundary (`PACK-E2E-NO-INTERNAL-IMPORT`)**: `test/e2e/**` talks to a live cluster via `kubeconfig` and `pkg/generated/clientset` — it never spins up in-process controllers or imports `internal/apiserver/**` or `internal/controller/**`.
2. **Eventually-Consistent Polling (`PACK-E2E-NO-SLEEP`)**: Never assert status on the `Create` response or call `time.Sleep`; poll until `ObservedGeneration >= Generation` and expected `Ready`/phase conditions converge.
3. **Namespace Isolation & Idempotent Cleanup**: Give each spec an isolated namespace/fixture and tolerate `NotFound` in `t.Cleanup` / `DeferCleanup`.

## Local framework variant

Use `--variant controlplane` with a single entry directory (`-p entry=plane` by default). Call an independent black-box contract with the real Run entry. See docs/foundations for the four commands and supported test setup. This path needs a pinned framework workspace and live tests. Keep the default for independent projects.
