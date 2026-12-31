// Package mcpserver implements a pure-stdlib Model Context Protocol (MCP) JSON-RPC 2.0
// server supporting stdio, streamable-http, and sse transports with optional Bearer
// authentication and a deterministically sorted governance registry.
package mcpserver

import (
	"bufio"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/norastack/invar/internal/invar/blueprint"
	cmdrules "github.com/norastack/invar/internal/invar/cmd/rules"
	cmdutil "github.com/norastack/invar/internal/invar/cmd/util"

	"github.com/norastack/invar/internal/invar/convention/card"
	"github.com/norastack/invar/internal/invar/convention/check"
	"github.com/norastack/invar/internal/invar/feature"
	"github.com/norastack/invar/internal/invar/pack"
	"github.com/norastack/invar/internal/invar/version"
	"github.com/norastack/invar/internal/invar/workspace"
	"github.com/norastack/invar/pkg/engine"
)

const ProtocolVersion = "2024-11-05"

// ToolSpec defines one MCP tool and its handler.
type ToolSpec struct {
	Name        string                                                      `json:"name"`
	Description string                                                      `json:"description"`
	InputSchema map[string]any                                              `json:"inputSchema"`
	Handler     func(ctx context.Context, args map[string]any) (any, error) `json:"-"`
}

// Server serves the Invar MCP JSON-RPC 2.0 protocol over stdio or HTTP.
type Server struct {
	eng         *engine.Engine
	workDir     string
	bearerToken string
	tools       []ToolSpec
	toolsByName map[string]ToolSpec

	sseMu      sync.Mutex
	sseClients map[string]chan []byte
}

// Config configures a new MCP Server.
type Config struct {
	Engine      *engine.Engine
	WorkDir     string
	BearerToken string
}

// New constructs a Server with deterministically sorted tools.
func New(cfg Config) *Server {
	s := &Server{
		eng:         cfg.Engine,
		workDir:     cfg.WorkDir,
		bearerToken: cfg.BearerToken,
		toolsByName: make(map[string]ToolSpec),
		sseClients:  make(map[string]chan []byte),
	}
	s.registerBuiltinTools()
	return s
}

// Tools returns the sorted list of registered tools.
func (s *Server) Tools() []ToolSpec {
	return append([]ToolSpec(nil), s.tools...)
}

func (s *Server) register(t ToolSpec) {
	s.toolsByName[t.Name] = t
}

func (s *Server) finalizeRegistry() {
	names := make([]string, 0, len(s.toolsByName))
	for n := range s.toolsByName {
		names = append(names, n)
	}
	sort.Strings(names)
	s.tools = make([]ToolSpec, 0, len(names))
	for _, n := range names {
		s.tools = append(s.tools, s.toolsByName[n])
	}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// ServeStdio serves newline-delimited JSON-RPC 2.0 requests from in to out.
func (s *Server) ServeStdio(ctx context.Context, in io.Reader, out io.Writer) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 64*1024), 8*1024*1024)
	var writeMu sync.Mutex

	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		respBytes := s.HandleJSONRPC(ctx, []byte(line))
		if len(respBytes) == 0 {
			continue // Notification requires no response
		}
		writeMu.Lock()
		_, err := out.Write(append(respBytes, '\n'))
		writeMu.Unlock()
		if err != nil {
			return err
		}
	}
	return scanner.Err()
}

// HTTPHandler returns an http.Handler supporting both Streamable HTTP (`POST /mcp` or `/`)
// and SSE (`GET /sse` + `POST /message`) with optional Bearer token authentication.
func (s *Server) HTTPHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("/mcp", s.authMiddleware(s.handleStreamableHTTP))
	mux.HandleFunc("/sse", s.authMiddleware(s.handleSSE))
	mux.HandleFunc("/message", s.authMiddleware(s.handleSSEMessage))
	mux.HandleFunc("/", s.authMiddleware(s.handleStreamableHTTP))
	return mux
}

func (s *Server) authMiddleware(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.bearerToken != "" {
			got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if subtle.ConstantTimeCompare([]byte(got), []byte(s.bearerToken)) != 1 {
				http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
				return
			}
		}
		next(w, r)
	}
}

func (s *Server) handleStreamableHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 8*1024*1024))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	resp := s.HandleJSONRPC(r.Context(), body)
	if len(resp) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(resp)
}

func (s *Server) handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	sessionID := fmt.Sprintf("sess_%d", r.Context().Value(http.LocalAddrContextKey))
	ch := make(chan []byte, 32)
	s.sseMu.Lock()
	s.sseClients[sessionID] = ch
	s.sseMu.Unlock()
	defer func() {
		s.sseMu.Lock()
		delete(s.sseClients, sessionID)
		s.sseMu.Unlock()
	}()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	fmt.Fprintf(w, "event: endpoint\ndata: /message?sessionId=%s\n\n", sessionID)
	flusher.Flush()

	for {
		select {
		case <-r.Context().Done():
			return
		case msg := <-ch:
			fmt.Fprintf(w, "event: message\ndata: %s\n\n", string(msg))
			flusher.Flush()
		}
	}
}

func (s *Server) handleSSEMessage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 8*1024*1024))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	resp := s.HandleJSONRPC(r.Context(), body)
	sessionID := r.URL.Query().Get("sessionId")
	if len(resp) > 0 && sessionID != "" {
		s.sseMu.Lock()
		ch := s.sseClients[sessionID]
		s.sseMu.Unlock()
		if ch != nil {
			select {
			case ch <- resp:
			default:
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	if len(resp) > 0 {
		_, _ = w.Write(resp)
	}
}

// HandleJSONRPC processes a single raw JSON-RPC 2.0 request and returns marshaled JSON response (or nil for notifications).
func (s *Server) HandleJSONRPC(ctx context.Context, raw []byte) []byte {
	var req rpcRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		b, _ := json.Marshal(rpcResponse{
			JSONRPC: "2.0",
			ID:      json.RawMessage("null"),
			Error:   &rpcError{Code: -32700, Message: "parse error: " + err.Error()},
		})
		return b
	}

	// JSON-RPC notifications have no "id"
	if len(req.ID) == 0 {
		return nil
	}

	reply := func(res any, rpcErr *rpcError) []byte {
		b, _ := json.Marshal(rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  res,
			Error:   rpcErr,
		})
		return b
	}

	switch req.Method {
	case "initialize":
		return reply(map[string]any{
			"protocolVersion": ProtocolVersion,
			"capabilities": map[string]any{
				"tools": map[string]any{"listChanged": false},
			},
			"serverInfo": map[string]any{
				"name":    "invar",
				"version": version.String(),
			},
		}, nil)

	case "ping":
		return reply(map[string]any{}, nil)

	case "tools/list":
		return reply(map[string]any{"tools": s.tools}, nil)

	case "tools/call":
		var callParams struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &callParams); err != nil {
			return reply(nil, &rpcError{Code: -32602, Message: "invalid tools/call params: " + err.Error()})
		}
		tool, ok := s.toolsByName[callParams.Name]
		if !ok {
			return reply(nil, &rpcError{Code: -32602, Message: fmt.Sprintf("unknown tool %q", callParams.Name)})
		}
		if callParams.Arguments == nil {
			callParams.Arguments = map[string]any{}
		}
		payload, toolErr := tool.Handler(ctx, callParams.Arguments)
		if toolErr != nil {
			return reply(map[string]any{
				"isError": true,
				"content": []any{map[string]any{"type": "text", "text": toolErr.Error()}},
			}, nil)
		}
		var text string
		switch v := payload.(type) {
		case string:
			text = v
		default:
			pretty, _ := json.MarshalIndent(v, "", "  ")
			text = string(pretty)
		}
		return reply(map[string]any{
			"isError": false,
			"content": []any{map[string]any{"type": "text", "text": text}},
		}, nil)

	default:
		return reply(nil, &rpcError{Code: -32601, Message: fmt.Sprintf("method %q not found", req.Method)})
	}
}

func (s *Server) resolveWorkDir(args map[string]any) (string, error) {
	raw, _ := args["workdir"].(string)
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return s.workDir, nil
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return "", fmt.Errorf("resolve workdir %q: %w", trimmed, err)
	}
	st, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("stat workdir %q: %w", abs, err)
	}
	if !st.IsDir() {
		return "", fmt.Errorf("workdir %q is not a directory", abs)
	}
	return abs, nil
}

func (s *Server) registerBuiltinTools() {
	// 1. invar_arch_map
	s.register(ToolSpec{
		Name:        "invar_arch_map",
		Description: "Read repository component/ring boundaries, allowed external dependencies, bound PatternPacks, and auto-triggered ConventionCards for a target path before writing code (T0).",
		InputSchema: objectSchema(map[string]any{
			"path": stringProp("Optional relative directory or file path being edited (e.g. 'internal/channel/adapter/feishu')"),
		}, nil),
		Handler: func(ctx context.Context, args map[string]any) (any, error) {
			workDir, err := s.resolveWorkDir(args)
			if err != nil {
				return nil, err
			}
			targetPath, _ := args["path"].(string)
			wsInfo, err := workspace.Discover(ctx, workDir, "")
			if err != nil {
				return nil, err
			}
			bundle, _, err := s.eng.LoadBundle(ctx, wsInfo.RootDir, "")
			if err != nil {
				return nil, err
			}

			var paths []string
			if targetPath != "" {
				norm := strings.TrimSuffix(filepath.ToSlash(targetPath), "/")
				paths = []string{norm, norm + "/placeholder.go"}
			}
			var imports []string
			if pg, _, _, gErr := s.eng.BuildFullGraph(ctx, wsInfo.RootDir); gErr == nil && targetPath != "" {
				norm := strings.TrimSuffix(filepath.ToSlash(targetPath), "/")
				for _, e := range pg.Edges {
					if e.FromRelDir == norm || e.File == norm || strings.HasPrefix(e.FromRelDir, norm+"/") {
						imports = append(imports, e.ToTarget)
					}
				}
			}

			triggered := card.MatchCards(bundle.Cards, paths, imports)
			var matchedComponent any
			if targetPath != "" {
				norm := strings.TrimSuffix(filepath.ToSlash(targetPath), "/")
				for _, comp := range bundle.Architecture.Spec.Components {
					if norm == comp.Root || strings.HasPrefix(norm, comp.Root+"/") || check.MatchGlob(comp.Root, norm) {
						matchedComponent = comp
						break
					}
				}
			}

			return map[string]any{
				"project":                  bundle.Config.Metadata.Project,
				"architectureDigest":       bundle.ArchitectureDigest,
				"targetPath":               targetPath,
				"matchedComponent":         matchedComponent,
				"globalInvariants":         bundle.Architecture.Spec.GlobalInvariants,
				"externalDependencies":     bundle.Architecture.Spec.ExternalDependencies,
				"archetypeBindings":        bundle.Architecture.Spec.ArchetypeBindings,
				"components":               bundle.Architecture.Spec.Components,
				"triggeredConventionCards": triggered,
			}, nil
		},
	})

	// 2. invar_convention
	s.register(ToolSpec{
		Name:        "invar_convention",
		Description: "Read coding ConventionCards ('overview' to list all cards, a card name like 'go/error-and-context', or pass 'playbook' to expand an on-demand deep-dive architectural Playbook). Replaces fragmented per-topic skills.",
		InputSchema: objectSchema(map[string]any{
			"topic":    stringProp("Card name (e.g. 'overview', 'go/error-and-context', 'go/concurrency-and-safety')"),
			"playbook": stringProp("Optional playbook ID from the card's playbooks index for on-demand deep dive"),
		}, nil),
		Handler: func(ctx context.Context, args map[string]any) (any, error) {
			workDir, err := s.resolveWorkDir(args)
			if err != nil {
				return nil, err
			}
			topic, _ := args["topic"].(string)
			playbookID, _ := args["playbook"].(string)
			if topic == "" {
				topic = "overview"
			}
			c, err := s.eng.Browse(ctx, workDir)
			if err != nil {
				return nil, err
			}
			cards := c.Cards
			if topic == "overview" {
				return card.RenderOverview(cards), nil
			}
			for _, c := range cards {
				if strings.EqualFold(c.Metadata.Name, topic) {
					if strings.TrimSpace(playbookID) != "" {
						return card.RenderPlaybook(c, playbookID)
					}
					return card.RenderCard(c), nil
				}
			}
			return nil, fmt.Errorf("unknown convention topic %q (pass topic='overview' to list available cards)", topic)
		},
	})

	// 3. invar_pattern_explain
	s.register(ToolSpec{
		Name:        "invar_pattern_explain",
		Description: "Inspect a PatternPack's decisionContract, variants, actions, scaffold parameters, editableSlots, protectedPlumbing, and reference index before generating files, or pass 'section' to read a deep reference playbook.",
		InputSchema: objectSchema(map[string]any{
			"pack":    stringProp("PatternPack name (e.g. 'k8s/apiserver-group', 'k8s/native-crd-group', 'hexagonal/adapter')"),
			"section": stringProp("Optional reference ID from spec.references to read its full Markdown body"),
		}, []string{"pack"}),
		Handler: func(_ context.Context, args map[string]any) (any, error) {
			workDir, err := s.resolveWorkDir(args)
			if err != nil {
				return nil, err
			}
			packName, _ := args["pack"].(string)
			section, _ := args["section"].(string)
			_, catalog, err := pack.ResolveCatalog(workDir)
			if err != nil {
				return nil, err
			}
			entry, ok := catalog[packName]
			if !ok {
				return nil, fmt.Errorf("unknown PatternPack %q", packName)
			}
			if strings.TrimSpace(section) != "" {
				body, exists := entry.Pack.References[section]
				if !exists {
					var avail []string
					for _, ref := range entry.Pack.Spec.References {
						avail = append(avail, ref.ID)
					}
					return nil, fmt.Errorf("unknown reference section %q on pack %q (available: %s)", section, packName, strings.Join(avail, ", "))
				}
				return body, nil
			}
			return map[string]any{
				"name":     entry.Name,
				"tier":     entry.Tier,
				"origin":   entry.Pack.Origin,
				"metadata": entry.Pack.Metadata,
				"spec":     entry.Pack.Spec,
				"card":     entry.Pack.CardBody,
			}, nil
		},
	})

	// 4. invar_new
	s.register(ToolSpec{
		Name:        "invar_new",
		Description: "Deterministically scaffold a PatternPack (with optional variant and lifecycle action), apply idempotent marker-anchored wiringPatches, and return patchedFiles, editableSlots, and wiringChecklist.",
		InputSchema: objectSchema(map[string]any{
			"expectPlan": stringProp("Require matching preview plan digest"),
			"pack":       stringProp("PatternPack name (e.g. 'k8s/native-crd-group', 'k8s/controller', 'hexagonal/adapter')"),
			"variant":    stringProp("Optional PatternPack variant selected from decisionContract / spec.scaffold.variants"),
			"action":     stringProp("Optional lifecycle action selected from spec.scaffold.actions (e.g. 'bootstrap-group', 'add-kind')"),
			"params":     map[string]any{"type": "object", "description": "Key-value template parameters (e.g. {\"group\":\"sandbox\",\"kind\":\"WarmPool\"})"},
			"dryRun":     map[string]any{"type": "boolean", "description": "Preview without writing files"},
			"force":      map[string]any{"type": "boolean", "description": "Overwrite existing slot files"},
		}, []string{"pack"}),
		Handler: func(_ context.Context, args map[string]any) (any, error) {
			workDir, err := s.resolveWorkDir(args)
			if err != nil {
				return nil, err
			}
			packName, _ := args["pack"].(string)
			variant, _ := args["variant"].(string)
			action, _ := args["action"].(string)
			params, _ := args["params"].(map[string]any)
			dryRun, _ := args["dryRun"].(bool)
			force, _ := args["force"].(bool)
			expected, _ := args["expectPlan"].(string)
			return pack.ScaffoldWithOptions(workDir, packName, pack.ScaffoldOptions{
				ExpectedPlan: expected,
				Variant:      variant,
				Action:       action,
				Params:       params,
				Force:        force,
				DryRun:       dryRun,
			})
		},
	})

	// 5. invar_feature_map
	s.register(ToolSpec{
		Name:        "invar_feature_map",
		Description: "List repository FeatureMap entries and compute affected features/verifiers from current workspace changes.",
		InputSchema: objectSchema(map[string]any{
			"baseRef": stringProp("Optional Git base ref for diff blast-radius calculation"),
		}, nil),
		Handler: func(ctx context.Context, args map[string]any) (any, error) {
			workDir, err := s.resolveWorkDir(args)
			if err != nil {
				return nil, err
			}
			baseRef, _ := args["baseRef"].(string)
			pg, bundle, _, err := s.eng.BuildFullGraph(ctx, workDir)
			if err != nil {
				return nil, err
			}
			wsInfo, err := workspace.Discover(ctx, workDir, baseRef)
			if err != nil {
				return nil, err
			}
			affected := feature.AnalyzeAffected(bundle, pg, wsInfo.ChangedFiles, false)
			var all []any
			if bundle.Features != nil {
				for _, f := range bundle.Features.Spec.Features {
					all = append(all, f)
				}
			}
			return map[string]any{
				"changedFiles":     wsInfo.ChangedFiles,
				"affectedFeatures": affected,
				"allFeatures":      all,
			}, nil
		},
	})

	// 6. invar_rules_explain
	s.register(ToolSpec{
		Name:        "invar_rules_explain",
		Description: "Explain a diagnostic rule ID with root-cause rationale, remediation steps, and code examples.",
		InputSchema: objectSchema(map[string]any{
			"ruleId": stringProp("Rule identifier (e.g. 'INV-ARCH-ORPHAN', 'INV-ARCH-PURE', 'GO-ERR-001')"),
		}, []string{"ruleId"}),
		Handler: func(ctx context.Context, args map[string]any) (any, error) {
			workDir, err := s.resolveWorkDir(args)
			if err != nil {
				return nil, err
			}
			ruleID, _ := args["ruleId"].(string)
			fac := cmdutil.NewFactory(s.eng, workDir)
			rules, err := cmdrules.CollectAllRules(fac)
			if err != nil {
				return nil, err
			}
			for _, r := range rules {
				if strings.EqualFold(r.ID, ruleID) {
					return r, nil
				}
			}
			return nil, fmt.Errorf("unknown rule ID %q", ruleID)
		},
	})

	// 7. invar_check
	s.register(ToolSpec{
		Name:        "invar_check",
		Description: "Run deterministic static invariants ('edit' per-file check or 'fast' full-graph check including ownership, hexagonal rings, and reachability).",
		InputSchema: objectSchema(map[string]any{
			"trustedPolicyRef": stringProp("Trusted Git revision for governance, dependencies and verification commands"),
			"profile":          stringProp("Check profile: 'edit' or 'fast' (default 'fast')"),
			"scope":            stringProp("Evaluation scope: 'full' or 'diff' (default 'full')"),
			"file":             stringProp("Optional single file path when profile='edit'"),
		}, nil),
		Handler: func(ctx context.Context, args map[string]any) (any, error) {
			workDir, err := s.resolveWorkDir(args)
			if err != nil {
				return nil, err
			}
			profile, _ := args["profile"].(string)
			scope, _ := args["scope"].(string)
			file, _ := args["file"].(string)
			var files []string
			if file != "" {
				files = []string{file}
			}
			trusted, provided := args["trustedPolicyRef"]
			ref, _ := trusted.(string)
			if provided && strings.TrimSpace(ref) == "" {
				return nil, fmt.Errorf("trustedPolicyRef must be a nonempty Git revision")
			}
			return s.eng.Check(ctx, engine.CheckRequest{
				TrustedPolicyRef: ref,
				WorkspaceDir:     workDir,
				Profile:          profile,
				Scope:            scope,
				TargetFiles:      files,
			}), nil
		},
	})

	// 8. invar_verify
	s.register(ToolSpec{
		Name:        "invar_verify",
		Description: "Execute T3 completion verification (static invariants + codegen drift check + affected builds/tests/features) and seal cryptographic evidenceDigest.",
		InputSchema: objectSchema(map[string]any{
			"trustedPolicyRef": stringProp("Trusted Git revision for governance, dependencies and verification commands"),
			"profile":          stringProp("Verification profile: 'task' or 'ci' (default 'task')"),
			"scope":            stringProp("Evaluation scope: 'diff' or 'full' (default 'diff')"),
			"baseRef":          stringProp("Optional Git base ref"),
		}, nil),
		Handler: func(ctx context.Context, args map[string]any) (any, error) {
			workDir, err := s.resolveWorkDir(args)
			if err != nil {
				return nil, err
			}
			profile, _ := args["profile"].(string)
			if profile == "" {
				profile = "task"
			}
			scope, _ := args["scope"].(string)
			if scope == "" {
				scope = "diff"
			}
			baseRef, _ := args["baseRef"].(string)
			trusted, provided := args["trustedPolicyRef"]
			ref, _ := trusted.(string)
			if provided && strings.TrimSpace(ref) == "" {
				return nil, fmt.Errorf("trustedPolicyRef must be a nonempty Git revision")
			}
			return s.eng.Check(ctx, engine.CheckRequest{
				TrustedPolicyRef: ref,
				WorkspaceDir:     workDir,
				Profile:          profile,
				Scope:            scope,
				BaseRef:          baseRef,
				RunVerifiers:     true,
			}), nil
		},
	})

	// 9. invar_arch_diff
	s.register(ToolSpec{
		Name:        "invar_arch_diff",
		Description: "Generate a structured architectural contract diff summary against baseRef for human/Feishu CODEOWNERS review.",
		InputSchema: objectSchema(map[string]any{
			"baseRef": stringProp("Base Git reference (defaults to 'HEAD')"),
		}, nil),
		Handler: func(ctx context.Context, args map[string]any) (any, error) {
			workDir, err := s.resolveWorkDir(args)
			if err != nil {
				return nil, err
			}
			baseRef, _ := args["baseRef"].(string)
			if baseRef == "" {
				baseRef = "HEAD"
			}
			return s.eng.ArchDiff(ctx, workDir, baseRef)
		},
	})

	// 10. invar_blueprint_apply
	s.register(ToolSpec{
		Name:        "invar_blueprint_apply",
		Description: "Bootstrap or extend a multi-service workspace from .invar/blueprint.yaml (8 backend archetypes + Makefile/Dockerfile/deployment manifests) while automatically synchronizing .invar/architecture.yaml.",
		InputSchema: objectSchema(map[string]any{
			"config": stringProp("Relative path to blueprint YAML (defaults to '.invar/blueprint.yaml')"),
			"dryRun": map[string]any{"type": "boolean", "description": "Preview generated files without writing to disk"},
		}, nil),
		Handler: func(_ context.Context, args map[string]any) (any, error) {
			workDir, err := s.resolveWorkDir(args)
			if err != nil {
				return nil, err
			}
			cfgPath, _ := args["config"].(string)
			dryRun, _ := args["dryRun"].(bool)
			return blueprint.Apply(workDir, cfgPath, false, dryRun)
		},
	})

	s.registerCodeMap()
	s.finalizeRegistry()
}

func objectSchema(props map[string]any, required []string) map[string]any {
	merged := make(map[string]any, len(props)+1)
	for k, v := range props {
		merged[k] = v
	}
	if _, exists := merged["workdir"]; !exists {
		merged["workdir"] = stringProp("Optional target repository root directory (defaults to MCP server startup working directory)")
	}
	s := map[string]any{
		"type":       "object",
		"properties": merged,
	}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func stringProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}
