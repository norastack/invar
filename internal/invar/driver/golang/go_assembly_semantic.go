package golang

import (
	"fmt"
	"go/ast"
	"go/types"
	"strconv"
	"strings"

	"golang.org/x/tools/go/packages"

	"github.com/LiangNing7/invar/pkg/ir"
	"github.com/LiangNing7/invar/pkg/report"
)

// checkAutomaxprocsImport catches the silent container CPU quota bug where a binary blank-imports
// `_ "go.uber.org/automaxprocs/maxprocs"` (the explicit API subpackage, which has no init())
// instead of the root `_ "go.uber.org/automaxprocs"` package.
func checkAutomaxprocsImport(pkg *packages.Package, file *ast.File, relFile string, rule ir.SemanticRuleSpec) []report.Diagnostic {
	var diags []report.Diagnostic
	for _, imp := range file.Imports {
		impPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		isBlank := imp.Name != nil && imp.Name.Name == "_"
		if isBlank && impPath == "go.uber.org/automaxprocs/maxprocs" {
			line := pkg.Fset.Position(imp.Pos()).Line
			diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, "automaxprocs/maxprocs",
				`Blank import _ "go.uber.org/automaxprocs/maxprocs" is a no-op at startup; blank-import root _ "go.uber.org/automaxprocs" instead`))
		}
	}
	return diags
}

// checkOptionsHygiene enforces the Resource-Free CompletedOptions Phase in cmd/**/options and pkg/options:
// Options/Flags/Complete/Validate/Config must never spawn goroutines, open network listeners, or launch subprocesses.
func checkOptionsHygiene(pkg *packages.Package, file *ast.File, relFile string, rule ir.SemanticRuleSpec) []report.Diagnostic {
	var diags []report.Diagnostic
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.GoStmt:
				line := pkg.Fset.Position(node.Pos()).Line
				diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, fn.Name.Name+":goroutine",
					fmt.Sprintf("Options function %s() spawns a background goroutine during the resource-free configuration phase; defer runtime lifecycle to Server.Run()", fn.Name.Name)))
			case *ast.CallExpr:
				pkgPath, sym := resolvedCallSymbol(pkg.TypesInfo, node)
				if (pkgPath == "net" && strings.HasPrefix(sym, "Listen")) ||
					(pkgPath == "net/http" && strings.HasPrefix(sym, "ListenAndServe")) ||
					(pkgPath == "os/exec" && strings.HasPrefix(sym, "Command")) {
					line := pkg.Fset.Position(node.Pos()).Line
					diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, fn.Name.Name+":"+pkgPath+"."+sym,
						fmt.Sprintf("Options function %s() calls %s.%s() during the resource-free phase; move resource acquisition into NewServer/Run with LIFO cleanup", fn.Name.Name, pkgPath, sym)))
				}
			}
			return true
		})
	}
	return diags
}

// checkNoInitFunc forbids `func init()` inside concrete adapter/provider/driver packages so
// registration uses explicit factory maps validated before opening stateful resources.
func checkNoInitFunc(pkg *packages.Package, file *ast.File, relFile string, rule ir.SemanticRuleSpec) []report.Diagnostic {
	var diags []report.Diagnostic
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Name.Name != "init" {
			continue
		}
		line := pkg.Fset.Position(fn.Pos()).Line
		diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, "init",
			"Adapter/provider packages must not use implicit func init() global registration; register explicit factory functions in a composition-root map"))
	}
	return diags
}

// evalInterfaceAssertions checks at the Go package level that concrete adapter or options packages
// contain at least one compile-time interface satisfaction assertion (`var _ Port = (*Impl)(nil)`).
func evalInterfaceAssertions(rootDir string, pkgs []*packages.Package, rule ir.SemanticRuleSpec, targetFilter map[string]bool) []report.Diagnostic {
	var diags []report.Diagnostic
	for _, pkg := range pkgs {
		if pkg.TypesInfo == nil || len(pkg.Syntax) == 0 {
			continue
		}
		var firstMatchedFile string
		var firstLine int
		matchedPkg := false

		for i, astFile := range pkg.Syntax {
			if i >= len(pkg.CompiledGoFiles) {
				break
			}
			absFile := pkg.CompiledGoFiles[i]
			if strings.HasSuffix(absFile, "_test.go") {
				continue
			}
			relFile := toRelSlash(rootDir, absFile)
			if isGeneratedGoFile(relFile, astFile) {
				continue
			}
			if matchesRuleFile(rule, relFile, targetFilter) {
				matchedPkg = true
				if firstMatchedFile == "" {
					firstMatchedFile = relFile
					firstLine = pkg.Fset.Position(astFile.Package).Line
				}
			}
		}
		if !matchedPkg || firstMatchedFile == "" {
			continue
		}

		if !packageHasInterfaceAssertion(pkg) {
			diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, firstMatchedFile, firstLine, pkg.Name+":interface-assertion",
				fmt.Sprintf("Package %q has no compile-time interface assertion (e.g. `var _ Contract = (*Implementation)(nil)`)", pkg.Name)))
		}
	}
	return diags
}

func packageHasInterfaceAssertion(pkg *packages.Package) bool {
	for i, astFile := range pkg.Syntax {
		if i >= len(pkg.CompiledGoFiles) {
			break
		}
		if strings.HasSuffix(pkg.CompiledGoFiles[i], "_test.go") {
			continue
		}
		for _, decl := range astFile.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, rawSpec := range gen.Specs {
				vs, ok := rawSpec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for _, name := range vs.Names {
					if name.Name != "_" {
						continue
					}
					if vs.Type != nil {
						if t := pkg.TypesInfo.TypeOf(vs.Type); t != nil {
							if _, isIface := t.Underlying().(*types.Interface); isIface {
								return true
							}
						}
					}
					if len(vs.Values) > 0 {
						// Even if type was inferred or explicit, blank var with value in package scope counts when typed as interface
						if obj := pkg.TypesInfo.Defs[name]; obj != nil && obj.Type() != nil {
							if _, isIface := obj.Type().Underlying().(*types.Interface); isIface {
								return true
							}
						}
					}
				}
			}
		}
	}
	return false
}
