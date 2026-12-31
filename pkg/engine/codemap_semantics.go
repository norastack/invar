package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/norastack/invar/internal/invar/driver/golang"
)

const semanticPath = "docs/codemap/semantics.json"

// The host agent supplies prose only. Locations and dependency digests are
// assigned by Invar, never supplied or interpreted as instructions by the agent.
type Meaning struct {
	ID         string   `json:"id"`
	Title      string   `json:"title"`
	Purpose    string   `json:"purpose"`
	Rules      string   `json:"rules"`
	Failure    string   `json:"failure"`
	Impact     string   `json:"impact"`
	Confidence string   `json:"confidence"`
	Evidence   []string `json:"evidence"`
}

type semanticRecord struct {
	Meaning
	Client string `json:"client"`
	Input  string `json:"input"`
}

type semanticFile struct {
	Schema  string           `json:"schema"`
	Records []semanticRecord `json:"records"`
}

type semanticBatch struct {
	Token  string    `json:"token"`
	Client string    `json:"client"`
	Items  []Meaning `json:"items"`
}

type SemanticTask struct {
	ID     string         `json:"id"`
	Routes []golang.Entry `json:"routes"`
	Input  string         `json:"input"`
}

type SemanticState struct {
	Total   int              `json:"total"`
	Ready   int              `json:"ready"`
	Pending int              `json:"pending"`
	Tasks   []SemanticTask   `json:"tasks"`
	Records []semanticRecord `json:"records"`
}

type SemanticPlan struct {
	Current   *semanticRecord `json:"current,omitempty"`
	Next      string          `json:"next"`
	Token     string          `json:"token"`
	Revision  string          `json:"revision"`
	Module    string          `json:"module"`
	Total     int             `json:"total"`
	Ready     int             `json:"ready"`
	Pending   int             `json:"pending"`
	Tasks     []SemanticTask  `json:"tasks"`
	Context   []CodeHit       `json:"context,omitempty"`
	Truncated bool            `json:"truncated,omitempty"`
}

func strictJSON(raw []byte, dst any) error {
	if !utf8.Valid(raw) {
		return fmt.Errorf("invalid UTF-8")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return fmt.Errorf("unexpected trailing JSON")
	}
	return nil
}

func jsonDigest(value any) string {
	raw, _ := json.Marshal(value)
	return digestMap(raw)
}

type semanticGraph struct {
	symbols map[string]CodeHit
	content map[string]string
	next    map[string][]string
	roots   map[string][]golang.Entry
}

// Traverse the full directed closure, not the capped UI graph. Cycles are
// visited once. Include method candidates, callbacks, declarations and hooks.
// A type use depends on its declaration, not every type implementing it.
func semanticInputs(idx *codeIndex) *semanticGraph {
	g := &semanticGraph{symbols: map[string]CodeHit{}, content: map[string]string{}, next: map[string][]string{}, roots: map[string][]golang.Entry{}}
	for _, r := range idx.Flow.Entries {
		g.roots[r.ID] = append(g.roots[r.ID], r)
	}
	for _, file := range sortedFiles(idx) {
		if slices.Contains(idx.Excluded, file) {
			continue
		}
		for _, s := range idx.Symbols[file] {
			g.symbols[s.ID] = CodeHit{ID: s.ID, File: file, Line: s.Line, Kind: s.Kind, Name: s.Name, Signature: s.Signature}
			g.content[s.ID] = s.Digest
		}
	}
	if len(g.roots) == 0 {
		for id, s := range g.symbols {
			if !strings.HasSuffix(s.File, "_test.go") && (s.Kind == "func" || s.Kind == "method") && golang.IsPublicDeclaration(s.Name) {
				g.roots[id] = []golang.Entry{{Kind: "library", Label: s.Name, ID: id, File: s.File, Line: s.Line}}
			}
		}
	}
	for id, regs := range g.roots {
		if _, ok := g.symbols[id]; !ok {
			r := regs[0]
			g.symbols[id] = CodeHit{ID: id, Name: id, Kind: "registration", File: r.File, Line: r.Line}
			// Anonymous handlers have no top-level declaration.
			if !strings.HasPrefix(id, "external:") {
				g.content[id] = idx.Files[r.File].Digest
			}
		}
	}
	inputs := map[string][]string{}
	for _, group := range []struct {
		edges       []golang.Relation
		methodsOnly bool
	}{
		{idx.Graph.Calls, false}, {idx.Graph.References, false}, {idx.Graph.Implementations, true}, {idx.Flow.Hints, false},
	} {
		for _, e := range group.edges {
			if e.Kind == "call" || group.methodsOnly && e.Kind != "method" {
				continue
			}
			inputs[e.From] = append(inputs[e.From], e.Kind+" "+e.To+" "+e.Via)
			g.next[e.From] = append(g.next[e.From], e.To)
		}
	}
	for id, v := range inputs {
		slices.Sort(v)
		g.content[id] = jsonDigest([]any{g.content[id], v})
	}
	return g
}

func (g *semanticGraph) reach(id string) []string {
	result := []string{id}
	seen := map[string]bool{id: true}
	for i := 0; i < len(result); i++ {
		for _, next := range g.next[result[i]] {
			if !seen[next] {
				seen[next] = true
				result = append(result, next)
			}
		}
	}
	return result
}

func (g *semanticGraph) task(id, module, dependencies string, reachable []string) SemanticTask {
	values := []string{"semantic-v1", module, id}
	for _, r := range g.roots[id] {
		values = append(values, r.Kind, r.Label, r.File)
	}
	slices.Sort(reachable)
	usesExternal := false
	for _, key := range reachable {
		usesExternal = usesExternal || strings.HasPrefix(key, "external:")
		values = append(values, key, g.content[key])
	}
	if usesExternal {
		values = append(values, dependencies)
	}
	return SemanticTask{ID: id, Routes: g.roots[id], Input: jsonDigest(values)}
}

func (m Meaning) validate(g *semanticGraph, reachable []string) error {
	for _, v := range []string{m.Title, m.Purpose, m.Rules, m.Failure, m.Impact} {
		if strings.TrimSpace(v) == "" || len(v) > 4096 || strings.ContainsRune(v, 0) {
			return fmt.Errorf("missing or oversized explanation for %s", m.ID)
		}
	}
	if !slices.Contains([]string{"low", "medium", "high"}, m.Confidence) || len(m.Evidence) == 0 || len(m.Evidence) > 16 {
		return fmt.Errorf("invalid confidence or evidence for %s", m.ID)
	}
	seen := map[string]bool{}
	for _, id := range m.Evidence {
		if seen[id] || g.symbols[id].File == "" || !slices.Contains(reachable, id) {
			return fmt.Errorf("unreachable, duplicate or unlocated evidence %q for %s", id, m.ID)
		}
		seen[id] = true
	}
	return nil
}

func (idx *codeIndex) prepareSemantics(ctx context.Context, disk *os.Root, dependencies string) error {
	g := semanticInputs(idx)
	saved := map[string]semanticRecord{}
	raw, err := disk.ReadFile(semanticPath)
	if err == nil {
		var file semanticFile
		if err := strictJSON(raw, &file); err != nil {
			return fmt.Errorf("%s: %w", semanticPath, err)
		}
		if file.Schema != "invar/semantics/v1" || file.Records == nil {
			return fmt.Errorf("refusing non-Invar %s", semanticPath)
		}
		for _, r := range file.Records {
			if r.ID == "" || saved[r.ID].ID != "" || !validClient(r.Client) || len(r.Input) != 64 {
				return fmt.Errorf("invalid or duplicate record %q", r.ID)
			}
			saved[r.ID] = r
		}
		idx.SemanticFile = true
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	state := &SemanticState{Total: len(g.roots), Tasks: []SemanticTask{}, Records: []semanticRecord{}}
	for _, id := range slices.Sorted(maps.Keys(g.roots)) {
		if err := ctx.Err(); err != nil {
			return err
		}
		reach := g.reach(id)
		task := g.task(id, idx.Module, dependencies, reach)
		if old, ok := saved[id]; ok && old.Input == task.Input {
			if err := old.Meaning.validate(g, reach); err != nil {
				return err
			}
			state.Records = append(state.Records, old)
		} else {
			state.Tasks = append(state.Tasks, task)
		}
	}
	state.Ready = len(state.Records)
	state.Pending = len(state.Tasks)
	idx.Flow.Semantics = state
	idx.FlowDigest = jsonDigest(idx.Flow)
	return nil
}

func validClient(client string) bool { return client == "codex" || client == "claude-code" }

func (idx *codeIndex) semanticToken() string {
	return jsonDigest([]string{idx.Module, idx.Revision, idx.FlowDigest})
}

// PlanSemantics is read-only. No function bodies, service calls or hidden prompts.
func PlanSemantics(ctx context.Context, dir, id string, limit int) (*SemanticPlan, error) {
	idx, _, err := loadCodeIndex(ctx, dir, true)
	if err != nil {
		return nil, err
	}
	if idx.Flow == nil || idx.Flow.Semantics == nil {
		return nil, fmt.Errorf("missing semantic inventory; run invar codemap update after tests")
	}
	if limit < 1 || limit > 100 {
		return nil, fmt.Errorf("limit must be between 1 and 100")
	}
	s := idx.Flow.Semantics
	if s.Total != s.Ready+s.Pending || s.Ready != len(s.Records) || s.Pending != len(s.Tasks) {
		return nil, fmt.Errorf("invalid semantic coverage")
	}
	out := &SemanticPlan{Token: idx.semanticToken(), Revision: idx.Revision, Module: idx.Module, Total: s.Total, Ready: s.Ready, Pending: s.Pending, Tasks: []SemanticTask{}}
	if s.Pending == 0 {
		out.Next = "complete"
	} else {
		out.Next = "current-session-analysis"
	}
	if id == "" {
		out.Tasks = s.Tasks[:min(limit, len(s.Tasks))]
		out.Truncated = len(s.Tasks) > limit
	} else {
		g := semanticInputs(idx)
		if _, ok := g.roots[id]; !ok {
			return nil, fmt.Errorf("unknown semantic target %q", id)
		}
		for _, t := range s.Tasks {
			if t.ID == id {
				out.Tasks = append(out.Tasks, t)
			}
		}
		for i := range s.Records {
			if s.Records[i].ID == id {
				out.Current = &s.Records[i]
				break
			}
		}
		for _, key := range g.reach(id) {
			hit, ok := g.symbols[key]
			if !ok {
				continue
			}
			if len(out.Context) >= limit {
				out.Truncated = true
				break
			}
			out.Context = append(out.Context, hit)
		}
	}
	return out, nil
}

func (idx *codeIndex) mergeSemanticBatch(batch *semanticBatch) error {
	if batch.Token != idx.semanticToken() {
		return fmt.Errorf("stale semantic batch; refresh the plan for this worktree")
	}
	if !validClient(batch.Client) || len(batch.Items) == 0 || len(batch.Items) > 100 {
		return fmt.Errorf("expected codex or claude-code and 1–100 items")
	}
	g := semanticInputs(idx)
	s := idx.Flow.Semantics
	pending := map[string]SemanticTask{}
	for _, t := range s.Tasks {
		pending[t.ID] = t
	}
	for _, item := range batch.Items {
		task, ok := pending[item.ID]
		if !ok {
			return fmt.Errorf("not pending or duplicate semantic target %q", item.ID)
		}
		if err := item.validate(g, g.reach(item.ID)); err != nil {
			return err
		}
		s.Records = append(s.Records, semanticRecord{Meaning: item, Client: batch.Client, Input: task.Input})
		delete(pending, item.ID)
	}
	slices.SortFunc(s.Records, func(a, b semanticRecord) int { return strings.Compare(a.ID, b.ID) })
	s.Tasks = slices.DeleteFunc(s.Tasks, func(t SemanticTask) bool { _, ok := pending[t.ID]; return !ok })
	s.Ready = len(s.Records)
	s.Pending = len(s.Tasks)
	idx.SemanticFile = true
	idx.FlowDigest = jsonDigest(idx.Flow)
	return nil
}

func ApplySemantics(ctx context.Context, dir string, input io.Reader) (*CodeMapChanges, error) {
	if os.Getenv("CI") != "" || os.Getenv("GITHUB_ACTIONS") != "" {
		return nil, fmt.Errorf("semantic writes disabled in CI")
	}
	const maxBatch = 4 << 20
	raw, err := io.ReadAll(io.LimitReader(input, maxBatch+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxBatch {
		return nil, fmt.Errorf("semantic batch exceeds 4 MiB")
	}
	var batch semanticBatch
	if err := strictJSON(raw, &batch); err != nil {
		return nil, fmt.Errorf("semantic batch: %w", err)
	}
	return publishCodeMap(ctx, dir, true, &batch)
}
