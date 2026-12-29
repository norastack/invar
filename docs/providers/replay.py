"""Run one stage at a time under the host resource guard in a fresh OUT directory."""
import argparse
from hashlib import sha256
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile

import yaml

G1 = "7059e65d2fbb022cd9e45a013aaf9b7830b57946"
G2 = "9740017116faecf112cf129bf8e658785ef4108d"
APP_REVIEW = "aaa1d21013fb4d2e24874ed457eac8e41818d280"
G = "9de8c5af6e405762c488af321eadf58c519a3e14"
C = "a4babe01a0fa02296466aa87327587df64279c3d"
APP = "github.com/LiangNing7/goutils"
CP = "github.com/norastack/controlplane"
HERE = Path(__file__).resolve().parent
BASE = HERE.parent / "foundations"
VERSION = "invar.dev/v1alpha1"


def run(*args, cwd=None, capture=False, reject=None):
    print("+", *args, flush=True)
    p = subprocess.run(args, cwd=cwd, stdout=subprocess.PIPE if capture or reject else None,
                       stderr=subprocess.STDOUT if reject else None)
    if reject:
        assert p.returncode and reject.encode() in p.stdout, (p.returncode, p.stdout)
        print(p.stdout.decode().strip())
    else:
        if p.returncode and p.stdout:
            print(p.stdout.decode())
        p.check_returncode()
    return p.stdout


def doc(file, kind, **spec):
    file.write_text(yaml.safe_dump(dict(apiVersion=VERSION, kind=kind, spec=spec), sort_keys=False))


def snapshot(root):
    return {p.relative_to(root): p.read_bytes() for p in root.rglob("*") if p.is_file()}


def tool(*args, reject=None):
    return run(binary, "-C", root, *args, capture=True, reject=reject)


def steps(items):
    bp = root / ".invar/blueprint.yaml"
    bp.write_text(yaml.safe_dump(dict(apiVersion=VERSION, kind="Blueprint",
        metadata=dict(modulePath="example.org/echo"), spec=dict(steps=items))))
    before = snapshot(root)
    preview = json.loads(tool("blueprint", "apply", "--dry-run", "-o", "json"))
    assert before == snapshot(root)
    result = json.loads(tool("blueprint", "apply", "-o", "json"))
    for step in preview["steps"]:
        assert step.pop("dryRun") is True
    assert preview["steps"] == result["steps"]
    return result["steps"]


def fill(items, patch):
    results = steps(items)
    (out / "plans.json").write_text(json.dumps(results, indent=2))
    slots = {Path(x["path"]) for r in results for x in r.get("fillSlots", [])}
    before = snapshot(root)
    for line in patch.read_text().splitlines():
        if line.startswith("base-sha256 "):
            _, expected, name = line.split()
            assert Path(name) in slots and sha256(before[Path(name)]).hexdigest() == expected
    run("patch", "--batch", "--fuzz=0", "--no-backup-if-mismatch", "-p0", "-i", patch, cwd=root)
    after = snapshot(root)
    changed = {p for p, body in after.items() if before.get(p) != body}
    assert changed and changed <= slots, (changed, slots)
    steps(items)
    assert after == snapshot(root)
    print("Replay preserved", sorted(map(str, changed)))


def build_app(label):
    for name in ("echo-service", "echo-once"):
        exe = out / (label + "-" + name)
        run("go", "build", "-p=1", "-ldflags=-s -w", "-o", exe, "./cmd/" + name, cwd=root)
        modules = run("go", "version", "-m", exe, capture=True)
        (out / (exe.name + ".modules")).write_bytes(modules)
        assert (APP + "\tv1.3.0").encode() in modules and CP.encode() not in modules
    run("python3", out / "check.py", out / (label + "-echo-service"), out / (label + "-echo-once"))
    run("go", "test", "-parallel=1", "-p=1", "-count=1", "./...", cwd=root)


def application():
    source = out / "provider.git"
    run("git", "clone", "--bare", "--no-local", args.goutils, source)
    fixture = APP_REVIEW if args.stage == "local-app" else G
    for name in ("go.mod", "go.sum", "check.py", "invar-fill.patch"):
        target = root if name.startswith("go.") else out
        (target / name).write_bytes(run("git", "-C", source, "show", fixture + ":examples/echo/" + name, capture=True))
    dep = dict(name="goutils", source=str(source), module=APP, version=G1,
               packs=["goutils/cmd-app"], conventions=["goutils/app"])
    declaration = root / ".invar/dependencies.yaml"
    lock = root / ".invar/dependencies.lock"
    doc(declaration, "Dependencies", dependencies=[dep])
    items = [dict(pack="goutils/cmd-app", variant=v, params=dict(binary=b, service=s)) for b, s, v in
             [("echo-service", "echo", "daemon-two-phase"), ("echo-once", "once", "oneshot-command")]]
    if args.stage == "local-app":
        run("git", "-C", source, "archive", "--output=" + str(out / "exports.tar"), APP_REVIEW, "invar")
        run("tar", "-xf", out / "exports.tar", "-C", out)
        work = out / "invar.work"
        doc(work, "Workspace", replace={"goutils": "./invar"})
        os.environ["INVAR_WORK"] = str(work)
        (out / "sources.yaml").write_bytes(tool("deps", "list"))
        tool("pack", "explain", "goutils/cmd-app")
        tool("convention", "goutils/app", "-p", "app")
        fill(items, out / "invar-fill.patch")
        for service, variant in [("app", "daemon-two-phase"), ("options", "oneshot-command")]:
            tool("new", "goutils/cmd-app", "--variant", variant, "-p", "binary=demo-" + service,
                 "-p", "service=" + service)
        for service in ["main", "type", "123test", 'bad"quote']:
            tool("new", "goutils/cmd-app", "-p", "binary=probe", "-p", "service=" + service, reject="service")
        tool("new", "goutils/cmd-app", "-p", "binary=probe", "-p", "service=echo", reject="matching entry")
        build_app("local")
        assert not lock.exists()
        return
    # Start with the reviewed module and no generated code or provider cache.
    tool("deps", "sync", "--locked", reject="missing")
    tool("deps", "sync")
    old = lock.read_bytes()
    (out / "v1.lock").write_bytes(old)
    os.environ["INVAR_CACHE"] = str(out / "empty-cache")
    tool("pack", "list", reject="deps sync --locked")
    tool("deps", "sync", "--locked")
    assert lock.read_bytes() == old
    source.rename(out / "offline.git")
    shutil.copyfile(BASE / "rules/config.yaml", root / ".invar/config.yaml")
    doc(root / ".invar/architecture.yaml", "ArchitectureMap", archetypeBindings=[
        dict(id="entry", uses="goutils/cmd-app")])
    fill(items, out / "invar-fill.patch")
    build_app("offline")
    evidence = tool("verify", "--profile", "task", "--scope", "full", "-o", "json")
    (out / "offline-verify.json").write_bytes(evidence)
    assert G1.encode() in evidence
    source_path = out / "offline.git"
    changed = out / "changed"
    changed.mkdir()
    run("git", "-C", source_path, "archive", "--output=" + str(out / "provider.tar"), G2, "invar")
    run("tar", "-xf", out / "provider.tar", "-C", changed)
    work = out / "invar.work"
    doc(work, "Workspace", replace={"goutils": "./changed/invar"})
    command = ["new", "goutils/cmd-app", "-p", "binary=echo-service", "-p", "service=echo", "--dry-run", "-o", "json"]
    preview = tool(*command)
    os.environ["INVAR_WORK"] = str(work)
    revised = json.loads(tool(*command))
    assert revised["outputs"] != json.loads(preview)["outputs"] and lock.read_bytes() == old
    tool("deps", "sync", "--locked", reject="INVAR_WORK")
    del os.environ["INVAR_WORK"]
    assert tool(*command) == preview
    source_path.rename(source)
    dep["version"] = G2
    doc(declaration, "Dependencies", dependencies=[dep])
    tool("deps", "sync", reject="stale")
    assert lock.read_bytes() == old
    tool("deps", "update", "goutils")
    (out / "v2.lock").write_bytes(lock.read_bytes())
    assert json.loads(tool(*command))["outputs"] == revised["outputs"]
    # Only the reviewed, unedited generated test file changes during this upgrade.
    test = root / "internal/echo/server_test.go"
    original = test.read_bytes()
    test.unlink()
    steps(items)
    assert b"errors.Is(err, initErr)" in test.read_bytes()
    build_app("upgraded")
    dep["version"] = G1
    doc(declaration, "Dependencies", dependencies=[dep])
    lock.write_bytes(old)
    test.write_bytes(original)
    assert tool(*command) == preview
    build_app("rollback")


def framework(mixed):
    framework = out / "upstream"
    run("git", "-C", args.controlplane, "archive", "--output=" + str(out / "plane.tar"), C)
    framework.mkdir()
    run("tar", "-xf", out / "plane.tar", "-C", framework)
    (root / "go.mod").write_text("module example.org/echo\n\ngo 1.27.1\n")
    names = ["apiserver-group", "component-config", "controller", "e2e-spec"]
    ids = ["controlplane/" + name for name in names]
    deps = [dict(name="controlplane", module=CP, source=str(args.controlplane), version=C,
                 packs=ids, conventions=["controlplane/registration"])]
    replace = {"controlplane": "./upstream/invar"}
    items = []
    if mixed:
        for name in ("go.mod", "go.sum"):
            data = run("git", "-C", args.goutils, "show", APP_REVIEW + ":examples/echo/" + name, capture=True)
            (root / name).write_bytes(data.replace(b"go 1.24.0", b"go 1.27.1"))
        run("git", "-C", args.goutils, "archive", "--output=" + str(out / "app.tar"), APP_REVIEW, "invar")
        run("tar", "-xf", out / "app.tar", "-C", out)
        deps.append(dict(name="goutils", module=APP, source=str(args.goutils), version=APP_REVIEW,
                         packs=["goutils/cmd-app"], conventions=["goutils/app"]))
        replace["goutils"] = "./invar"
        items.append(dict(pack="goutils/cmd-app", params=dict(binary="combined", service="combined")))
    run("go", "work", "init", "./upstream", "./upstream/examples", "./consumer", cwd=out)
    os.environ["GOWORK"] = str(out / "go.work")
    os.environ["INVAR_WORK"] = str(out / "invar.work")
    doc(out / "invar.work", "Workspace", replace=replace)
    doc(root / ".invar/dependencies.yaml", "Dependencies", dependencies=deps)
    (out / "sources.yaml").write_bytes(tool("deps", "list"))
    facts = dict(group="sample", kind="Sample", entry="plane")
    items.extend([dict(pack=ids[0], action="bootstrap-group", params=dict(facts, domain="norastack.io")),
                  dict(pack=ids[1], params=dict(group="sample", entry="plane")),
                  dict(pack=ids[2], params=facts),
                  dict(pack=ids[3], params=dict(facts, contractPath="example.com/controlplane/contract"))])
    fill(items, framework / "examples/sample/invar-fill.patch")
    if mixed:
        server = root / "internal/combined/server.go"
        src = server.read_text().replace('"context"', '''"context"
    "os"
    "example.org/echo/plane"
    "k8s.io/client-go/rest"''')
        src = src.replace("func (s *Server) Run(", "var Ready func(*rest.Config)\n\nfunc (s *Server) Run(")
        src = src.replace("\t<-ctx.Done()\n\treturn nil", 'return plane.Run(ctx, os.Getenv("SAMPLE_TEST_ETCD"), Ready)')
        server.write_text(src)
        (root / "cmd/combined/mixed_test.go").write_bytes((HERE / "mixed.go.txt").read_bytes())
        run("gofmt", "-w", server, root / "cmd/combined/mixed_test.go")
    else:
        conflicts(items)
        manager(framework)
    print("Consumer ready", root)


def conflicts(items):
    wiring = root / "plane/run.go"
    src = wiring.read_text()
    token = "// +invar:wiring:begin controllers"
    assert src.count(token) == 1
    late = [dict(pack=items[0]["pack"], action="add-kind", params=dict(items[0]["params"], kind="Second")),
            dict(pack=items[2]["pack"], params=dict(items[2]["params"], kind="Second"))]
    bp = root / ".invar/blueprint.yaml"
    bp.write_text(yaml.safe_dump(dict(apiVersion=VERSION, kind="Blueprint",
                  metadata=dict(modulePath="example.org/echo"), spec=dict(steps=late))))
    for bad in [src.replace(token, ""), src.replace(token, token + "\n" + token),
                src + src[src.index("func Run("):].replace("func Run(", "func Alternate(").replace("api-groups", "other-groups")]:
        wiring.write_text(bad)
        before = snapshot(root)
        for extra in [["--dry-run"], []]:
            response = tool("blueprint", "apply", *extra, reject="controllers")
            assert b"plane/run.go" in response and snapshot(root) == before
    wiring.write_text(src)
    before = snapshot(root)
    tool("new", items[0]["pack"], "--action", "add-kind", "-p", "kind=Wrong",
         "-p", "group=other", "-p", "domain=norastack.io", reject="matching entry")
    assert snapshot(root) == before
    tool("new", items[3]["pack"], "-p", "kind=Sample", "-p", "group=sample",
         "-p", "contractPath=example.org/other", reject="matching entry")
    assert snapshot(root) == before
    steps(late)
    again = snapshot(root)
    steps(late)
    assert again == snapshot(root)
    for file, tokens in [("run.go", ["Group(),", "SecondController(),", "SampleController(),"]),
                         ("group.go", ["&Second{}", "SecondResource(),", "SampleResource(),"])]:
        for token in tokens:
            assert (root / "plane" / file).read_text().count(token) == 1
    # Restore the original single-resource input for the Sample-only contract.
    for f in (root / "plane").glob("second_*.go"):
        f.unlink()
    wiring.write_text(src)
    group = root / "plane/group.go"
    group.write_text("".join(line for line in group.read_text().splitlines(True) if "Second" not in line))
    steps(items)


def manager(framework):
    work = framework / "examples"
    exe = out / "manageronly"
    run("go", "build", "-p=1", "-ldflags=-s -w", "-gcflags=k8s.io/...=-dwarf=false", "-o", exe, "./manageronly", cwd=work)
    deps = run("go", "list", "-deps", "./manageronly", cwd=work, capture=True)
    assert (CP + "/storage").encode() not in deps and (CP + "/apiserver").encode() not in deps
    run(exe, reject="--kubeconfig is required")
    run(exe, "--kubeconfig", out / "does-not-exist", reject="does-not-exist")


def live(mixed):
    os.environ["GOWORK"] = str(out / "go.work")
    package = "./cmd/combined" if mixed else "./plane"
    exe = out / "consumer.test"
    run("go", "test", "-c", "-p=1", "-vet=off", "-ldflags=-s -w", "-gcflags=k8s.io/...=-dwarf=false",
        "-o", exe, package, cwd=root)
    (out / "modules").write_bytes(run("go", "version", "-m", exe, capture=True))
    modules = [CP, "k8s.io/api", "k8s.io/apimachinery", "k8s.io/client-go", "k8s.io/apiserver",
               "k8s.io/component-base", "sigs.k8s.io/controller-runtime", "go.etcd.io/etcd/client/v3"]
    if mixed:
        modules.append(APP)
    (out / "graph").write_bytes(run("go", "list", "-m", *modules, cwd=root, capture=True))
    with tempfile.TemporaryDirectory(dir=out) as temp:
        os.environ["TMPDIR"] = temp
        data = run(exe, "-test.parallel=1", "-test.count=1", "-test.v", "-test.timeout=120s", cwd=root / package, capture=True)
        (out / "live.raw").write_bytes(data)
        print(data.decode())
        for token in (b"409,200", b"B1 read back uid=", b"10 consecutive 404", b"rebound", b"--- PASS: TestSample"):
            assert token in data
        assert not list(Path(temp).iterdir())


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("stage", choices=["app", "local-app", "plane", "mixed", "run-plane", "run-mixed"])
    parser.add_argument("out", type=Path)
    parser.add_argument("tool", type=Path)
    parser.add_argument("goutils", type=Path)
    parser.add_argument("controlplane", type=Path)
    args = parser.parse_args()
    binary, out = args.tool.resolve(), args.out.resolve()
    root = out / "consumer"
    os.environ.update(GOWORK="off", INVAR_HOME=str(out / "empty-home"), INVAR_CACHE=str(out / "cache"))
    os.environ.pop("INVAR_WORK", None)
    if not args.stage.startswith("run-"):
        (root / ".invar").mkdir(parents=True)
    if args.stage in ("app", "local-app"):
        application()
    elif args.stage.startswith("run-"):
        live(args.stage == "run-mixed")
    else:
        framework(args.stage == "mixed")
    print(args.stage, "PASS")
