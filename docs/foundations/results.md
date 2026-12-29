# Foundation consumer validation · local r1

S3 used [the replay stages](README.md) and [business edits](consumers.py) on Debian WSL, linux/amd64, Go 1.27.1. The implementation was recorded at `03757f625f1389c953a0cca4fa2774c71e7da621`. The pre-commit s3-local executable reported its parent `e308659` and had SHA-256 `0fb2bbfb1277ac1c1dc1d17b2320ae3fe58fc9399f2df1dcfb70e604246ad157`. The consumer script had SHA-256 `aacaeac5191b8a54374bc6d6c837b3e00f31ed44878dc3326b628f4597ff615a`. Generated projects, raw reports and the linked matrix live in the local checkout under `_output/s3/`. They can be recreated in a fresh directory using the following fixed inputs.

| Input | Revision and selection |
|---|---|
| Stable governance tool | Invar v0.1.0 at `11d6bd2677c16a53a07ba94bb3a3515ff7b3f53e` |
| Plain Go, A | go/cmd-app 1.1.0. Consumer declares Go 1.24.0 |
| A reference and local module | G3 `1772f7476b080ce9ffbaae2d43e47580ba925149` |
| A published module | github.com/LiangNing7/goutils v1.3.0 at `d43ea4f1e973cfd5f402807130ab230274acfaf4`. Selected k8s.io/apimachinery, client-go and component-base v0.33.1 |
| B and N | k8s/apiserver-group and k8s/controller 2.1.0, k8s/component-config and k8s/e2e-spec 1.1.0. Consumer declares Go 1.27.1 |
| B reference and framework | C4 r1.1 `4da26374cb77337ae3e613df23f42c7eeb8fb7c1` for github.com/norastack/controlplane and its example.com/controlplane test contract |

## Standalone commands

- Plain passed in a fresh module. Both commands built, both internal packages passed and the module list contained only example.org/echo. See `r1-plain/plain.log`. The earlier interrupted batch only established the package results.
- A-ref ran the exported reference against v1.3.0. A built from a fresh module with GOWORK=off. A-work selected G3 via a temporary workspace. G3 changes only tests under pkg, so these runs cover two ways of selecting identical production code. See `a-ref.log`, `r1-A/A-build.log` and `r1-A/A-work.log`.
- A1 returned 200 ok at /healthz, exited 0 on SIGTERM and released the port. The first ports were 41332, 41118 and 41442 respectively. A2 checked flag, environment, file and default precedence, bad configuration and recovery, invalid and occupied addresses, exactly one line of output and an exit of 1 with task failed. The generated service and command use no control plane, cluster or etcd.
- Replacing or mixing goutils paths and selecting an unverified version are diagnosed before application. github.com/norastack/goutils was tested only as a preview. KAI, Nexorax and Nora were outside this executable matrix.

## Sample API and observer

Go selected k8s.io/api, apimachinery, apiserver and client-go v0.37.0, controller-runtime v0.25.1 and go.etcd.io/etcd/client/v3 v3.7.1. Both test binaries used the same module versions and a temporary loopback etcd 3.6.11. The generated application changed only four slot files, setting the storage prefix, desired and observed values, validation and idempotent reconciliation.

| Stage | Observed result | Local raw evidence |
|---|---|---|
| B-ref | A new build from C4 r1.1 passed TestSample in 4.10 s | r1-B/ref.raw |
| B | A fresh module generated after B-ref passed TestSample in 4.44 s | r1-B/generated.raw and r1-B/reports/fill.diff |
| B3 | S2 reported a separate Manager build, dependency inspection, help and missing kubeconfig checks on r1.1. Running on an external cluster is untested | S2 controlplane docs/evidence/manageronly.log |
| N1-static | The generated test detected a missing Group at run.go line 32 and a missing SampleController at line 23. The restored test passed each time | r1-B/N1-static.log |
| N1-api | Keeping imports and removing Group() still linked. Startup returned no API group registered from Run/apiserver.Run | r1-B/N1-api.raw |
| N1-controller | Removing SampleController() still linked. Startup returned no controller registered from Run/manager.Run | r1-B/N1-controller.raw |
| N2 | Dry runs left all files intact. Repeated generation preserved edits and single registrations. Removing the controllers marker or supplying two entries returned 2, named plane/run.go and identified the duplicate at lines 24 and 52. No partial writes occurred | r1-B/B.log |

B1 discovered cluster-scoped samples and samples/status. Invalid creates and updates returned 422. Restarting the application and etcd with the same data preserved the UID, resource version 9 and both beta values. B2 showed a stale status PUT followed by a successful retry (409, 200), convergence from alpha to beta, no extra writes for three metadata updates and ten 404 responses in the second after deletion. The two restored N1 runs passed these same checks after a byte comparison of run.go. See both r1-B/N1-*-restored.raw files.

## Regression scope

The stable tool passed its 13 built-in packs before resource limits took effect. The subsequent mainline full run was stopped. Positive and negative miniature repositories cover ownership, dependency direction, orphan API and controller packages and a PUBLIC-CONSUMER task triggered by a changed file.

A separate standalone API regression exposed an import collision on both mainline and r1 for group sample and Kind Sample. Commit `a1f73358784082b945f87f568249d7dd54ae12e7` aliases the API package only when necessary. The repaired standalone storage and generated tests passed. The updated tool s3-local.1 (SHA-256 `fd6a8d0e02c96c6ea919374cc75764feff2aa879aa24612469888d7566a48380`) reproduced identical Go files, previews, application reports and business edits for plain, A and B. Live runtime results above refer to s3-local. See `legacy-main-repro.log`, `legacy-r1.log`, `same-red.log` and `fix-r1.log`.

Eleven standalone outputs using agent and AgentSession matched mainline byte for byte, including the four original controller variants. Report comparison ignored the newly named default variant. Nine complete fixtures ran their Go tests, while add-kind and add-crd were compared as incremental outputs. The separate controlplane add-kind wiring test checked two Kinds and repeated application.

S3 used one guarded stage at a time with two Go scheduler threads, a 512 MiB Go memory limit, a 768 MiB cgroup high threshold, a 1 GiB hard limit and no cgroup swap. Resource interruptions and recoveries are documented in the local matrix. The stable and patch tools passed task-profile analyzer checks. The patch tool validated policy, 17 convention cards and the cli/kubectl-command wiring pack. Separate targeted tests covered the Go driver, filesystem, compiler, convention cards and affected pack functions. See `checks-r2.log` and `gates-r1.log`. Full candidate pack tests, repository task verification and CI require broader tests or the race detector and remain deferred. The framework is a local snapshot. Cross-version data compatibility, backup restoration and production rollout remain untested.
