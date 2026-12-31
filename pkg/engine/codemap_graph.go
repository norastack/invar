package engine

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/norastack/invar/internal/invar/driver/golang"
)

// GraphMetadata is additive to v3. Existing maps remain searchable until the
// next explicit update. Do not reconstruct missing metadata on a read.
type GraphMetadata struct {
	Semantics *SemanticState    `json:"semantics,omitempty"`
	Entries   []golang.Entry    `json:"entries"`
	Hints     []golang.Relation `json:"hints,omitempty"`
	Scope     []string          `json:"scope,omitempty"`
	Notes     []mapView         `json:"notes,omitempty"`
}

type CallGraph struct {
	GraphMetadata
	Sources  map[string]string  `json:"sources,omitempty"`
	Schema   int                `json:"schema"`
	Module   string             `json:"module"`
	Revision string             `json:"revision"`
	Root     string             `json:"root,omitempty"`
	Nodes    map[string]CodeHit `json:"nodes"`
	Edges    []golang.Relation  `json:"edges"`
	Excluded []string           `json:"excluded,omitempty"`
}

func (idx *codeIndex) graphMeta() {
	idx.Flow = &GraphMetadata{Entries: idx.Graph.Entries, Hints: idx.Graph.Hints, Scope: idx.Scope, Notes: idx.Views}
	raw, _ := json.Marshal(idx.Flow)
	idx.FlowDigest = digestMap(raw)
}

func (idx *codeIndex) callGraph() *CallGraph {
	g := &CallGraph{GraphMetadata: *idx.Flow, Schema: 1, Module: idx.Module, Revision: idx.Revision, Excluded: idx.Excluded, Nodes: map[string]CodeHit{}, Edges: []golang.Relation{}}
	for _, file := range sortedFiles(idx) {
		for _, s := range idx.Symbols[file] {
			if _, ok := g.Nodes[s.ID]; ok && slices.Contains(idx.Excluded, file) {
				continue
			}
			g.Nodes[s.ID] = CodeHit{File: file, Line: s.Line, Name: s.Name, Kind: s.Kind, Signature: s.Signature, Features: idx.Files[file].Features}
		}
	}
	g.Edges = append(g.Edges, idx.Graph.Calls...)
	for _, e := range idx.Graph.References {
		if e.Kind == "function-value" {
			g.Edges = append(g.Edges, e)
		}
	}
	g.Edges = append(g.Edges, idx.Graph.Implementations...)
	g.Edges = append(g.Edges, g.Hints...)
	g.Hints = nil
	if g.Entries == nil {
		g.Entries = []golang.Entry{}
	}
	return g
}

func sortedFiles(idx *codeIndex) []string {
	files := make([]string, 0, len(idx.Symbols))
	for f := range idx.Symbols {
		files = append(files, f)
	}
	slices.Sort(files)
	return files
}

// ExportCallGraph returns a self-contained read model without absolute paths,
// live Go files, application code, credentials or repository-provided markup.
func ExportCallGraph(ctx context.Context, dir, entry string) (*CallGraph, error) {
	return exportGraph(ctx, dir, entry, false)
}

// ExportSourceGraph is opt-in. Verify exact file digests and keep excerpts
// out of versioned HTML, normal API responses and model context.
func ExportSourceGraph(ctx context.Context, dir, entry string) (*CallGraph, error) {
	return exportGraph(ctx, dir, entry, true)
}

func exportGraph(ctx context.Context, dir, entry string, source bool) (*CallGraph, error) {
	idx, root, err := loadCodeIndex(ctx, dir, true)
	if err != nil {
		return nil, err
	}
	if idx.Flow == nil {
		return nil, fmt.Errorf("snapshot predates graph discovery; run invar codemap update after tests")
	}
	g := idx.callGraph()
	if source {
		disk, err := os.OpenRoot(root)
		if err != nil {
			return nil, err
		}
		defer disk.Close()
		g.Sources = make(map[string]string)
		total := 0
		for _, file := range sortedFiles(idx) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if !fs.ValidPath(file) || !strings.HasSuffix(file, ".go") {
				return nil, fmt.Errorf("invalid graph source path %q", file)
			}
			st, err := disk.Lstat(file)
			if err != nil || !st.Mode().IsRegular() {
				return nil, fmt.Errorf("invalid graph source %s", file)
			}
			raw, err := disk.ReadFile(file)
			if err != nil {
				return nil, err
			}
			raw = bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
			if digestMap(raw) != idx.Files[file].Digest {
				return nil, fmt.Errorf("graph source drift: %s", file)
			}
			lines := bytes.Split(raw, []byte("\n"))
			for _, s := range idx.Symbols[file] {
				if s.EndLine == 0 || g.Nodes[s.ID].File != file {
					continue
				}
				if s.Line < 1 || s.Line > s.EndLine || s.EndLine > len(lines) {
					return nil, fmt.Errorf("invalid source span for %s", s.ID)
				}
				text := bytes.Join(lines[s.Line-1:s.EndLine], []byte("\n"))
				if len(text) > 65536 {
					continue
				}
				total += len(text)
				if total > 32<<20 {
					return nil, fmt.Errorf("graph source budget exceeded; narrow scope or omit --with-source")
				}
				g.Sources[s.ID] = string(text)
			}
		}
	}
	if entry != "" {
		if _, ok := g.Nodes[entry]; ok {
			g.Root = entry
			return g, nil
		}
		for _, r := range g.Entries {
			if r.Label == entry || r.ID == entry {
				if g.Root != "" && g.Root != r.ID {
					return nil, fmt.Errorf("ambiguous entry %q; specify its exact symbol ID", entry)
				}
				g.Root = r.ID
			}
		}
		if g.Root == "" {
			return nil, fmt.Errorf("unknown graph entry %q", entry)
		}
	}
	return g, nil
}

type graphPageData struct {
	Graph  *CallGraph
	Legacy string
	Packed string
}

// Avoid duplicating the large symbol/reference index as escaped srcdoc.
// The primary graph remains immediately available offline without JS libraries.
func mapPageData(graph *CallGraph, legacy string) graphPageData {
	payload := graphPageData{Graph: graph, Legacy: legacy}
	if len(legacy) <= 8<<20 {
		return payload
	}
	var compressed bytes.Buffer
	zw := gzip.NewWriter(&compressed)
	if _, err := io.WriteString(zw, legacy); err != nil {
		return payload
	}
	if err := zw.Close(); err != nil {
		return payload
	}
	encoded := base64.StdEncoding.EncodeToString(compressed.Bytes())
	if len(encoded) < len(legacy) {
		payload.Packed = encoded
		payload.Legacy = ""
	}
	return payload
}

// WriteGraphPage embeds only Invar-generated content. A nil graph is the
// trusted browser shell used by Console to load same-origin JSON.
func WriteGraphPage(out io.Writer, graph *CallGraph, legacy string) error {
	return flowPage.Execute(out, mapPageData(graph, legacy))
}

func codeScope(ctx context.Context, disk *os.Root, idx *codeIndex, accept func(string) bool) (map[string]bool, error) {
	raw, err := disk.ReadFile("docs/codemap/scope.json")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(raw, &idx.Scope); err != nil {
		return nil, fmt.Errorf("invalid docs/codemap/scope.json: %w", err)
	}
	slices.Sort(idx.Scope)
	idx.Scope = slices.Compact(idx.Scope)
	files := map[string][]string{}
	err = mapInputs(ctx, disk.FS(), func(name string, _ fs.DirEntry) error {
		if accept(name) {
			d := path.Dir(name)
			files[d] = append(files[d], name)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return golang.MapScope(ctx, disk.FS(), idx.Module, idx.Scope, files)
}
