package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/norastack/invar/pkg/engine"
)

func (s *Server) registerCodeMap() {
	s.register(ToolSpec{Name: "invar_code_semantics", Description: "Read pending business analysis work for this session. Optional exact id returns reachable evidence locations. Never writes or invokes a model.",
		InputSchema: objectSchema(map[string]any{"id": stringProp("Exact entry ID for evidence lookup"), "limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 100}}, nil),
		Handler: func(ctx context.Context, args map[string]any) (any, error) {
			dir, err := s.resolveWorkDir(args)
			if err != nil {
				return nil, err
			}
			id, ok := args["id"].(string)
			if _, provided := args["id"]; provided && !ok {
				return nil, fmt.Errorf("id must be a string")
			}
			limit := 12
			if raw, ok := args["limit"]; ok {
				v, ok := raw.(float64)
				if !ok || v != float64(int(v)) || v < 1 || v > 100 {
					return nil, fmt.Errorf("invalid limit")
				}
				limit = int(v)
			}
			return engine.PlanSemantics(ctx, dir, id, limit)
		}})
	s.register(ToolSpec{Name: "invar_code_entries", Description: "Discover Go entry points from the saved Code Map. Use IDs with invar_code_map. No live scanning.",
		InputSchema: objectSchema(map[string]any{"query": stringProp("Optional substring in label, kind or qualified ID")}, nil),
		Handler: func(ctx context.Context, args map[string]any) (any, error) {
			dir, err := s.resolveWorkDir(args)
			if err != nil {
				return nil, err
			}
			g, err := engine.ExportCallGraph(ctx, dir, "")
			if err != nil {
				return nil, err
			}
			query, valid := args["query"].(string)
			if _, exists := args["query"]; exists && !valid {
				return nil, fmt.Errorf("expected a string query")
			}
			list := g.Entries[:0]
			for _, r := range g.Entries {
				if strings.Contains(strings.ToLower(r.Kind+" "+r.Label+" "+r.ID), strings.ToLower(query)) {
					list = append(list, r)
				}
			}
			total := len(list)
			if total > 100 {
				list = list[:100]
			}
			return map[string]any{"revision": g.Revision, "entries": list, "total": total, "truncated": total > len(list)}, nil
		}})
	s.register(ToolSpec{
		Name:        "invar_code_map",
		Description: "Read the last published Code Map snapshot: Go symbols, file locations, feature IDs, package importers and forward/reverse call, reference or implementation paths. Query by dir::Receiver.Method to disambiguate. Check the current diff for newer code. Never refreshes or writes.",
		InputSchema: objectSchema(map[string]any{
			"query":     stringProp("Search by name, path or feature. Relationship queries require an exact, case-sensitive symbol or directory::Receiver.Method."),
			"relation":  map[string]any{"type": "string", "enum": []string{"calls", "references", "implementations", "all", "flow"}},
			"direction": map[string]any{"type": "string", "enum": []string{"in", "out", "both"}},
			"depth":     map[string]any{"type": "integer", "minimum": 1, "maximum": 5},
			"limit":     map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
		}, nil),
		Handler: func(ctx context.Context, args map[string]any) (any, error) {
			dir, err := s.resolveWorkDir(args)
			if err != nil {
				return nil, err
			}
			query, ok := args["query"].(string)
			if _, provided := args["query"]; provided && !ok {
				return nil, fmt.Errorf("expected a string query")
			}
			limit := 15
			if raw, ok := args["limit"]; ok {
				value, ok := raw.(float64)
				if !ok || value < 1 || value > 100 || value != float64(int(value)) {
					return nil, fmt.Errorf("limit must be an integer between 1 and 100")
				}
				limit = int(value)
			}
			var opt engine.RelationQuery
			for name, dest := range map[string]*string{"relation": &opt.Relation, "direction": &opt.Direction} {
				if raw, ok := args[name]; ok {
					value, ok := raw.(string)
					if !ok || value == "" {
						return nil, fmt.Errorf("expected non-empty %s", name)
					}
					*dest = value
				}
			}
			if raw, ok := args["depth"]; ok {
				v, ok := raw.(float64)
				if !ok || v < 1 || v > 5 || v != float64(int(v)) {
					return nil, fmt.Errorf("expected integer depth 1–5")
				}
				opt.Depth = int(v)
			}
			return engine.QueryCodeMap(ctx, dir, query, limit, opt)
		},
	})
}
