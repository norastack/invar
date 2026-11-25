// Package graph evaluates universal dependency-graph invariants over pkg/ir.ProjectGraph:
// 100% unit ownership, direct dependency registry, composition root & public unit boundaries,
// SDK confinement, hexagonal ring directions & purity, sibling isolation, cycle detection,
// and completion-phase composition-root graph reachability (INV-ARCH-ORPHAN).
//
// Architectural Invariant (INV-SELF-002): zero imports of go/ast, go/types, or go/packages.
package graph

import (
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/LiangNing7/invar/internal/invar/compiler"
	"github.com/LiangNing7/invar/internal/invar/convention/check"
	"github.com/LiangNing7/invar/pkg/ir"
	"github.com/LiangNing7/invar/pkg/report"
)

// Evaluate runs all applicable graph invariants for the given phase ("per-edit" vs "completion").
func Evaluate(bundle *compiler.CompiledBundle, pg *ir.ProjectGraph, phase report.Phase) []report.Diagnostic {
	if pg == nil {
		return nil
	}
	var diags []report.Diagnostic
	arch := &bundle.Architecture

	// 1. 100% Unit Ownership (INV-ARCH-UNCLAIMED)
	if arch.Spec.GlobalInvariants.RequireFullUnitOwnership {
		for _, u := range sortedUnits(pg) {
			if !isGovernedUnitRoot(u.RelDir) {
				continue
			}
			if !check.IsUnitClaimed(arch, bundle.Packs, u.RelDir) {
				file := u.RelDir
				if len(u.Files) > 0 {
					file = u.Files[0]
				}
				diags = append(diags, report.Diagnostic{
					RuleID:      "INV-ARCH-UNCLAIMED",
					Severity:    report.SeverityError,
					Phase:       report.PhasePreWrite,
					Language:    u.Language,
					Unit:        u.ID,
					Path:        file,
					Symbol:      u.RelDir,
					Message:     fmt.Sprintf("Unclaimed unit %q (%s) is not registered under any component, publicUnits, compositionRoots, or archetypeBindings", u.RelDir, u.ID),
					Rationale:   "100% 包归属铁律要求所有子系统与 API Group 先在 .invar/architecture.yaml 明确架构边界后再编写业务实现。",
					Remediation: "在 .invar/architecture.yaml 的 components、claimedPaths 或 archetypeBindings 中认领该目录。",
				})
			}
		}
	}

	// 2. Direct Manifest Dependency Registry (INV-ARCH-UNDECLARED-DEP)
	if arch.Spec.GlobalInvariants.RequireDirectDepRegistry && len(pg.DirectDeps) > 0 {
		declaredPatterns := collectDeclaredExternalPatterns(arch)
		for _, dep := range pg.DirectDeps {
			if !matchesExternalDep(declaredPatterns, dep.Path) {
				diags = append(diags, report.Diagnostic{
					RuleID:      "INV-ARCH-UNDECLARED-DEP",
					Severity:    report.SeverityError,
					Phase:       report.PhasePerEdit,
					Language:    pg.Language,
					Unit:        dep.Path,
					Path:        dep.File,
					Line:        dep.Line,
					Symbol:      dep.Path,
					Message:     fmt.Sprintf("Direct dependency %q in %s is not registered in architecture.yaml externalDependencies", dep.Path, dep.File),
					Rationale:   "新增外部直接依赖必须明确归类为基础白名单（foundationalAllowlist）或圈定至特定适配器目录（confined），防止第三方 SDK 无序渗透核心层。",
					Remediation: fmt.Sprintf("在 .invar/architecture.yaml 的 externalDependencies 中登记 %q 的允许使用范围，并附 invar arch diff 审批。", dep.Path),
				})
			}
		}
	}

	// 3. Evaluate directed DependencyEdges (Root, Public, Confined SDK, Hexagonal Rings, Sibling Isolation)
	for _, edge := range pg.Edges {
		diags = append(diags, evaluateEdge(bundle, pg, edge)...)
	}

	// 4. Dependency Cycle Detection (INV-ARCH-CYCLE) via Tarjan SCC
	if arch.Spec.GlobalInvariants.NoDependencyCycles {
		diags = append(diags, detectCycles(pg)...)
	}

	// 5. Completion-Only Graph Reachability (INV-ARCH-ORPHAN)
	// Skipped during T2 per-edit or partial single-package graph loads so intermediate multi-file edits aren't falsely flagged!
	if phase == report.PhaseCompletion && !pg.Partial {
		diags = append(diags, evaluateReachability(bundle, pg)...)
	}

	return diags
}

func evaluateEdge(bundle *compiler.CompiledBundle, pg *ir.ProjectGraph, edge ir.DependencyEdge) []report.Diagnostic {
	var diags []report.Diagnostic
	arch := &bundle.Architecture
	gi := arch.Spec.GlobalInvariants

	// 3a. Composition Root Non-Importability (INV-ARCH-ROOT)
	if !edge.IsExternal && !edge.IsStdlib && edge.ToRelDir != "" {
		if len(gi.CompositionRoots) > 0 &&
			!check.MatchAnyGlob(gi.CompositionRoots, edge.FromRelDir) &&
			check.MatchAnyGlob(gi.CompositionRoots, edge.ToRelDir) {
			diags = append(diags, report.Diagnostic{
				RuleID:      "INV-ARCH-ROOT",
				Severity:    report.SeverityError,
				Phase:       report.PhasePerEdit,
				Language:    pg.Language,
				Unit:        edge.FromUnit,
				Path:        edge.File,
				Line:        edge.Line,
				Column:      edge.Column,
				Symbol:      edge.ToTarget,
				Message:     fmt.Sprintf("Package %q cannot import composition root package %q", edge.FromRelDir, edge.ToRelDir),
				Rationale:   "组合根（cmd/**）仅负责最外层依赖组装，任何内部或公共包严禁反向依赖组合根。",
				Remediation: "将需要共享的抽象接口或配置下沉至 internal/ 或 pkg/ 领域包中。",
			})
		}
	}

	// 3b. Public Units Purity (INV-ARCH-PKG)
	if !edge.IsExternal && !edge.IsStdlib && edge.ToRelDir != "" && gi.PublicUnits != nil {
		if check.MatchAnyGlob(gi.PublicUnits.Paths, edge.FromRelDir) &&
			check.MatchAnyGlob(gi.PublicUnits.ForbidImports, edge.ToRelDir) {
			diags = append(diags, report.Diagnostic{
				RuleID:      "INV-ARCH-PKG",
				Severity:    report.SeverityError,
				Phase:       report.PhasePerEdit,
				Language:    pg.Language,
				Unit:        edge.FromUnit,
				Path:        edge.File,
				Line:        edge.Line,
				Column:      edge.Column,
				Symbol:      edge.ToTarget,
				Message:     fmt.Sprintf("Public unit %q cannot import forbidden path %q (%s)", edge.FromRelDir, edge.ToRelDir, edge.ToTarget),
				Rationale:   "公共导出包（pkg/**）必须保持外部可独立引用，严禁反向依赖私有 internal/** 或 cmd/** 实现。",
				Remediation: "将共享类型提取至 pkg/，或将该包迁入 internal/。",
			})
		}
	}

	// 3c. SDK / Package Confinement (INV-ARCH-SDK / custom rule ID)
	for _, conf := range arch.Spec.ExternalDependencies.Confined {
		if check.MatchAnyGlob(conf.Packages, edge.ToTarget) || (edge.ToRelDir != "" && check.MatchAnyGlob(conf.Packages, edge.ToRelDir)) {
			if !check.MatchAnyGlob(conf.AllowIn, edge.FromRelDir) {
				ruleID := conf.ID
				if ruleID == "" {
					ruleID = "INV-ARCH-SDK"
				}
				diags = append(diags, report.Diagnostic{
					RuleID:      ruleID,
					Severity:    report.SeverityError,
					Phase:       report.PhasePerEdit,
					Language:    pg.Language,
					Unit:        edge.FromUnit,
					Path:        edge.File,
					Line:        edge.Line,
					Column:      edge.Column,
					Symbol:      edge.ToTarget,
					Message:     fmt.Sprintf("Unit %q imports confined dependency %q outside allowed paths %v", edge.FromRelDir, edge.ToTarget, conf.AllowIn),
					Rationale:   conf.Rationale,
					Remediation: nonEmpty(conf.Remediation, fmt.Sprintf("Confine %q strictly within %v behind a domain Port interface.", edge.ToTarget, conf.AllowIn)),
				})
			}
		}
	}

	// 3d. Archetype forbidClientsIn (e.g. na-runner forbidden from importing Control Plane A APIs/clients)
	for _, bind := range arch.Spec.ArchetypeBindings {
		forbidIn := compiler.StringSliceFromAny(bind.With["forbidClientsIn"])
		if len(forbidIn) == 0 || !check.MatchAnyGlob(forbidIn, edge.FromRelDir) {
			continue
		}
		apisRoot, _ := bind.With["apisRoot"].(string)
		regRoot, _ := bind.With["registryRoot"].(string)
		for _, grp := range compiler.StringSliceFromAny(bind.With["groups"]) {
			if (apisRoot != "" && strings.HasPrefix(edge.ToRelDir, apisRoot+"/"+grp)) ||
				(regRoot != "" && strings.HasPrefix(edge.ToRelDir, regRoot+"/"+grp)) {
				diags = append(diags, report.Diagnostic{
					RuleID:      "INV-ARCH-PLANE-ISOLATION",
					Severity:    report.SeverityError,
					Phase:       report.PhasePerEdit,
					Language:    pg.Language,
					Unit:        edge.FromUnit,
					Path:        edge.File,
					Line:        edge.Line,
					Column:      edge.Column,
					Symbol:      edge.ToTarget,
					Message:     fmt.Sprintf("Unit %q is forbidden from importing API group %q (%s) by archetype binding %q", edge.FromRelDir, grp, edge.ToTarget, bind.Uses),
					Rationale:   "跨控制面隔离铁律：受限数据面/运行时组件不得直接耦合控制面 API 注册或客户端。",
					Remediation: "请通过受控传输协议或独立 DTO 契约通信。",
				})
			}
		}
	}

	// 3e. Orthogonal Sibling Isolation Groups (INV-ARCH-ISO)
	for _, iso := range arch.Spec.IsolationGroups {
		if edge.ToRelDir == "" || check.MatchAnyGlob(iso.ConvergeOnlyIn, edge.FromRelDir) {
			continue
		}
		fromIdx := matchingPeerIndex(iso.Peers, edge.FromRelDir)
		toIdx := matchingPeerIndex(iso.Peers, edge.ToRelDir)
		if fromIdx >= 0 && toIdx >= 0 && fromIdx != toIdx {
			ruleID := iso.ID
			if ruleID == "" {
				ruleID = "INV-ARCH-ISO"
			}
			diags = append(diags, report.Diagnostic{
				RuleID:      ruleID,
				Severity:    report.SeverityError,
				Phase:       report.PhasePerEdit,
				Language:    pg.Language,
				Unit:        edge.FromUnit,
				Path:        edge.File,
				Line:        edge.Line,
				Column:      edge.Column,
				Symbol:      edge.ToTarget,
				Message:     fmt.Sprintf("Orthogonal domain violation: %q cannot import peer domain %q", edge.FromRelDir, edge.ToRelDir),
				Rationale:   iso.Rationale,
				Remediation: nonEmpty(iso.Remediation, fmt.Sprintf("Keep peer domains decoupled; converge them only inside %v.", iso.ConvergeOnlyIn)),
			})
		}
	}

	// 3f. Hexagonal / Component Ring Purity & Ring Direction (INV-ARCH-PURE, INV-ARCH-HEX)
	comp, ringName, ringSpec := locateComponentRing(arch, edge.FromRelDir)
	if comp != nil {
		// Component-wide forbidExternal (matches external import path OR repo import path)
		if check.MatchAnyGlob(comp.ForbidExternal, edge.ToTarget) || (edge.ToRelDir != "" && check.MatchAnyGlob(comp.ForbidExternal, edge.ToRelDir)) {
			diags = append(diags, report.Diagnostic{
				RuleID:      "INV-ARCH-HEX",
				Severity:    report.SeverityError,
				Phase:       report.PhasePerEdit,
				Language:    pg.Language,
				Component:   comp.Name,
				Unit:        edge.FromUnit,
				Path:        edge.File,
				Line:        edge.Line,
				Column:      edge.Column,
				Symbol:      edge.ToTarget,
				Message:     fmt.Sprintf("Component %q (%s) cannot import forbidden dependency %q", comp.Name, edge.FromRelDir, edge.ToTarget),
				Rationale:   "组件级边界禁止跨越有界上下文引入被禁外部包或控制面实现。",
				Remediation: "请通过组件 Port 接口解耦，并在 cmd/ 组合根完成注入。",
			})
		}

		if ringSpec != nil {
			// Ring-specific forbidExternal
			if check.MatchAnyGlob(ringSpec.ForbidExternal, edge.ToTarget) || (edge.ToRelDir != "" && check.MatchAnyGlob(ringSpec.ForbidExternal, edge.ToRelDir)) {
				diags = append(diags, report.Diagnostic{
					RuleID:      "INV-ARCH-PURE",
					Severity:    report.SeverityError,
					Phase:       report.PhasePerEdit,
					Language:    pg.Language,
					Component:   comp.Name,
					Unit:        edge.FromUnit,
					Path:        edge.File,
					Line:        edge.Line,
					Column:      edge.Column,
					Symbol:      edge.ToTarget,
					Message:     fmt.Sprintf("Ring %s.%s (%s) cannot import forbidden package %q", comp.Name, ringName, edge.FromRelDir, edge.ToTarget),
					Rationale:   "核心业务/领域环禁止直接依赖具体数据库、传输框架或底层 SDK。",
					Remediation: fmt.Sprintf("在 %s 的 domain/ports 环定义窄接口，由外层适配器实现并在 %v 组装。", comp.Name, comp.ComposedBy),
				})
			}

			// External purity allowlist check (stdlib-only / foundational-only)
			if edge.IsExternal {
				allowedByRing := check.MatchAnyGlob(ringSpec.AllowExternal, edge.ToTarget) || check.MatchAnyGlob(comp.AllowExternal, edge.ToTarget)
				switch ringSpec.Purity {
				case "stdlib-only":
					if !allowedByRing {
						diags = append(diags, report.Diagnostic{
							RuleID:      "INV-ARCH-PURE",
							Severity:    report.SeverityError,
							Phase:       report.PhasePerEdit,
							Language:    pg.Language,
							Component:   comp.Name,
							Unit:        edge.FromUnit,
							Path:        edge.File,
							Line:        edge.Line,
							Column:      edge.Column,
							Symbol:      edge.ToTarget,
							Message:     fmt.Sprintf("Pure stdlib-only ring %s.%s (%s) cannot import external package %q", comp.Name, ringName, edge.FromRelDir, edge.ToTarget),
							Rationale:   "stdlib-only 核心层仅允许依赖语言标准库及显式 allowExternal 白名单，确保领域模型零外部污染。",
							Remediation: "移除该第三方包引用，通过领域接口将其隔离至外层 Adapter / Store。",
						})
					}
				case "foundational-only":
					if !allowedByRing && !check.MatchAnyGlob(arch.Spec.ExternalDependencies.FoundationalAllowlist, edge.ToTarget) {
						diags = append(diags, report.Diagnostic{
							RuleID:      "INV-ARCH-PURE",
							Severity:    report.SeverityError,
							Phase:       report.PhasePerEdit,
							Language:    pg.Language,
							Component:   comp.Name,
							Unit:        edge.FromUnit,
							Path:        edge.File,
							Line:        edge.Line,
							Column:      edge.Column,
							Symbol:      edge.ToTarget,
							Message:     fmt.Sprintf("Foundational-only ring %s.%s (%s) cannot import non-foundational external package %q", comp.Name, ringName, edge.FromRelDir, edge.ToTarget),
							Rationale:   "核心层白名单纯净度：任何不在 foundationalAllowlist 中的第三方 SDK 严禁进入核心领域与编排层。",
							Remediation: fmt.Sprintf("在 %s 核心层定义平台无关接口，将 %q 移入外层适配器并在 %v 注入。", comp.Name, edge.ToTarget, comp.ComposedBy),
						})
					}
				}
			}

			// Intra-component ring-to-ring dependency direction & sibling isolation
			if !edge.IsExternal && !edge.IsStdlib && edge.ToRelDir != "" {
				targetComp, targetRing, _ := locateComponentRing(arch, edge.ToRelDir)
				if targetComp != nil && targetComp.Name == comp.Name && targetRing != "" {
					if targetRing != ringName {
						if !containsStr(ringSpec.AllowRings, targetRing) {
							diags = append(diags, report.Diagnostic{
								RuleID:      "INV-ARCH-HEX",
								Severity:    report.SeverityError,
								Phase:       report.PhasePerEdit,
								Language:    pg.Language,
								Component:   comp.Name,
								Unit:        edge.FromUnit,
								Path:        edge.File,
								Line:        edge.Line,
								Column:      edge.Column,
								Symbol:      edge.ToTarget,
								Message:     fmt.Sprintf("Hexagonal violation in %q: ring %q (%s) cannot import ring %q (%s); allowed target rings: %v", comp.Name, ringName, edge.FromRelDir, targetRing, edge.ToRelDir, ringSpec.AllowRings),
								Rationale:   "六边形架构依赖方向必须严格向内指向领域与端口契约，禁止核心层向外依赖或外层适配器横向穿透。",
								Remediation: fmt.Sprintf("提取共享抽象至 %s 的 domain/ports 环，由 %v 组合根完成绑定。", comp.Name, comp.ComposedBy),
							})
						}
					} else if ringSpec.IsolateSiblings {
						if fromSub, toSub := siblingBucket(ringSpec.Paths, edge.FromRelDir), siblingBucket(ringSpec.Paths, edge.ToRelDir); fromSub != "" && toSub != "" && fromSub != toSub {
							diags = append(diags, report.Diagnostic{
								RuleID:      "INV-ARCH-HEX",
								Severity:    report.SeverityError,
								Phase:       report.PhasePerEdit,
								Language:    pg.Language,
								Component:   comp.Name,
								Unit:        edge.FromUnit,
								Path:        edge.File,
								Line:        edge.Line,
								Column:      edge.Column,
								Symbol:      edge.ToTarget,
								Message:     fmt.Sprintf("Sibling adapter violation in %s.%s: %q cannot cross-import sibling %q", comp.Name, ringName, edge.FromRelDir, edge.ToRelDir),
								Rationale:   "同级适配器/驱动（如 feishu 与 telegram）必须彼此正交独立，禁止横向互相耦合。",
								Remediation: "若存在公共协议辅助逻辑，请上提至领域/公共辅助包或通过独立接口解耦。",
							})
						}
					}
				} else if ringSpec.Purity == "stdlib-only" && edge.ToRelDir != edge.FromRelDir {
					if !check.MatchAnyGlob(ringSpec.AllowExternal, edge.ToTarget) && !check.MatchAnyGlob(ringSpec.AllowExternal, edge.ToRelDir) {
						// Allow importing pure pkg/** if not explicitly forbidden, otherwise block importing internal child packages
						if strings.HasPrefix(edge.ToRelDir, comp.Root+"/") {
							diags = append(diags, report.Diagnostic{
								RuleID:      "INV-ARCH-HEX",
								Severity:    report.SeverityError,
								Phase:       report.PhasePerEdit,
								Language:    pg.Language,
								Component:   comp.Name,
								Unit:        edge.FromUnit,
								Path:        edge.File,
								Line:        edge.Line,
								Column:      edge.Column,
								Symbol:      edge.ToTarget,
								Message:     fmt.Sprintf("Domain root %q cannot import subpackage %q outside allowed rings %v", edge.FromRelDir, edge.ToRelDir, ringSpec.AllowRings),
								Rationale:   "领域根包作为最内层核心，不得反向依赖外围子包。",
								Remediation: "反转依赖方向，由子包依赖领域根包。",
							})
						}
					}
				}
			}
		}
	}

	return diags
}

func evaluateReachability(bundle *compiler.CompiledBundle, pg *ir.ProjectGraph) []report.Diagnostic {
	var diags []report.Diagnostic
	arch := &bundle.Architecture

	// Build adjacency map by RelDir -> []ToRelDir
	adj := make(map[string][]string)
	for _, e := range pg.Edges {
		if !e.IsExternal && !e.IsStdlib && e.FromRelDir != "" && e.ToRelDir != "" {
			adj[e.FromRelDir] = append(adj[e.FromRelDir], e.ToRelDir)
		}
	}

	reachableFromPatterns := func(rootPatterns []string) map[string]bool {
		visited := make(map[string]bool)
		var queue []string
		for _, u := range pg.Units {
			if check.MatchAnyGlob(rootPatterns, u.RelDir) {
				visited[u.RelDir] = true
				queue = append(queue, u.RelDir)
			}
		}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for _, nxt := range adj[cur] {
				if !visited[nxt] {
					visited[nxt] = true
					queue = append(queue, nxt)
				}
			}
		}
		return visited
	}

	// 1. Component ring reachability (requireReachableFromComposedBy)
	for _, comp := range arch.Spec.Components {
		if len(comp.ComposedBy) == 0 {
			continue
		}
		// Only enforce if at least one matching composedBy unit exists in the graph
		reachable := reachableFromPatterns(comp.ComposedBy)
		if len(reachable) == 0 {
			continue
		}
		for ringName, ringSpec := range comp.Rings {
			if !ringSpec.RequireReachableFromComposedBy {
				continue
			}
			for _, u := range sortedUnits(pg) {
				if check.MatchAnyGlob(ringSpec.Paths, u.RelDir) && !check.MatchAnyGlob(ringSpec.ExcludePaths, u.RelDir) {
					if !reachable[u.RelDir] {
						file := u.RelDir
						if len(u.Files) > 0 {
							file = u.Files[0]
						}
						diags = append(diags, report.Diagnostic{
							RuleID:      "INV-ARCH-ORPHAN",
							Severity:    report.SeverityError,
							Phase:       report.PhaseCompletion,
							Language:    u.Language,
							Component:   comp.Name,
							Unit:        u.ID,
							Path:        file,
							Symbol:      u.RelDir,
							Message:     fmt.Sprintf("Orphan unit %q in %s.%s is not reachable from composition root %v", u.RelDir, comp.Name, ringName, comp.ComposedBy),
							Rationale:   "组合根可达性铁律：新建的 Adapter / Driver / Store 必须实际接线注入到对应的 cmd/ 入口中，杜绝单测全绿却从未生效的悬空死代码。",
							Remediation: fmt.Sprintf("在组合根 %v（或组件注册表）中引入并组装 %q。", comp.ComposedBy, u.ID),
						})
					}
				}
			}
		}
	}

	// 2. PatternPack arch.reachability invariants
	for _, bind := range arch.Spec.ArchetypeBindings {
		pack := bundle.Packs[bind.Uses]
		if pack == nil {
			continue
		}
		for _, inv := range pack.Spec.Invariants {
			if inv.Kind != "arch.reachability" {
				continue
			}
			var roots []string
			switch rf := inv.ReachableFrom.(type) {
			case string:
				if strings.HasPrefix(rf, "${") && strings.HasSuffix(rf, "}") {
					key := rf[2 : len(rf)-1]
					roots = compiler.StringSliceFromAny(bind.With[key])
				} else {
					roots = compiler.ExpandBindingGlob(rf, bind.With)
				}
			default:
				roots = compiler.StringSliceFromAny(rf)
			}
			if len(roots) == 0 {
				continue
			}
			reachable := reachableFromPatterns(roots)
			if len(reachable) == 0 {
				continue
			}
			var targetGlobs []string
			for _, t := range inv.Targets {
				targetGlobs = append(targetGlobs, compiler.ExpandBindingGlob(t, bind.With)...)
			}
			for _, u := range sortedUnits(pg) {
				if check.MatchAnyGlob(targetGlobs, u.RelDir) && !reachable[u.RelDir] {
					file := u.RelDir
					if len(u.Files) > 0 {
						file = u.Files[0]
					}
					diags = append(diags, report.Diagnostic{
						RuleID:      nonEmpty(inv.ID, "INV-ARCH-ORPHAN"),
						Severity:    report.SeverityError,
						Phase:       report.PhaseCompletion,
						Language:    u.Language,
						Unit:        u.ID,
						Path:        file,
						Symbol:      u.RelDir,
						Message:     fmt.Sprintf("Orphan package %q (%s) is not reachable from required roots %v", u.RelDir, bind.Uses, roots),
						Rationale:   inv.Rationale,
						Remediation: nonEmpty(inv.Remediation, fmt.Sprintf("Wire %q into %v.", u.ID, roots)),
					})
				}
			}
		}
	}

	return diags
}

func detectCycles(pg *ir.ProjectGraph) []report.Diagnostic {
	adj := make(map[string][]string)
	edgeSample := make(map[string]ir.DependencyEdge)
	for _, e := range pg.Edges {
		if e.IsExternal || e.IsStdlib || e.FromRelDir == "" || e.ToRelDir == "" || e.FromRelDir == e.ToRelDir {
			continue
		}
		adj[e.FromRelDir] = append(adj[e.FromRelDir], e.ToRelDir)
		key := e.FromRelDir + "->" + e.ToRelDir
		if _, exists := edgeSample[key]; !exists {
			edgeSample[key] = e
		}
	}

	var (
		index   = 0
		indices = make(map[string]int)
		lowlink = make(map[string]int)
		onStack = make(map[string]bool)
		stack   []string
		diags   []report.Diagnostic
	)

	nodes := make([]string, 0, len(pg.Units))
	for _, u := range pg.Units {
		nodes = append(nodes, u.RelDir)
	}
	sort.Strings(nodes)

	var strongConnect func(v string)
	strongConnect = func(v string) {
		indices[v] = index
		lowlink[v] = index
		index++
		stack = append(stack, v)
		onStack[v] = true

		targets := append([]string(nil), adj[v]...)
		sort.Strings(targets)
		for _, w := range targets {
			if _, visited := indices[w]; !visited {
				strongConnect(w)
				if lowlink[w] < lowlink[v] {
					lowlink[v] = lowlink[w]
				}
			} else if onStack[w] && indices[w] < lowlink[v] {
				lowlink[v] = indices[w]
			}
		}

		if lowlink[v] == indices[v] {
			var scc []string
			for {
				w := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				onStack[w] = false
				scc = append(scc, w)
				if w == v {
					break
				}
			}
			if len(scc) > 1 {
				sort.Strings(scc)
				chain := strings.Join(scc, " <-> ")
				sample := edgeSample[scc[0]+"->"+scc[1]]
				diags = append(diags, report.Diagnostic{
					RuleID:      "INV-ARCH-CYCLE",
					Severity:    report.SeverityError,
					Phase:       report.PhasePerEdit,
					Language:    pg.Language,
					Unit:        scc[0],
					Path:        sample.File,
					Line:        sample.Line,
					Symbol:      chain,
					Message:     fmt.Sprintf("Dependency cycle detected across %d units: %s", len(scc), chain),
					Rationale:   "包级循环依赖会破坏分层可测试性并导致架构边界坍塌。",
					Remediation: "提取公共端口接口至下层领域包，通过依赖倒置打断循环引用。",
				})
			}
		}
	}

	for _, n := range nodes {
		if _, visited := indices[n]; !visited {
			strongConnect(n)
		}
	}
	return diags
}

func locateComponentRing(arch *compiler.ArchitectureMap, relDir string) (*compiler.ComponentSpec, string, *compiler.RingSpec) {
	for i := range arch.Spec.Components {
		comp := &arch.Spec.Components[i]
		if relDir != comp.Root && !strings.HasPrefix(relDir, comp.Root+"/") && !check.MatchGlob(comp.Root, relDir) {
			continue
		}
		// Match most specific ring (exact path match before wildcard /**)
		var matchedName string
		var matchedSpec *compiler.RingSpec
		bestScore := -1
		ringNames := make([]string, 0, len(comp.Rings))
		for rn := range comp.Rings {
			ringNames = append(ringNames, rn)
		}
		sort.Strings(ringNames)
		for _, rn := range ringNames {
			rs := comp.Rings[rn]
			if check.MatchAnyGlob(rs.ExcludePaths, relDir) {
				continue
			}
			for _, pat := range rs.Paths {
				if check.MatchGlob(pat, relDir) {
					score := len(strings.TrimSuffix(pat, "/**")) * 2
					if !strings.Contains(pat, "*") {
						score += 1000
					}
					if score > bestScore {
						bestScore = score
						matchedName = rn
						rsCopy := rs
						matchedSpec = &rsCopy
					}
				}
			}
		}
		return comp, matchedName, matchedSpec
	}
	return nil, "", nil
}

func siblingBucket(ringPatterns []string, relDir string) string {
	for _, pat := range ringPatterns {
		base := strings.TrimSuffix(strings.TrimSuffix(pat, "/**"), "/*")
		if strings.HasPrefix(relDir, base+"/") {
			rest := strings.TrimPrefix(relDir, base+"/")
			seg := strings.SplitN(rest, "/", 2)[0]
			return base + "/" + seg
		}
	}
	return path.Clean(relDir)
}

func matchingPeerIndex(peers []string, relDir string) int {
	for i, p := range peers {
		if check.MatchGlob(p, relDir) {
			return i
		}
	}
	return -1
}

func collectDeclaredExternalPatterns(arch *compiler.ArchitectureMap) []string {
	var patterns []string
	patterns = append(patterns, arch.Spec.ExternalDependencies.FoundationalAllowlist...)
	patterns = append(patterns, arch.Spec.ExternalDependencies.AllowedAnywhere...)
	for _, c := range arch.Spec.ExternalDependencies.Confined {
		patterns = append(patterns, c.Packages...)
	}
	for _, comp := range arch.Spec.Components {
		patterns = append(patterns, comp.AllowExternal...)
		for _, r := range comp.Rings {
			patterns = append(patterns, r.AllowExternal...)
		}
	}
	return patterns
}

func matchesExternalDep(patterns []string, modPath string) bool {
	for _, pat := range patterns {
		if check.MatchGlob(pat, modPath) {
			return true
		}
		base := strings.TrimSuffix(strings.TrimSuffix(pat, "/**"), "/*")
		// Module path "k8s.io/client-go" matches package pattern "k8s.io/client-go/**" or parent "k8s.io/**"
		if modPath == base || strings.HasPrefix(base, modPath+"/") || strings.HasPrefix(modPath, base+"/") {
			return true
		}
	}
	return false
}

func isGovernedUnitRoot(relDir string) bool {
	return relDir == "cmd" || strings.HasPrefix(relDir, "cmd/") ||
		relDir == "internal" || strings.HasPrefix(relDir, "internal/") ||
		relDir == "pkg" || strings.HasPrefix(relDir, "pkg/")
}

func sortedUnits(pg *ir.ProjectGraph) []*ir.Unit {
	keys := make([]string, 0, len(pg.Units))
	for k := range pg.Units {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]*ir.Unit, 0, len(keys))
	for _, k := range keys {
		out = append(out, pg.Units[k])
	}
	return out
}

func containsStr(slice []string, target string) bool {
	for _, s := range slice {
		if s == target {
			return true
		}
	}
	return false
}

func nonEmpty(s, fallback string) string {
	if strings.TrimSpace(s) != "" {
		return s
	}
	return fallback
}
