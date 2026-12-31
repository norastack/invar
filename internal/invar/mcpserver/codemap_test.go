package mcpserver_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/norastack/invar/internal/invar/mcpserver"
	"github.com/norastack/invar/pkg/engine"
)

func TestCodeMapStdioSession(t *testing.T) {

	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".invar"), 0755); err != nil {
		t.Fatal(err)
	}
	write := func(p, s string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, p), []byte(s), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write(".invar/config.yaml", "spec:\n  drivers: [{language: go}]\n")
	write("lib.go", "package lib\nfunc Existing() {}\nfunc Invoke(){Existing()}")
	if _, err := engine.UpdateCodeMap(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	in, send := io.Pipe()
	recv, out := io.Pipe()
	defer recv.Close()
	defer send.Close()
	srv := mcpserver.New(mcpserver.Config{WorkDir: t.TempDir()})
	done := make(chan error, 1)
	go func() { done <- srv.ServeStdio(context.Background(), in, out) }()
	request := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"invar_code_map","arguments":{"workdir":%q,"query":"existing","limit":2}}}`, dir)
	decoder := json.NewDecoder(recv)
	query := func() engine.CodeMapResult {
		t.Helper()
		if _, err := fmt.Fprintln(send, request); err != nil {
			t.Fatal(err)
		}
		var reply struct {
			Result struct{ Content []struct{ Text string } }
		}
		if err := decoder.Decode(&reply); err != nil || len(reply.Result.Content) != 1 {
			t.Fatal(reply, err)
		}
		var result engine.CodeMapResult
		if err := json.Unmarshal([]byte(reply.Result.Content[0].Text), &result); err != nil {
			t.Fatal(err, reply)
		}
		return result
	}
	semReq := fmt.Sprintf(`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"invar_code_semantics","arguments":{"workdir":%q,"id":".::Invoke"}}}`, dir)
	if _, err := fmt.Fprintln(send, semReq); err != nil {
		t.Fatal(err)
	}
	var reply struct {
		Result struct{ Content []struct{ Text string } }
	}
	if err := decoder.Decode(&reply); err != nil || len(reply.Result.Content) != 1 {
		t.Fatal("no semantic plan", err)
	}
	var plan engine.SemanticPlan
	if err := json.Unmarshal([]byte(reply.Result.Content[0].Text), &plan); err != nil || plan.Pending != 2 || len(plan.Context) != 2 || len(plan.Tasks) != 1 {
		t.Fatal("unexpected semantic plan", plan, err)
	}
	before := query()
	if before.Total != 1 {
		t.Fatal(before)
	}
	plain := request
	request = fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"invar_code_map","arguments":{"workdir":%q,"query":"Existing","relation":"calls","direction":"in","depth":2}}}`, dir)
	if r := query(); len(r.Relations) != 1 || r.Relations[0].From != ".::Invoke" {
		t.Fatalf("reverse: %+v", r)
	}
	request = fmt.Sprintf(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"invar_code_map","arguments":{"workdir":%q,"query":"Invoke","relation":"references","direction":"out"}}}`, dir)
	if r := query(); len(r.Relations) != 1 || r.Relations[0].To != ".::Existing" {
		t.Fatalf("forward: %+v", r)
	}
	request = plain
	write("lib.go", "package lib\nfunc Replaced() {}")
	if result := query(); result.Total != 1 || result.Revision != before.Revision {
		t.Fatal("MCP refreshed during development", result)
	}
	if _, err := engine.UpdateCodeMap(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	if result := query(); result.Total != 0 || result.Revision == before.Revision {
		t.Fatal("MCP missed explicit update", result)
	}
	send.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
