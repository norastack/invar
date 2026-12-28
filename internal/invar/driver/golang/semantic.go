package golang

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/tools/go/packages"

	"github.com/norastack/invar/internal/invar/compiler"
	"github.com/norastack/invar/internal/invar/convention/check"
	"github.com/norastack/invar/pkg/ir"
	"github.com/norastack/invar/pkg/report"
)

// SupportedAnalyzers returns the set of built-in Go semantic analyzer identifiers.
func SupportedAnalyzers() []string {
	return []string{
		"go.struct-tags",
		"go.comment-marker",
		"go.forbidden-import",
		"go.no-panic",
		"go.error-wrap",
		"go.context-usage",
		"go.typed-nil-return",
		"go.structured-logging",
		"go.forbidden-call",
		"go.field-ownership",
		"go.k8s-reconciler",
		"go.k8s-strategy",
		"go.k8s-table-cells",
		"go.stdio-hygiene",
		"go.slog-kv",
		"go.exported-doc",
		"go.generated-header",
		"go.e2e-hygiene",
		"go.automaxprocs-import",
		"go.options-hygiene",
		"go.no-init-func",
		"go.interface-assertion",
		"go.lean-trusted",
	}
}

// RunSemanticChecks executes configured Go semantic and type-level analyzers.
func (d *Driver) RunSemanticChecks(ctx context.Context, req ir.SemanticCheckRequest) ([]report.Diagnostic, error) {
	if len(req.Rules) == 0 {
		return nil, nil
	}

	d.mu.Lock()
	pkgs := d.lastPkgs
	sameRoot := d.lastRoot == req.RootDir
	d.mu.Unlock()

	if !sameRoot || pkgs == nil {
		cfg := &packages.Config{
			Context: ctx,
			Dir:     req.RootDir,
			Mode: packages.NeedName |
				packages.NeedFiles |
				packages.NeedCompiledGoFiles |
				packages.NeedImports |
				packages.NeedTypes |
				packages.NeedSyntax |
				packages.NeedTypesInfo,
		}
		loaded, err := packages.Load(cfg, computePatterns(ir.BuildOptions{RootDir: req.RootDir, TargetFiles: req.TargetFiles})...)
		if err != nil {
			return nil, err
		}
		pkgs = loaded
	}

	targetFilter := make(map[string]bool, len(req.TargetFiles))
	for _, tf := range req.TargetFiles {
		targetFilter[toRelSlash(req.RootDir, tf)] = true
	}

	var diags []report.Diagnostic
	for _, rule := range req.Rules {
		switch rule.Analyzer {
		case "go.struct-tags":
			diags = append(diags, evalStructTags(req.Graph, rule, targetFilter)...)
		case "go.comment-marker":
			diags = append(diags, evalCommentMarker(req.Graph, rule, targetFilter)...)
		case "go.forbidden-import":
			diags = append(diags, evalForbiddenImport(req.Graph, rule, targetFilter)...)
		case "go.generated-header":
			diags = append(diags, evalGeneratedHeaders(req.RootDir, rule, targetFilter)...)
		case "go.e2e-hygiene":
			diags = append(diags, evalE2EHygiene(req.RootDir, rule, targetFilter)...)
		case "go.interface-assertion":
			diags = append(diags, evalInterfaceAssertions(req.RootDir, pkgs, rule, targetFilter)...)
		case "go.lean-trusted":
			diags = append(diags, evalLeanTrusted(req.RootDir, pkgs, req.Graph, rule, targetFilter)...)
		default:
			diags = append(diags, evalTypedAST(req.RootDir, pkgs, rule, targetFilter)...)
		}
	}
	return diags, nil
}

func evalStructTags(pg *ir.ProjectGraph, rule ir.SemanticRuleSpec, targetFilter map[string]bool) []report.Diagnostic {
	if pg == nil {
		return nil
	}
	forbidTags := compiler.StringSliceFromAny(rule.Params["forbidTags"])
	requireTags := compiler.StringSliceFromAny(rule.Params["requireTags"])
	var diags []report.Diagnostic

	for _, u := range pg.Units {
		for _, st := range u.Structs {
			if !matchesRuleFile(rule, st.File, targetFilter) {
				continue
			}
			for _, fld := range st.Fields {
				for _, ft := range forbidTags {
					if containsStr(fld.TagKeys, ft) {
						diags = append(diags, makeRuleDiag(rule, u.ID, st.File, fld.Line, st.Name+"."+fld.Name,
							fmt.Sprintf("Struct %s field %q carries forbidden tag %q", st.Name, fld.Name, ft)))
					}
				}
				if fld.Name != "" && isExportedIdent(fld.Name) {
					for _, rt := range requireTags {
						if !containsStr(fld.TagKeys, rt) {
							diags = append(diags, makeRuleDiag(rule, u.ID, st.File, fld.Line, st.Name+"."+fld.Name,
								fmt.Sprintf("Struct %s exported field %q is missing required tag %q", st.Name, fld.Name, rt)))
						}
					}
				}
			}
		}
	}
	return diags
}

func evalCommentMarker(pg *ir.ProjectGraph, rule ir.SemanticRuleSpec, targetFilter map[string]bool) []report.Diagnostic {
	if pg == nil {
		return nil
	}
	rawRe, _ := rule.Params["requireMarkerRegex"].(string)
	if rawRe == "" {
		return nil
	}
	re, err := regexp.Compile(rawRe)
	if err != nil {
		return nil
	}
	var diags []report.Diagnostic
	for _, u := range pg.Units {
		for _, file := range u.Files {
			if !matchesRuleFile(rule, file, targetFilter) {
				continue
			}
			matched := false
			for _, m := range u.Markers {
				if m.File == file && re.MatchString(m.Text) {
					matched = true
					break
				}
			}
			if !matched {
				diags = append(diags, makeRuleDiag(rule, u.ID, file, 1, file,
					fmt.Sprintf("File %s is missing required directive comment matching %q", file, rawRe)))
			}
		}
	}
	return diags
}

func evalLeanTrusted(rootDir string, pkgs []*packages.Package, pg *ir.ProjectGraph, rule ir.SemanticRuleSpec, targetFilter map[string]bool) []report.Diagnostic {
	if pg == nil {
		return nil
	}
	arch, _ := rule.Params["architecture"].(*compiler.ArchitectureMap)
	engineName, _ := rule.Params["engine"].(string)
	if engineName == "" {
		engineName = compiler.FormalEngineGo2Lean
	}

	// Index loaded AST files by slash-normalized relative path for symbol anchoring.
	type parsedFile struct {
		fset *token.FileSet
		file *ast.File
	}
	astIndex := make(map[string]parsedFile)
	for _, pkg := range pkgs {
		for i, astFile := range pkg.Syntax {
			if i >= len(pkg.CompiledGoFiles) {
				break
			}
			rel := toRelSlash(rootDir, pkg.CompiledGoFiles[i])
			astIndex[rel] = parsedFile{fset: pkg.Fset, file: astFile}
		}
	}
	loadParsed := func(relFile string) (parsedFile, bool) {
		if pf, ok := astIndex[relFile]; ok {
			return pf, true
		}
		abs := filepath.Join(rootDir, filepath.FromSlash(relFile))
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, abs, nil, parser.ParseComments)
		if err != nil || f == nil {
			return parsedFile{}, false
		}
		pf := parsedFile{fset: fset, file: f}
		astIndex[relFile] = pf
		return pf, true
	}

	unitIDs := make([]string, 0, len(pg.Units))
	for id := range pg.Units {
		unitIDs = append(unitIDs, id)
	}
	sort.Strings(unitIDs)

	var diags []report.Diagnostic
	for _, id := range unitIDs {
		u := pg.Units[id]
		if arch != nil && !check.IsFormalRing(arch, u.RelDir, engineName) {
			continue
		}
		perFileSymCount := make(map[string]int)
		for _, m := range u.Markers {
			if !check.IsLeanTrustedComment(m.Text) {
				continue
			}
			if len(targetFilter) > 0 && !targetFilter[m.File] {
				continue
			}
			if arch == nil && !matchesRuleFile(rule, m.File, targetFilter) {
				continue
			}
			baseSym := fmt.Sprintf("lean:trusted@L%d", m.Line)
			if pf, ok := loadParsed(m.File); ok {
				if declSym := findNearestDeclSymbol(pf.fset, pf.file, m.Line); declSym != "" {
					baseSym = "lean:trusted:" + declSym
				}
			}
			key := m.File + "\x00" + baseSym
			perFileSymCount[key]++
			sym := baseSym
			if perFileSymCount[key] > 1 {
				sym = fmt.Sprintf("%s#%d", baseSym, perFileSymCount[key])
			}
			diags = append(diags, makeRuleDiag(rule, u.ID, m.File, m.Line, sym,
				fmt.Sprintf("Unregistered //lean:trusted directive at %s:%d assumes contract without formal proof", m.File, m.Line)))
		}
	}
	return diags
}

func findNearestDeclSymbol(fset *token.FileSet, file *ast.File, line int) string {
	if fset == nil || file == nil {
		return ""
	}
	bestNextLine := 0
	bestNextSym := ""
	for _, decl := range file.Decls {
		startLine := fset.Position(decl.Pos()).Line
		endLine := fset.Position(decl.End()).Line
		sym := declSymbolName(decl)
		if sym == "" {
			continue
		}
		if line >= startLine && line <= endLine {
			return sym
		}
		if startLine >= line && (bestNextLine == 0 || startLine < bestNextLine) {
			bestNextLine = startLine
			bestNextSym = sym
		}
	}
	return bestNextSym
}

func declSymbolName(decl ast.Decl) string {
	switch d := decl.(type) {
	case *ast.FuncDecl:
		if d.Recv != nil && len(d.Recv.List) > 0 {
			return fmt.Sprintf("(%s).%s", exprTypeName(d.Recv.List[0].Type), d.Name.Name)
		}
		return d.Name.Name
	case *ast.GenDecl:
		for _, spec := range d.Specs {
			switch s := spec.(type) {
			case *ast.TypeSpec:
				return s.Name.Name
			case *ast.ValueSpec:
				if len(s.Names) > 0 {
					return s.Names[0].Name
				}
			}
		}
	}
	return ""
}

func exprTypeName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		return "*" + exprTypeName(t.X)
	case *ast.IndexExpr:
		return exprTypeName(t.X)
	case *ast.IndexListExpr:
		return exprTypeName(t.X)
	default:
		return ""
	}
}

func evalForbiddenImport(pg *ir.ProjectGraph, rule ir.SemanticRuleSpec, targetFilter map[string]bool) []report.Diagnostic {
	if pg == nil {
		return nil
	}
	banned := compiler.StringSliceFromAny(rule.Params["imports"])
	var diags []report.Diagnostic
	for _, e := range pg.Edges {
		if !matchesRuleFile(rule, e.File, targetFilter) {
			continue
		}
		if check.MatchAnyGlob(banned, e.ToTarget) {
			diags = append(diags, makeRuleDiag(rule, e.FromUnit, e.File, e.Line, e.ToTarget,
				fmt.Sprintf("Forbidden import %q in %s", e.ToTarget, e.File)))
		}
	}
	return diags
}

func evalTypedAST(rootDir string, pkgs []*packages.Package, rule ir.SemanticRuleSpec, targetFilter map[string]bool) []report.Diagnostic {
	var diags []report.Diagnostic

	for _, pkg := range pkgs {
		if pkg.TypesInfo == nil || len(pkg.Syntax) == 0 {
			continue
		}
		for i, astFile := range pkg.Syntax {
			if i >= len(pkg.CompiledGoFiles) {
				break
			}
			absFile := pkg.CompiledGoFiles[i]
			if strings.HasSuffix(absFile, "_test.go") {
				continue
			}
			relFile := toRelSlash(rootDir, absFile)
			if isGeneratedGoFile(relFile, astFile) || !matchesRuleFile(rule, relFile, targetFilter) {
				continue
			}

			switch rule.Analyzer {
			case "go.no-panic":
				allowInit, _ := rule.Params["allowInInitRegistration"].(bool)
				diags = append(diags, checkNoPanic(pkg, astFile, relFile, rule, allowInit)...)
			case "go.error-wrap":
				diags = append(diags, checkErrorWrap(pkg, astFile, relFile, rule)...)
			case "go.context-usage":
				diags = append(diags, checkContextUsage(pkg, astFile, relFile, rule)...)
			case "go.typed-nil-return":
				diags = append(diags, checkTypedNilReturn(pkg, astFile, relFile, rule)...)
			case "go.structured-logging":
				diags = append(diags, checkStructuredLogging(pkg, astFile, relFile, rule)...)
			case "go.forbidden-call":
				diags = append(diags, checkForbiddenCall(pkg, astFile, relFile, rule)...)
			case "go.field-ownership":
				diags = append(diags, checkFieldOwnership(pkg, astFile, relFile, rule)...)
			case "go.k8s-reconciler":
				diags = append(diags, checkK8sReconciler(pkg, astFile, relFile, rule)...)
			case "go.k8s-strategy":
				diags = append(diags, checkK8sStrategy(pkg, astFile, relFile, rule)...)
			case "go.k8s-table-cells":
				diags = append(diags, checkK8sTableCells(pkg, astFile, relFile, rule)...)
			case "go.stdio-hygiene":
				diags = append(diags, checkStdioHygiene(pkg, astFile, relFile, rule)...)
			case "go.slog-kv":
				diags = append(diags, checkSlogKV(pkg, astFile, relFile, rule)...)
			case "go.exported-doc":
				diags = append(diags, checkExportedDocs(pkg, astFile, relFile, rule)...)
			case "go.automaxprocs-import":
				diags = append(diags, checkAutomaxprocsImport(pkg, astFile, relFile, rule)...)
			case "go.options-hygiene":
				diags = append(diags, checkOptionsHygiene(pkg, astFile, relFile, rule)...)
			case "go.no-init-func":
				diags = append(diags, checkNoInitFunc(pkg, astFile, relFile, rule)...)
			}
		}
	}
	return diags
}

func checkNoPanic(pkg *packages.Package, file *ast.File, relFile string, rule ir.SemanticRuleSpec, allowInit bool) []report.Diagnostic {
	var diags []report.Diagnostic
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		if allowInit && fn.Recv == nil && fn.Name.Name == "init" {
			continue
		}
		if pkg.Name == "main" && fn.Recv == nil && fn.Name.Name == "main" {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			// Builtin panic(...)
			if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "panic" {
				if _, isBuiltin := pkg.TypesInfo.Uses[id].(*types.Builtin); isBuiltin {
					line := pkg.Fset.Position(call.Pos()).Line
					diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, fn.Name.Name+":panic",
						fmt.Sprintf("Forbidden panic() call in %s(); return an error instead", fn.Name.Name)))
				}
			}
			// os.Exit, log.Fatal*, or klog.Fatal*/klog.Exit*
			pkgPath, sym := resolvedCallSymbol(pkg.TypesInfo, call)
			if (pkgPath == "os" && sym == "Exit") ||
				(pkgPath == "log" && strings.HasPrefix(sym, "Fatal")) ||
				(isKlogPkgPath(pkgPath) && (strings.HasPrefix(sym, "Fatal") || strings.HasPrefix(sym, "Exit"))) {
				line := pkg.Fset.Position(call.Pos()).Line
				diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, fn.Name.Name+":"+pkgPath+"."+sym,
					fmt.Sprintf("Forbidden %s.%s() call in non-main function %s()", pkgPath, sym, fn.Name.Name)))
			}
			return true
		})
	}
	return diags
}

func isKlogPkgPath(pkgPath string) bool {
	return pkgPath == "k8s.io/klog/v2" || pkgPath == "k8s.io/klog" ||
		strings.HasSuffix(pkgPath, "/klog/v2") || strings.HasSuffix(pkgPath, "/klog")
}

// A package named errorsx alone does not imply a fluent error API.
func hasCauseMethod(info *types.Info, call *ast.CallExpr) bool {
	t := info.TypeOf(call)
	if t == nil {
		return false
	}
	method, _, _ := types.LookupFieldOrMethod(t, false, nil, "WithCause")
	fn, ok := method.(*types.Func)
	if !ok {
		return false
	}
	sig := fn.Signature()
	return sig.Params().Len() == 1 && types.Identical(sig.Params().At(0).Type(), types.Universe.Lookup("error").Type()) &&
		sig.Results().Len() == 1 && types.Identical(sig.Results().At(0).Type(), t)
}

func checkErrorWrap(pkg *packages.Package, file *ast.File, relFile string, rule ir.SemanticRuleSpec) []report.Diagnostic {
	var diags []report.Diagnostic
	errIface := types.Universe.Lookup("error").Type().Underlying().(*types.Interface)

	// Pre-index calls anchored inside a fluent .WithCause(...) chain (e.g. errorsx.New(...).WithCause(err)).
	withCauseCalls := make(map[*ast.CallExpr]bool)
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "WithCause" {
			return true
		}
		cur := sel.X
		for {
			innerCall, ok := cur.(*ast.CallExpr)
			if !ok {
				break
			}
			withCauseCalls[innerCall] = true
			innerSel, ok := innerCall.Fun.(*ast.SelectorExpr)
			if !ok {
				break
			}
			cur = innerSel.X
		}
		return true
	})

	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) < 2 {
			return true
		}
		pkgPath, sym := resolvedCallSymbol(pkg.TypesInfo, call)

		// 1. errorsx.New(code, reason, format, args...) formatting an error value without .WithCause(...)
		if strings.HasSuffix(pkgPath, "/errorsx") && sym == "New" && len(call.Args) >= 4 &&
			!withCauseCalls[call] && hasCauseMethod(pkg.TypesInfo, call) {
			for _, arg := range call.Args[3:] {
				if implementsErrorType(pkg.TypesInfo, arg, errIface) {
					line := pkg.Fset.Position(call.Pos()).Line
					diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, "errorsx.New",
						"errorsx.New formats an error value without chaining .WithCause(err), dropping the underlying error cause"))
					break
				}
			}
			return true
		}

		// 2. fmt.Errorf positional %w check (catches both missing %w and multi-error "%w: %v")
		if pkgPath != "fmt" || sym != "Errorf" || call.Ellipsis != token.NoPos {
			return true
		}
		fmtLit, ok := call.Args[0].(*ast.BasicLit)
		if !ok || fmtLit.Kind != token.STRING {
			return true
		}
		fmtStr, err := strconv.Unquote(fmtLit.Value)
		if err != nil {
			return true
		}

		verbs, simple := parseSequentialPrintfVerbs(fmtStr)
		if simple && len(verbs) == len(call.Args)-1 {
			for idx, arg := range call.Args[1:] {
				if implementsErrorType(pkg.TypesInfo, arg, errIface) && verbs[idx] != 'w' {
					line := pkg.Fset.Position(arg.Pos()).Line
					diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, "fmt.Errorf",
						fmt.Sprintf("fmt.Errorf formats an error value with %%%c instead of %%w, truncating the error chain", verbs[idx])))
					break
				}
			}
			return true
		}

		if strings.Contains(fmtStr, "%w") {
			return true
		}
		for _, arg := range call.Args[1:] {
			if implementsErrorType(pkg.TypesInfo, arg, errIface) {
				line := pkg.Fset.Position(call.Pos()).Line
				diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, "fmt.Errorf",
					"fmt.Errorf formats an error value without %w, truncating the error chain"))
				break
			}
		}
		return true
	})
	return diags
}

func implementsErrorType(info *types.Info, expr ast.Expr, errIface *types.Interface) bool {
	tv, ok := info.Types[expr]
	return ok && tv.Type != nil && types.Implements(tv.Type, errIface)
}

func parseSequentialPrintfVerbs(format string) ([]byte, bool) {
	var verbs []byte
	for i := 0; i < len(format); i++ {
		if format[i] != '%' {
			continue
		}
		i++
		if i >= len(format) {
			return nil, false
		}
		if format[i] == '%' {
			continue
		}
		for i < len(format) && strings.ContainsRune("+-# 0", rune(format[i])) {
			i++
		}
		if i < len(format) && (format[i] == '*' || format[i] == '[') {
			return nil, false
		}
		for i < len(format) && format[i] >= '0' && format[i] <= '9' {
			i++
		}
		if i < len(format) && format[i] == '.' {
			i++
			if i < len(format) && (format[i] == '*' || format[i] == '[') {
				return nil, false
			}
			for i < len(format) && format[i] >= '0' && format[i] <= '9' {
				i++
			}
		}
		if i >= len(format) || format[i] == '[' {
			return nil, false
		}
		verbs = append(verbs, format[i])
	}
	return verbs, true
}

func checkContextUsage(pkg *packages.Package, file *ast.File, relFile string, rule ir.SemanticRuleSpec) []report.Diagnostic {
	var diags []report.Diagnostic
	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.TypeSpec:
			st, ok := node.Type.(*ast.StructType)
			if !ok || st.Fields == nil {
				return true
			}
			for _, fld := range st.Fields.List {
				t := pkg.TypesInfo.TypeOf(fld.Type)
				if t != nil && t.String() == "context.Context" {
					line := pkg.Fset.Position(fld.Pos()).Line
					diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, node.Name.Name+".ctx",
						fmt.Sprintf("Struct %s stores context.Context in a struct field", node.Name.Name)))
				}
			}
		case *ast.FuncDecl:
			if node.Type.Params == nil || len(node.Type.Params.List) <= 1 {
				return true
			}
			for idx, param := range node.Type.Params.List {
				if idx == 0 {
					continue
				}
				t := pkg.TypesInfo.TypeOf(param.Type)
				if t != nil && t.String() == "context.Context" {
					line := pkg.Fset.Position(param.Pos()).Line
					diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, node.Name.Name,
						fmt.Sprintf("Function %s accepts context.Context at parameter index %d instead of first parameter", node.Name.Name, idx)))
				}
			}
		}
		return true
	})
	return diags
}

func checkTypedNilReturn(pkg *packages.Package, file *ast.File, relFile string, rule ir.SemanticRuleSpec) []report.Diagnostic {
	var diags []report.Diagnostic
	ast.Inspect(file, func(n ast.Node) bool {
		fn, ok := n.(*ast.FuncDecl)
		if !ok || fn.Body == nil || fn.Type.Results == nil {
			return true
		}
		// Locate result slots that have an interface type (including error)
		var resultTypes []types.Type
		for _, res := range fn.Type.Results.List {
			t := pkg.TypesInfo.TypeOf(res.Type)
			count := len(res.Names)
			if count == 0 {
				count = 1
			}
			for k := 0; k < count; k++ {
				resultTypes = append(resultTypes, t)
			}
		}
		// Track local pointer variables declared without non-nil initializer (classic typed-nil trap: `var err *MyErr; ...; return err`)
		zeroPtrVars := make(map[types.Object]bool)
		ast.Inspect(fn.Body, func(dn ast.Node) bool {
			vs, ok := dn.(*ast.ValueSpec)
			if !ok {
				return true
			}
			for i, nameIdent := range vs.Names {
				hasNonNilInit := false
				if i < len(vs.Values) {
					if id, isIdent := vs.Values[i].(*ast.Ident); !isIdent || id.Name != "nil" {
						hasNonNilInit = true
					}
				}
				if !hasNonNilInit {
					if obj := pkg.TypesInfo.Defs[nameIdent]; obj != nil && obj.Type() != nil {
						if _, isPtr := obj.Type().Underlying().(*types.Pointer); isPtr {
							zeroPtrVars[obj] = true
						}
					}
				}
			}
			return true
		})

		ast.Inspect(fn.Body, func(bn ast.Node) bool {
			ret, ok := bn.(*ast.ReturnStmt)
			if !ok {
				return true
			}
			for idx, expr := range ret.Results {
				if idx >= len(resultTypes) || resultTypes[idx] == nil {
					continue
				}
				if _, isIface := resultTypes[idx].Underlying().(*types.Interface); !isIface {
					continue
				}
				// 1. Explicit typed-nil conversion e.g. (*MyError)(nil) returned as interface/error
				if call, ok := expr.(*ast.CallExpr); ok && len(call.Args) == 1 {
					if argID, ok := call.Args[0].(*ast.Ident); ok && argID.Name == "nil" {
						et := pkg.TypesInfo.TypeOf(expr)
						if et != nil {
							if _, isPtr := et.Underlying().(*types.Pointer); isPtr {
								line := pkg.Fset.Position(expr.Pos()).Line
								diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, fn.Name.Name,
									fmt.Sprintf("Returning typed-nil pointer (%s)(nil) as interface %s creates a non-nil interface trap", et.String(), resultTypes[idx].String())))
							}
						}
					}
				}
				// 2. Local nil-initialized concrete pointer variable returned directly as interface/error
				if id, ok := expr.(*ast.Ident); ok {
					if obj := pkg.TypesInfo.Uses[id]; obj != nil && zeroPtrVars[obj] {
						line := pkg.Fset.Position(expr.Pos()).Line
						diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, fn.Name.Name+":"+id.Name,
							fmt.Sprintf("Returning concrete pointer variable %q (%s) as interface %s risks returning a non-nil typed-nil interface", id.Name, obj.Type().String(), resultTypes[idx].String())))
					}
				}
			}
			return true
		})
		return true
	})
	return diags
}

func checkStructuredLogging(pkg *packages.Package, file *ast.File, relFile string, rule ir.SemanticRuleSpec) []report.Diagnostic {
	var diags []report.Diagnostic
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		pkgPath, sym := resolvedCallSymbol(pkg.TypesInfo, call)
		if pkgPath == "log" && (strings.HasPrefix(sym, "Print") || strings.HasPrefix(sym, "Fatal") || strings.HasPrefix(sym, "Panic")) {
			line := pkg.Fset.Position(call.Pos()).Line
			diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, "log."+sym,
				fmt.Sprintf("Stdlib log.%s is forbidden; use structured logger (slog/klog)", sym)))
		}
		return true
	})
	return diags
}

func checkForbiddenCall(pkg *packages.Package, file *ast.File, relFile string, rule ir.SemanticRuleSpec) []report.Diagnostic {
	banned := compiler.StringSliceFromAny(rule.Params["symbols"])
	if len(banned) == 0 {
		return nil
	}
	var diags []report.Diagnostic
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		if len(rule.Functions) > 0 && !matchesFunctionFilter(rule.Functions, fn.Name.Name) {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			pkgPath, sym := resolvedCallSymbol(pkg.TypesInfo, call)
			if pkgPath == "" || sym == "" {
				return true
			}
			qualified := pkgPath + "." + sym
			for _, b := range banned {
				if qualified == b || check.MatchGlob(b, qualified) {
					line := pkg.Fset.Position(call.Pos()).Line
					diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, qualified,
						fmt.Sprintf("Forbidden call to %s inside %s()", qualified, fn.Name.Name)))
				}
			}
			return true
		})
	}
	return diags
}

func checkFieldOwnership(pkg *packages.Package, file *ast.File, relFile string, rule ir.SemanticRuleSpec) []report.Diagnostic {
	targetType, _ := rule.Params["targetType"].(string)
	fields := compiler.StringSliceFromAny(rule.Params["fields"])
	allowedPkgs := compiler.StringSliceFromAny(rule.Params["allowedPackages"])
	if targetType == "" || len(fields) == 0 {
		return nil
	}
	if check.MatchAnyGlob(allowedPkgs, pkg.PkgPath) {
		return nil
	}

	fieldSet := make(map[string]bool, len(fields))
	for _, f := range fields {
		fieldSet[f] = true
	}

	matchesOwnedSelector := func(expr ast.Expr) (string, bool) {
		sel, ok := expr.(*ast.SelectorExpr)
		if !ok || !fieldSet[sel.Sel.Name] {
			return "", false
		}
		xt := pkg.TypesInfo.TypeOf(sel.X)
		if xt == nil {
			return "", false
		}
		if ptr, ok := xt.(*types.Pointer); ok {
			xt = ptr.Elem()
		}
		if xt.String() == targetType {
			return sel.Sel.Name, true
		}
		return "", false
	}

	var diags []report.Diagnostic
	ast.Inspect(file, func(n ast.Node) bool {
		switch stmt := n.(type) {
		case *ast.AssignStmt:
			for _, lhs := range stmt.Lhs {
				if fld, ok := matchesOwnedSelector(lhs); ok {
					line := pkg.Fset.Position(lhs.Pos()).Line
					diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, targetType+"."+fld,
						fmt.Sprintf("Package %q cannot directly mutate owned field %s.%s (allowed owners: %v)", pkg.PkgPath, targetType, fld, allowedPkgs)))
				}
			}
		case *ast.IncDecStmt:
			if fld, ok := matchesOwnedSelector(stmt.X); ok {
				line := pkg.Fset.Position(stmt.Pos()).Line
				diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, targetType+"."+fld,
					fmt.Sprintf("Package %q cannot directly increment/decrement owned field %s.%s", pkg.PkgPath, targetType, fld)))
			}
		case *ast.UnaryExpr:
			if stmt.Op == token.AND {
				if fld, ok := matchesOwnedSelector(stmt.X); ok {
					line := pkg.Fset.Position(stmt.Pos()).Line
					diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, "&"+targetType+"."+fld,
						fmt.Sprintf("Package %q cannot take mutable address of owned field %s.%s", pkg.PkgPath, targetType, fld)))
				}
			}
		}
		return true
	})
	return diags
}

func resolvedCallSymbol(info *types.Info, call *ast.CallExpr) (string, string) {
	switch fun := call.Fun.(type) {
	case *ast.SelectorExpr:
		if obj := info.Uses[fun.Sel]; obj != nil && obj.Pkg() != nil {
			return obj.Pkg().Path(), obj.Name()
		}
	case *ast.Ident:
		if obj := info.Uses[fun]; obj != nil && obj.Pkg() != nil {
			return obj.Pkg().Path(), obj.Name()
		}
	}
	return "", ""
}

func matchesRuleFile(rule ir.SemanticRuleSpec, relFile string, targetFilter map[string]bool) bool {
	if len(targetFilter) > 0 && !targetFilter[relFile] {
		return false
	}
	if len(rule.ExcludePaths) > 0 && check.MatchAnyGlob(rule.ExcludePaths, relFile) {
		return false
	}
	if len(rule.MatchPaths) == 0 {
		return true
	}
	return check.MatchAnyGlob(rule.MatchPaths, relFile)
}

func matchesFunctionFilter(patterns []string, fnName string) bool {
	for _, pat := range patterns {
		if check.MatchGlob(pat, fnName) {
			return true
		}
	}
	return false
}

func makeRuleDiag(rule ir.SemanticRuleSpec, unit, file string, line int, symbol, msg string) report.Diagnostic {
	return report.Diagnostic{
		RuleID:       rule.ID,
		Severity:     rule.Severity,
		Phase:        rule.Phase,
		EvidenceKind: report.EvidenceDeterministicStatic,
		Language:     "go",
		Unit:         unit,
		Path:         file,
		Line:         line,
		Symbol:       symbol,
		Message:      msg,
		Rationale:    rule.Rationale,
		Remediation:  rule.Remediation,
	}
}

func isExportedIdent(name string) bool {
	return name != "" && name[0] >= 'A' && name[0] <= 'Z'
}

func containsStr(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}
