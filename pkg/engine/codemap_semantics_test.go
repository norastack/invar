package engine_test

import (
	"bytes"
	"encoding/json"
	"github.com/norastack/invar/pkg/engine"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodeMapSemanticPlan(t *testing.T) {
	root := t.TempDir()
	putMap(t, root, "go.mod", "module example.org/test\n\ngo 1.24\n")
	putMap(t, root, "main.go", `package main
import "net/http"
func main(){http.HandleFunc("/one",one);http.HandleFunc("/two",two)}
func one(w http.ResponseWriter,r *http.Request){helper()}
func two(w http.ResponseWriter,r *http.Request){}
func helper(){}
`)
	callMap(t, root, 0, "init")
	raw := callMap(t, root, 0, "codemap", "semantics", "plan")
	var plan struct {
		Pending int
		Token   string
	}
	if json.Unmarshal([]byte(raw), &plan) != nil || plan.Pending != 3 || plan.Token == "" {
		t.Fatalf("missing tasks %s", raw)
	}
	callMap(t, root, 1, "codemap", "semantics", "check")
}

func TestCodeMapSemanticSession(t *testing.T) {
	t.Setenv("CI", "")
	t.Setenv("GITHUB_ACTIONS", "")
	root := t.TempDir()
	putMap(t, root, "go.mod", "module example.org/lib\n\ngo 1.24\n")
	code := "package lib\nfunc A(){step()}\nfunc B(){}\nfunc step(){step()}\n"
	putMap(t, root, "lib.go", code)
	putMap(t, root, "docs/codemap/views.json", `[{"id":".::A","label":"human decision"}]`)
	callMap(t, root, 0, "init")
	for _, host := range []string{".agents", ".claude"} {
		raw, err := os.ReadFile(filepath.Join(root, host, "skills/invar-code-map/SKILL.md"))
		if err != nil || !bytes.Contains(raw, []byte("semantics apply")) {
			t.Fatal(host, err)
		}
	}
	get := func() *engine.SemanticPlan {
		t.Helper()
		plan, err := engine.PlanSemantics(t.Context(), root, "", 100)
		if err != nil {
			t.Fatal(err)
		}
		return plan
	}
	p := get()
	if p.Total != 2 || p.Pending != 2 {
		t.Fatal(p)
	}
	record := func(id, proof string) engine.Meaning {
		return engine.Meaning{ID: id, Title: "explanation", Purpose: "purpose", Rules: "rule", Failure: "uncertain", Impact: "impact", Confidence: "medium", Evidence: []string{proof}}
	}
	a, b := record(".::A", ".::step"), record(".::B", ".::B")
	apply := func(token, client string, ok bool, items ...engine.Meaning) {
		t.Helper()
		before := snapshot(t, root)
		raw, err := json.Marshal(map[string]any{"token": token, "client": client, "items": items})
		if err != nil {
			t.Fatal(err)
		}
		_, err = engine.ApplySemantics(t.Context(), root, bytes.NewReader(raw))
		if (err == nil) != ok {
			t.Fatalf("unexpected batch result %v", err)
		}
		if !ok && snapshot(t, root) != before {
			t.Fatal("failed batch published")
		}
	}
	apply(p.Token, "codex", false, a, a)
	apply(p.Token, "codex", false, b, record(".::A", ".::B"))
	apply(p.Token, "other", false, a)
	t.Setenv("CI", "true")
	apply(p.Token, "codex", false, a)
	t.Setenv("CI", "")
	apply(p.Token, "codex", true, a)
	if get().Pending != 1 {
		t.Fatal("partial batch")
	}
	apply(p.Token, "codex", false, b)
	apply(get().Token, "claude-code", true, b)
	callMap(t, root, 0, "codemap", "semantics", "check")
	if get().Ready != 2 || !strings.Contains(snapshot(t, root), "human decision") {
		t.Fatal("lost data")
	}
	putMap(t, root, "lib.go", strings.ReplaceAll(code, "step(){step()", "step(){println(1);step()"))
	callMap(t, root, 0, "codemap", "update")
	changed := get()
	if changed.Pending != 1 || changed.Tasks[0].ID != ".::A" || changed.Ready != 1 {
		t.Fatalf("bad invalidation %+v", changed)
	}
	putMap(t, root, "lib.go", code)
	apply(changed.Token, "codex", false, a)
	putMap(t, root, "lib.go", strings.ReplaceAll(code, "func B(){}", "func C(){}"))
	callMap(t, root, 0, "codemap", "update")
	if p := get(); p.Pending != 2 || p.Tasks[1].ID != ".::C" {
		t.Fatal(p)
	}
	apply(get().Token, "codex", true, a, record(".::C", ".::C"))
	callMap(t, root, 0, "codemap", "check")
	out := callMap(t, root, 0, "codemap", "graph")
	if strings.Contains(out, ".::B") || !strings.Contains(out, "human decision") {
		t.Fatal("stale evidence")
	}
	putMap(t, root, "docs/codemap/semantics.json", "not generated")
	callMap(t, root, 2, "codemap", "update")
}
