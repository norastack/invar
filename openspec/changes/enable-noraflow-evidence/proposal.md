## Why

Invar needs a repeatable check of the delivery receipt and saved Go map on pull requests and main. The older workstation receipt describes a different revision. Public checkouts permit verification without a repository deploy key.

## What Changes

- NF-1 Run the pinned NoraFlow v2.0.0 policy and Invar v0.2.0 graph verifier separately from the candidate with read-only repository access.
- NF-2 Bind OpenSpec scope, task verification and the reviewed Git index to one delivery receipt. Reject stale input or missing evidence.
- NF-3 Check map drift, entry export and semantic coverage without writing the candidate or calling a model.

## Impact

Only Invar's delivery workflow, review template, OpenSpec record and receipt change. The existing CI remains in place. The repositories' public visibility is an operator setting outside this code change.
