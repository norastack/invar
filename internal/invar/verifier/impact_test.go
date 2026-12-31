package verifier

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/norastack/invar/internal/invar/compiler"
	"github.com/norastack/invar/internal/invar/feature"
)

func TestImpact(t *testing.T) {
	snapshot := func(moved bool) string {
		root := t.TempDir()
		files := map[string]string{
			"go.mod":             "module example.org/demo\n\ngo 1.23\n",
			"dep/d.go":           "package dep",
			"caller/c.go":        "package caller\nimport _ \"example.org/demo/dep\"",
			"consumer/c.go":      "package consumer",
			"consumer/c_test.go": "package consumer_test\nimport _ \"example.org/demo/caller\"",
			"top/t.go":           "package top\nimport _ \"example.org/demo/consumer\"",
			"other/o.go":         "package other",
			"ui/u.go":            "package ui\nimport _ \"embed\"\n//go:embed assets/title.md\nvar title string",
			"ui/assets/title.md": "title",
		}
		if moved {
			delete(files, "dep/d.go")
			files["caller/c.go"] = "package caller"
			files["new/d.go"] = "package new"
		}
		for name, body := range files {
			path := filepath.Join(root, name)
			if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(body), 0644); err != nil {
				t.Fatal(err)
			}
		}
		return root
	}
	old, current := snapshot(false), snapshot(true)
	bundle := &compiler.CompiledBundle{Features: &compiler.FeatureMap{Spec: compiler.FeatureMapSpec{Features: []compiler.FeatureEntry{
		{ID: "C", Owners: []string{"consumer/**", "config/c.yaml"}, Verifiers: []compiler.FeatureVerifier{
			{Profile: "task", Command: []string{"go", "test", "-count=1", "./consumer/..."}},
			{Profile: "fast", Command: []string{"check-consumer"}},
			{Profile: "fast", Command: []string{"check-consumer"}},
		}},
	}}}}
	for _, tc := range []struct {
		path, want string
		next       string
	}{
		{"dep/d.go", "./caller ./consumer ./dep", old},
		{"dep/d.go new/d.go", "./caller ./consumer ./new", current},
		{"ui/assets/title.md", "./ui", current},
		{"consumer/c_test.go", "./consumer", current},
		{"consumer/c.go", "./consumer ./top", current},
		{"config/c.yaml", "./consumer", current},
		{"README.md", "", current},
		{".noraflow/delivery.json", "", current},
		{".noraflow/delivery.json consumer/c.go", "./consumer ./top", current},
		{"other/o.go", "./other", current},
		{"go.mod", "./caller ./consumer ./new ./other ./top ./ui", current},
		{"schema.proto", "./caller ./consumer ./new ./other ./top ./ui", current},
	} {
		t.Run(tc.path, func(t *testing.T) {
			got, err := SelectImpact(t.Context(), bundle, []string{old}, tc.next, strings.Fields(tc.path))
			if err != nil || strings.Join(got.Packages, " ") != tc.want {
				t.Fatalf("want %q got %+v err=%v", tc.want, got, err)
			}
			if strings.Contains(tc.want, "consumer") && (len(got.Commands) != 1 || len(got.Features) != 1) {
				t.Fatalf("unexpected feature selection: %+v", got)
			}
		})
	}
	for _, paths := range [][]string{nil, {".noraflow/unrecognized.json"}, {".noraflow/delivery.json.bak"}, {"no-owner.dat"}, {"missing/pkg.go"}, {"../other/o.go"}} {
		if _, err := SelectImpact(t.Context(), bundle, []string{old}, current, paths); err == nil {
			t.Errorf("accepted %v", paths)
		}
	}
	if _, err := SelectImpact(t.Context(), bundle, []string{t.TempDir()}, current, []string{"README.md"}); err == nil {
		t.Error("unavailable graph was trusted")
	}
}

func TestFullFeatureCoverage(t *testing.T) {
	bundle := &compiler.CompiledBundle{Features: &compiler.FeatureMap{Spec: compiler.FeatureMapSpec{Features: []compiler.FeatureEntry{
		{ID: "unrelated", Owners: []string{"src/**"}},
	}}}}
	if len(profileFeatures(bundle, nil, []string{"README.md"}, true)) != 1 {
		t.Fatal("full verification narrowed by dirty tree")
	}
	if len(profileFeatures(bundle, nil, []string{"README.md"}, false)) != 0 {
		t.Fatal("incremental verification expanded to full")
	}
}

func TestNoDuplicateRace(t *testing.T) {
	command := func(extra ...string) compiler.FeatureVerifier {
		return compiler.FeatureVerifier{Profile: "task", Command: append([]string{"go", "test", "-race", "-count=1"}, extra...)}
	}
	checks := []compiler.FeatureVerifier{command("./a/..."), command("./missing/..."), command("-tags=integration", "./a/...")}
	input := []feature.AffectedFeature{{Feature: compiler.FeatureEntry{Verifiers: checks}}}
	dirs := []string{"a"}
	if got := withoutCoveredTests(input, dirs, []string{"./..."}, true)[0].Feature.Verifiers; len(got) != 2 || got[0].Command[4] != "./missing/..." {
		t.Fatalf("incorrect deduplication: %v", got)
	}
	if len(withoutCoveredTests(input, nil, []string{"./..."}, true)[0].Feature.Verifiers) != 3 {
		t.Fatal("lost original checks")
	}
	if len(withoutCoveredTests(input, dirs, []string{"./a"}, false)[0].Feature.Verifiers) != 3 {
		t.Fatal("lost race check")
	}
	dirs = append(dirs, "a/b")
	if len(withoutCoveredTests(input, dirs, []string{"./a"}, true)[0].Feature.Verifiers) != 3 {
		t.Fatal("lost nested checks")
	}
}

func TestTimeoutStopsChild(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix process group test")
	}
	root := t.TempDir()
	result := runCmd(t.Context(), nil, root, "timeout", "", nil, []string{"sh", "-c", "(sleep .35; echo stale > stale) & echo started > started; wait"}, 150*time.Millisecond)
	if _, err := os.Stat(filepath.Join(root, "started")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(350 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(root, "stale")); !os.IsNotExist(err) {
		t.Fatal("child kept running after the timeout")
	}
	if result.Status != "FAIL" || !strings.Contains(result.Output, "deadline exceeded") {
		t.Fatalf("missing timeout reason: %+v", result)
	}
}

func TestIndependentInputsAndTestAssets(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		"go.mod":               "module example.org/demo\n\ngo 1.23\n",
		"lib/lib.go":           "package lib",
		"lib/lib_test.go":      "package lib_test\nimport _ \"embed\"\n//go:embed text.md\nvar fixture string",
		"lib/text.md":          "test input",
		"caller/c.go":          "package caller\nimport _ \"example.org/demo/lib\"",
		"lib/extra/x_test.go":  "package extra",
		"store/s.go":           "package store\nimport _ \"embed\"\n//go:embed util/code.go\nvar text string",
		"store/util/code.go":   "package util",
		"docs/trigger.md":      "mapped",
		"config/settings.yaml": "enabled: true",
	} {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	bundle := &compiler.CompiledBundle{Features: &compiler.FeatureMap{Spec: compiler.FeatureMapSpec{Features: []compiler.FeatureEntry{
		{ID: "C", Entrypoints: []string{"docs/trigger.md"}, Verifiers: []compiler.FeatureVerifier{{Profile: "fast", Command: []string{"check-trigger"}}}},
		{ID: "config", Owners: []string{"config/**"}, Verifiers: []compiler.FeatureVerifier{{Profile: "ci", Command: []string{"nightly"}}}},
	}}}}
	for _, tc := range []struct{ file, pkgs, extra string }{
		{"lib/text.md", "./lib", ""},
		{"store/util/code.go", "./store ./store/util", ""},
		{"docs/trigger.md", "", "check-trigger"},
	} {
		t.Run(tc.file, func(t *testing.T) {
			got, err := SelectImpact(t.Context(), bundle, []string{root}, root, []string{tc.file})
			if err != nil {
				t.Fatal(err)
			}
			if strings.Join(got.Packages, " ") != tc.pkgs || tc.extra != "" && (len(got.Commands) != 1 || got.Commands[0][0] != tc.extra) {
				t.Fatalf("unexpected selection: %+v", got)
			}
		})
	}
	featureTests := []feature.AffectedFeature{{Feature: compiler.FeatureEntry{Verifiers: []compiler.FeatureVerifier{{Profile: "task", Command: []string{"go", "test", "-count=1", "./lib/..."}}}}}}
	// The normal driver excludes lib/extra (only *_test.go files).
	dirs := testDirectories(t.Context(), root, false)
	if len(withoutCoveredTests(featureTests, dirs, []string{"./lib", "./lib/extra"}, false)[0].Feature.Verifiers) != 0 {
		t.Fatal("failed to fold complete wildcard")
	}
	if len(withoutCoveredTests(featureTests, dirs, []string{"./lib"}, false)[0].Feature.Verifiers) != 1 {
		t.Error("wildcard lost a test-only subpackage")
	}
	bundle.Features.Spec.Features = append(bundle.Features.Spec.Features, compiler.FeatureEntry{
		ID: "dual", Owners: []string{"lib/**"}, Verifiers: []compiler.FeatureVerifier{{Profile: "task", Command: []string{"go", "test", "-race", "-count=1", "./lib"}}},
	})
	both, err := SelectImpact(t.Context(), bundle, []string{root}, root, []string{"lib/lib_test.go"})
	if err != nil || strings.Join(both.Unit, " ") != "./lib" || strings.Join(both.Race, " ") != "./lib" {
		t.Fatalf("missing build mode: %+v %v", both, err)
	}
	if _, err := SelectImpact(t.Context(), bundle, []string{root}, root, []string{"config/settings.yaml"}); err == nil {
		t.Error("non-Go input with no PR verifier silently passed")
	}
}

func TestRaceLimitRespectsCIBudget(t *testing.T) {
	budget := newExecBudget("10m")
	budget.deduct(2 * time.Minute)
	if limit := budget.raceLimit("ci"); limit != 8*time.Minute {
		t.Fatalf("full race suite got %s, expected the remaining 8m", limit)
	}
	if limit := budget.raceLimit("task"); limit != 5*time.Minute {
		t.Fatalf("other profiles lost their existing fallback: %s", limit)
	}
	if limit := newExecBudget("").raceLimit("ci"); limit != 5*time.Minute {
		t.Fatalf("unbounded profile needs a finite fallback, got %s", limit)
	}
	budget.deduct(8 * time.Minute)
	if _, allowed := budget.stepTimeout(budget.raceLimit("ci")); allowed {
		t.Fatal("exhausted budget allowed another command")
	}
}

func TestCoverageAcrossMultipleGoRoots(t *testing.T) {
	dirs := []string{"cmd/server", "internal/runtime", "internal/runtime/testonly", "internalOther/worker", "pkg/api", "test/integration"}
	tested := []string{"./cmd/...", "./internal/...", "./pkg/..."}
	mixed := []string{"go", "test", "-race", "-count=1", "./internal/runtime/...", "./test/integration/..."}
	checks := []compiler.FeatureVerifier{
		{Profile: "task", Command: []string{"go", "test", "-race", "-count=1", "./cmd/server", "./pkg/..."}},
		{Profile: "task", Command: mixed},
		{Profile: "task", Command: []string{"go", "test", "-race", "./internalOther/..."}},
		{Profile: "task", Command: []string{"go", "test", "-race", "./missing/..."}},
		{Profile: "task", Command: mixed, Timeout: "1m"},
		{Profile: "task", Command: mixed, Artifacts: []string{"report"}},
	}
	input := []feature.AffectedFeature{{Feature: compiler.FeatureEntry{Verifiers: checks}}}
	got := withoutCoveredTests(input, dirs, tested, true)[0].Feature.Verifiers
	if len(got) != 5 {
		t.Fatalf("expected only unmatched checks, got %v", got)
	}
	want := []string{"go test -race -count=1 ./test/integration/...", "go test -race ./internalOther/...", "go test -race ./missing/...", strings.Join(mixed, " "), strings.Join(mixed, " ")}
	for i, v := range got {
		if strings.Join(v.Command, " ") != want[i] {
			t.Errorf("got %v, want %s", v.Command, want[i])
		}
	}
	if strings.Join(input[0].Feature.Verifiers[1].Command, " ") != "go test -race -count=1 ./internal/runtime/... ./test/integration/..." {
		t.Fatal("mutated trusted input")
	}
}
