package golang

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/tools/go/packages"

	"github.com/LiangNing7/invar/internal/invar/compiler"
	"github.com/LiangNing7/invar/pkg/ir"
	"github.com/LiangNing7/invar/pkg/report"
)

// checkK8sReconciler enforces Kubernetes controller/operator reconciliation invariants:
// 1. No time.Sleep blocking worker queues inside controller packages (use RequeueAfter).
// 2. Never mutate the primary reconciled resource's .Spec inside controller code.
// 3. Never persist .Status mutations via root Client.Update/Patch instead of .Status().Update/Patch.
func checkK8sReconciler(pkg *packages.Package, file *ast.File, relFile string, rule ir.SemanticRuleSpec) []report.Diagnostic {
	primaryTypes := discoverPrimaryReconciledTypes(pkg, rule)
	var diags []report.Diagnostic

	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}

		// Track earliest token.Pos where a local variable's .Status (or .Status.*) is mutated in this function.
		statusMutatedPos := make(map[types.Object]token.Pos)

		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch stmt := n.(type) {
			case *ast.AssignStmt:
				for _, lhs := range stmt.Lhs {
					rootIdent, topField := rootIdentAndTopField(lhs)
					if rootIdent == nil {
						continue
					}
					if topField == "Spec" {
						if obj := pkg.TypesInfo.Uses[rootIdent]; obj != nil && primaryTypes[derefTypeName(obj.Type())] {
							line := pkg.Fset.Position(lhs.Pos()).Line
							diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, fn.Name.Name+":Spec",
								fmt.Sprintf("Controller function %s() mutates primary reconciled resource Spec (%s.Spec); write observed state to Status instead", fn.Name.Name, rootIdent.Name)))
						}
					}
					if topField == "Status" {
						if obj := pkg.TypesInfo.Uses[rootIdent]; obj != nil {
							if prev, exists := statusMutatedPos[obj]; !exists || lhs.Pos() < prev {
								statusMutatedPos[obj] = lhs.Pos()
							}
						}
					}
				}

			case *ast.IncDecStmt:
				rootIdent, topField := rootIdentAndTopField(stmt.X)
				if rootIdent != nil {
					if topField == "Spec" {
						if obj := pkg.TypesInfo.Uses[rootIdent]; obj != nil && primaryTypes[derefTypeName(obj.Type())] {
							line := pkg.Fset.Position(stmt.Pos()).Line
							diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, fn.Name.Name+":Spec",
								fmt.Sprintf("Controller function %s() mutates primary reconciled resource Spec (%s.Spec)", fn.Name.Name, rootIdent.Name)))
						}
					}
					if topField == "Status" {
						if obj := pkg.TypesInfo.Uses[rootIdent]; obj != nil {
							if prev, exists := statusMutatedPos[obj]; !exists || stmt.Pos() < prev {
								statusMutatedPos[obj] = stmt.Pos()
							}
						}
					}
				}

			case *ast.CallExpr:
				// 1. Check time.Sleep
				pkgPath, sym := resolvedCallSymbol(pkg.TypesInfo, stmt)
				if pkgPath == "time" && sym == "Sleep" {
					line := pkg.Fset.Position(stmt.Pos()).Line
					diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, fn.Name.Name+":time.Sleep",
						fmt.Sprintf("Forbidden time.Sleep() inside controller function %s(); return RequeueAfter instead of blocking worker queues", fn.Name.Name)))
				}

				// 2. Check root Update/Patch after .Status mutation without .Status() subresource writer
				sel, ok := stmt.Fun.(*ast.SelectorExpr)
				if !ok || (sel.Sel.Name != "Update" && sel.Sel.Name != "Patch") || len(stmt.Args) < 2 {
					return true
				}
				if isStatusSubresourceReceiver(pkg.TypesInfo, sel.X) {
					return true
				}
				targetIdent := extractObjectArgIdent(stmt.Args[1])
				if targetIdent == nil {
					return true
				}
				if obj := pkg.TypesInfo.Uses[targetIdent]; obj != nil {
					if mutPos, mutated := statusMutatedPos[obj]; mutated && mutPos < stmt.Pos() {
						line := pkg.Fset.Position(stmt.Pos()).Line
						diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, fn.Name.Name+":"+sel.Sel.Name,
							fmt.Sprintf("Controller function %s() mutates %s.Status and calls root %s() instead of Status().%s(), which silently discards status updates",
								fn.Name.Name, targetIdent.Name, sel.Sel.Name, sel.Sel.Name)))
					}
				}
			}
			return true
		})
	}
	diags = append(diags, checkControllerSetupAndMappers(pkg, file, relFile, rule)...)
	return diags
}

func discoverPrimaryReconciledTypes(pkg *packages.Package, rule ir.SemanticRuleSpec) map[string]bool {
	primary := make(map[string]bool)
	for _, explicit := range compiler.StringSliceFromAny(rule.Params["primaryTypes"]) {
		if explicit != "" {
			primary[explicit] = true
		}
	}
	for _, f := range pkg.Syntax {
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			switch fn.Name.Name {
			case "SetupWithManager":
				// Inspect .For(&MyKind{}) calls
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					call, ok := n.(*ast.CallExpr)
					if !ok || len(call.Args) == 0 {
						return true
					}
					if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "For" {
						if t := derefTypeName(pkg.TypesInfo.TypeOf(call.Args[0])); t != "" {
							primary[t] = true
						}
					}
					return true
				})

			case "Reconcile":
				// 1. Typed Reconcile(ctx, obj *MyKind) where 2nd param is a struct pointer carrying Spec/Status
				if fn.Type.Params != nil && len(fn.Type.Params.List) >= 2 {
					secondType := pkg.TypesInfo.TypeOf(fn.Type.Params.List[1].Type)
					if structHasSpecAndStatus(secondType) {
						if t := derefTypeName(secondType); t != "" {
							primary[t] = true
						}
					}
				}
				// 2. controller-runtime Reconcile(ctx, req ctrl.Request): inspect first Get(ctx, req..., obj)
				var reqParamObj types.Object
				if fn.Type.Params != nil && len(fn.Type.Params.List) >= 2 && len(fn.Type.Params.List[1].Names) > 0 {
					reqParamObj = pkg.TypesInfo.Defs[fn.Type.Params.List[1].Names[0]]
				}
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					call, ok := n.(*ast.CallExpr)
					if !ok || len(call.Args) < 3 {
						return true
					}
					sel, ok := call.Fun.(*ast.SelectorExpr)
					if !ok || sel.Sel.Name != "Get" {
						return true
					}
					if reqParamObj == nil || exprReferencesObj(pkg.TypesInfo, call.Args[1], reqParamObj) {
						targetType := pkg.TypesInfo.TypeOf(call.Args[2])
						if structHasSpecAndStatus(targetType) {
							if t := derefTypeName(targetType); t != "" {
								primary[t] = true
							}
						}
					}
					return true
				})
			}
		}
	}
	return primary
}

// checkK8sStrategy verifies Aggregated APIServer REST Strategy status/spec isolation:
// 1. Main PrepareForCreate must reset .Status so clients cannot spoof initial observed status.
// 2. Main PrepareForUpdate must preserve old .Status so clients cannot overwrite status via PUT/PATCH.
// 3. StatusStrategy PrepareForUpdate must preserve old .Spec so /status writes cannot mutate desired spec.
func checkK8sStrategy(pkg *packages.Package, file *ast.File, relFile string, rule ir.SemanticRuleSpec) []report.Diagnostic {
	var diags []report.Diagnostic
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil || fn.Recv == nil || len(fn.Recv.List) == 0 {
			continue
		}
		recvName := receiverTypeName(fn.Recv.List[0].Type)
		isStatusStrategy := strings.Contains(strings.ToLower(recvName), "status")

		switch fn.Name.Name {
		case "PrepareForCreate":
			if !isStatusStrategy && !bodyAssignsTopField(fn.Body, "Status") {
				line := pkg.Fset.Position(fn.Pos()).Line
				diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, recvName+".PrepareForCreate",
					fmt.Sprintf("%s.PrepareForCreate must reset .Status so clients cannot spoof observed status on creation", recvName)))
			}
		case "PrepareForUpdate":
			if !isStatusStrategy && !bodyAssignsTopField(fn.Body, "Status") {
				line := pkg.Fset.Position(fn.Pos()).Line
				diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, recvName+".PrepareForUpdate",
					fmt.Sprintf("%s.PrepareForUpdate must preserve old .Status (newObj.Status = oldObj.Status) so main resource updates cannot overwrite status", recvName)))
			}
			if isStatusStrategy && !bodyAssignsTopField(fn.Body, "Spec") {
				line := pkg.Fset.Position(fn.Pos()).Line
				diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, recvName+".PrepareForUpdate",
					fmt.Sprintf("%s.PrepareForUpdate must preserve old .Spec (newObj.Spec = oldObj.Spec) so /status updates cannot mutate spec", recvName)))
			}
			if isStatusStrategy && !bodyCallsFunctionNamed(fn.Body, "ResetObjectMetaForStatus") {
				line := pkg.Fset.Position(fn.Pos()).Line
				diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, recvName+".PrepareForUpdate:ResetObjectMetaForStatus",
					fmt.Sprintf("%s.PrepareForUpdate must call ResetObjectMetaForStatus(&newObj.ObjectMeta, &oldObj.ObjectMeta) so /status callers cannot mutate labels, annotations, finalizers, or ownerReferences", recvName)))
			}
		case "GetResetFields":
			if !isStatusStrategy && !bodyContainsStringLiteral(fn.Body, "status") {
				line := pkg.Fset.Position(fn.Pos()).Line
				diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, recvName+".GetResetFields",
					fmt.Sprintf("%s.GetResetFields must reset \"status\" for Server-Side Apply field ownership isolation", recvName)))
			}
			if isStatusStrategy && (!bodyContainsStringLiteral(fn.Body, "spec") || !bodyContainsStringLiteral(fn.Body, "metadata")) {
				line := pkg.Fset.Position(fn.Pos()).Line
				diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, recvName+".GetResetFields",
					fmt.Sprintf("%s.GetResetFields must reset both \"metadata\" and \"spec\" so Server-Side Apply on /status cannot claim metadata/spec ownership", recvName)))
			}
		}
	}
	return diags
}

// checkStdioHygiene forbids fmt.Print* and direct os.Stdout writes inside MCP server/tool packages
// (where stdout carries JSON-RPC frames) and CLI subcommands (where IOStreams must be used).
func checkStdioHygiene(pkg *packages.Package, file *ast.File, relFile string, rule ir.SemanticRuleSpec) []report.Diagnostic {
	forbidStderr, _ := rule.Params["forbidOsStderr"].(bool)
	var diags []report.Diagnostic

	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		if pkg.Name == "main" && fn.Recv == nil && fn.Name.Name == "main" {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.CallExpr:
				pkgPath, sym := resolvedCallSymbol(pkg.TypesInfo, node)
				if pkgPath == "fmt" && (sym == "Print" || sym == "Println" || sym == "Printf") {
					line := pkg.Fset.Position(node.Pos()).Line
					diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, "fmt."+sym,
						fmt.Sprintf("Direct fmt.%s() writes to os.Stdout inside %s(); use injected IOStreams or structured stderr logging", sym, fn.Name.Name)))
				}
			case *ast.SelectorExpr:
				if obj := pkg.TypesInfo.Uses[node.Sel]; obj != nil && obj.Pkg() != nil && obj.Pkg().Path() == "os" {
					if obj.Name() == "Stdout" || (forbidStderr && obj.Name() == "Stderr") {
						line := pkg.Fset.Position(node.Pos()).Line
						diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, "os."+obj.Name(),
							fmt.Sprintf("Direct reference to os.%s inside %s(); use injected IOStreams or structured logger", obj.Name(), fn.Name.Name)))
					}
				}
			}
			return true
		})
	}
	return diags
}

var sensitiveLogKeySet = map[string]bool{
	"password":      true,
	"passwd":        true,
	"secret":        true,
	"access_token":  true,
	"accesstoken":   true,
	"refresh_token": true,
	"refreshtoken":  true,
	"api_key":       true,
	"apikey":        true,
	"private_key":   true,
	"privatekey":    true,
	"client_secret": true,
	"clientsecret":  true,
	"bearer_token":  true,
	"bearertoken":   true,
}

// checkSlogKV validates structured logging key-value pairs in log/slog and klog (*S):
// 1. Balanced key-value arity (no dangling odd key without value).
// 2. snake_case key names on log/slog calls (configurable for klog via checkKlogSnakeCase).
// 3. Rejects logging raw sensitive credential values without a redaction/masking/truncation helper.
func checkSlogKV(pkg *packages.Package, file *ast.File, relFile string, rule ir.SemanticRuleSpec) []report.Diagnostic {
	checkKlogSnake, _ := rule.Params["checkKlogSnakeCase"].(bool)
	var diags []report.Diagnostic

	inspectScope := func(scopeName string, root ast.Node) {
		ast.Inspect(root, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || call.Ellipsis != token.NoPos {
				return true
			}
			kvStart, isSlog, matched := classifyStructuredLogCall(pkg.TypesInfo, call)
			if !matched || kvStart > len(call.Args) {
				return true
			}
			enforceSnake := isSlog || checkKlogSnake

			for i := kvStart; i < len(call.Args); {
				arg := call.Args[i]
				// Handle slog.Attr helper calls e.g. slog.String("key", val)
				if isSlogAttrType(pkg.TypesInfo.TypeOf(arg)) {
					if attrCall, ok := arg.(*ast.CallExpr); ok && len(attrCall.Args) >= 2 {
						if keyStr, ok := stringLiteralValue(attrCall.Args[0]); ok {
							line := pkg.Fset.Position(attrCall.Args[0].Pos()).Line
							diags = append(diags, validateLogKeyAndValue(pkg, relFile, line, scopeName, rule, keyStr, attrCall.Args[1], enforceSnake)...)
						}
					}
					i++
					continue
				}

				if i+1 >= len(call.Args) {
					line := pkg.Fset.Position(arg.Pos()).Line
					diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, scopeName+":log-kv-arity",
						"Unbalanced structured logging key-value arguments (dangling key without value)"))
					break
				}

				valArg := call.Args[i+1]
				if keyStr, ok := stringLiteralValue(arg); ok {
					line := pkg.Fset.Position(arg.Pos()).Line
					diags = append(diags, validateLogKeyAndValue(pkg, relFile, line, scopeName, rule, keyStr, valArg, enforceSnake)...)
				}
				i += 2
			}
			return true
		})
	}

	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Body != nil {
				scope := d.Name.Name
				if d.Recv != nil && len(d.Recv.List) > 0 {
					if recv := receiverTypeName(d.Recv.List[0].Type); recv != "" {
						scope = recv + "." + scope
					}
				}
				inspectScope(scope, d.Body)
			}
		case *ast.GenDecl:
			inspectScope("<pkg>", d)
		}
	}

	return diags
}

func validateLogKeyAndValue(pkg *packages.Package, relFile string, line int, scopeName string, rule ir.SemanticRuleSpec, key string, valExpr ast.Expr, enforceSnake bool) []report.Diagnostic {
	var diags []report.Diagnostic
	if enforceSnake && !isSnakeCaseKey(key) {
		diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, scopeName+":log-key:"+key,
			fmt.Sprintf("Structured log key %q must use snake_case", key)))
	}
	normKey := strings.ToLower(strings.TrimSpace(key))
	if sensitiveLogKeySet[normKey] && !isRedactedValueExpr(valExpr) {
		diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, scopeName+":log-secret:"+key,
			fmt.Sprintf("Sensitive credential key %q logged without a redaction/truncation helper", key)))
	}
	return diags
}

// checkK8sTableCells verifies that values placed into metav1.TableRow.Cells satisfy
// Kubernetes runtime.DeepCopyJSONValue (string, int64, bool, float64, json.Number,
// []any, map[string]any, any, nil), catching int/int32/named-enum panics statically.
func checkK8sTableCells(pkg *packages.Package, file *ast.File, relFile string, rule ir.SemanticRuleSpec) []report.Diagnostic {
	var diags []report.Diagnostic
	checked := make(map[ast.Expr]bool)

	checkCell := func(scopeName string, elt ast.Expr) {
		if elt == nil || checked[elt] {
			return
		}
		checked[elt] = true
		tv, ok := pkg.TypesInfo.Types[elt]
		if !ok || tv.Type == nil {
			return
		}
		if !isSafeK8sTableCellType(tv.Type) {
			line := pkg.Fset.Position(elt.Pos()).Line
			diags = append(diags, makeRuleDiag(rule, pkg.PkgPath, relFile, line, scopeName+":TableRow.Cells",
				fmt.Sprintf("TableRow.Cells element has type %q, which panics in runtime.DeepCopyJSONValue; convert to int64, string, bool, or float64", tv.Type.String())))
		}
	}

	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		scopeName := fn.Name.Name
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.CompositeLit:
				if isK8sTableRowType(pkg.TypesInfo.TypeOf(node)) {
					for _, elt := range node.Elts {
						kv, ok := elt.(*ast.KeyValueExpr)
						if !ok {
							continue
						}
						if keyIdent, ok := kv.Key.(*ast.Ident); ok && keyIdent.Name == "Cells" {
							if cellsLit, ok := kv.Value.(*ast.CompositeLit); ok {
								for _, cellExpr := range cellsLit.Elts {
									checkCell(scopeName, cellExpr)
								}
							}
						}
					}
				}
			case *ast.AssignStmt:
				for idx, lhs := range node.Lhs {
					if idx < len(node.Rhs) && isTableRowCellsSelector(pkg.TypesInfo, lhs) {
						if cellsLit, ok := node.Rhs[idx].(*ast.CompositeLit); ok {
							for _, cellExpr := range cellsLit.Elts {
								checkCell(scopeName, cellExpr)
							}
						}
					}
				}
			case *ast.CallExpr:
				if node.Ellipsis != token.NoPos || len(node.Args) < 2 {
					return true
				}
				if id, ok := node.Fun.(*ast.Ident); ok && id.Name == "append" {
					if _, isBuiltin := pkg.TypesInfo.Uses[id].(*types.Builtin); isBuiltin && isTableRowCellsSelector(pkg.TypesInfo, node.Args[0]) {
						for _, cellExpr := range node.Args[1:] {
							checkCell(scopeName, cellExpr)
						}
					}
				}
			}
			return true
		})
	}
	return diags
}

func isK8sTableRowType(t types.Type) bool {
	name := derefTypeName(t)
	return strings.HasSuffix(name, ".TableRow")
}

func isTableRowCellsSelector(info *types.Info, expr ast.Expr) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Cells" {
		return false
	}
	return isK8sTableRowType(info.TypeOf(sel.X))
}

func isSafeK8sTableCellType(t types.Type) bool {
	u := types.Unalias(t)
	switch typ := u.(type) {
	case *types.Basic:
		switch typ.Kind() {
		case types.UntypedNil,
			types.String, types.UntypedString,
			types.Bool, types.UntypedBool,
			types.Int64,
			types.Float64, types.UntypedFloat:
			return true
		default:
			return false
		}
	case *types.Interface:
		return typ.NumMethods() == 0
	case *types.Named:
		if obj := typ.Obj(); obj != nil && obj.Pkg() != nil {
			return obj.Pkg().Path() == "encoding/json" && obj.Name() == "Number"
		}
		return false
	case *types.Slice:
		elem, ok := types.Unalias(typ.Elem()).(*types.Interface)
		return ok && elem.NumMethods() == 0
	case *types.Map:
		key, kOK := types.Unalias(typ.Key()).(*types.Basic)
		val, vOK := types.Unalias(typ.Elem()).(*types.Interface)
		return kOK && key.Kind() == types.String && vOK && val.NumMethods() == 0
	default:
		return false
	}
}

func classifyStructuredLogCall(info *types.Info, call *ast.CallExpr) (kvStart int, isSlog bool, ok bool) {
	pkgPath, sym := resolvedCallSymbol(info, call)
	if pkgPath == "log/slog" {
		switch sym {
		case "Debug", "Info", "Warn", "Error":
			return 1, true, true
		case "DebugContext", "InfoContext", "WarnContext", "ErrorContext":
			return 2, true, true
		case "With":
			return 0, true, true
		}
	}
	if strings.HasSuffix(pkgPath, "/klog/v2") || strings.HasSuffix(pkgPath, "/klog") {
		switch sym {
		case "InfoS":
			return 1, false, true
		case "ErrorS":
			return 2, false, true
		}
	}
	return 0, false, false
}

func isSlogAttrType(t types.Type) bool {
	return t != nil && t.String() == "log/slog.Attr"
}

func isSnakeCaseKey(k string) bool {
	if k == "" {
		return false
	}
	for _, r := range k {
		if unicode.IsUpper(r) || unicode.IsSpace(r) {
			return false
		}
		if !(unicode.IsLower(r) || unicode.IsDigit(r) || r == '_' || r == '.' || r == '-' || r == '/') {
			return false
		}
	}
	return true
}

func isRedactedValueExpr(expr ast.Expr) bool {
	if lit, ok := expr.(*ast.BasicLit); ok && lit.Kind == token.STRING {
		return true
	}
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return false
	}
	var fnName string
	switch fun := call.Fun.(type) {
	case *ast.Ident:
		fnName = fun.Name
	case *ast.SelectorExpr:
		fnName = fun.Sel.Name
	}
	lower := strings.ToLower(fnName)
	for _, safe := range []string{"redact", "mask", "truncate", "sanitize", "scrub", "hash", "len", "kobj", "kref", "objectkey"} {
		if strings.Contains(lower, safe) {
			return true
		}
	}
	return false
}

func stringLiteralValue(expr ast.Expr) (string, bool) {
	lit, ok := expr.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	if err != nil {
		return "", false
	}
	return s, true
}

func rootIdentAndTopField(expr ast.Expr) (*ast.Ident, string) {
	var chain []*ast.SelectorExpr
	cur := expr
	for {
		sel, ok := cur.(*ast.SelectorExpr)
		if !ok {
			break
		}
		chain = append(chain, sel)
		cur = sel.X
	}
	if len(chain) == 0 {
		return nil, ""
	}
	if paren, ok := cur.(*ast.ParenExpr); ok {
		cur = paren.X
	}
	ident, ok := cur.(*ast.Ident)
	if !ok {
		return nil, ""
	}
	topSel := chain[len(chain)-1]
	return ident, topSel.Sel.Name
}

func isStatusSubresourceReceiver(info *types.Info, recv ast.Expr) bool {
	if call, ok := recv.(*ast.CallExpr); ok {
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Status" {
			return true
		}
	}
	if t := info.TypeOf(recv); t != nil {
		ts := strings.ToLower(t.String())
		if strings.Contains(ts, "statuswriter") || strings.Contains(ts, "subresourcewriter") || strings.Contains(ts, "statusclient") {
			return true
		}
	}
	return false
}

func extractObjectArgIdent(expr ast.Expr) *ast.Ident {
	switch e := expr.(type) {
	case *ast.Ident:
		return e
	case *ast.UnaryExpr:
		if e.Op == token.AND {
			if id, ok := e.X.(*ast.Ident); ok {
				return id
			}
		}
	}
	return nil
}

func derefTypeName(t types.Type) string {
	if t == nil {
		return ""
	}
	if ptr, ok := t.(*types.Pointer); ok {
		t = ptr.Elem()
	}
	return t.String()
}

func structHasSpecAndStatus(t types.Type) bool {
	if t == nil {
		return false
	}
	if ptr, ok := t.(*types.Pointer); ok {
		t = ptr.Elem()
	}
	st, ok := t.Underlying().(*types.Struct)
	if !ok {
		return false
	}
	hasSpec, hasStatus := false, false
	for i := 0; i < st.NumFields(); i++ {
		switch st.Field(i).Name() {
		case "Spec":
			hasSpec = true
		case "Status":
			hasStatus = true
		}
	}
	return hasSpec && hasStatus
}

func exprReferencesObj(info *types.Info, expr ast.Expr, target types.Object) bool {
	found := false
	ast.Inspect(expr, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && info.Uses[id] == target {
			found = true
			return false
		}
		return true
	})
	return found
}

func receiverTypeName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		return receiverTypeName(t.X)
	}
	return ""
}

func bodyAssignsTopField(body *ast.BlockStmt, fieldName string) bool {
	assigned := false
	ast.Inspect(body, func(n ast.Node) bool {
		assign, ok := n.(*ast.AssignStmt)
		if !ok {
			return true
		}
		for _, lhs := range assign.Lhs {
			if _, top := rootIdentAndTopField(lhs); top == fieldName {
				assigned = true
				return false
			}
		}
		return true
	})
	return assigned
}

func bodyContainsStringLiteral(body *ast.BlockStmt, want string) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		lit, ok := n.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		if s, err := strconv.Unquote(lit.Value); err == nil && s == want {
			found = true
			return false
		}
		return true
	})
	return found
}
