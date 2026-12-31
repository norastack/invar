package golang

import (
	"cmp"
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"path"
	"slices"
	"strings"
)

// Entry is a registration site, not evidence that a service is deployed.
type Entry struct {
	Kind  string `json:"kind"`
	Label string `json:"label"`
	ID    string `json:"id"`
	File  string `json:"file"`
	Line  int    `json:"line"`
}

func literal(p *mapPackage, x ast.Expr) (string, bool) {
	v := p.info.Types[x].Value
	if v == nil || v.Kind() != constant.String {
		return "", false
	}
	return constant.StringVal(v), true
}

func field(x *ast.CompositeLit, key string) ast.Expr {
	if x == nil {
		return nil
	}
	for _, item := range x.Elts {
		kv, ok := item.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		if k, ok := kv.Key.(*ast.Ident); ok && k.Name == key {
			return kv.Value
		}
	}
	return nil
}

func funcObject(p *mapPackage, x ast.Expr) *types.Func {
	if x == nil {
		return nil
	}
	obj, _ := p.info.Uses[callee(x)].(*types.Func)
	return obj
}

func (b *RelationshipBuilder) register(p *mapPackage, kind, label string, x ast.Expr, pos token.Pos) {
	if label == "" || x == nil {
		return
	}
	at := b.fset.PositionFor(pos, false)
	var id string
	if fn, ok := ast.Unparen(x).(*ast.FuncLit); ok {
		pt := b.fset.PositionFor(fn.Pos(), false)
		id = fmt.Sprintf("%s::<handler@%s:%d:%d>", p.dir, path.Base(pt.Filename), pt.Line, pt.Column)
		b.handlers[fn] = id
	} else if factory, ok := x.(*ast.CallExpr); ok {
		if fn := funcObject(p, factory.Fun); fn != nil {
			id = b.id(fn)
		}
	} else if fn := funcObject(p, x); fn != nil {
		id = b.id(fn)
	}
	if id != "" {
		b.result.Entries = append(b.result.Entries, Entry{kind, label, id, at.Filename, at.Line})
	}
}

func (b *RelationshipBuilder) descriptors(p *mapPackage, c *ast.CompositeLit) {
	t := p.info.TypeOf(c)
	if t == nil {
		return
	}
	typ := baseNamed(t)
	if typ == nil {
		return
	}
	switch b.id(typ.Obj()) {
	case "external:google.golang.org/grpc::ServiceDesc":
		service, ok := literal(p, field(c, "ServiceName"))
		if !ok {
			return
		}
		for _, name := range []string{"Methods", "Streams"} {
			list, _ := field(c, name).(*ast.CompositeLit)
			if list == nil {
				continue
			}
			for _, e := range list.Elts {
				m, _ := e.(*ast.CompositeLit)
				method, ok := literal(p, field(m, strings.TrimSuffix(name, "s")+"Name"))
				if ok {
					b.register(p, "grpc", "/"+service+"/"+method, field(m, "Handler"), e.Pos())
				}
			}
		}
	case "external:github.com/spf13/cobra::Command":
		if use, ok := literal(p, field(c, "Use")); ok {
			for _, name := range []string{"Run", "RunE"} {
				b.register(p, "cli", use, field(c, name), c.Pos())
			}
		}
	}
}

func routerPrefix(p *mapPackage, x ast.Expr, groups map[types.Object]string) (string, bool) {
	switch e := x.(type) {
	case *ast.Ident:
		obj := p.info.ObjectOf(e)
		if prefix, ok := groups[obj]; ok {
			return prefix, prefix != ""
		}
		if obj != nil && obj.Type() != nil {
			if t := baseNamed(obj.Type()); t != nil && t.Obj().Name() == "Engine" {
				return "/", true
			}
		}
	case *ast.CallExpr:
		f := funcObject(p, e.Fun)
		if f == nil || f.Pkg() == nil || (f.Pkg().Path() != "github.com/gin-gonic/gin" && f.Pkg().Path() != "github.com/go-kratos/kratos/v2/transport/http") {
			return "", false
		}
		if f.Name() == "Route" && len(e.Args) > 0 {
			return literal(p, e.Args[0])
		}
		if f.Name() == "New" || f.Name() == "Default" {
			return "/", true
		}
		sel, ok := e.Fun.(*ast.SelectorExpr)
		if ok && f.Name() == "Group" && len(e.Args) > 0 {
			prefix, known := routerPrefix(p, sel.X, groups)
			sub, ok := literal(p, e.Args[0])
			if known && ok {
				return path.Join(prefix, sub), true
			}
		}
	}
	return "", false
}

func (b *RelationshipBuilder) registration(p *mapPackage, c *ast.CallExpr, groups map[types.Object]string) {
	f := funcObject(p, c.Fun)
	if f == nil || f.Pkg() == nil || len(c.Args) < 2 {
		return
	}
	pkg, name := f.Pkg().Path(), f.Name()
	last := c.Args[len(c.Args)-1]
	switch pkg {
	case "net/http":
		if name != "HandleFunc" && name != "Handle" {
			return
		}
		pattern, ok := literal(p, c.Args[0])
		if !ok {
			return
		}
		if call, ok := last.(*ast.CallExpr); ok && len(call.Args) == 1 {
			if typ, ok := p.info.Uses[callee(call.Fun)].(*types.TypeName); ok && b.id(typ) == "external:net/http::HandlerFunc" {
				last = call.Args[0]
			}
		}
		b.register(p, "http", pattern, last, c.Pos())
	case "github.com/gin-gonic/gin", "github.com/go-kratos/kratos/v2/transport/http":
		sel, ok := c.Fun.(*ast.SelectorExpr)
		if !ok {
			return
		}
		switch name {
		case "GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS", "Any":
		default:
			return
		}
		sub, ok := literal(p, c.Args[0])
		if !ok {
			return
		}
		prefix, known := routerPrefix(p, sel.X, groups)
		route := path.Join(prefix, sub)
		if !known {
			route = "…/" + strings.TrimLeft(sub, "/")
		} else if strings.HasSuffix(sub, "/") && route != "/" {
			route += "/"
		}
		if pkg == "github.com/go-kratos/kratos/v2/transport/http" {
			last = c.Args[1]
		}
		b.register(p, "http", name+" "+route, last, c.Pos())
	case "github.com/robfig/cron/v3", "github.com/robfig/cron":
		if name == "AddFunc" {
			if spec, ok := literal(p, c.Args[0]); ok {
				b.register(p, "cron", spec, last, c.Pos())
			}
		}
	}
}

func (b *RelationshipBuilder) entries(p *mapPackage, file *ast.File) {
	at := b.fset.PositionFor(file.Pos(), false)
	if strings.HasSuffix(at.Filename, "_test.go") {
		return
	}
	groups := map[types.Object]string{}
	ast.Inspect(file, func(node ast.Node) bool {
		switch x := node.(type) {
		case *ast.FuncDecl:
			if x.Recv == nil && x.Name.Name == "main" && p.pkg.Name() == "main" {
				b.result.Entries = append(b.result.Entries, Entry{"cli", p.dir, b.id(p.info.Defs[x.Name]), at.Filename, b.fset.PositionFor(x.Name.Pos(), false).Line})
			}
		case *ast.AssignStmt:
			if len(x.Lhs) != len(x.Rhs) {
				break
			}
			for i, lhs := range x.Lhs {
				id, ok := lhs.(*ast.Ident)
				if !ok {
					continue
				}
				obj := p.info.ObjectOf(id)
				if obj == nil {
					continue
				}
				if p.info.Defs[id] == nil {
					groups[obj] = ""
					continue
				}
				if prefix, ok := routerPrefix(p, x.Rhs[i], groups); ok {
					groups[obj] = prefix
				}
			}
		case *ast.CallExpr:
			b.registration(p, x, groups)
		case *ast.CompositeLit:
			b.descriptors(p, x)
		}
		return true
	})
}

func sortEntries(entries []Entry) {
	slices.SortFunc(entries, func(a, b Entry) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Label, b.Label), cmp.Compare(a.ID, b.ID), cmp.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line))
	})
}
