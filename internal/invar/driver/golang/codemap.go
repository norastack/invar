package golang

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"go/ast"
	"go/format"
	"go/token"
	"strconv"
	"strings"

	"golang.org/x/mod/modfile"
)

// Declaration is a navigation hint. It does not assert build eligibility or type identity.
type Declaration struct {
	Digest    string `json:"digest,omitempty"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Line      int    `json:"line"`
	EndLine   int    `json:"endLine,omitempty"`
	Signature string `json:"signature,omitempty"`
}

// FileOutline intentionally omits comments, initializers and function bodies.
type FileOutline struct {
	Package string        `json:"package"`
	Imports []string      `json:"imports,omitempty"`
	Symbols []Declaration `json:"symbols,omitempty"`
}

func outline(set *token.FileSet, file *ast.File, src []byte) (FileOutline, error) {
	out := FileOutline{Package: file.Name.Name}
	for _, imp := range file.Imports {
		name, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			return FileOutline{}, fmt.Errorf("import in %s: %w", set.PositionFor(imp.Pos(), false).Filename, err)
		}
		out.Imports = append(out.Imports, name)
	}
	printNode := func(n ast.Node) string {
		var buf bytes.Buffer
		if err := format.Node(&buf, set, n); err != nil {
			return ""
		}
		return strings.Join(strings.Fields(buf.String()), " ")
	}
	add := func(id *ast.Ident, kind, name, signature string, node ast.Node) {
		if id.Name == "_" {
			return
		}
		start, end := set.PositionFor(node.Pos(), false).Offset, set.PositionFor(node.End(), false).Offset
		out.Symbols = append(out.Symbols, Declaration{Digest: fmt.Sprintf("%x", sha256.Sum256(src[start:end])), Name: name, Kind: kind, Line: set.PositionFor(id.Pos(), false).Line, Signature: signature})
	}
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			signature := *d
			signature.Body = nil
			name, kind := d.Name.Name, "func"
			if d.Recv != nil && len(d.Recv.List) > 0 {
				typ := printNode(d.Recv.List[0].Type)
				typ, _, _ = strings.Cut(strings.TrimLeft(typ, "*("), "[")
				name = strings.TrimRight(typ, ")") + "." + name
				kind = "method"
			}
			add(d.Name, kind, name, printNode(&signature), d)
			if d.Name.Name != "_" && d.Body != nil {
				out.Symbols[len(out.Symbols)-1].EndLine = set.PositionFor(d.End(), false).Line
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					kind := "type"
					switch v := s.Type.(type) {
					case *ast.StructType:
						kind = "struct"
					case *ast.InterfaceType:
						kind = "interface"
						for _, m := range v.Methods.List {
							for _, n := range m.Names {
								add(n, "interface-method", s.Name.Name+"."+n.Name, n.Name+strings.TrimPrefix(printNode(m.Type), "func"), m)
							}
						}
					}
					add(s.Name, kind, s.Name.Name, "", s)
				case *ast.ValueSpec:
					for _, n := range s.Names {
						add(n, d.Tok.String(), n.Name, "", s)
					}
				}
			}
		}
	}
	return out, nil
}

// MapModule returns the current module prefix without loading dependencies.
func MapModule(data []byte) string { return modfile.ModulePath(data) }

func IsPublicDeclaration(name string) bool {
	parts := strings.Split(name, ".")
	return ast.IsExported(parts[0]) && ast.IsExported(parts[len(parts)-1])
}
