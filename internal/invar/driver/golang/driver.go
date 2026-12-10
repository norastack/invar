// Package golang implements the native Go LanguageDriver backed by
// golang.org/x/tools/go/packages, go/types, go/ast, and golang.org/x/mod/modfile.
//
// Architectural Invariant (INV-SELF-003): isolated from sibling drivers (manifest, external).
package golang

import (
	"bytes"
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/mod/modfile"
	"golang.org/x/tools/go/packages"

	"github.com/norastack/invar/internal/invar/convention/check"
	"github.com/norastack/invar/internal/invar/fsx"
	"github.com/norastack/invar/pkg/ir"
)

var _ ir.LanguageDriver = (*Driver)(nil)

// Driver extracts ProjectGraph IR and runs type-checked Go semantic analyzers.
type Driver struct {
	mu       sync.Mutex
	lastRoot string
	lastPkgs []*packages.Package
}

// New creates a Go LanguageDriver.
func New() *Driver { return &Driver{} }

func (d *Driver) Language() string { return "go" }

// BuildGraph loads Go packages (full module or single-package incremental mode) into Universal IR.
func (d *Driver) BuildGraph(ctx context.Context, opts ir.BuildOptions) (*ir.ProjectGraph, error) {
	pg := ir.NewProjectGraph("go", opts.RootDir)

	includeTests := false
	if opts.Options != nil {
		if b, ok := opts.Options["includeTests"].(bool); ok {
			includeTests = b
		}
		if mp, ok := opts.Options["modulePath"].(string); ok && mp != "" {
			pg.ModulePath = mp
		}
	}

	// 1. Parse go.mod for canonical module path and direct dependencies
	modPath := filepath.Join(opts.RootDir, "go.mod")
	if modBytes, err := os.ReadFile(modPath); err == nil {
		mf, parseErr := modfile.Parse("go.mod", modBytes, nil)
		if parseErr != nil {
			return nil, fmt.Errorf("parse go.mod: %w", parseErr)
		}
		if mf.Module != nil && mf.Module.Mod.Path != "" {
			pg.ModulePath = mf.Module.Mod.Path
		}
		for _, req := range mf.Require {
			if req.Indirect {
				continue
			}
			line := 0
			if req.Syntax != nil {
				line = req.Syntax.Start.Line
			}
			pg.DirectDeps = append(pg.DirectDeps, ir.ExternalDep{
				Path:    req.Mod.Path,
				Version: req.Mod.Version,
				File:    "go.mod",
				Line:    line,
			})
		}
	}

	// 2. Compute go/packages load patterns
	patterns := computePatterns(opts)
	if len(opts.TargetFiles) > 0 {
		pg.Partial = true
	}

	cfg := &packages.Config{
		Context: ctx,
		Dir:     opts.RootDir,
		Env:     fsx.EnvWithGoPath(opts.RootDir),
		Tests:   includeTests,
		Mode: packages.NeedName |
			packages.NeedFiles |
			packages.NeedCompiledGoFiles |
			packages.NeedImports |
			packages.NeedTypes |
			packages.NeedSyntax |
			packages.NeedTypesInfo,
	}
	pkgs, err := packages.Load(cfg, patterns...)
	if err != nil {
		return nil, fmt.Errorf("go/packages load: %w", err)
	}

	var loadErrs []string
	for _, p := range pkgs {
		for _, perr := range p.Errors {
			loadErrs = append(loadErrs, perr.Error())
		}
	}
	if len(loadErrs) > 0 {
		return nil, fmt.Errorf("go package load/type errors:\n%s", strings.Join(loadErrs, "\n"))
	}

	d.mu.Lock()
	d.lastRoot = opts.RootDir
	d.lastPkgs = pkgs
	d.mu.Unlock()

	// 3. Populate Units, DependencyEdges, CommentMarkers, Structs, and Suppressions
	seenFiles := make(map[string]bool)
	scannedTestDirs := make(map[string]bool)
	for _, p := range pkgs {
		if strings.HasSuffix(p.ID, ".test") || strings.Contains(p.ID, " [") {
			if !includeTests {
				continue
			}
		}
		if len(p.Syntax) == 0 || len(p.GoFiles) == 0 {
			continue
		}
		relDir := packageRelDir(opts.RootDir, pg.ModulePath, p)
		if len(opts.Include) > 0 && !pg.Partial && !check.MatchAnyGlob(opts.Include, relDir) {
			continue
		}

		unit := pg.Units[p.PkgPath]
		if unit == nil {
			unit = &ir.Unit{
				ID:         p.PkgPath,
				RelDir:     relDir,
				Name:       p.Name,
				Language:   "go",
				Visibility: classifyGoVisibility(relDir),
			}
			pg.Units[p.PkgPath] = unit
		}

		for i, astFile := range p.Syntax {
			if i >= len(p.CompiledGoFiles) {
				break
			}
			absFile := p.CompiledGoFiles[i]
			if !includeTests && strings.HasSuffix(absFile, "_test.go") {
				continue
			}
			relFile := toRelSlash(opts.RootDir, absFile)
			seenFiles[relFile] = true
			unit.Files = append(unit.Files, relFile)
			generated := isGeneratedGoFile(relFile, astFile)

			// Extract imports with exact file:line:col
			for _, imp := range astFile.Imports {
				impPath, unqErr := strconv.Unquote(imp.Path.Value)
				if unqErr != nil {
					continue
				}
				pos := p.Fset.Position(imp.Pos())
				edge := ir.DependencyEdge{
					FromUnit:   p.PkgPath,
					FromRelDir: relDir,
					ToTarget:   impPath,
					Kind:       ir.EdgeImport,
					File:       relFile,
					Line:       pos.Line,
					Column:     pos.Column,
				}
				if pg.ModulePath != "" && (impPath == pg.ModulePath || strings.HasPrefix(impPath, pg.ModulePath+"/")) {
					edge.ToRelDir = strings.TrimPrefix(strings.TrimPrefix(impPath, pg.ModulePath), "/")
					if edge.ToRelDir == "" {
						edge.ToRelDir = "."
					}
				} else if isGoStdlib(impPath) {
					edge.IsStdlib = true
				} else {
					edge.IsExternal = true
				}
				pg.Edges = append(pg.Edges, edge)
			}

			// Extract comment markers (+groupName=, +kubebuilder:, etc.) and //nolint suppressions
			for _, cg := range astFile.Comments {
				for _, c := range cg.List {
					txt := strings.TrimSpace(c.Text)
					pos := p.Fset.Position(c.Pos())
					if strings.HasPrefix(txt, "// +") || strings.HasPrefix(txt, "//+") || check.IsLeanDirectiveComment(txt) {
						unit.Markers = append(unit.Markers, ir.CommentMarker{
							File: relFile,
							Line: pos.Line,
							Text: txt,
						})
					}
					if !generated && isNolintComment(txt) {
						pg.Suppressions = append(pg.Suppressions, ir.Suppression{
							Kind: "nolint",
							Raw:  txt,
							File: relFile,
							Line: pos.Line,
						})
					}
				}
			}

			if generated {
				continue
			}

			// Extract struct declarations and field struct tags
			for _, decl := range astFile.Decls {
				gd, ok := decl.(*ast.GenDecl)
				if !ok || gd.Tok != token.TYPE {
					continue
				}
				for _, spec := range gd.Specs {
					ts, ok := spec.(*ast.TypeSpec)
					if !ok {
						continue
					}
					st, ok := ts.Type.(*ast.StructType)
					if !ok {
						continue
					}
					sInfo := ir.StructInfo{
						Name: ts.Name.Name,
						File: relFile,
						Line: p.Fset.Position(ts.Pos()).Line,
					}
					if st.Fields != nil {
						for _, fld := range st.Fields.List {
							fName := ""
							if len(fld.Names) > 0 {
								fName = fld.Names[0].Name
							}
							var rawTag string
							var tagKeys []string
							if fld.Tag != nil {
								rawTag, _ = strconv.Unquote(fld.Tag.Value)
								tagKeys = parseStructTagKeys(rawTag)
							}
							sInfo.Fields = append(sInfo.Fields, ir.StructFieldInfo{
								Name:    fName,
								Line:    p.Fset.Position(fld.Pos()).Line,
								TagKeys: tagKeys,
								RawTag:  rawTag,
							})
						}
					}
					unit.Structs = append(unit.Structs, sInfo)
				}
			}
		}

		// Collect //lean: directive comments from sibling *_test.go files even when includeTests is false,
		// without adding test imports into pg.Edges.
		if !scannedTestDirs[relDir] {
			scannedTestDirs[relDir] = true
			collectSiblingTestLeanMarkers(opts.RootDir, relDir, seenFiles, unit)
		}
	}

	return pg, nil
}

func collectSiblingTestLeanMarkers(rootDir, relDir string, seenFiles map[string]bool, unit *ir.Unit) {
	dirAbs := filepath.Join(rootDir, filepath.FromSlash(relDir))
	entries, err := os.ReadDir(dirAbs)
	if err != nil {
		return
	}
	var names []string
	for _, ent := range entries {
		if !ent.IsDir() && strings.HasSuffix(ent.Name(), "_test.go") {
			names = append(names, ent.Name())
		}
	}
	sort.Strings(names)
	for _, name := range names {
		absFile := filepath.Join(dirAbs, name)
		relFile := toRelSlash(rootDir, absFile)
		if seenFiles[relFile] {
			continue
		}
		seenFiles[relFile] = true
		raw, readErr := os.ReadFile(absFile)
		if readErr != nil || !bytes.Contains(raw, []byte("//lean:")) {
			continue
		}
		fset := token.NewFileSet()
		astFile, parseErr := parser.ParseFile(fset, absFile, raw, parser.ParseComments)
		if parseErr != nil || astFile == nil {
			continue
		}
		for _, cg := range astFile.Comments {
			for _, c := range cg.List {
				txt := strings.TrimSpace(c.Text)
				if check.IsLeanDirectiveComment(txt) {
					unit.Markers = append(unit.Markers, ir.CommentMarker{
						File: relFile,
						Line: fset.Position(c.Pos()).Line,
						Text: txt,
					})
				}
			}
		}
	}
}

func computePatterns(opts ir.BuildOptions) []string {
	if len(opts.TargetFiles) > 0 {
		seen := make(map[string]bool)
		var out []string
		for _, f := range opts.TargetFiles {
			rel := filepath.ToSlash(f)
			if filepath.IsAbs(f) {
				if r, err := filepath.Rel(opts.RootDir, f); err == nil {
					rel = filepath.ToSlash(r)
				}
			}
			dir := filepath.ToSlash(filepath.Dir(rel))
			pat := "./" + strings.TrimPrefix(dir, "./")
			if dir == "." || dir == "" {
				pat = "."
			}
			if !seen[pat] {
				seen[pat] = true
				out = append(out, pat)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	if len(opts.Include) == 0 {
		return []string{"./..."}
	}
	var pats []string
	for _, inc := range opts.Include {
		norm := strings.TrimPrefix(strings.TrimSpace(inc), "./")
		if norm == "..." || norm == "**" || norm == "**/*" || norm == "." || norm == "" {
			return []string{"./..."}
		}
		trimmed := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(norm, "/..."), "/**"), "/*")
		fullDir := filepath.Join(opts.RootDir, filepath.FromSlash(trimmed))
		if st, err := os.Stat(fullDir); err == nil && st.IsDir() {
			pats = append(pats, "./"+trimmed+"/...")
		}
	}
	if len(pats) == 0 {
		return []string{"./..."}
	}
	return pats
}

func packageRelDir(rootDir, modulePath string, p *packages.Package) string {
	if len(p.GoFiles) > 0 {
		if rel, err := filepath.Rel(rootDir, filepath.Dir(p.GoFiles[0])); err == nil {
			s := filepath.ToSlash(rel)
			if s == "." {
				return "."
			}
			return s
		}
	}
	if modulePath != "" && strings.HasPrefix(p.PkgPath, modulePath+"/") {
		return strings.TrimPrefix(p.PkgPath, modulePath+"/")
	}
	return p.PkgPath
}

func classifyGoVisibility(relDir string) ir.Visibility {
	if relDir == "cmd" || strings.HasPrefix(relDir, "cmd/") {
		return ir.VisibilityPrivate
	}
	for _, seg := range strings.Split(relDir, "/") {
		if seg == "internal" {
			return ir.VisibilityInternal
		}
	}
	return ir.VisibilityPublic
}

func isGoStdlib(impPath string) bool {
	if impPath == "C" {
		return true
	}
	first := impPath
	if idx := strings.IndexByte(impPath, '/'); idx >= 0 {
		first = impPath[:idx]
	}
	return !strings.Contains(first, ".")
}

func isGeneratedGoFile(relFile string, f *ast.File) bool {
	base := filepath.Base(relFile)
	if strings.HasPrefix(base, "zz_generated") || strings.HasSuffix(base, "_generated.go") || strings.HasSuffix(base, ".pb.go") || strings.HasSuffix(base, "_gen.go") {
		return true
	}
	for _, cg := range f.Comments {
		for _, c := range cg.List {
			if (strings.Contains(c.Text, "Code generated") || strings.Contains(c.Text, "AUTO-GENERATED")) && strings.Contains(c.Text, "DO NOT EDIT") {
				return true
			}
		}
	}
	return false
}

func isNolintComment(txt string) bool {
	return strings.HasPrefix(txt, "//nolint") || strings.HasPrefix(txt, "// nolint")
}

func parseStructTagKeys(tag string) []string {
	var keys []string
	st := reflect.StructTag(tag)
	_ = st
	for tag != "" {
		i := 0
		for i < len(tag) && tag[i] == ' ' {
			i++
		}
		tag = tag[i:]
		if tag == "" {
			break
		}
		i = 0
		for i < len(tag) && tag[i] > ' ' && tag[i] != ':' && tag[i] != '"' && tag[i] != 0x7f {
			i++
		}
		if i == 0 || i+1 >= len(tag) || tag[i] != ':' || tag[i+1] != '"' {
			break
		}
		name := tag[:i]
		keys = append(keys, name)
		tag = tag[i+1:]
		i = 1
		for i < len(tag) && tag[i] != '"' {
			if tag[i] == '\\' {
				i++
			}
			i++
		}
		if i >= len(tag) {
			break
		}
		tag = tag[i+1:]
	}
	return keys
}

func toRelSlash(rootDir, absPath string) string {
	rel, err := filepath.Rel(rootDir, absPath)
	if err != nil {
		return filepath.ToSlash(absPath)
	}
	return filepath.ToSlash(rel)
}
