package pack_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/norastack/invar/internal/invar/pack"
)

func TestAppModuleSelection(t *testing.T) {
	const old = "github.com/LiangNing7/goutils"
	const next = "github.com/norastack/goutils"
	for _, tt := range []struct {
		name, requirements, choice string
		preview                    bool
		want, problem              string
	}{
		{"plain", "", "", false, "", ""},
		{"auto", old + " v1.3.0 // indirect", "", false, old, ""},
		{"explicit", old + " v1.3.0", old, false, old, ""},
		{"generic", old + " v1.3.0", "generic", false, "", ""},
		{"both", old + " v1.3.0\n" + next + " v1.3.0", "", false, "", "conflicting"},
		{"unknown", old + " v1.1.5", "", false, "", "v1.1.5"},
		{"missing", "", old, false, "", "go.mod"},
		{"wrong", old + " v1.3.0", next, true, "", "go.mod"},
		{"migration", next + " v1.3.0", next, true, next, ""},
		{"unpublished", next + " v1.3.0", "", false, "", "preview"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.org/plain\nrequire (\n"+tt.requirements+"\n)\n"), 0644); err != nil {
				t.Fatal(err)
			}
			params := map[string]any{"binary": "hello", "service": "hello"}
			if tt.choice != "" {
				params["goutils"] = tt.choice
			}
			res, err := pack.Scaffold(root, "go/cmd-app", params, false, tt.preview)
			if tt.problem != "" || tt.preview {
				if _, e := os.Stat(filepath.Join(root, "cmd")); !os.IsNotExist(e) {
					t.Fatal("unexpected write")
				}
			}
			if tt.problem != "" {
				if err == nil || !strings.Contains(err.Error(), tt.problem) {
					t.Fatalf("want %q, got %v", tt.problem, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tt.preview {
				if !strings.Contains(strings.Join(res.WiringChecklist, " "), tt.want) {
					t.Fatal(res.WiringChecklist)
				}
				return
			}
			data, err := os.ReadFile(filepath.Join(root, "cmd/hello/app/server.go"))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(data), "goutils/pkg/app") != (tt.want != "") || (tt.want != "" && !strings.Contains(string(data), tt.want+"/pkg/app")) {
				t.Fatalf("unexpected import: %s", data)
			}
		})
	}
}

func TestControlPlaneWiring(t *testing.T) {
	root := t.TempDir()
	generate := func(name, kind, action string, dry bool) (string, error) {
		opts := pack.ScaffoldOptions{Variant: "controlplane", Action: action, DryRun: dry, Params: map[string]any{"kind": kind, "group": "sample", "domain": "norastack.io"}}
		if name == "controller" {
			opts.Variant = "controlplane-observer"
		}
		res, err := pack.ScaffoldWithOptions(root, "k8s/"+name, opts)
		if err != nil {
			return "", err
		}
		return strings.Join(res.ProtectedPlumbing, ","), nil
	}
	for _, test := range []struct{ name, kind, action, file string }{
		{"apiserver-group", "Sample", "bootstrap-group", "group.go"},
		{"apiserver-group", "Other", "add-kind", "group.go"},
		{"controller", "Sample", "add-controller", "run.go"},
		{"controller", "Other", "add-controller", "run.go"},
	} {
		for _, dry := range []bool{true, false, false} {
			got, err := generate(test.name, test.kind, test.action, dry)
			if err != nil || !strings.Contains(got, test.file) {
				t.Fatalf("%s: %v %s", test.name, err, got)
			}
		}
	}
	file := filepath.Join(root, "plane", "run.go")
	read := func(path string) string {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	run := read(file)
	group := read(filepath.Join(root, "plane", "group.go"))
	for _, kind := range []string{"Sample", "Other"} {
		if strings.Count(run, kind+"Controller(),") != 1 || strings.Count(group, kind+"Resource(),") != 1 || strings.Count(group, "&"+kind+"List{}") != 1 {
			t.Fatalf("duplicate or missing registration:\n%s\n%s", run, group)
		}
	}
	missing := strings.ReplaceAll(run, " controllers", " absent")
	duplicate := strings.Replace(run, "// +invar:wiring:end controllers", "// +invar:wiring:end controllers\n// +invar:wiring:begin controllers\n// +invar:wiring:end controllers", 1)
	for _, src := range []string{missing, duplicate} {
		if err := os.WriteFile(file, []byte(src), 0644); err != nil {
			t.Fatal(err)
		}
		for _, dry := range []bool{true, false} {
			_, err := generate("controller", "Missing", "add-controller", dry)
			if err == nil || !strings.Contains(err.Error(), "plane/run.go") || !strings.Contains(err.Error(), "controllers") {
				t.Fatalf("undetected conflict: %v", err)
			}
			if read(file) != src {
				t.Fatal("damaged original")
			}
			if _, err := os.Stat(filepath.Join(root, "plane", "missing_controller.go")); !os.IsNotExist(err) {
				t.Fatal("wrote partial result")
			}
		}
	}
}

func TestStandaloneStorageSameGroupAndKind(t *testing.T) {
	root := t.TempDir()
	params := map[string]any{"group": "sample", "kind": "Sample", "modulePath": "example.org/regression"}
	if _, err := pack.Scaffold(root, "k8s/apiserver-group", params, false, false); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, "internal/apiserver/registry/sample/sample/storage/storage.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`sampleapi "example.org/regression/pkg/apis/sample"`, "[]sampleapi.Sample", "sample.NewStrategy()"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("storage must distinguish API and registry packages, missing %q", want)
		}
	}
}
