"""Generate independent S3 consumers. Run builds and the pinned black-box checks separately."""
import argparse
import difflib
import json
import subprocess
from pathlib import Path


def snapshot(root):
    return {p.relative_to(root).as_posix(): p.read_bytes()
            for p in root.rglob("*") if p.is_file()}


class Consumer:
    def __init__(self, directory, tool):
        self.root = directory / "consumer"
        self.logs = directory / "reports"
        self.root.mkdir(parents=True, exist_ok=False)
        self.logs.mkdir()
        self.tool = tool.resolve()
        self.slots = set()
        self.calls = []

    def scaffold(self, label, pack, *flags):
        args = [self.tool, "-C", self.root, "new", pack, "-o", "json", *flags]
        self.calls.append((label, args))
        before = snapshot(self.root)
        for mode, extra in (("preview", ["--dry-run"]), ("apply", [])):
            print(*args, *extra, flush=True)
            data = subprocess.check_output([*args, *extra])
            (self.logs / f"{label}-{mode}.json").write_bytes(data)
            result = json.loads(data)
            if result.get("wiringFallbacks"):
                raise RuntimeError(result["wiringFallbacks"])
            if extra and snapshot(self.root) != before:
                raise RuntimeError("preview changed consumer files")
            self.slots.update(slot["path"] for slot in result.get("fillSlots", []))

    def edit(self, path, old, new):
        if path not in self.slots:
            raise RuntimeError(f"outside fillSlots: {path}")
        file = self.root / path
        src = file.read_text()
        if src.count(old) != 1:
            raise RuntimeError(f"expected exactly one {old!r} in {path}")
        file.write_text(src.replace(old, new))

    def replay(self, pristine):
        filled = snapshot(self.root)
        diff = []
        for name, data in filled.items():
            if pristine[name] != data:
                diff.extend(difflib.unified_diff(pristine[name].decode().splitlines(True),
                                                 data.decode().splitlines(True), name, name))
        (self.logs / "fill.diff").write_text("".join(diff))
        for label, args in list(self.calls):
            self.scaffold(label + "-repeat", args[4], *args[7:])
            if snapshot(self.root) != filled:
                raise RuntimeError(f"{label} overwrote edits or duplicated wiring")
        print("N2 preview, repeated writes and fill preservation PASS")


def commands(c, plain):
    mod = "module example.org/echo\n\ngo 1.24.0\n"
    if not plain:
        mod += "\nrequire github.com/LiangNing7/goutils v1.3.0\n"
    (c.root / "go.mod").write_text(mod)
    for binary, name, variant in [("echo-service", "echo", "daemon-two-phase"),
                                  ("echo-once", "once", "oneshot-command")]:
        c.scaffold(binary, "go/cmd-app", "--variant", variant, "-p", "binary=" + binary,
                   "-p", "service=" + name)
    pristine = snapshot(c.root)
    if not plain:
        daemon = "cmd/echo-service/app/options/options.go"
        c.edit(daemon, '"fmt"', '"fmt"\n\t"net"')
        c.edit(daemon, "if o.ShutdownTimeout <= 0 {", """if host, _, _ := net.SplitHostPort(o.BindAddress); host != "127.0.0.1" {
		return errors.New("listen: use the loopback interface")
	}
	if o.ShutdownTimeout <= 0 {""")
        server = "internal/echo/server.go"
        c.edit(server, '"fmt"', '"fmt"\n\t"net"\n\t"net/http"')
        c.edit(server, "\t<-ctx.Done()\n\treturn nil", """	ln, err := net.Listen("tcp", s.inputs.bindAddress)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})
	httpd := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	done := make(chan error, 1)
	go func() { done <- httpd.Serve(ln) }()
	fmt.Println("LISTEN", ln.Addr())
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	stop, cancel := context.WithTimeout(context.Background(), s.inputs.shutdownTimeout)
	defer cancel()
	err = httpd.Shutdown(stop)
	if err != nil {
		err = errors.Join(err, httpd.Close())
	}
	if serveErr := <-done; !errors.Is(serveErr, http.ErrServerClosed) {
		return errors.Join(err, serveErr)
	}
	return err""")
        opts = "cmd/echo-once/app/options/options.go"
        c.edit(opts, "// Add command-specific fields here.", 'Fail bool `mapstructure:"fail"`')
        c.edit(opts, "AddFlags(fs *pflag.FlagSet) {",
               'AddFlags(fs *pflag.FlagSet) {\n\tfs.BoolVar(&o.Fail, "fail", false, "return a task error")')
        c.edit(opts, "return &once.Config{", "return &once.Config{\n\t\tFail: o.Fail,")
        task = "internal/once/server.go"
        c.edit(task, 'import "io"', 'import (\n\t"errors"\n\t"fmt"\n\t"io"\n)')
        c.edit(task, "type Config struct{}", "type Config struct{ Fail bool }")
        c.edit(task, "\t// SLOT: write the result and propagate any failure.\n\treturn nil",
               """	if cfg.Fail {
		return errors.New("task failed")
	}
	_, err := fmt.Fprintln(out, "once")
	return err""")
    c.replay(pristine)


def plane(c):
    (c.root / "go.mod").write_text("module example.org/generated\n\ngo 1.27.1\n")
    facts = ["-p", "group=sample", "-p", "kind=Sample"]
    c.scaffold("api", "k8s/apiserver-group", "--variant", "controlplane",
               "--action", "bootstrap-group", "-p", "domain=norastack.io", *facts)
    c.scaffold("config", "k8s/component-config", "--variant", "controlplane", "-p", "group=sample")
    c.scaffold("manager", "k8s/controller", "--variant", "controlplane-observer",
               "--action", "add-controller", *facts)
    c.scaffold("contract", "k8s/e2e-spec", "--variant", "controlplane", *facts)
    pristine = snapshot(c.root)
    c.edit("plane/config.go", "/registry/sample", "/registry/s2")
    c.edit("plane/sample_types.go", "// Desired fields.", 'Value string `json:"value"`')
    c.edit("plane/sample_types.go", "// Observed fields.", 'ObservedValue string `json:"observedValue"`')
    c.edit("plane/sample_resource.go", "// SLOT: enforce domain constraints using field paths.",
           """if obj.(*Sample).Spec.Value == "" {
		return field.ErrorList{field.Required(field.NewPath("spec", "value"), "a value is required")}
	}""")
    c.edit("plane/sample_controller.go",
           "// SLOT: derive status, skip equal values and propagate write errors.\n\treturn ctrl.Result{}, nil",
           """if current.Status.ObservedValue == current.Spec.Value {
		return ctrl.Result{}, nil
	}
	current.Status.ObservedValue = current.Spec.Value
	return ctrl.Result{}, r.Status().Update(ctx, &current)""")
    c.replay(pristine)
    check_conflicts(c)


def check_conflicts(c):
    wiring = c.root / "plane/run.go"
    original = wiring.read_text()
    for token in ["Group(),", "SampleController(),"]:
        if original.count(token) != 1:
            raise RuntimeError(f"registration count for {token}")
    missing = "".join(line for line in original.splitlines(True)
                      if not line.rstrip().endswith(" controllers"))
    # Two legitimate entry functions in the same selected file. Keep only the
    # controller anchor ambiguous so the earlier API patch cannot mask it.
    extra = original[original.index("func Run("):]
    duplicate = original + "\n" + extra.replace("func Run(", "func Alternate(").replace(
        "api-groups", "other-groups")
    for case, content in [("missing", missing), ("two-entries", duplicate)]:
        try:
            wiring.write_text(content)
            before = snapshot(c.root)
            for mode in (["--dry-run"], []):
                command = [c.tool, "-C", c.root, "new", "k8s/controller", "--variant",
                           "controlplane-observer", "-p", "kind=Second", "-p", "group=sample", *mode]
                result = subprocess.run(command, capture_output=True, text=True)
                message = result.stdout + result.stderr
                print("N2", case, *mode, result.returncode, message, flush=True)
                if not result.returncode or "plane/run.go" not in message or "controllers" not in message:
                    raise RuntimeError("did not identify wiring conflict")
                if snapshot(c.root) != before:
                    raise RuntimeError("partial write on conflict")
        finally:
            wiring.write_text(original)
    print("N2 missing and duplicate anchors PASS")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("case", choices=["plain", "A", "B"])
    parser.add_argument("invar", type=Path)
    parser.add_argument("out", type=Path)
    args = parser.parse_args()
    consumer = Consumer(args.out.resolve(), args.invar)
    if args.case == "B":
        plane(consumer)
    else:
        commands(consumer, args.case == "plain")
