package engine_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodeMapGraphEntries(t *testing.T) {
	root := t.TempDir()
	putMap(t, root, "go.mod", "module example.org/app\n\ngo 1.24\n")
	putMap(t, root, "main.go", `package main
import "net/http"
type fake struct{}
func (fake) HandleFunc(p string, h http.HandlerFunc) {}
func Ping(w http.ResponseWriter, r *http.Request) { walk() }
func walk(){ walk() }
func main() {
 const path="GET /alive"
 mux:=http.NewServeMux()
 mux.HandleFunc(path,Ping)
 http.HandleFunc("/other",func(w http.ResponseWriter,r *http.Request){walk()})
 fake{}.HandleFunc("/false",Ping)
}
`)
	putMap(t, root, "x_test.go", `package main
import "net/http"
func helper(){http.HandleFunc("/test",Ping)}
`)
	callMap(t, root, 0, "init", "--preset", "minimal")
	before := snapshot(t, root)
	raw := callMap(t, root, 0, "codemap", "graph")
	var graph struct {
		Entries []struct{ Kind, Label, ID string }
		Edges   []struct{ From, To, Kind string }
	}
	if err := json.Unmarshal([]byte(raw), &graph); err != nil {
		t.Fatal(err)
	}
	if len(graph.Entries) != 3 || strings.Contains(raw, "/false") || strings.Contains(raw, "/test\"") || !strings.Contains(raw, "GET /alive") {
		t.Fatal(raw)
	}
	found := false
	for _, e := range graph.Edges {
		if strings.Contains(e.From, "<handler@") && e.To == ".::walk" {
			found = true
		}
	}
	if !found {
		t.Fatal(raw)
	}
	html := callMap(t, root, 0, "codemap", "graph", "--format", "html", "--entry", "GET /alive")
	if !strings.Contains(html, "<svg") || strings.Contains(html, root) {
		t.Fatal("bad standalone graph")
	}
	callMap(t, root, 2, "codemap", "graph", "--entry", "missing")
	if before != snapshot(t, root) {
		t.Fatal("read changed snapshot")
	}
	putMap(t, root, ".invar/codemap/calls.json", "[]")
	callMap(t, root, 2, "codemap", "graph")
}

func TestCodeMapScopedGraph(t *testing.T) {
	root := t.TempDir()
	putMap(t, root, "go.mod", "module app.local/x\n\ngo 1.24\n")
	putMap(t, root, "apps/one/main.go", "package main\nimport \"app.local/x/lib\"\nfunc main(){lib.F()}")
	putMap(t, root, "lib/f.go", "package lib\nfunc F(){}")
	putMap(t, root, "unrelated/problem.go", "not a valid package")
	putMap(t, root, "docs/codemap/scope.json", `["apps/one"]`)
	callMap(t, root, 0, "init")
	out := callMap(t, root, 0, "codemap", "graph")
	if !strings.Contains(out, "lib::F") || strings.Contains(out, "unrelated") {
		t.Fatal(out)
	}
	if !strings.Contains(callMap(t, root, 0, "codemap", ".", "--relation", "flow"), "relations") {
		t.Fatal("flow")
	}
	before := snapshot(t, root)
	putMap(t, root, "docs/codemap/scope.json", `["../unrelated"]`)
	callMap(t, root, 2, "codemap", "update")
	if snapshot(t, root) != before {
		t.Fatal("invalid scope replaced graph")
	}
}

func TestCodeMapGraphMetadata(t *testing.T) {
	root := t.TempDir()
	putMap(t, root, "main.go", "package main\nfunc main(){}")
	callMap(t, root, 0, "init")
	raw, err := os.ReadFile(filepath.Join(root, outputs[0]))
	if err != nil {
		t.Fatal(err)
	}
	putMap(t, root, outputs[0], strings.Replace(string(raw), ".::main", "other::changed", 1))
	callMap(t, root, 2, "codemap", "graph")
}

func TestCodeMapPrivateExport(t *testing.T) {
	root := t.TempDir()
	putMap(t, root, "app.go", "package app\nfunc F()string{return \"content-marker\"}\n")
	putMap(t, root, "docs/codemap/views.json", `[{"id":".::F","label":"checked","source":"ai","evidence":"app.go:2","confidence":"high"}]`)
	callMap(t, root, 0, "init")
	if strings.Contains(snapshot(t, root), "content-marker") {
		t.Fatal("leaked body")
	}
	if !strings.Contains(callMap(t, root, 0, "codemap", "graph", "--with-source"), "content-marker") {
		t.Fatal("no source")
	}
	putMap(t, root, "app.go", "package app\nfunc F(){}")
	callMap(t, root, 2, "codemap", "graph", "--with-source")
	putMap(t, root, "docs/codemap/views.json", `[{"id":".::F","label":"unsupported","source":"ai"}]`)
	callMap(t, root, 2, "codemap", "update")
}
