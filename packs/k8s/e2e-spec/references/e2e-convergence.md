# Kubernetes E2E Convergence & Isolation Playbook

## 1. Suite Architecture
- **Bootstrap (`e2e_test.go` / `suite_helper.go`)**: parses `--kubeconfig` / `$KUBECONFIG`, constructs the generated `clientset`, and skips gracefully when no live cluster is configured during unit-only runs.
- **Feature Spec (`<kind>_e2e_test.go`)**:
  1. Create a unique test `Namespace` (`e2e-<kind>-<rand>`);
  2. Register `DeferCleanup` / `t.Cleanup` deleting created objects and ignoring `apierrors.IsNotFound`;
  3. Create minimal valid `<Kind>` via `clientset`;
  4. Poll via Gomega `Eventually(ctx, func(g Gomega) { ... }).WithTimeout(30*time.Second).WithPolling(500*time.Millisecond).Should(Succeed())` checking both `obj.Status.ObservedGeneration >= created.Generation` and terminal condition/phase.

## 2. Anti-Patterns Blocked by Invar
- Calling `time.Sleep(...)` in `test/e2e/**` (`PACK-E2E-NO-SLEEP`).
- Importing `internal/controller/**` or `internal/apiserver/**` helpers (`PACK-E2E-NO-INTERNAL-IMPORT`).
- Hand-writing fake generated clients instead of importing `pkg/generated/clientset`.
