package golang

import (
	"context"
	"fmt"
	"go/ast"
	"go/types"
	"maps"
	"path"
	"slices"
	"strings"

	"golang.org/x/tools/go/packages"
)

// Inspect only external packages promoted into local interface method sets.
// Do not import dependency bodies into the repository symbol inventory.
func (b *RelationshipBuilder) promotedCalls(ctx context.Context, root string) error {
	targets := map[string][]Relation{}
	pkgs := map[string]bool{}
	for _, impl := range b.result.Implementations {
		if impl.Kind != "method" || !strings.HasPrefix(impl.To, "external:") {
			continue
		}
		pkg, _, _ := strings.Cut(strings.TrimPrefix(impl.To, "external:"), "::")
		if !strings.Contains(pkg, ".") {
			continue
		}
		targets[impl.To] = append(targets[impl.To], impl)
		pkgs[pkg] = true
	}
	if len(pkgs) == 0 {
		return nil
	}
	cfg := offlineConfig(ctx, root)
	cfg.Mode |= packages.NeedFiles | packages.NeedCompiledGoFiles | packages.NeedSyntax | packages.NeedTypesInfo
	loaded, err := packages.Load(&cfg, slices.Sorted(maps.Keys(pkgs))...)
	if err != nil {
		return fmt.Errorf("inspect embedded types: %w", err)
	}
	for _, dep := range loaded {
		if dep.TypesInfo == nil || len(dep.Errors) != 0 {
			return fmt.Errorf("incomplete embedded dependency %s", dep.PkgPath)
		}
		for _, file := range dep.Syntax {
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					continue
				}
				id := b.id(dep.TypesInfo.Defs[fn.Name])
				if len(targets[id]) == 0 {
					continue
				}
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					call, ok := n.(*ast.CallExpr)
					if !ok {
						return true
					}
					obj, ok := dep.TypesInfo.Uses[callee(call.Fun)].(*types.Func)
					if !ok {
						return true
					}
					to := b.id(obj)
					if to == "" {
						return true
					}
					loc := dep.Fset.PositionFor(call.Pos(), false)
					rel := Relation{From: id, To: to, Kind: "dependency-call", File: "external:" + dep.PkgPath + "/" + path.Base(loc.Filename), Line: loc.Line, Column: loc.Column}
					b.result.Hints = append(b.result.Hints, rel)
					if to == "external:gorm.io/gorm::DB.Create" && len(call.Args) == 1 {
						// Require the actual formal argument forwarded into GORM. Bind the
						// hook to the local contract, never to every use of DB.Create.
						sig := dep.TypesInfo.Defs[fn.Name].Type().(*types.Signature)
						arg, _ := ast.Unparen(call.Args[0]).(*ast.Ident)
						if arg != nil {
							for i := 0; i < sig.Params().Len(); i++ {
								if sig.Params().At(i) != dep.TypesInfo.Uses[arg] {
									continue
								}
								for _, impl := range targets[id] {
									b.promotedHook(impl, i, rel)
								}
							}
						}
					}
					return true
				})
			}
		}
	}
	return nil
}

func (b *RelationshipBuilder) promotedHook(impl Relation, i int, rel Relation) {
	dir, method, _ := strings.Cut(impl.From, "::")
	name, key, _ := strings.Cut(method, ".")
	p := b.local[path.Join(b.module, dir)]
	if p == nil {
		return
	}
	owner := p.pkg.Scope().Lookup(name)
	if owner == nil {
		return
	}
	obj, _, _ := types.LookupFieldOrMethod(owner.Type(), true, p.pkg, key)
	if obj == nil {
		return
	}
	sig, ok := obj.Type().(*types.Signature)
	if !ok || i >= sig.Params().Len() {
		return
	}
	b.modelHooks(impl.From, sig.Params().At(i).Type(), rel)
}

func (b *RelationshipBuilder) modelHooks(from string, typ types.Type, rel Relation) {
	if typ == nil {
		return
	}
	for _, name := range []string{"BeforeCreate", "AfterCreate"} {
		fn, _, _ := types.LookupFieldOrMethod(typ, false, nil, name)
		if fn == nil {
			continue
		}
		sig, ok := fn.Type().(*types.Signature)
		if !ok || sig.Params().Len() != 1 || sig.Results().Len() != 1 || !types.Identical(sig.Results().At(0).Type(), types.Universe.Lookup("error").Type()) {
			continue
		}
		ptr, ok := types.Unalias(sig.Params().At(0).Type()).(*types.Pointer)
		if !ok {
			continue
		}
		db := baseNamed(ptr.Elem())
		if db == nil || b.id(db.Obj()) != "external:gorm.io/gorm::DB" {
			continue
		}
		to := b.id(fn)
		if to == "" || strings.HasPrefix(to, "external:") {
			continue
		}
		edge := rel
		edge.From, edge.To, edge.Via, edge.Kind = from, to, rel.To, "hook-candidate"
		b.result.Hints = append(b.result.Hints, edge)
	}
}
