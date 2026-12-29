## Context and choices
Use the approved noraflow-acceptance-and-research v1 plan. Only the router asks questions. Invar publishes a conditional playbook and computes impact. Index blobs feed format/syntax checks and the existing pre-write guard in a temporary snapshot. A base-built CLI receives NUL-delimited paths and compares Go package metadata from old and new snapshots including test imports and embed files. Missing ownership fails closed.

The workflow separates the PR budget from per-push main work. GitHub pull_request tests the merge revision. Compare both PR history and the actual merged delta. Base tooling supplies policy. Enforcing the workflow itself requires separately configured repository rules. Attach reports to the run and check artifact bytes against trusted records before handoff.

## Evidence and alternatives
For CI-03/14, the [paths-filter v3 implementation](https://github.com/dorny/paths-filter/blob/v3/src/git.ts) and [tests](https://github.com/dorny/paths-filter/blob/v3/__tests__/git.test.ts) informed merge-base and NUL-safe no-rename handling. [Release history](https://github.com/dorny/paths-filter/releases) records older Git and checkout compatibility problems. Use full history and installed Git, fail closed on inaccessible revisions. Path filters alone do not capture Go consumers. Use the existing Go toolchain and FeatureMap, without copying upstream code or adding an action for selection. Exercise removed dependencies and ambiguous baselines locally. See [merge ref semantics](https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows#pull_request).

## Rollback
Suspend merges and eligibility on uncertain selection. Restore previous hook generator, workflow and profile from the pre-change revision as a reviewed fix. Re-run full checks on a new SHA, keep earlier records, original research drafts and failing fixtures. No changes to deployment.

## Verification refinements
The initial single graph propagated test-only dependencies into production consumers. In the MCP test fixture this selected 29 packages. Keep test-only imports terminal, while production imports propagate transitively. The matching FeatureMap now selects two packages. Preserve both revisions for removed edges.

Two different cancellation paths were reproduced. A command deadline could leave children running, and a runner SIGTERM could strand the isolated process group. Reuse the existing process group helper for verifier commands and pass CLI termination into their context. Exercise both the timeout marker test and the real CLI cancellation fixture. The task profile remains bounded by its configured total, including the accumulated active verifier time. PR has a separate hard wall-clock deadline.

The binary scanner flagged the local Go 1.27.1 standard library. Use the [Go 1.27.5 patch](https://go.dev/doc/devel/release#go1.27.5) in both CI jobs without changing go.mod or developer toolchains. Release checks remain mandatory.

## Review corrections
- Resolve test embeds with Go's test metadata. An asset can be both source and an embedded input. Test-only assets do not propagate to callers. A non-Go mapping without a PR verifier blocks the check.
- Keep normal and race test batches independent. Use Go's actual package list when folding a feature wildcard, since the architecture graph can omit test-only directories.
- Pre-commit parses whole staged Go files, including the package clause. The trusted PR policy checks the base run receipt, project minimum and current merge parents again after network operations. The release checker requires the same minimum plus matching bytes. A successful workflow conclusion alone cannot attest a complete run.
- Preserve the read-only pull_request workflow and explicit merge SHA. Follow the [GitHub guidance for untrusted checkouts](https://docs.github.com/en/actions/reference/security/secure-use#mitigating-the-risks-of-untrusted-code-checkout). Repository rules for the workflow itself still require separate authorization.

## Hosted bootstrap
The first hosted run exposed export data v5 in Go 1.27.5. The existing x/tools dependency was upgraded to v0.54.0 to read this format. On a cold hosted runner, the full race step then took 551 seconds. Use the remaining CI profile budget for this step and allow 20 minutes total on this repository's main profile. The incremental PR budget stays at 300 seconds. A regression test covers the fallback, non-CI limit and exhaustion.
