package engine_test

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCodeMapRelationQueries(t *testing.T) {
	root := t.TempDir()
	putMap(t, root, "go.mod", "module local.test/app\n\ngo 1.24\n")
	putMap(t, root, "lib/api.go", `package lib
type Reader interface { Read(int) string }
type File struct{}
func (*File) Read(n int) string { return Convert(n) }
func Convert[T any](t T) string {return ""}
type Wrong struct{}
func (Wrong) Read(n string) string {return n}
func Loop(){Loop()}
`)
	putMap(t, root, "client/run.go", `package client
import api "local.test/app/lib"
func Run(r api.Reader) string {return r.Read(1)}
func Callback(r api.Reader) func(int) string {return r.Read}
func Local(){Convert:=func(int){};Convert(2)}
func Start(){go api.Convert[int](1);defer api.Convert(1)}
`)
	callMap(t, root, 0, "init", "--preset", "minimal")
	query := func(name, relation, dir string, extra ...string) string {
		t.Helper()
		raw := callMap(t, root, 0, append([]string{"codemap", name, "--relation", relation, "--direction", dir, "-o", "json"}, extra...)...)
		var result struct{ Relations json.RawMessage }
		if err := json.Unmarshal([]byte(raw), &result); err != nil {
			t.Fatal(err)
		}
		return string(result.Relations)
	}
	for _, tc := range []struct{ name, rel, dir, want, avoid string }{
		{"client::Run", "calls", "out", "lib::Reader.Read", "Callback"},
		{"lib::Reader.Read", "calls", "in", "client::Run", "Callback"},
		{"client::Callback", "references", "out", "lib::Reader.Read", "client::Run"},
		{"lib::Reader.Read", "references", "in", "client::Callback", "client::Local"},
		{"lib::Reader", "implementations", "out", "lib::File", "Wrong"},
		{"lib::File.Read", "implementations", "in", "lib::Reader.Read", "Wrong"},
		{"lib::Convert", "calls", "in", "client::Start", "client::Local"},
		{"lib::File.Read", "calls", "in", "client::Run", "client::Callback"},
	} {
		got := query(tc.name, tc.rel, tc.dir)
		if !strings.Contains(got, tc.want) || strings.Contains(got, tc.avoid) {
			t.Errorf("%+v: %s", tc, got)
		}
	}
	if got := query("lib::Convert", "calls", "in", "--depth", "2"); !strings.Contains(got, "client::Run") {
		t.Fatal(got)
	}
	if got := query("lib::Loop", "calls", "both", "--depth", "4"); strings.Count(got, `"from"`) != 1 {
		t.Fatal(got)
	}
	if got := query("client::Callback", "calls", "out"); got != "[]" {
		t.Fatal(got)
	}
	if got := query("client::Start", "calls", "out"); strings.Count(got, `"from"`) != 2 {
		t.Fatal(got)
	}
	if got := query("client::Start", "all", "out"); strings.Count(got, `"from"`) != 2 {
		t.Fatal("call sites double counted", got)
	}
	if got := query("client::Start", "references", "out"); strings.Count(got, `"from"`) != 2 {
		t.Fatal("call sites missing", got)
	}
	callMap(t, root, 2, "codemap", "Run", "--relation", "unknown")
	callMap(t, root, 2, "codemap", "Run", "--direction", "other")
}

func TestCodeMapEdgesAreScopedAndRebuilt(t *testing.T) {
	root := t.TempDir()
	putMap(t, root, "go.mod", "module example.org/repo\n\ngo 1.24\n")
	putMap(t, root, "alt/a.go", "package alt\nfunc Work() {}")
	putMap(t, root, "worker/main.go", `package worker
import "example.org/repo/alt"
type Runner interface { Run() }
type Base struct{}
func (Base) Run(){alt.Work()}
type Extended struct{ Base }
func Work(){}
func Pass(){ _ = Work }
func NoCall(){ Work:=func(){};Work() }
func Example(){var r Runner=Extended{}; r.Run()}
`)
	putMap(t, root, "worker/skip.go", "//go:build ignore\n\npackage worker\nfunc Skip(){Work()}")
	callMap(t, root, 0, "init", "--preset", "minimal")
	before := snapshot(t, root)
	get := func(id, rel, dir string) string {
		return callMap(t, root, 0, "codemap", id, "--relation", rel, "--direction", dir)
	}
	if got := get("worker::Work", "calls", "in"); !strings.Contains(got, "0 relations") {
		t.Fatal(got)
	}
	if got := get("alt::Work", "calls", "in"); !strings.Contains(got, "worker::Base.Run") || strings.Contains(got, "NoCall") {
		t.Fatal(got)
	}
	if got := get("worker::Work", "references", "in"); !strings.Contains(got, "worker::Pass") || strings.Contains(got, "NoCall") {
		t.Fatal(got)
	}
	if got := get("worker::Extended", "implementations", "in"); !strings.Contains(got, "worker::Runner") {
		t.Fatal(got)
	}
	callMap(t, root, 0, "codemap", "check")
	if before != snapshot(t, root) {
		t.Fatal("non-deterministic relations")
	}
	putMap(t, root, "worker/main.go", "package worker\nfunc NewName(){}")
	if !strings.Contains(get("alt::Work", "calls", "in"), "worker::Base.Run") {
		t.Fatal("query refreshed automatically")
	}
	callMap(t, root, 1, "codemap", "check")
	callMap(t, root, 0, "codemap", "update")
	if !strings.Contains(get("alt::Work", "calls", "in"), "0 relations") {
		t.Fatal("stale edge after update")
	}
}

func TestCodeMapLastGoodAndViews(t *testing.T) {
	root := t.TempDir()
	putMap(t, root, "app.go", "package p\nfunc Existing(){}\nfunc Run(){Existing()}")
	putMap(t, root, "docs/codemap/views.json", `[{"id":".::Run","label":"Start","note":"entry \u003c/script\u003e"}]`)
	callMap(t, root, 0, "init")
	before := snapshot(t, root)
	if !strings.Contains(before, "Start") || strings.Contains(before, "entry </script>") {
		t.Fatal("invalid view encoding")
	}
	putMap(t, root, "app.go", "package p\nfunc Existing(){}\nfunc Run(){Missing()}")
	callMap(t, root, 2, "codemap", "update")
	if before != snapshot(t, root) {
		t.Fatal("published incomplete graph")
	}
	putMap(t, root, "app.go", "package p\nfunc Existing(){}")
	callMap(t, root, 2, "codemap", "update")
	if before != snapshot(t, root) {
		t.Fatal("published dangling shortcut")
	}
}
