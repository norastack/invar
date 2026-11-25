package golang

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/tools/go/packages"

	"github.com/LiangNing7/invar/pkg/ir"
	"github.com/LiangNing7/invar/pkg/report"
)

// evalGeneratedHeaders ensures files named zz_generated*.go, generated.pb.go, or
// types_swagger_doc_generated.go carry an authentic "// Code generated ... DO NOT EDIT" header
// rather than being hand-forged by an Agent.
func evalGeneratedHeaders(rootDir string, rule ir.SemanticRuleSpec, targetFilter map[string]bool) []report.Diagnostic {
	var diags []report.Diagnostic
	_ = filepath.WalkDir(rootDir, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "_output" || d.Name() == "vendor" || d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		base := d.Name()
		if !isGeneratedFilename(base) {
			return nil
		}
		rel := toRelSlash(rootDir, p)
		if !matchesRuleFile(rule, rel, targetFilter) {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		head := string(raw[:min(len(raw), 2048)])
		if !hasAuthenticGeneratedHeader(head) {
			diags = append(diags, makeRuleDiag(rule, filepath.ToSlash(filepath.Dir(rel)), rel, 1, base,
				fmt.Sprintf("Generated file %q is missing a '// Code generated ... DO NOT EDIT.' header; run codegen instead of hand-writing generated files", base)))
		}
		return nil
	})
	return diags
}

func hasAuthenticGeneratedHeader(head string) bool {
	for _, rawLine := range strings.Split(head, "\n") {
		line := strings.TrimSpace(rawLine)
		if (strings.HasPrefix(line, "// Code generated") || strings.HasPrefix(line, "// AUTO-GENERATED")) &&
			strings.Contains(line, "DO NOT EDIT") {
			return true
		}
	}
	return false
}

func isGeneratedFilename(base string) bool {
	return strings.HasPrefix(base, "zz_generated.") ||
		base == "generated.pb.go" ||
		base == "types_swagger_doc_generated.go"
}

// evalE2EHygiene scans matching Go E2E files (including *_test.go) for brittle sleeps
// that violate asynchronous controller convergence assertions (Eventually / PollUntilContextTimeout).
func evalE2EHygiene(rootDir string, rule ir.SemanticRuleSpec, targetFilter map[string]bool) []report.Diagnostic {
	var diags []report.Diagnostic
	fset := token.NewFileSet()
	_ = filepath.WalkDir(rootDir, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "_output" || d.Name() == "vendor" || d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") {
			return nil
		}
		rel := toRelSlash(rootDir, p)
		if !matchesRuleFile(rule, rel, targetFilter) {
			return nil
		}
		file, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			return nil
		}
		timeAliases := map[string]bool{"time": true}
		for _, imp := range file.Imports {
			pathVal := strings.Trim(imp.Path.Value, `"`)
			if pathVal == "time" && imp.Name != nil && imp.Name.Name != "_" && imp.Name.Name != "." {
				timeAliases[imp.Name.Name] = true
			}
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "Sleep" {
					return true
				}
				if pkgIdent, ok := sel.X.(*ast.Ident); ok && timeAliases[pkgIdent.Name] {
					line := fset.Position(call.Pos()).Line
					diags = append(diags, makeRuleDiag(rule, filepath.ToSlash(filepath.Dir(rel)), rel, line, fn.Name.Name+":time.Sleep",
						fmt.Sprintf("Forbidden time.Sleep() inside E2E test %s(); poll convergence via gomega.Eventually or wait.PollUntilContextTimeout", fn.Name.Name)))
				}
				return true
			})
		}
		return nil
	})
	return diags
}

// checkExportedDocs enforces Kubernetes API & ComponentConfig documentation discipline
// (ported from k8s-crd-api/scripts/check-exported-docs.go):
// 1. Every exported func/method, type, and const/var doc comment begins with its exact identifier.
// 2. Every named exported struct field carries a semantic doc or line comment.
func checkExportedDocs(pkg *packages.Package, file *ast.File, relFile string, rule ir.SemanticRuleSpec) []report.Diagnostic {
	if isGeneratedFilename(filepath.Base(relFile)) {
		return nil
	}
	var diags []report.Diagnostic
	isTest := strings.HasSuffix(relFile, "_test.go")

	add := func(pos token.Pos, sym, msg string) {
		line := pkg.Fset.Position(pos).Line
		diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, sym, msg))
	}

	for _, decl := range file.Decls {
		switch node := decl.(type) {
		case *ast.FuncDecl:
			if node.Name.IsExported() && !(isTest && isGoTestEntryPoint(node.Name.Name)) && !docBeginsWithIdent(node.Doc, node.Name.Name) {
				add(node.Name.Pos(), node.Name.Name,
					fmt.Sprintf("Exported function or method %s needs a doc comment beginning with %q", node.Name.Name, node.Name.Name))
			}
		case *ast.GenDecl:
			for _, rawSpec := range node.Specs {
				switch spec := rawSpec.(type) {
				case *ast.TypeSpec:
					if spec.Name.IsExported() {
						doc := spec.Doc
						if doc == nil {
							doc = node.Doc
						}
						if !docBeginsWithIdent(doc, spec.Name.Name) {
							add(spec.Name.Pos(), spec.Name.Name,
								fmt.Sprintf("Exported type %s needs a doc comment beginning with %q", spec.Name.Name, spec.Name.Name))
						}
					}
					if st, ok := spec.Type.(*ast.StructType); ok && st.Fields != nil {
						for _, fld := range st.Fields.List {
							if len(fld.Names) == 0 {
								continue
							}
							for _, fn := range fld.Names {
								if fn.IsExported() && !hasNonEmptyComment(fld.Doc, fld.Comment) {
									add(fn.Pos(), spec.Name.Name+"."+fn.Name,
										fmt.Sprintf("Exported struct field %s.%s needs a semantic doc comment", spec.Name.Name, fn.Name))
								}
							}
						}
					}
				case *ast.ValueSpec:
					doc := spec.Doc
					if doc == nil && len(node.Specs) == 1 {
						doc = node.Doc
					}
					for _, name := range spec.Names {
						if name.IsExported() && !docBeginsWithIdent(doc, name.Name) {
							add(name.Pos(), name.Name,
								fmt.Sprintf("Exported constant or variable %s needs its own doc comment beginning with %q", name.Name, name.Name))
						}
					}
				}
			}
		}
	}
	return diags
}

func isGoTestEntryPoint(name string) bool {
	for _, p := range []string{"Test", "Benchmark", "Fuzz", "Example"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

func docBeginsWithIdent(doc *ast.CommentGroup, ident string) bool {
	if doc == nil {
		return false
	}
	txt := strings.TrimSpace(doc.Text())
	return txt == ident || strings.HasPrefix(txt, ident+" ") || strings.HasPrefix(txt, ident+"\n")
}

func hasNonEmptyComment(groups ...*ast.CommentGroup) bool {
	for _, g := range groups {
		if g != nil && strings.TrimSpace(g.Text()) != "" {
			return true
		}
	}
	return false
}

// checkControllerSetupAndMappers enforces k8s-controller builder & watch-mapper safety:
// 1. No duplicate .Owns(&T{}) + .Watches(&T{}, ...) for the same type on the same controller builder chain.
// 2. No global .WithEventFilter(...) on a builder that also registers secondary .Owns(...) or .Watches(...).
// 3. Map functions passed to EnqueueRequestsFromMapFunc must not issue unfiltered O(N) .List(...) scans.
func checkControllerSetupAndMappers(pkg *packages.Package, file *ast.File, relFile string, rule ir.SemanticRuleSpec) []report.Diagnostic {
	var diags []report.Diagnostic

	// Collect package-level function/method declarations by name so cross-file mapper references can be inspected.
	pkgFuncs := make(map[string]*ast.FuncDecl)
	for _, sf := range pkg.Syntax {
		for _, decl := range sf.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Body != nil {
				pkgFuncs[fn.Name.Name] = fn
			}
		}
	}

	mapperNamesInThisFile := make(map[string]token.Pos)

	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}

		// Inspect controller-runtime builder chains inside SetupWithManager (or setup helpers)
		visitedChainCalls := make(map[*ast.CallExpr]bool)
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || visitedChainCalls[call] {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}

			// Detect EnqueueRequestsFromMapFunc / TypedEnqueueRequestsFromMapFunc arguments
			if (sel.Sel.Name == "EnqueueRequestsFromMapFunc" || sel.Sel.Name == "TypedEnqueueRequestsFromMapFunc") && len(call.Args) >= 1 {
				switch arg := call.Args[0].(type) {
				case *ast.FuncLit:
					diags = append(diags, checkMapperBodyUnindexedList(pkg, relFile, fn.Name.Name, arg.Body, rule)...)
				case *ast.Ident:
					mapperNamesInThisFile[arg.Name] = arg.Pos()
				case *ast.SelectorExpr:
					mapperNamesInThisFile[arg.Sel.Name] = arg.Pos()
				}
			}

			if sel.Sel.Name != "Complete" && sel.Sel.Name != "Build" {
				return true
			}

			// Walk backwards down the fluent builder chain: ctrl.NewControllerManagedBy(mgr)...Complete(r)
			ownedTypes := make(map[string]token.Pos)
			watchedTypes := make(map[string]token.Pos)
			var eventFilterPos token.Pos
			isCtrlBuilder := false

			cur := ast.Expr(call)
			for {
				c, isCall := cur.(*ast.CallExpr)
				if !isCall {
					break
				}
				visitedChainCalls[c] = true
				s, isSel := c.Fun.(*ast.SelectorExpr)
				if !isSel {
					break
				}
				switch s.Sel.Name {
				case "NewControllerManagedBy", "ControllerManagedBy":
					isCtrlBuilder = true
				case "Owns":
					if len(c.Args) >= 1 {
						if t := derefTypeName(pkg.TypesInfo.TypeOf(c.Args[0])); t != "" {
							ownedTypes[t] = c.Pos()
						}
					}
				case "Watches":
					if len(c.Args) >= 1 {
						if t := derefTypeName(pkg.TypesInfo.TypeOf(c.Args[0])); t != "" {
							watchedTypes[t] = c.Pos()
						}
					}
				case "WithEventFilter":
					eventFilterPos = c.Pos()
				}
				cur = s.X
			}

			if !isCtrlBuilder {
				return true
			}

			for t, wPos := range watchedTypes {
				if _, alsoOwned := ownedTypes[t]; alsoOwned {
					line := pkg.Fset.Position(wPos).Line
					diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, fn.Name.Name+":Owns+Watches:"+t,
						fmt.Sprintf("Controller builder in %s() registers both Owns() and Watches() for %s, causing duplicate enqueue storms", fn.Name.Name, t)))
				}
			}

			if eventFilterPos != token.NoPos && (len(ownedTypes) > 0 || len(watchedTypes) > 0) {
				line := pkg.Fset.Position(eventFilterPos).Line
				diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, fn.Name.Name+":WithEventFilter",
					fmt.Sprintf("Global WithEventFilter() in %s() applies primary predicates to Owns/Watches secondary resources and can silently drop child events; use builder.WithPredicates(...) per input", fn.Name.Name)))
			}
			return true
		})
	}

	// Check named mapper functions declared in this file (or referenced from SetupWithManager in this package)
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		if _, isMapper := mapperNamesInThisFile[fn.Name.Name]; isMapper || isWatchMapperSignature(pkg.TypesInfo, fn) {
			diags = append(diags, checkMapperBodyUnindexedList(pkg, relFile, fn.Name.Name, fn.Body, rule)...)
		}
	}
	_ = pkgFuncs
	return diags
}

func isWatchMapperSignature(info *types.Info, fn *ast.FuncDecl) bool {
	if fn.Type.Params == nil || fn.Type.Results == nil || len(fn.Type.Results.List) != 1 {
		return false
	}
	resType := info.TypeOf(fn.Type.Results.List[0].Type)
	if resType == nil {
		return false
	}
	slice, ok := resType.(*types.Slice)
	if !ok {
		return false
	}
	elemStr := slice.Elem().String()
	return strings.HasSuffix(elemStr, "reconcile.Request")
}

func checkMapperBodyUnindexedList(pkg *packages.Package, relFile, fnName string, body *ast.BlockStmt, rule ir.SemanticRuleSpec) []report.Diagnostic {
	var diags []report.Diagnostic
	ast.Inspect(body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) < 2 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "List" {
			return true
		}
		// Verify receiver is a controller-runtime client.Reader / client.Client
		recvType := pkg.TypesInfo.TypeOf(sel.X)
		if recvType == nil || !strings.Contains(recvType.String(), "sigs.k8s.io/controller-runtime/pkg/client") {
			return true
		}
		hasIndexOrSelector := false
		for _, optArg := range call.Args[2:] {
			optType := pkg.TypesInfo.TypeOf(optArg)
			if optType == nil {
				continue
			}
			ts := optType.String()
			if strings.Contains(ts, "MatchingFields") ||
				strings.Contains(ts, "MatchingLabels") ||
				strings.Contains(ts, "ListOptions") {
				hasIndexOrSelector = true
				break
			}
		}
		if !hasIndexOrSelector {
			line := pkg.Fset.Position(call.Pos()).Line
			diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, fnName+":unindexed-List",
				fmt.Sprintf("Watch map function %s() calls client.List() without client.MatchingFields or client.MatchingLabels, causing O(N) full-cache scans on every secondary event", fnName)))
		}
		return true
	})
	return diags
}

func bodyCallsFunctionNamed(body *ast.BlockStmt, targetName string) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		switch fun := call.Fun.(type) {
		case *ast.Ident:
			if fun.Name == targetName {
				found = true
				return false
			}
		case *ast.SelectorExpr:
			if fun.Sel.Name == targetName {
				found = true
				return false
			}
		}
		return true
	})
	return found
}
