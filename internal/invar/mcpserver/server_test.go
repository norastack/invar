package mcpserver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/norastack/invar/internal/invar/mcpserver"
	"github.com/norastack/invar/internal/invar/runtimebundle"
)

func TestMCPStdioToolsFeatureMapAndHTTPBearerAuth(t *testing.T) {
	repo := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("go.mod", "module example.com/mcptest\n\ngo 1.24\n")
	write("cmd/app/main.go", "package main\n\nimport \"example.com/mcptest/internal/core\"\n\nfunc main() { _ = core.Ping() }\n")
	write("internal/core/core.go", "package core\n\nimport \"context\"\n\nfunc Ping() error { _ = context.Background(); return nil }\n")
	write(".invar/config.yaml", `apiVersion: invar.dev/v1alpha1
kind: Config
metadata:
  project: mcptest
spec:
  drivers:
    - language: go
      include: ["./..."]
  governance:
    forbidInlineSuppressions: true
`)
	write(".invar/architecture.yaml", `apiVersion: invar.dev/v1alpha1
kind: ArchitectureMap
metadata:
  name: mcptest-arch
spec:
  globalInvariants:
    noDependencyCycles: true
    requireFullUnitOwnership: true
    compositionRoots: ["cmd/**"]
  components:
    - name: core
      root: internal/core
      composedBy: ["cmd/app"]
      pattern: hexagonal
      rings:
        domain:
          paths: ["internal/core"]
          purity: stdlib-only
`)
	write(".invar/features.yaml", `apiVersion: invar.dev/v1alpha1
kind: FeatureMap
metadata:
  name: mcptest-features
spec:
  features:
    - id: FEAT-CORE
      title: Core Ping Feature
      owners: ["internal/core/**"]
      verifiers:
        - profile: task
          command: ["go", "test", "./..."]
`)

	eng := runtimebundle.NewDefaultEngine()
	srv := mcpserver.New(mcpserver.Config{
		Engine:      eng,
		WorkDir:     repo,
		BearerToken: "secret-token-123",
	})

	// 1. Verify deterministic sorted 10-tool registry
	tools := srv.Tools()
	if len(tools) != 10 {
		t.Fatalf("expected 10 MCP tools, got %d", len(tools))
	}
	if tools[0].Name != "invar_arch_diff" || tools[1].Name != "invar_arch_map" || tools[2].Name != "invar_blueprint_apply" {
		t.Fatalf("tools not sorted alphabetically: %s, %s, %s", tools[0].Name, tools[1].Name, tools[2].Name)
	}

	// 2. Stdio JSON-RPC round-trip: initialize -> tools/call invar_arch_map -> tools/call invar_verify
	requests := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"invar_arch_map","arguments":{"path":"internal/core"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"invar_verify","arguments":{"profile":"task","scope":"full"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"invar_convention","arguments":{"topic":"common/git-and-refactoring","playbook":"production-references"}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	if err := srv.ServeStdio(context.Background(), strings.NewReader(requests), &out); err != nil {
		t.Fatalf("ServeStdio failed: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 JSON-RPC responses (notification skipped), got %d:\n%s", len(lines), out.String())
	}
	if !strings.Contains(lines[1], "production-references") || !strings.Contains(lines[3], "验收编号") {
		t.Fatalf("missing research index or expanded content: %s", out.String())
	}
	if !strings.Contains(lines[1], "go/error-and-context") {
		t.Fatalf("expected invar_arch_map to return auto-triggered ConventionCard 'go/error-and-context', got:\n%s", lines[1])
	}
	if !strings.Contains(lines[2], "evidenceDigest") || !strings.Contains(lines[2], "PASS") {
		t.Fatalf("expected invar_verify to return PASS report with evidenceDigest, got:\n%s", lines[2])
	}

	// 3. Streamable HTTP Bearer auth verification
	ts := httptest.NewServer(srv.HTTPHandler())
	defer ts.Close()

	unauthResp, err := http.Post(ts.URL+"/mcp", "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	if err != nil {
		t.Fatal(err)
	}
	unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without Bearer token, got %d", unauthResp.StatusCode)
	}

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Authorization", "Bearer secret-token-123")
	req.Header.Set("Content-Type", "application/json")
	authResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer authResp.Body.Close()
	if authResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 with valid Bearer token, got %d", authResp.StatusCode)
	}
	var rpcOut map[string]any
	if err := json.NewDecoder(authResp.Body).Decode(&rpcOut); err != nil {
		t.Fatal(err)
	}
	if rpcOut["error"] != nil {
		t.Fatalf("unexpected RPC error: %+v", rpcOut["error"])
	}
}

func TestMCPWorkDirOverrideAcrossMultipleRepos(t *testing.T) {
	makeRepo := func(projectName string) string {
		t.Helper()
		repo := t.TempDir()
		write := func(rel, content string) {
			t.Helper()
			full := filepath.Join(repo, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		write("go.mod", "module example.com/"+projectName+"\n\ngo 1.24\n")
		write("cmd/app/main.go", "package main\n\nimport \"example.com/"+projectName+"/internal/core\"\n\nfunc main() { _ = core.Ping() }\n")
		write("internal/core/core.go", "package core\n\nfunc Ping() error { return nil }\n")
		write(".invar/config.yaml", "apiVersion: invar.dev/v1alpha1\nkind: Config\nmetadata:\n  project: "+projectName+"\nspec:\n  drivers:\n    - language: go\n      include: [\"./...\"]\n")
		write(".invar/architecture.yaml", "apiVersion: invar.dev/v1alpha1\nkind: ArchitectureMap\nmetadata:\n  name: "+projectName+"-arch\nspec:\n  globalInvariants:\n    noDependencyCycles: true\n    requireFullUnitOwnership: true\n    compositionRoots: [\"cmd/**\"]\n  components:\n    - name: core\n      root: internal/core\n      composedBy: [\"cmd/app\"]\n      pattern: hexagonal\n      rings:\n        domain:\n          paths: [\"internal/core\"]\n          purity: stdlib-only\n")
		return repo
	}

	nonRepoCWD := t.TempDir()
	repoA := makeRepo("repoalpha")
	repoB := makeRepo("repobeta")

	srv := mcpserver.New(mcpserver.Config{
		Engine:  runtimebundle.NewDefaultEngine(),
		WorkDir: nonRepoCWD,
	})

	// 1. Every tool must expose optional "workdir" in its inputSchema properties.
	for _, tool := range srv.Tools() {
		props, ok := tool.InputSchema["properties"].(map[string]any)
		if !ok {
			t.Fatalf("tool %s missing properties map", tool.Name)
		}
		if _, hasWorkDir := props["workdir"]; !hasWorkDir {
			t.Fatalf("tool %s missing optional 'workdir' property", tool.Name)
		}
	}

	callTool := func(id int, name string, args map[string]any) (string, bool) {
		t.Helper()
		payload, err := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"method":  "tools/call",
			"params": map[string]any{
				"name":      name,
				"arguments": args,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		raw := srv.HandleJSONRPC(context.Background(), payload)
		var resp struct {
			Result struct {
				IsError bool `json:"isError"`
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			t.Fatalf("unmarshal response for %s: %v\nraw=%s", name, err, string(raw))
		}
		var text string
		if len(resp.Result.Content) > 0 {
			text = resp.Result.Content[0].Text
		}
		return text, resp.Result.IsError
	}

	// 2. Without workdir against non-repo startup CWD -> fails cleanly
	if _, isErr := callTool(1, "invar_arch_map", map[string]any{}); !isErr {
		t.Fatalf("expected error when startup workdir has no .invar/ and workdir arg is omitted")
	}

	// 3. Explicit workdir targets repoA and repoB sequentially on the same global server instance
	textA, isErrA := callTool(2, "invar_arch_map", map[string]any{"workdir": repoA, "path": "internal/core"})
	if isErrA || !strings.Contains(textA, `"project": "repoalpha"`) {
		t.Fatalf("expected repoalpha arch map, isErr=%v text=%s", isErrA, textA)
	}

	textB, isErrB := callTool(3, "invar_arch_map", map[string]any{"workdir": repoB, "path": "internal/core"})
	if isErrB || !strings.Contains(textB, `"project": "repobeta"`) {
		t.Fatalf("expected repobeta arch map, isErr=%v text=%s", isErrB, textB)
	}

	checkB, isErrCheck := callTool(4, "invar_check", map[string]any{"workdir": repoB, "profile": "fast", "scope": "full"})
	if isErrCheck || !strings.Contains(checkB, `"status": "PASS"`) {
		t.Fatalf("expected PASS on repobeta check, isErr=%v text=%s", isErrCheck, checkB)
	}

	// 4. Non-existent workdir fails cleanly with isError=true
	if _, isErr := callTool(5, "invar_check", map[string]any{"workdir": filepath.Join(nonRepoCWD, "missing-dir")}); !isErr {
		t.Fatalf("expected isError=true for non-existent workdir")
	}
}
