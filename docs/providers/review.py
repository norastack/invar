"""Show the two verification views for the already prepared application example."""
import json
import os
from pathlib import Path
import shutil
import sys
import tempfile

from replay import G1, G2, run


def compare(tool, app):
    with tempfile.TemporaryDirectory() as temp:
        root = Path(temp) / "candidate"
        shutil.copytree(app / "consumer", root)
        os.environ.update(INVAR_HOME=str(root.parent / "empty"), INVAR_WORK="off",
                          GOWORK="off", INVAR_CACHE=str(app / "empty-cache"),
                          GIT_CONFIG_NOSYSTEM="1", GIT_CONFIG_GLOBAL=os.devnull)
        run("git", "init", "-q", root)
        run("git", "add", ".", cwd=root)
        run("git", "-c", "user.name=Fixture", "-c", "user.email=fixture@example.org",
            "commit", "-qm", "approved application", cwd=root)
        declaration = root / ".invar/dependencies.yaml"
        declaration.write_text(declaration.read_text().replace(G1, G2))
        shutil.copyfile(app / "v2.lock", root / ".invar/dependencies.lock")
        command = [tool, "-C", root]
        diff = run(*command, "arch", "diff", "HEAD", capture=True).decode()
        assert G1 in diff and G2 in diff and "internal_server_test.go.tmpl" in diff
        print(diff)
        views = []
        for revision, options in [(G1, ["--trusted-policy-ref", "HEAD"]), (G2, [])]:
            result = json.loads(run(*command, "verify", "--profile", "task", "--scope", "full",
                                    "-o", "json", *options, capture=True))
            assert result["status"] == "PASS" and revision in result["digests"]["providers"][0]
            views.append(result["digests"]["dependencies"])
            print(revision, result["status"], views[-1])
        assert views[0] != views[1]
        assert (root / ".invar/dependencies.lock").read_bytes() == (app / "v2.lock").read_bytes()


if __name__ == "__main__":
    compare(*(Path(p).resolve() for p in sys.argv[1:]))
