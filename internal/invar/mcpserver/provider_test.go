package mcpserver

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/norastack/invar/internal/invar/blueprint"
	"github.com/norastack/invar/internal/invar/pack"
	"github.com/norastack/invar/internal/invar/runtimebundle"
	"github.com/norastack/invar/pkg/report"
)

func TestWorkspaceCatalogAndPlanner(t *testing.T) {
	t.Setenv("INVAR_HOME", t.TempDir())
	t.Setenv("INVAR_WORK", "invar.work")
	t.Setenv("GOWORK", "off")
	eng := runtimebundle.NewDefaultEngine()
	s := New(Config{Engine: eng})
	params := map[string]any{"name": "test"}
	preview := func(dir string) (*report.ScaffoldResult, error) {
		out, err := s.toolsByName["invar_new"].Handler(context.Background(), map[string]any{
			"workdir": dir, "pack": "demo/hello", "params": params, "dryRun": true})
		if err != nil {
			return nil, err
		}
		return out.(*report.ScaffoldResult), nil
	}
	var wg sync.WaitGroup
	for i := range 2 {
		dir := t.TempDir()
		if err := os.CopyFS(dir, os.DirFS("../compiler/testdata/provider")); err != nil {
			t.Fatal(err)
		}
		write := func(name, body string) {
			t.Helper()
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0644); err != nil {
				t.Fatal(err)
			}
		}
		template := "invar/packs/hello/templates/hello.txt.tmpl"
		write(template, fmt.Sprintf("workspace %d", i))
		write(".invar/blueprint.yaml", "apiVersion: invar.dev/v1alpha1\nkind: Blueprint\nmetadata: {modulePath: example.org/greeting}\nspec:\n  steps: [{pack: demo/hello, params: {name: test}}]")
		cli, err := pack.Scaffold(dir, "demo/hello", params, false, true)
		if err != nil {
			t.Fatal(err)
		}
		bp, err := blueprint.Apply(dir, "", false, true)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(cli, bp.Steps[0]) || cli.Outputs["hello.txt"] != report.HashBytes([]byte(fmt.Sprintf("workspace %d", i))) {
			t.Fatal("preview mismatch")
		}
		wg.Go(func() {
			for range 3 {
				out, err := preview(dir)
				if err != nil || !reflect.DeepEqual(out, cli) {
					t.Errorf("MCP mismatch %v %v", out, err)
				}
			}
			if _, err := os.Stat(filepath.Join(dir, "hello.txt")); !os.IsNotExist(err) {
				t.Error("preview wrote to disk")
			}
			if err := os.WriteFile(filepath.Join(dir, template), []byte("changed"), 0644); err != nil {
				t.Error(err)
				return
			}
			next, err := preview(dir)
			if err != nil || next.Origin == cli.Origin {
				t.Errorf("stale catalog %v", err)
				return
			}
			if err := os.WriteFile(filepath.Join(dir, "hello.txt"), []byte("handwritten"), 0644); err != nil {
				t.Error(err)
				return
			}
			if _, err := pack.ScaffoldWithOptions(dir, "demo/hello", pack.ScaffoldOptions{ExpectedPlan: next.PlanDigest, Params: params}); err == nil || !strings.Contains(err.Error(), "changed") {
				t.Errorf("accepted stale plan %v", err)
			}
			if _, err := pack.Scaffold(dir, "demo/hello", params, true, false); err != nil {
				t.Error(err)
			}
			if got, err := os.ReadFile(filepath.Join(dir, "hello.txt")); err != nil || string(got) != "handwritten" {
				t.Errorf("overwritten %q", got)
			}
		})
	}
	wg.Wait()
}

func TestMCPTrustedRefCannotSilentlyDowngrade(t *testing.T) {
	s := New(Config{Engine: runtimebundle.NewDefaultEngine(), WorkDir: t.TempDir()})
	for _, name := range []string{"invar_check", "invar_verify"} {
		tool := s.toolsByName[name]
		if _, err := tool.Handler(t.Context(), map[string]any{"trustedPolicyRef": true}); err == nil {
			t.Errorf("%s: malformed trustedPolicyRef ignored", name)
		}
		value, err := tool.Handler(t.Context(), map[string]any{"trustedPolicyRef": "missing-ref"})
		if err != nil {
			t.Fatal(err)
		}
		rep := value.(*report.Report)
		if rep.Digests.TrustedPolicyRef != "missing-ref" || rep.ExitCode == 0 || !strings.Contains(rep.IncompleteReason, "trusted policy") {
			t.Fatalf("%s: %+v", name, rep)
		}
	}
}
