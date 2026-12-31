package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/norastack/invar/internal/invar/compiler"
	"github.com/norastack/invar/internal/invar/convention/check"
	"github.com/norastack/invar/internal/invar/driver/golang"
	"github.com/norastack/invar/internal/invar/workspace"
)

const (
	mapVersion   = 3
	callsPath    = ".invar/codemap/calls.json"
	refsPath     = ".invar/codemap/references.json"
	implPath     = ".invar/codemap/implementations.json"
	CodeMapIndex = ".invar/codemap/index.json"
	symbolsPath  = ".invar/codemap/symbols.json"
	depsPath     = ".invar/codemap/dependencies.json"
	mapHTML      = "docs/codemap/index.html"
)

type mappedFile struct {
	Digest   string   `json:"digest,omitempty"`
	Package  string   `json:"package"`
	Features []string `json:"features,omitempty"`
}

// Publish the manifest last. Snapshot reads never depend on current feature rules.
// Optional human review paths affect only HTML navigation. Never infer
// relationships from annotations or treat them as executable instructions.
type mapView struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	Note       string `json:"note,omitempty"`
	Source     string `json:"source,omitempty"`
	Evidence   string `json:"evidence,omitempty"`
	Confidence string `json:"confidence,omitempty"`
}
type codeIndex struct {
	SemanticFile       bool                            `json:"-"`
	Flow               *GraphMetadata                  `json:"flow,omitempty"`
	FlowDigest         string                          `json:"flowDigest,omitempty"`
	Scope              []string                        `json:"-"`
	Views              []mapView                       `json:"-"`
	Graph              golang.Relations                `json:"-"`
	Incomplete         []string                        `json:"incompletePackages,omitempty"`
	Excluded           []string                        `json:"excludedFiles,omitempty"`
	RelationDigests    map[string]string               `json:"relationDigests"`
	Version            int                             `json:"version"`
	Module             string                          `json:"module,omitempty"`
	Revision           string                          `json:"revision"`
	SymbolsDigest      string                          `json:"symbolsDigest"`
	DependenciesDigest string                          `json:"dependenciesDigest"`
	Files              map[string]mappedFile           `json:"files"`
	Symbols            map[string][]golang.Declaration `json:"-"`
	Dependencies       map[string]PackageLinks         `json:"-"`
}

// CodeMapRoot resolves a project even when invoked below its root.
func CodeMapRoot(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	abs, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	root := workspace.Root(abs)
	if st, err := os.Lstat(filepath.Join(root, ".invar", "config.yaml")); err != nil || !st.Mode().IsRegular() {
		return "", fmt.Errorf("no Invar configuration at %s; run invar init at the project root", root)
	}
	return root, nil
}

func mapInputs(ctx context.Context, disk fs.FS, visit func(string, fs.DirEntry) error) error {
	return fs.WalkDir(disk, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if name == "." {
			return nil
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") || strings.HasPrefix(d.Name(), "_") || slices.Contains([]string{"vendor", "node_modules", "testdata", "dist"}, d.Name()) {
				return fs.SkipDir
			}
			// Each nested module / repository owns its own import namespace.
			for _, marker := range []string{"go.mod", ".git", ".invar"} {
				if _, e := fs.Stat(disk, name+"/"+marker); e == nil {
					return fs.SkipDir
				} else if !errors.Is(e, fs.ErrNotExist) {
					return e
				}
			}
			return nil
		}
		if !d.Type().IsRegular() || !strings.HasSuffix(name, ".go") || strings.HasPrefix(d.Name(), ".") || strings.HasPrefix(d.Name(), "_") {
			return nil
		}
		return visit(name, d)
	})
}

func digestMap(raw []byte) string { return fmt.Sprintf("%x", sha256.Sum256(raw)) }

// buildCodeMap is shared by the two explicit operations update and check.
// Only repository-relative paths and stable, source-derived values are emitted.
func buildCodeMap(ctx context.Context, disk *os.Root) (*codeIndex, error) {
	allowed, err := workspace.CodeMapInputs(ctx, disk.Name())
	if err != nil {
		return nil, err
	}
	index := &codeIndex{Version: mapVersion, Files: map[string]mappedFile{}, Symbols: map[string][]golang.Declaration{}, Dependencies: map[string]PackageLinks{}}
	var cfg compiler.Config
	var features compiler.FeatureMap
	for _, name := range []string{"go.mod", ".invar/config.yaml", ".invar/features.yaml"} {
		data, err := disk.ReadFile(name)
		if errors.Is(err, fs.ErrNotExist) && name != ".invar/config.yaml" {
			continue
		}
		if err != nil {
			return nil, err
		}
		switch name {
		case "go.mod":
			index.Module = golang.MapModule(data)
		case ".invar/config.yaml":
			err = compiler.DecodeStrictYAML(name, data, &cfg)
		case ".invar/features.yaml":
			err = compiler.DecodeStrictYAML(name, data, &features)
		}
		if err != nil {
			return nil, err
		}
	}
	var includes []string
	for _, drv := range cfg.Spec.Drivers {
		if drv.Language != "go" && drv.Language != "golang" {
			continue
		}
		if len(drv.Include) == 0 {
			includes = append(includes, "**")
		}
		includes = append(includes, drv.Include...)
	}
	if len(includes) == 0 {
		return nil, fmt.Errorf("Code Map requires a configured Go driver")
	}
	accept := func(name string) bool {
		return (allowed == nil || allowed[name]) && (check.MatchAnyGlob(includes, path.Dir(name)) || check.MatchAnyGlob(includes, name))
	}
	scope, err := codeScope(ctx, disk, index, accept)
	if err != nil {
		return nil, err
	}
	graph := golang.NewRelationshipBuilder(index.Module)
	hash := sha256.New()
	fmt.Fprintf(hash, "%s\n", index.Module)
	for _, name := range []string{"go.mod", "go.sum"} {
		data, err := disk.ReadFile(name)
		if err == nil {
			fmt.Fprintf(hash, "%s %x\n", name, sha256.Sum256(bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))))
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	dependencies := fmt.Sprintf("%x", hash.Sum(nil))
	imports := map[string][]string{}
	err = mapInputs(ctx, disk.FS(), func(name string, _ fs.DirEntry) error {
		dir := path.Dir(name)
		if !accept(name) || scope != nil && !scope[dir] {
			return nil
		}
		raw, err := disk.ReadFile(name)
		if err != nil {
			return err
		}
		raw = bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
		outline, err := graph.Add(name, raw)
		if err != nil {
			return err
		}
		f := mappedFile{Package: outline.Package, Digest: digestMap(raw)}
		for _, feat := range features.Spec.Features {
			if check.MatchAnyGlob(feat.Owners, name) || check.MatchAnyGlob(feat.Entrypoints, name) {
				f.Features = append(f.Features, feat.ID)
			}
		}
		slices.Sort(f.Features)
		fmt.Fprintf(hash, "%q %x %q\n", name, sha256.Sum256(raw), f.Features)
		index.Files[name] = f
		if len(outline.Symbols) > 0 {
			index.Symbols[name] = outline.Symbols
		}
		links := index.Dependencies[dir]
		if strings.HasSuffix(name, "_test.go") {
			links.Tests = append(links.Tests, name)
		} else {
			imports[dir] = append(imports[dir], outline.Imports...)
		}
		index.Dependencies[dir] = links
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("build Code Map: %w", err)
	}
	index.Graph, err = graph.Build(ctx, disk.Name())
	if err != nil {
		return nil, fmt.Errorf("build Code Map relations: %w", err)
	}
	index.Incomplete, index.Excluded = index.Graph.Incomplete, index.Graph.Excluded
	if raw, readErr := disk.ReadFile("docs/codemap/views.json"); readErr == nil {
		if err := json.Unmarshal(raw, &index.Views); err != nil {
			return nil, fmt.Errorf("docs/codemap/views.json: %w", err)
		}
		known := map[string]bool{}
		for _, list := range index.Symbols {
			for _, d := range list {
				known[d.ID] = true
			}
		}
		for _, v := range index.Views {
			if !known[v.ID] || strings.TrimSpace(v.Label) == "" {
				return nil, fmt.Errorf("docs/codemap/views.json: invalid, missing or duplicate symbol %q or empty label", v.ID)
			}
			if v.Source != "" && v.Source != "human" && v.Source != "ai" {
				return nil, fmt.Errorf("unknown view source %q", v.Source)
			}
			if v.Source == "ai" && (strings.TrimSpace(v.Evidence) == "" || !slices.Contains([]string{"low", "medium", "high"}, v.Confidence)) {
				return nil, fmt.Errorf("AI annotations require evidence and confidence for %s", v.ID)
			}
			delete(known, v.ID)
		}
	} else if !errors.Is(readErr, fs.ErrNotExist) {
		return nil, readErr
	}
	index.graphMeta()
	if err := index.prepareSemantics(ctx, disk, dependencies); err != nil {
		return nil, err
	}
	index.Revision = fmt.Sprintf("%x", hash.Sum(nil))
	if index.Module != "" {
		for from, list := range imports {
			for _, imp := range list {
				to, ok := strings.CutPrefix(imp, index.Module+"/")
				if imp == index.Module {
					to, ok = ".", true
				}
				dest, local := index.Dependencies[to]
				if !ok || !local || from == to {
					continue
				}
				src := index.Dependencies[from]
				src.Imports = append(src.Imports, to)
				dest.ImportedBy = append(dest.ImportedBy, from)
				index.Dependencies[from], index.Dependencies[to] = src, dest
			}
		}
	}
	for dir, p := range index.Dependencies {
		slices.Sort(p.Imports)
		slices.Sort(p.ImportedBy)
		p.Imports = slices.Compact(p.Imports)
		p.ImportedBy = slices.Compact(p.ImportedBy)
		index.Dependencies[dir] = p
	}
	return index, nil
}

// ReadCodeMap never walks sources, starts a watcher or refreshes any output.
func ReadCodeMap(ctx context.Context, dir, query string, limit int) (*CodeMapResult, error) {
	return QueryCodeMap(ctx, dir, query, limit, RelationQuery{})
}

// QueryCodeMap reads only versioned artifacts. It never scans live sources.
func QueryCodeMap(ctx context.Context, dir, query string, limit int, opt RelationQuery) (*CodeMapResult, error) {
	hasRelations := opt.Relation != "" || opt.Direction != "" || opt.Depth != 0
	index, root, err := loadCodeIndex(ctx, dir, hasRelations)
	if err != nil {
		return nil, err
	}
	if limit < 1 || limit > 100 {
		return nil, fmt.Errorf("limit must be between 1 and 100")
	}
	result := &CodeMapResult{Root: root, IndexPath: CodeMapIndex, Revision: index.Revision, Files: len(index.Files)}
	result.Incomplete, result.Excluded = index.Incomplete, index.Excluded
	if hasRelations {
		if err := result.walk(index, strings.TrimSpace(query), limit, opt); err != nil {
			return nil, err
		}
	} else {
		result.search(index, query, limit)
	}
	return result, nil
}

func loadCodeIndex(ctx context.Context, dir string, hasRelations bool) (*codeIndex, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	root, err := CodeMapRoot(dir)
	if err != nil {
		return nil, "", err
	}
	disk, err := os.OpenRoot(root)
	if err != nil {
		return nil, "", err
	}
	defer disk.Close()
	var index codeIndex
	raw, err := disk.ReadFile(CodeMapIndex)
	if err != nil {
		return nil, "", fmt.Errorf("read Code Map (run invar codemap update at completion): %w", err)
	}
	if json.Unmarshal(raw, &index) != nil || (index.Version != mapVersion && index.Version != 2) || index.Revision == "" || index.Files == nil {
		return nil, "", fmt.Errorf("invalid %s; run invar codemap update", CodeMapIndex)
	}

	if index.Version == 2 && hasRelations {
		return nil, "", fmt.Errorf("v2 snapshot has no symbol relations; run invar codemap update at completion")
	}
	for _, part := range []struct {
		name, digest string
		value        any
	}{
		{symbolsPath, index.SymbolsDigest, &index.Symbols},
		{depsPath, index.DependenciesDigest, &index.Dependencies},
		{callsPath, index.RelationDigests[callsPath], &index.Graph.Calls},
		{refsPath, index.RelationDigests[refsPath], &index.Graph.References},
		{implPath, index.RelationDigests[implPath], &index.Graph.Implementations},
	} {
		if index.Version == 2 && part.name != symbolsPath && part.name != depsPath {
			continue
		}
		raw, err = disk.ReadFile(part.name)
		raw = bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
		if err != nil || digestMap(raw) != part.digest || json.Unmarshal(raw, part.value) != nil {
			return nil, "", fmt.Errorf("missing or inconsistent %s; run invar codemap update", part.name)
		}
	}

	if index.Flow != nil || index.FlowDigest != "" {
		raw, _ := json.Marshal(index.Flow)
		if index.Flow == nil || digestMap(raw) != index.FlowDigest {
			return nil, "", fmt.Errorf("inconsistent graph metadata; run invar codemap update")
		}
	}
	return &index, root, nil
}
