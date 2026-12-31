## Decisions

Use the standard NoraFlow Go delivery workflow. The target is the PR merge tree or the main push. Build the verifier from its own pinned checkout before loading the candidate. The policy and verifier share no checkout with that candidate. Repository contents are read-only and checkout credentials are not persisted. Both source repositories are public. The two optional SSH inputs in the upstream template remain unset. No repository deploy key is required.

The two GitHub Actions variables are full commit IDs. NORAFLOW_POLICY_SHA is 661920f4df5667b9539273f5706d61bc8bbd9c77 and INVAR_GRAPH_SHA is 1b0866a66bd227a0db554c205fa371c88103609f. Change either only after verifying the new source against a representative consumer. The bootstrap selector shipped separately in PR #14.

## Validation

Recreate the three-checkout layout with Go 1.27.5. Validate the receipt, metadata and generated map. Test stale revision, missing PRD, mismatching T3 evidence, incomplete tasks and missing snapshot in disposable checkouts. Keep the review decision independent of CI. Check both PR and push job results and the exact candidate digest after delivery.

## Rollback

Keep the verified policy and graph pins. For a bad receipt, regenerate evidence against the corrected candidate. If the integration itself needs reverting, coordinate required-check settings with maintainers and revert this integration via a reviewed PR. Preserve the existing native CI and the map. Do not change repository visibility as part of reverting code.
