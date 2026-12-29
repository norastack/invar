# Foundation consumer checks

[Local validation results and tested revisions](results.md)

Use an absolute path to a build of tag v0.1.0 for repository checks. Keep the generator under test separate. Run `docs/foundations/check.sh /path/to/stable/invar` from the Invar checkout for temporary positive and negative repositories. These fixtures exercise detection only. Each owner merges the examples with its existing policy.

- Install one of [goutils](rules/goutils.yaml), [framework](rules/controlplane.yaml), [application](rules/consumer.yaml) as the module's `.invar/architecture.yaml`. Enumerate actual pkg paths before enabling full ownership. The ownership check covers cmd, internal and pkg. Top-level storage, apiserver and manager still need explicit review. Inspect every nested module separately.
- Merge [features.yaml](rules/features.yaml) and [config.yaml](rules/config.yaml) into the same module. Replace the miniature `go test -count=1 ./contract` with a command that builds and runs the real independent consumer, using the selected source revision. For S1 use the G3 behavior script. For S2 exercise TestSample and its etcd dependency from the consumer workspace. Add paths for the actual registration and test packages. The trigger covers any change to an owned file, including changes that preserve the exported signatures.
- Use `invar -C "$repo" guard --pre-write pkg/app/app.go`, `check --profile fast --scope full` and `verify --profile task --base "$base"`. Run the task command with a known Git comparison and check that PUBLIC-CONSUMER ran. A fast graph pass alone supplies no execution evidence.

| Accepted | Rejected input and diagnostic | Correction |
|---|---|---|
| pkg/app belongs to library | internal/unknown, INV-ARCH-UNCLAIMED | Use an owned directory or register the new component |
| Library imports standard packages | Import framework or product, FOUNDATION-NO-UPSTREAM-APP | Move assembly into consumer |
| Framework accepts descriptors | Import Nora or example.com/controlplane, FOUNDATION-NO-PRODUCT | Register consumer callbacks from outside |
| cmd/sample imports api and controller | Remove one import, INV-ARCH-ORPHAN | Restore the correct root and its registration |
| Public returns 1, affected consumer succeeds | Change result to 2, PUBLIC-CONSUMER fails | Restore compatibility and rerun |

Reachability requires an existing root and separate packages. A blank import is sufficient for the graph. For a single-package Run or removal of a variadic argument, use the registration tests and live behavior. A Manager-only binary on an existing cluster needs just the controller branch and its tests. Omit private API/storage requirements. The independent native-crd-group path continues to use cluster CRDs and RBAC.

## Independent consumers

Build the candidate with `make build`. From this repository run the following with absolute paths. OUT must be new. REF_A and REF_B point at upstream Git repositories. G3 and C4 identify immutable commits containing the reference contracts. Each stage fails on a nonzero exit. When resource controls apply, run one stage under the host guard at a time. N1-static runs the generated registration test file alone. It checks the syntax of explicit arguments in Run and cannot establish runtime execution. The live negative stages require etcd, a free loopback interface and a Linux test host.

```bash
tool="$PWD/_output/invar"
run=docs/foundations/replay.sh
"$run" plain "$OUT/plain" "$tool"
"$run" A-ref "$OUT/A" "$tool" "$REF_A" "$G3"
"$run" A "$OUT/A" "$tool"
"$run" A-work "$OUT/A" "$tool"
"$run" B-ref "$OUT/B" "$tool" "$REF_B" "$C4"
"$run" B "$OUT/B" "$tool"
"$run" N1-static "$OUT/B" "$tool"
"$run" N1-api "$OUT/B" "$tool"
"$run" N1-controller "$OUT/B" "$tool"
```

A-ref uses the published v1.3.0 dependency by default. A verifies the independently selected module with GOWORK=off. A-work overrides only the module via a disposable go.work. Check the `.modules` files for the selected versions. The service and command run as separate processes. The example depends on goutils' own component-base dependencies but requires no cluster or storage.

If a build is interrupted, the reference stages can be repeated with the same revision. After the consumer is filled and dependencies are resolved, use A-build or B-build to resume without regenerating. Start fresh for new revisions or incomplete generation.

B-ref exports the framework and its examples. Both B stages save the selected modules in a .graph file and link a single stripped test binary before running TestSample. To keep the Kubernetes build small, these stages skip vet and omit debug symbols. The generated consumer imports only public framework packages and Kubernetes modules. The test imports the reference **contract**. The application package stays independent of the reference application. Use the G3 and C4 source snapshots only for the indicated tests. Neither module is added to Invar's own go.mod.

### How B is assembled

With a fresh Go module, use these in order. Add `--dry-run -o json` to inspect each step first. Use the same `-p entry=plane` for all four commands. Choose a distinct directory for another group. The observer expects a cluster-scoped single-version resource with scalar desired and observed fields.

```bash
invar new k8s/apiserver-group --variant controlplane --action bootstrap-group -p group=sample -p domain=norastack.io -p kind=Sample
invar new k8s/component-config --variant controlplane -p group=sample
invar new k8s/controller --variant controlplane-observer --action add-controller -p group=sample -p kind=Sample
invar new k8s/e2e-spec --variant controlplane -p group=sample -p kind=Sample
```

Use add-kind for subsequent Kinds in the same group. Add their controllers separately. The generated group and Run files own type and variadic registration. Use each reported fill slot for fields, deep copies, strategy, prefix and status logic. Keep one marker pair per named block. Restore a missing marker at its original location from version control and review preview output. Reconcile existing code manually before switching integration modes. Default generation skips existing files and cannot upgrade earlier plumbing.

For other resources supply a test-only `-p contractPath=...` with a compatible Check function. Copy [the consumer FeatureMap example](rules/plane-features.yaml) to the consumer's .invar/features.yaml with [the task profile](rules/config.yaml). Ensure etcd and the pinned temporary workspace are set before verify. TestSample exercises discovery, main and status writes, validation, conflict retry, convergence, quiescence, restart and deletion. This setup does not test authorization, multi-version conversion or upgrades.
