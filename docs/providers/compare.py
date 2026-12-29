"""Compare public preview clients on copies of the app and plane replay inputs."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

import yaml


def compare(directory, tool, step, env):
    def command(*args, **kwargs):
        return subprocess.run([tool, "-C", directory, *args], env=env, capture_output=True, **kwargs)

    bp = directory / ".invar/blueprint.yaml"
    bp.write_text(yaml.safe_dump(dict(apiVersion="invar.dev/v1alpha1", kind="Blueprint",
                                      metadata=dict(modulePath="example.org/echo"), spec=dict(steps=[step]))))

    def snapshot():
        return {f: f.read_bytes() for f in directory.rglob("*") if f.is_file()}

    flags = []
    for key in ("variant", "action"):
        if key in step:
            flags += ["--" + key, step[key]]
    for key, value in step["params"].items():
        flags += ["-p", key + "=" + value]
    before = snapshot()
    cli = command("new", step["pack"], *flags, "--dry-run", "-o", "json")
    blueprint = command("blueprint", "apply", "--dry-run", "-o", "json")
    request = dict(jsonrpc="2.0", method="tools/call", id=1,
                   params=dict(name="invar_new", arguments=dict(step, workdir=str(directory), dryRun=True)))
    reply = command("mcp", input=(json.dumps(request) + "\n").encode(), check=True)
    payload = json.loads(reply.stdout)["result"]
    text = payload["content"][0]["text"]
    assert snapshot() == before
    if cli.returncode:
        assert blueprint.returncode and payload["isError"] and "controllers" in text
        assert all(text in p.stderr.decode() + p.stdout.decode() for p in (cli, blueprint))
        print("Matched conflict", text)
        return
    assert not payload["isError"], text
    result = json.loads(cli.stdout)
    assert result == json.loads(blueprint.stdout)["steps"][0] == json.loads(text)
    print("Matched plan", step["pack"], result["planDigest"], result.get("registrations", []))


def main(binary, app, plane):
    with tempfile.TemporaryDirectory() as tmp:
        work = Path(tmp)
        env = dict(os.environ, INVAR_HOME=str(work / "empty"), GOWORK="off",
                   INVAR_CACHE=str(app / "empty-cache"), INVAR_WORK="off")
        first = work / "echo"
        shutil.copytree(app / "consumer", first)
        compare(first, binary, dict(pack="goutils/cmd-app", variant="daemon-two-phase",
                                    params=dict(binary="service", service="api")), env)
        second = work / "sample"
        shutil.copytree(plane / "consumer", second)
        # This copy must be a member of its own Go workspace.
        gowork = work / "go.work"
        gowork.write_text(f'go 1.27.1\nuse (\n ./sample\n {json.dumps(str(plane / "upstream"))}\n)\n')
        env.update(GOWORK=str(gowork), INVAR_WORK=str(plane / "invar.work"))
        step = dict(pack="controlplane/controller", action="add-controller",
                    params=dict(group="sample", kind="Sample", entry="plane"))
        compare(second, binary, step, env)
        run = second / "plane/run.go"
        run.write_text(run.read_text().replace("wiring:begin controllers", "wiring:begin missing"))
        compare(second, binary, step, env)


if __name__ == "__main__":
    main(*(Path(a).resolve() for a in sys.argv[1:]))
