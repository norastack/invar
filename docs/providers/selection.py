"""Exercise generic mode, local exclusions and selective exports without downloading code."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

import yaml


def check(tool, app, plane):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        config = root / ".invar"
        config.mkdir()
        mod = root / "go.mod"
        env = dict(os.environ, GOWORK="off", INVAR_WORK="off", INVAR_HOME=str(root / "personal"))
        bad = root / "personal/packs/hidden"
        bad.mkdir(parents=True)
        (bad / "pack.yaml").write_text("invalid: true")
        declaration = config / "dependencies.yaml"

        def call(*args, expect=""):
            result = subprocess.run([tool, "-C", root, *args], capture_output=True, text=True, env=env)
            if expect:
                assert result.returncode and expect in result.stdout + result.stderr, (args, result)
            else:
                result.check_returncode()
            return result.stdout

        plain = "module example.org/service\n\ngo 1.27.1\n"
        old = "github.com/LiangNing7/goutils"
        declaration.write_text("apiVersion: invar.dev/v1alpha1\nkind: Dependencies\nspec: {dependencies: []}\n")
        for i, req in enumerate(["", "require " + old + " v1.3.0 // indirect\n",
                                 "require " + old + " v1.2.0\n"]):
            mod.write_text(plain + req)
            name = "app" + str(i)
            call("new", "go/cmd-app", "-p", "binary=" + name, "-p", "service=" + name)
            assert "goutils" not in (root / "cmd" / name / "app/server.go").read_text()
        call("new", "goutils/cmd-app", "--dry-run", expect="unknown PatternPack")
        call("new", "k8s/native-crd-group", "-p", "kind=Widget", "-p", "group=demo",
             "--dry-run", expect="domain")
        assert not (root / "pkg").exists()
        print("Generic / indirect / unselected legacy version PASS")

        shutil.copyfile(app / "consumer/.invar/dependencies.yaml", declaration)
        env["INVAR_WORK"] = str(app / "invar.work")
        for version in ["v1.1.5", "v1.2.0"]:
            mod.write_text(plain + f"require {old} {version}\n")
            call("pack", "list", expect=version)
        mod.write_text(plain + f"require {old} v1.3.0\nrequire github.com/norastack/goutils v1.3.0\n")
        call("pack", "list", expect="conflicting module")
        mod.write_text(plain + f"require {old} v1.3.0\n")
        call("pack", "explain", "goutils/cmd-app")
        print("Version selection and alternate paths PASS")

        gowork = root / "go.work"
        gowork.write_text(f'go 1.27.1\nuse (\n .\n {json.dumps(str(plane / "upstream"))}\n)\n')
        env.update(GOWORK=str(gowork), INVAR_WORK=str(plane / "invar.work"))
        payload = yaml.safe_load((plane / "consumer/.invar/dependencies.yaml").read_text())
        provider = payload["spec"]["dependencies"][0]
        provider["packs"] = ["controlplane/apiserver-group"]
        del provider["conventions"]
        declaration.write_text(yaml.safe_dump(payload))
        call("pack", "explain", "controlplane/apiserver-group")
        call("pack", "explain", "controlplane/controller", expect="unknown PatternPack")
        assert "controlplane/registration" not in call("convention", "overview")
        group = ["new", "controlplane/apiserver-group", "-p", "entry=api",
                 "-p", "group=edge-jobs", "-p", "domain=example.org"]
        for invalid in ("Run", "Main", "bad-kind", "123"):
            call(*group, "-p", f"kind={invalid}", expect="kind")
        assert not (root / "api").exists()
        call(*group, "-p", "kind=HTTPRoute")
        generated = (root / "api/group.go").read_text()
        assert "edge-jobs.example.org" in generated and "&HTTPRoute{}" in generated
        assert "HTTPRouteResource()," in generated
        provider["packs"] = ["controlplane/e2e-spec"]
        declaration.write_text(yaml.safe_dump(payload))
        call("new", "controlplane/e2e-spec", "-p", "kind=Sample", "-p", "group=sample", expect="contractPath")
        assert not (root / "plane").exists()
        env["INVAR_WORK"] = str(app / "invar.work")
        call("pack", "list", expect="undeclared")
        print("One export, missing contract and undeclared replacement PASS")


if __name__ == "__main__":
    check(*(Path(p).resolve() for p in sys.argv[1:]))
