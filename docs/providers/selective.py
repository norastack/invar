"""Prove that the other locked source survives both a failed and a successful update."""
from pathlib import Path
import os
import shutil
import sys
import tempfile

import yaml

from replay import G2, HERE, run


def check(tool, app):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        os.environ.update(INVAR_HOME=str(root / "home"), INVAR_CACHE=str(root / "cache"),
                          INVAR_WORK="off", GOWORK="off", GIT_CONFIG_NOSYSTEM="1",
                          GIT_CONFIG_GLOBAL=os.devnull)
        config = root / ".invar"
        config.mkdir()
        for file in ("go.mod", "go.sum"):
            shutil.copyfile(app / "consumer" / file, root / file)

        # Adapt the minimal fixture to a second module already in the consumer.
        # This is a local protocol test, no claim of a published collection.
        src = root / "second"
        fixture = HERE.parents[1] / "internal/invar/compiler/testdata/provider"
        shutil.copytree(fixture / "invar", src / "invar")
        manifest = src / "invar/manifest.yaml"
        module = "github.com/spf13/pflag"
        manifest.write_text(manifest.read_text().replace("example.org/demo", module).replace("v1.0.0", "v1.0.6"))
        run("git", "init", "-q", src)
        run("git", "add", "invar", cwd=src)
        run("git", "-c", "user.name=Fixture", "-c", "user.email=test@example.org",
            "commit", "-qm", "fixture", cwd=src)
        rev = run("git", "rev-parse", "HEAD", cwd=src, capture=True).decode().strip()
        declaration = config / "dependencies.yaml"
        doc = yaml.safe_load((app / "consumer/.invar/dependencies.yaml").read_text())
        reqs = doc["spec"]["dependencies"]
        reqs.append(dict(name="demo", module=module, source=str(src), version=rev, packs=["demo/hello"]))
        declaration.write_text(yaml.safe_dump(doc))
        deps = [tool, "-C", root, "deps"]
        run(*deps, "sync", capture=True)
        lock = config / "dependencies.lock"
        old = lock.read_bytes()
        src.rename(root / "offline")
        reqs[0]["version"] = "missing-ref"
        declaration.write_text(yaml.safe_dump(doc))
        run(*deps, "update", "goutils", reject="missing-ref")
        assert old == lock.read_bytes()
        reqs[0]["version"] = G2
        declaration.write_text(yaml.safe_dump(doc))
        run(*deps, "update", "goutils", capture=True)
        before = yaml.safe_load(old)["dependencies"]
        after = yaml.safe_load(lock.read_bytes())["dependencies"]
        assert before[0]["name"] == "demo" and before[0] == after[0]
        assert before[1]["revision"] != G2 and after[1]["revision"] == G2
        run(*deps, "sync", "--locked", capture=True)
        print("Selective update PASS, second source disconnected and unchanged")


if __name__ == "__main__":
    check(*(Path(p).resolve() for p in sys.argv[1:]))
