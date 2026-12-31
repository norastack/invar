package golang

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/tools/go/packages"

	"github.com/norastack/invar/internal/invar/fsx"
)

// Relation records a source occurrence, not a runtime trace. Interface
// dispatch candidates retain the interface method in Via.
type Relation struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Kind   string `json:"kind"`
	File   string `json:"file"`
	Line   int    `json:"line"`
	Column int    `json:"column"`
	Via    string `json:"via,omitempty"`
}

type Relations struct {
	Entries         []Entry
	Hints           []Relation
	Calls           []Relation
	References      []Relation
	Implementations []Relation
	Incomplete      []string
	Excluded        []string
}

type mapPackage struct {
	dir      string
	files    []*ast.File
	pkg      *types.Package
	checking bool
	info     types.Info
}

// RelationshipBuilder consumes exactly the bytes already selected by the
// Code Map scanner, including tests. No second walk of the repository.
type RelationshipBuilder struct {
	fset     *token.FileSet
	module   string
	local    map[string]*mapPackage
	external map[string]*types.Package
	result   Relations
	firstErr error
	handlers map[*ast.FuncLit]string
}

func NewRelationshipBuilder(module string) *RelationshipBuilder {
	if module == "" {
		module = "codemap.local"
	}
	return &RelationshipBuilder{
		fset: token.NewFileSet(), module: module,
		local: map[string]*mapPackage{}, external: map[string]*types.Package{},
		handlers: map[*ast.FuncLit]string{}, result: Relations{Calls: []Relation{}, References: []Relation{}, Implementations: []Relation{}},
	}
}

func (b *RelationshipBuilder) Add(name string, src []byte) (FileOutline, error) {
	file, err := parser.ParseFile(b.fset, name, src, parser.SkipObjectResolution)
	if err != nil {
		return FileOutline{}, fmt.Errorf("parse %s: %w", name, err)
	}
	ctx := build.Default
	ctx.OpenFile = func(string) (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(src)), nil }
	ok, err := ctx.MatchFile(path.Dir(name), path.Base(name))
	if err != nil {
		return FileOutline{}, err
	}
	dir := path.Dir(name)
	key := path.Join(b.module, dir)
	if strings.HasSuffix(name, "_test.go") && strings.HasSuffix(file.Name.Name, "_test") {
		key += "#test"
		dir += "#test"
	}
	if !ok {
		b.result.Excluded = append(b.result.Excluded, name)
	} else {
		if b.local[key] == nil {
			b.local[key] = &mapPackage{dir: dir}
		}
		b.local[key].files = append(b.local[key].files, file)
	}
	out, err := outline(b.fset, file, src)
	for i, s := range out.Symbols {
		id := dir + "::" + s.Name
		if s.Name == "init" {
			id += fmt.Sprintf("@%s:%d", path.Base(name), s.Line)
		}
		out.Symbols[i].ID = id
	}
	return out, err
}

// Only load imported API types not provided by our own in-memory packages.
// Do not download modules, change go.mod, invoke third-party package drivers,
// or allow an ambient go.work to substitute a different module.
func (b *RelationshipBuilder) loadExternal(ctx context.Context, root string) error {
	imports := map[string]bool{}
	for _, p := range b.local {
		for _, f := range p.files {
			for _, s := range f.Imports {
				imp, err := strconv.Unquote(s.Path.Value)
				if err != nil {
					return err
				}
				if b.local[imp] == nil && imp != "unsafe" && imp != "C" && !strings.HasPrefix(imp, b.module+"/") && imp != b.module && !strings.HasPrefix(imp, "-") && !strings.ContainsAny(imp, "=\\:") {
					imports[imp] = true
				}
			}
		}
	}
	if len(imports) == 0 {
		return nil
	}
	cfg := offlineConfig(ctx, root)
	pkgs, err := packages.Load(&cfg, slices.Sorted(maps.Keys(imports))...)
	if err != nil {
		return fmt.Errorf("resolve offline Go API types: %w", err)
	}
	for _, p := range pkgs {
		if len(p.Errors) == 0 && p.Types != nil {
			b.external[p.PkgPath] = p.Types
		}
	}
	return nil
}

// Import implements types.Importer. Reuse one type universe for interface
// identity across packages; deliberately do not guess by spelling.
func (b *RelationshipBuilder) Import(key string) (*types.Package, error) {
	if key == "unsafe" {
		return types.Unsafe, nil
	}
	p := b.local[key]
	if p == nil {
		if ext := b.external[key]; ext != nil {
			return ext, nil
		}
		return nil, fmt.Errorf("unresolved import %q", key)
	}
	if p.checking {
		return nil, fmt.Errorf("import cycle at %q", key)
	}
	if p.pkg != nil {
		return p.pkg, nil
	}
	p.checking = true
	defer func() { p.checking = false }()
	p.info = types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{}}
	cfg := types.Config{Importer: b, Error: func(error) {}}
	pkg, err := cfg.Check(key, b.fset, p.files, &p.info)
	if err != nil {
		b.result.Incomplete = append(b.result.Incomplete, p.dir)
		if b.firstErr == nil {
			b.firstErr = err
		}
	}
	p.pkg = pkg
	return pkg, nil
}

func baseNamed(t types.Type) *types.Named {
	t = types.Unalias(t)
	if ptr, ok := t.(*types.Pointer); ok {
		t = types.Unalias(ptr.Elem())
	}
	n, _ := t.(*types.Named)
	return n
}

// Object keys use package directory, receiver and exact case. An external
// target is never mistaken for a workspace declaration.
func (b *RelationshipBuilder) id(o types.Object) string {
	if o == nil || o.Pkg() == nil || o.Name() == "_" {
		return ""
	}
	prefix := "external:" + o.Pkg().Path()
	if p := b.local[o.Pkg().Path()]; p != nil {
		prefix = p.dir
	}
	name := o.Name()
	switch obj := o.(type) {
	case *types.Func:
		recv := obj.Origin().Signature().Recv()
		if recv != nil {
			n := baseNamed(recv.Type())
			if n == nil {
				return ""
			}
			name = n.Obj().Name() + "." + name
		} else if name == "init" {
			pos := b.fset.PositionFor(o.Pos(), false)
			name += fmt.Sprintf("@%s:%d", path.Base(pos.Filename), pos.Line)
		}
	case *types.TypeName, *types.Var, *types.Const:
		if o.Parent() != o.Pkg().Scope() {
			return ""
		}
	default:
		return ""
	}
	return prefix + "::" + name
}

func (b *RelationshipBuilder) edge(from, to, kind string, at token.Pos) Relation {
	pos := b.fset.PositionFor(at, false)
	return Relation{From: from, To: to, Kind: kind, File: pos.Filename, Line: pos.Line, Column: pos.Column}
}

// Peel generic instantiation and parentheses, not arbitrary receiver
// expressions. A conversion, builtin or function variable is not a static call.
func callee(e ast.Expr) *ast.Ident {
	switch x := ast.Unparen(e).(type) {
	case *ast.Ident:
		return x
	case *ast.SelectorExpr:
		return x.Sel
	case *ast.IndexExpr:
		return callee(x.X)
	case *ast.IndexListExpr:
		return callee(x.X)
	}
	return nil
}

func (b *RelationshipBuilder) uses(p *mapPackage, from string, node ast.Node) {
	if from == "" {
		return
	}
	calls := map[*ast.Ident]bool{}
	ast.Inspect(node, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.FuncLit:
			if handler := b.handlers[x]; handler != "" {
				b.uses(p, handler, x.Body)
				return false
			}
		case *ast.CallExpr:
			calls[callee(x.Fun)] = true
			if fn := funcObject(p, x.Fun); fn != nil && b.id(fn) == "external:gorm.io/gorm::DB.Create" && len(x.Args) == 1 {
				b.modelHooks(from, p.info.TypeOf(x.Args[0]), b.edge(from, b.id(fn), "direct", x.Pos()))
			}
		case *ast.Ident:
			obj := p.info.Uses[x]
			to := b.id(obj)
			if to == "" {
				break
			}
			kind := "value"
			switch o := obj.(type) {
			case *types.Func:
				kind = "function-value"
				if calls[x] {
					kind = "direct"
					if recv := o.Signature().Recv(); recv != nil && types.IsInterface(recv.Type()) {
						kind = "interface"
					}
					b.result.Calls = append(b.result.Calls, b.edge(from, to, kind, x.Pos()))
					kind = "call"
				}
			case *types.TypeName:
				kind = "type"
			}
			b.result.References = append(b.result.References, b.edge(from, to, kind, x.Pos()))
		}
		return true
	})
}

func (b *RelationshipBuilder) collect(p *mapPackage) {
	for _, file := range p.files {
		b.entries(p, file)
		for _, decl := range file.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				b.uses(p, b.id(p.info.Defs[d.Name]), d)
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					switch s := spec.(type) {
					case *ast.TypeSpec:
						from := b.id(p.info.Defs[s.Name])
						if it, ok := s.Type.(*ast.InterfaceType); ok {
							for _, field := range it.Methods.List {
								owner := from
								if len(field.Names) > 0 {
									owner = b.id(p.info.Defs[field.Names[0]])
								}
								b.uses(p, owner, field.Type)
							}
						} else {
							b.uses(p, from, s)
						}
					case *ast.ValueSpec:
						for i, id := range s.Names {
							from := b.id(p.info.Defs[id])
							if id.Name == "_" {
								from = p.dir + "::<init>"
							}
							if s.Type != nil {
								b.uses(p, from, s.Type)
							}
							if len(s.Values) == len(s.Names) {
								b.uses(p, from, s.Values[i])
							} else if len(s.Values) == 1 {
								b.uses(p, from, s.Values[0])
							}
						}
					}
				}
			}
		}
	}
}

func (b *RelationshipBuilder) implementations(ctx context.Context) error {
	var concrete, contracts []*types.Named
	for _, p := range b.local {
		scope := p.pkg.Scope()
		for _, name := range scope.Names() {
			obj, ok := scope.Lookup(name).(*types.TypeName)
			if !ok || obj.IsAlias() {
				continue
			}
			n, ok := obj.Type().(*types.Named)
			if !ok {
				continue
			}
			if iface, ok := n.Underlying().(*types.Interface); ok {
				if iface.IsMethodSet() && iface.NumMethods() > 0 {
					contracts = append(contracts, n)
				}
			} else {
				concrete = append(concrete, n)
			}
		}
	}
	for _, c := range concrete {
		if err := ctx.Err(); err != nil {
			return err
		}
		ptr := types.NewPointer(c)
		for _, contract := range contracts {
			iface := contract.Underlying().(*types.Interface)
			value := types.Implements(c, iface)
			if !value && !types.Implements(ptr, iface) {
				continue
			}
			kind := "pointer"
			if value {
				kind = "value"
			}
			b.result.Implementations = append(b.result.Implementations, b.edge(b.id(contract.Obj()), b.id(c.Obj()), kind, c.Obj().Pos()))
			for i := 0; i < iface.NumMethods(); i++ {
				method := iface.Method(i)
				impl, _, _ := types.LookupFieldOrMethod(ptr, true, method.Pkg(), method.Name())
				if impl == nil {
					continue
				}
				from, to := b.id(method), b.id(impl)
				if from == "" || to == "" {
					continue
				}
				at := impl.Pos()
				if strings.HasPrefix(to, "external:") {
					at = c.Obj().Pos()
				}
				edge := b.edge(from, to, "method", at)
				edge.Via = b.id(c.Obj())
				b.result.Implementations = append(b.result.Implementations, edge)
			}
		}
	}
	return nil
}

func sortedEdges(edges []Relation) []Relation {
	slices.SortFunc(edges, func(a, b Relation) int {
		return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line), cmp.Compare(a.Column, b.Column), cmp.Compare(a.To, b.To), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Via, b.Via))
	})
	return slices.Compact(edges)
}

func (b *RelationshipBuilder) Build(ctx context.Context, root string) (Relations, error) {
	if err := b.loadExternal(ctx, root); err != nil {
		return Relations{}, err
	}
	for _, key := range slices.Sorted(maps.Keys(b.local)) {
		if err := ctx.Err(); err != nil {
			return Relations{}, err
		}
		p, err := b.Import(key)
		if err != nil || p == nil {
			return Relations{}, fmt.Errorf("unavailable Go package %s", key)
		}
		b.collect(b.local[key])
	}
	if b.firstErr != nil {
		return Relations{}, fmt.Errorf("incomplete Go types in %s; check module cache and sources: %w", strings.Join(b.result.Incomplete, ", "), b.firstErr)
	}
	if err := b.implementations(ctx); err != nil {
		return Relations{}, err
	}
	if err := b.promotedCalls(ctx, root); err != nil {
		return Relations{}, err
	}
	b.result.Hints = sortedEdges(b.result.Hints)
	sortEntries(b.result.Entries)
	b.result.Calls = sortedEdges(b.result.Calls)
	b.result.References = sortedEdges(b.result.References)
	b.result.Implementations = sortedEdges(b.result.Implementations)
	slices.Sort(b.result.Incomplete)
	return b.result, nil
}

func offlineConfig(ctx context.Context, root string) packages.Config {
	return packages.Config{Context: ctx, Dir: root, Mode: packages.NeedName | packages.NeedTypes | packages.NeedImports,
		Env: append(fsx.EnvWithGoPath(root), "GOWORK=off", "GOTOOLCHAIN=local", "GOPROXY=off", "GONOPROXY=none", "GOPACKAGESDRIVER=off", "GOFLAGS=-mod=readonly")}
}
