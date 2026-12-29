"""Invar pilot. The main profile owns build-all, race, slow E2E and pack consistency."""

import json
import os
import sys

ARTIFACT = "invar"
MAIN_CHECKS = frozenset(
    {
        "policy",
        "hooks",
        "tools",
        "module-integrity",
        "build",
        "cancellation",
        "security",
        "vet",
        "contract",
        "ci",
        "artifact-smoke",
    }
)


def full(job, root, out, here):
    binary = root / "_output" / ARTIFACT
    job.require(*sorted(MAIN_CHECKS))
    job.run("policy", [sys.executable, "-B", here / "test_policy.py"])
    job.run("hooks", ["cmp", ".invar/hooks/pre-commit", "internal/invar/ide/pre-commit"])
    job.run(
        "tools",
        [
            "bash",
            "-ec",
            'for tool in protoc protoc-gen-go protoc-gen-go-grpc protoc-gen-go-http; do command -v "$tool"; done',
        ],
    )
    job.run("module-integrity", ["go", "mod", "verify"])
    job.run("build", ["make", "build"])
    job.run("cancellation", [sys.executable, "-B", here / "termination.py", binary])
    job.run("security", ["govulncheck", "-mode=binary", binary])
    job.run("vet", ["go", "vet", "./..."])
    job.run("contract", [binary, "-C", root, "policy", "validate"])
    output = job.run(
        "ci",
        [
            binary,
            "-C",
            root,
            "verify",
            "--profile",
            "ci",
            "--scope",
            "full",
            "--trusted-policy-ref",
            job.report["sha"],
            "-o",
            "json",
        ],
        capture=True,
    )
    (out / "invar-report.json").write_bytes(output)
    report = json.loads(output)
    checks = report["verifications"]
    required = {
        "go.build-all",
        "go.test-race",
        "feature:FEAT-PACK-ISOMORPHISM:ci",
        "feature:FEAT-ARCH-MEMORY:ci",
    }
    if (
        report["status"] != "PASS"
        or any(c["status"] != "PASS" for c in checks)
        or required - {c["verifierId"] for c in checks}
    ):
        raise ValueError("missing or unsuccessful main checks")
    job.report["invar"] = checks
    (out / ARTIFACT).write_bytes(binary.read_bytes())
    (out / ARTIFACT).chmod(0o755)
    job.run("artifact-smoke", [out / ARTIFACT, "version"])


def verify(job, root, out, here):
    if job.report["stage"] == "main":
        return full(job, root, out, here)
    paths = job.report["paths"]
    base = job.report["base"]
    policy = here.parents[1]
    binary = out / "trusted-invar"
    job.require("trusted-build", "static", "impact")
    job.run("trusted-build", ["go", "build", "-o", binary, "./cmd/invar"], cwd=policy)
    job.run(
        "static",
        [
            binary,
            "-C",
            root,
            "check",
            "--profile",
            "fast",
            "--scope",
            "diff",
            "--base",
            base,
            "--trusted-policy-ref",
            base,
        ],
    )
    before = ["--before", policy]
    if job.report["ancestor"] != base:
        old = out / "ancestor"
        job.run("old-snapshot", ["git", "worktree", "add", "--detach", old, job.report["ancestor"]])
        before.extend(["--before", old])
    selection = json.loads(
        job.run(
            "impact",
            [binary, "-C", root, "verify", "impact", *before, "--trusted-policy-ref", base],
            data=("\0".join(paths) + "\0").encode(),
            capture=True,
        )
    )
    job.report["selection"] = selection
    packages = set(selection["packages"] or [])
    unit = set(selection["unit"] or [])
    race = set(selection["race"] or [])
    if packages != unit | race:
        raise ValueError("inconsistent impact groups")
    selected = {}
    if any(p.startswith((".github/", ".invar/", "internal/invar/ide/")) for p in paths):
        selected["policy"] = [sys.executable, "-B", ".github/ci/test_policy.py"]
        selected["hooks"] = ["cmp", ".invar/hooks/pre-commit", "internal/invar/ide/pre-commit"]
    if any(p.startswith(("conventions/", "packs/", ".invar/")) for p in paths):
        # Validate the newly embedded catalog as well as enforcing the trusted rules above.
        selected["catalog-build"] = ["go", "build", "-o", out / "candidate-invar", "./cmd/invar"]
        selected["catalog"] = [out / "candidate-invar", "-C", root, "convention", "lint"]
        selected["candidate-contract"] = [out / "candidate-invar", "-C", root, "policy", "validate"]
    for name, targets, flags in [("unit", unit, []), ("race", race, ["-race"])]:
        if targets:
            selected[name] = ["go", "test", "-count=1", *flags, *sorted(targets)]
        else:
            job.report["skipped"][name] = "no matching packages in trusted selection"
    for i, cmd in enumerate(selection["commands"] or []):
        selected[f"feature-{i}"] = cmd
    job.require(*selected)
    go_files = ["./" + p for p in paths if p.endswith(".go") and os.path.isfile(p)]
    if go_files:
        job.run("gofmt", ["gofmt", "-l", *go_files], expect_empty=True)
    for name, cmd in selected.items():
        job.run(name, cmd)
