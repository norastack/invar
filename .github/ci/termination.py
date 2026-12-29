"""Verify that runner cancellation also stops a feature command's descendants."""

import shutil
import subprocess
import sys
import tempfile
import time
from pathlib import Path

with tempfile.TemporaryDirectory() as temp:
    root = Path(temp)
    shutil.copytree(".invar", root / ".invar")
    (root / ".invar/features.yaml").write_text("""apiVersion: invar.dev/v1alpha1
kind: FeatureMap
metadata:
  name: cancellation
spec:
  features:
    - id: FEAT-CANCEL
      title: Runner shutdown
      owners: ["**"]
      verifiers:
        - profile: task
          command: ["sh", "-c", "(sleep 1; echo stale > stale) & echo starting > started; wait"]
""")
    p = root / ".invar/config.yaml"
    p.write_text(
        p.read_text().replace(
            "go.build-affected, go.test-affected, feature.affected-fast", "feature.affected-fast"
        )
    )
    (root / "go.mod").write_text("module example.org/cancel\n\ngo 1.23\n")
    (root / "cmd/invar").mkdir(parents=True)
    (root / "cmd/invar/main.go").write_text("package main\nfunc main() {}\n")
    subprocess.run(["git", "init", "-q"], cwd=root, check=True)
    cmd = [Path(sys.argv[1]).resolve(), "-C", root, "verify", "--profile", "task"]
    with subprocess.Popen(cmd, cwd=root, stdout=subprocess.PIPE, stderr=subprocess.STDOUT) as proc:
        for _ in range(200):
            if (root / "started").exists() or proc.poll() is not None:
                break
            time.sleep(0.05)
        proc.terminate()
        output = proc.communicate(timeout=5)[0]
        if not (root / "started").exists():
            raise SystemExit(f"fixture did not start: {output!r}")
        time.sleep(1.2)
        if not proc.returncode or (root / "stale").exists():
            raise SystemExit("cancelled verifier left a live child or reported success")
        print("CLI cancellation stopped the feature subtree")
