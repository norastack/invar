package engine

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/norastack/invar/internal/invar/driver/golang"
)

// RelationQuery bounds a traversal from exact, case-sensitive symbol names.
type RelationQuery struct {
	Relation  string
	Direction string
	Depth     int
}

type RelationHit struct {
	golang.Relation
	Category string `json:"relation"`
	Depth    int    `json:"depth"`
}

// Keep the original orientation of every edge, even for callers. In "both"
// mode traverse independently, so a shared callee never joins two callers.
func (r *CodeMapResult) walk(index *codeIndex, name string, limit int, q RelationQuery) error {
	if name == "" {
		return fmt.Errorf("provide a symbol or a qualified directory::Receiver.Method")
	}
	if q.Direction == "" {
		q.Direction = "both"
	}
	if q.Relation == "" {
		q.Relation = "all"
	}
	if q.Depth == 0 {
		q.Depth = 1
	}
	if q.Depth < 1 || q.Depth > 5 || !slices.Contains([]string{"in", "out", "both"}, q.Direction) || !slices.Contains([]string{"calls", "references", "implementations", "all", "flow"}, q.Relation) {
		return fmt.Errorf("invalid relation, direction or depth (1–5)")
	}
	roots := map[string]bool{}
	resolve := func(id string) {
		_, short, ok := strings.Cut(id, "::")
		if id == name || ok && (short == name || strings.HasSuffix(short, "."+name)) {
			roots[id] = true
		}
	}
	for _, decls := range index.Symbols {
		for _, d := range decls {
			resolve(d.ID)
		}
	}
	impl, contracts := map[string][]string{}, map[string][]string{}
	for _, e := range index.Graph.Implementations {
		resolve(e.To)
		if e.Kind == "method" {
			if !slices.Contains(impl[e.From], e.To) {
				impl[e.From] = append(impl[e.From], e.To)
				contracts[e.To] = append(contracts[e.To], e.From)
			}
		}
	}
	type arc struct {
		golang.Relation
		category string
	}
	out, in := map[string][]arc{}, map[string][]arc{}
	add := func(e arc) {
		out[e.From] = append(out[e.From], e)
		in[e.To] = append(in[e.To], e)
		resolve(e.From)
		resolve(e.To)
	}
	groups := []struct {
		key   string
		edges []golang.Relation
	}{
		{"calls", index.Graph.Calls}, {"references", index.Graph.References}, {"implementations", index.Graph.Implementations},
	}
	if q.Relation == "flow" {
		if index.Flow == nil {
			return fmt.Errorf("snapshot predates graph discovery; update after tests")
		}
		groups = append(groups, struct {
			key   string
			edges []golang.Relation
		}{"flow", index.Flow.Hints})
	}
	for _, group := range groups {
		if q.Relation != "flow" && q.Relation != "all" && q.Relation != group.key {
			continue
		}
		for _, e := range group.edges {
			// A call is also a reference. Keep it once in the combined view, exactly as in the HTML.
			if q.Relation == "flow" && group.key == "references" && e.Kind != "function-value" {
				continue
			}
			if q.Relation == "all" && group.key == "references" && e.Kind == "call" {
				continue
			}
			add(arc{e, group.key})
		}
	}
	r.Roots = slices.Sorted(maps.Keys(roots))
	// Relationship queries use exact IDs, never case-insensitive substring
	// matches. In particular PostBiz.Create and postBiz.Create are distinct.
	r.Hits = []CodeHit{}
	for _, file := range slices.Sorted(maps.Keys(index.Symbols)) {
		for _, d := range index.Symbols[file] {
			if !roots[d.ID] {
				continue
			}
			r.Total++
			if len(r.Hits) < limit {
				r.Hits = append(r.Hits, CodeHit{ID: d.ID, File: file, Line: d.Line, Kind: d.Kind, Name: d.Name, Signature: d.Signature, Features: index.Files[file].Features})
			}
		}
	}
	r.Relations = []RelationHit{}
	seen := map[arc]bool{}
	type step struct {
		id      string
		reverse bool
		depth   int
	}
	var queue []step
	for _, root := range r.Roots {
		if q.Direction != "in" {
			queue = append(queue, step{root, false, 1})
		}
		if q.Direction != "out" {
			queue = append(queue, step{root, true, 1})
		}
	}
	visited := map[step]bool{}
	for len(queue) > 0 {
		s := queue[0]
		queue = queue[1:]
		key := step{s.id, s.reverse, 0}
		if visited[key] {
			continue
		}
		visited[key] = true
		// Expand candidates only for a symbol the bounded traversal reaches.
		visit := func(e arc) bool {
			if !seen[e] {
				if len(r.Relations) >= limit {
					r.Truncated = true
					return false
				}
				r.Relations = append(r.Relations, RelationHit{e.Relation, e.category, s.depth})
				seen[e] = true
			}
			if s.depth < q.Depth {
				next := e.To
				if s.reverse {
					next = e.From
				}
				queue = append(queue, step{next, s.reverse, s.depth + 1})
			}
			return true
		}
		candidate := func(e arc, target string) arc {
			e.To, e.Via, e.Kind = target, e.To, "possible-"+e.Kind
			return e
		}
		if s.reverse {
			for _, e := range in[s.id] {
				if !visit(e) {
					return nil
				}
			}
			if q.Relation == "flow" {
				continue
			}
			for _, method := range contracts[s.id] {
				for _, e := range in[method] {
					if e.category != "implementations" && !visit(candidate(e, s.id)) {
						return nil
					}
				}
			}
		} else {
			for _, e := range out[s.id] {
				if !visit(e) {
					return nil
				}
				if e.category == "implementations" || q.Relation == "flow" {
					continue
				}
				for _, target := range impl[e.To] {
					if !visit(candidate(e, target)) {
						return nil
					}
				}
			}
		}
	}
	return nil
}
