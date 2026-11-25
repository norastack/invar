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

	"github.com/LiangNing7/invar/internal/invar/mcpserver"
	"github.com/LiangNing7/invar/internal/invar/runtimebundle"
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
	}, "\n") + "\n"

	var out bytes.Buffer
	if err := srv.ServeStdio(context.Background(), strings.NewReader(requests), &out); err != nil {
		t.Fatalf("ServeStdio failed: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 JSON-RPC responses (notification skipped), got %d:\n%s", len(lines), out.String())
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
