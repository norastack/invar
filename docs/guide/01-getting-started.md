# 01丨Invar 安装、配置与四段式工作流入门

当团队引入 AI Coding Agent 加速 Go 服务开发时，第一周通常非常顺畅；但到了第三周、第十次需求迭代之后，架构漂移几乎总会以同样的方式发生：

- Agent 为了省事在 `internal/` 下新建了一个未登记的辅助包（Shadow Package），绕过既有分层直接互相引用；
- 新写的 HTTP Handler 直接 `import ".../store"` 绕过了 Biz 校验；
- 新加了一个 `adapter/feishu`，单元测试全绿，却忘了注册进 `cmd/` 组合根，上线后功能根本没有加载；
- 为了让 linter 通过，Agent 在代码里悄悄补了一行 `//nolint:errcheck`；
- 写在 `AGENTS.md` 里的口头规范随着对话变长逐渐被遗忘。

Invar 解决的就是这类「高速写代码与架构保真」之间的根本矛盾：**把架构边界、模式脚手架和语义规范编译进确定性静态引擎与实时 Hook 中**。本章以演示仓库 **`github.com/acme/cloudops`** 为例，带你完成 Invar 安装、项目治理初始化、IDE/Hook 接入，并在 5 分钟内亲手触发并修复一次 `INV-ARCH-UNCLAIMED` 与 `INV-ARCH-ORPHAN` 门禁闭环。

## 安装与 CLI 体系

### 安装 `invar` 二进制

在 Invar 仓库根目录执行 `make install`（默认构建静态二进制并复制到 `$HOME/.local/bin/invar`），或直接使用 `go build`：

```bash
# 1. 从源码编译并安装到 ~/.local/bin/invar
make install

# 或者直接指定输出路径构建
CGO_ENABLED=0 go build -trimpath -o ~/.local/bin/invar ./cmd/invar

# 2. 确保 ~/.local/bin 在 PATH 中，并验证版本与命令列表
export PATH="$HOME/.local/bin:$PATH"
invar version
invar --help
```

全局持久标志 `-C, --workdir <dir>` 允许你在任意目录对目标仓库运行 Invar（默认当前工作目录）。

### 升级到 v0.2.0

在已有项目中先保留原有二进制、治理配置和已提交的地图。安装后用 `invar version` 核对版本。需要安装项目技能时先执行 `invar init --dry-run` 检查写入范围，已有地图会保留。不要用 `--force` 进行常规升级。

项目测试和任务验证通过后，运行一次 `invar codemap update`。旧页面的渲染方式可能变化，即使 Go 源码没有改动，离线 HTML 也可能需要更新。按照[业务说明流程](code-map.md)核对待办，执行 `invar codemap check` 和 `invar codemap semantics check`，将地图和业务说明一起提交。CI 只检查已保存的版本。回退时同时恢复旧二进制及其配套快照。

### 19 个内置子命令与 `$PATH` 插件机制

`invar --help` 将全部 19 个顶层命令按职责分为 5 个分组：

| 分组 | 子命令（共 19 个） | 职责定位 |
| :--- | :--- | :--- |
| **Enforcement & Governance Gates** (6) | `init`、`guard`、`check`、`verify`、`policy`、`baseline` | 初始化 `.invar/`、T1/T2/T3 门禁、契约校验与存量基线快照 |
| **PatternPacks & Slot Scaffolding** (4) | `deps`、`blueprint`、`new`、`pack` | 多服务 Blueprint 编排、槽位脚手架生成、PatternPack 检视与同构测试 |
| **Architecture, Conventions & Feature Inspection** (5) | `codemap`、`arch`、`convention`、`feature`、`rules` | T0 架构地图/Mermaid 拓扑/`arch diff`、规范卡与 Playbook、影响面与规则解释 |
| **AI Coding Agent & IDE Integration** (2) | `ide`、`mcp` | 无损配置 `.mcp.json`/锚点/Skills/Hooks，启动 MCP Server |
| **Other Commands** (2) | `completion`、`version` | 生成 Shell 自动补全脚本、打印版本与构建元信息 |

**轻量 `$PATH` 插件扩展**：与 `kubectl` 类似，当你调用未注册的顶层子命令（例如 `invar release-check --tag v1.2.0`）时，Invar 会自动在 `$PATH` 中查找可执行文件 `invar-release-check` 并透传参数、标准流与退出码，无需重编译主程序即可扩展企业内部治理命令。

### Fail-Closed 确定性退出码

所有门禁命令（`guard`、`check`、`verify`、`policy validate`）均严格遵守 Fail-Closed 语义——只要配置缺失、解析异常或超时，绝不静默放行：

| 退出码 | 常量 | 报告状态 | 工程含义与处置策略 |
| :---: | :--- | :--- | :--- |
| `0` | `ExitPass` | `PASS` | 所有静态不变量与启用的行为验证器全部通过 |
| `1` | `ExitViolation` | `FAIL` | 存在 `error` 级诊断违规或构建/测试/Codegen 验证器失败 |
| `2` | `ExitIncomplete` | `INCOMPLETE` | 契约 YAML 语法错误、驱动加载失败、命令参数非法等未完成状态 |
| `3` | `ExitTimeout` | `INCOMPLETE` | 超过当前 Profile 设定的超时阈值（如 `pre-write` 500ms、`edit` 5s、`fast` 15s） |

## 四段式工作流（T0 → T1 → T2 → T3）

T0 可先只读了解现状。由 noraflow 将日常语言转成可观察的验收条件，逐个澄清影响结果的问题。非机械变更先取得当前版本的明确确认，再调研或设计。项目缺少可复用的生产实现时，在 T0 之后插入一次 T0.5 调研。

```mermaid
flowchart LR
    T0["T0 读图、查本仓实现与范式\ninvar arch map / convention / pack explain"]
    Ref["T0.5 生产实现调研\nGitHub 源码、测试、故障修复"]
    Design["确定方案与失败用例"]
    T1["T1 写前边界门禁 (<10ms)\ninvar guard --pre-write <path>\n(PreToolUse Hook)"]
    T2["T2 写后单文件校验\ninvar check --profile edit --file <path>\n(PostToolUse Hook)"]
    T3["T3 完成态闭环验证\ninvar check --profile fast\ninvar verify --profile task"]
    Fix["定位规则根因并修复\ninvar rules explain <ID>"]

    T0 -->|"本仓已覆盖"| Design
    T0 -->|"存在缺口"| Ref --> Design
    Design --> T1
    T1 -->|"exit 0 允许写入"| T2
    T1 -->|"exit 1/2 拦截影子包或锁策略"| Fix
    T2 -->|"exit 0 局部不变量通过"| T3
    T2 -->|"exit 1 环方向/纯度/%w/panic违规"| Fix
    T3 -->|"exit 1 孤儿包/伴生文件/测试失败"| Fix
    Fix --> T1
    T3 -->|"exit 0 封存 evidenceDigest"| Done["可提交 / 合并"]
```

各阶段的分工非常清晰：

1. **T0（编码前读图与选型）**。调用 `invar arch map <dir> -o json`（或 MCP `invar_arch_map`），查看目标目录的组件、依赖限制和触发的规范卡。检查本地代码、测试、已有依赖与 `invar pack explain <pack>`。存在未覆盖的生产行为时，先完成下方 T0.5，再确定设计及生成方案。
2. **T1（写前边界拦截）**：运行 `invar guard --pre-write <path>`，执行 `pre-write` Profile（默认超时 500ms），在文件落盘前拦截未认领影子包（`INV-ARCH-UNCLAIMED`）、PatternPack 禁用文件（`INV-PACK-FORBIDDEN-FILE`）以及开启 `--lock-policy` 时对 `.invar/` 的私自篡改（`INV-POLICY-LOCKED`）。
3. **T2（编辑后单文件增量检查）**：运行 `invar check --profile edit --file <path>`，即时反馈六边形环方向（`INV-ARCH-HEX`）、核心纯度（`INV-ARCH-PURE`）、跨包循环（`INV-ARCH-CYCLE`）、外部依赖登记（`INV-ARCH-UNDECLARED-DEP`）、禁止行内抑制（`INV-NO-ESCAPE-HATCH`）以及 `GO-ERR-001`/`GO-PANIC-001` 等 Go 语义规则。
4. **T3（任务完成闭环验证）**：先用 `invar check --profile fast` 做全图分析（重点检查组合根可达性 `INV-ARCH-ORPHAN` 与伴生文件），再执行 `invar verify --profile task` 串联受影响目标的 `codegen.verify`、`go build`、`go test` 与 FeatureMap 验证器，并输出带 SHA-256 `evidenceDigest` 的结构化报告。

### T0.5 生产实现调研

使用 `invar convention common/git-and-refactoring -p production-references` 或 MCP `invar_convention(topic="common/git-and-refactoring", playbook="production-references")` 展开[调研指南](../../conventions/common/playbooks/production-references.md)。Invar 提供触发条件与记录要求，联网检索由 Agent 完成。普通检查和 CI 不需要为此连接 GitHub。此流程没有自动验证调研是否充分。

按验收编号记录本地缺口、版本、修复历史、测试、取舍及未验证风险。改变承诺时回到用户确认。

**同一个任务执行期间又收到多次更新。** 假设业务只需要最终状态收敛。查阅 client-go 的 [Add 和 Done](https://github.com/kubernetes/client-go/blob/v0.32.0/util/workqueue/queue.go) 及 [TestCollapseWhileProcessing](https://github.com/kubernetes/client-go/blob/v0.32.0/util/workqueue/queue_test.go)，可看到它分别记录待处理和正在处理的键。处理期间的重复更新可合并为一次后续处理。采用该思路前要核对项目实际依赖版本。

- **设计决策**。若已有同类工作队列，复用它并在消费者中重读最新状态。对每笔都必须处理的扣款事件，按账户合并会丢失业务动作。单进程队列也无法独自保证跨副本互斥和重启恢复。
- **SDD**。同一队列中，键 A 正在执行时连续收到十次更新，第二个 Worker 不能同时执行 A。第一次完成后，若无新事件和重试，只再处理一次，并读取最新状态。
- **TDD**。先用同步信号阻塞第一次处理，再注入更新并检查并发数、后续执行次数和最终状态。分别用“忽略全部更新”和“每条都排队”的错误实现确认测试会失败。另测不同键能否并行推进。

## 初始化受治仓库与 IDE 集成

### 步骤 1：创建演示仓库并初始化 `.invar/`

```bash
mkdir -p ~/workspace/cloudops && cd ~/workspace/cloudops
git init
go mod init github.com/acme/cloudops

# 使用 hexagonal-go 预设初始化确定性治理目录（可选 --preset minimal 或 --dry-run）
invar init --preset hexagonal-go
```

`invar init --preset hexagonal-go` 会生成 4 个核心契约文件：

- `.invar/config.yaml`：定义语言驱动（`go`）、治理开关（`forbidInlineSuppressions: true`、`maxAutoRepairRounds: 3`）以及 5 套执行 Profile（`pre-write`、`edit`、`fast`、`task`、`ci`）。
- `.invar/architecture.yaml`：定义全局不变量（`noDependencyCycles`、`requireFullUnitOwnership`、`requireDirectDepRegistry`、`compositionRoots: ["cmd/**"]`、`publicUnits` 禁止导入 `cmd/**` 和 `internal/**`）、外部依赖白名单与组件环边界。
- `.invar/policies/go-core.yaml`：仓库级策略包，默认激活 `INV-GO-NO-PANIC` 与 `INV-GO-ERR-WRAP`。
- `.invar/features.yaml`：FeatureMap 特性归属与定向验证器清单。

> **本地零外设边界说明**：`invar init`、`invar guard`、`invar check`、`invar new` 与纯 Go 单测完全在本地离线运行，无需数据库、Docker 或网络服务。

### 步骤 2：无损接入 AI IDE、Skills 与实时 Hooks

执行 `invar ide init` 可一次性完成主流 Coding Agent（Claude Code、Codex、Cursor、OpenCode）的无损集成：

```bash
invar ide init --ide all --hooks --git-hooks
```

该命令遵循「无损合并」原则，不会覆盖你已有的其他 MCP 配置或手工编写的提示词：

| 生成 / 更新路径 | 作用说明 |
| :--- | :--- |
| `.mcp.json` | 合并写入 `mcpServers.invar`（`invar mcp --transport stdio`），保留其他已有 MCP Server |
| `AGENTS.md` / `CLAUDE.md` | 仅在 `<!-- BEGIN invar -->` 与 `<!-- END invar -->` 锚点之间更新四段式指引 |
| `.cursor/rules/invar.mdc` | Cursor 持久规则文件（`alwaysApply: true`，覆盖 `**/*.go`、`**/*.yaml`、`.invar/**`） |
| `.claude/skills/invar-conventions/SKILL.md` 及 `.claude/commands/invar-{review,commit}.md` | 为 Agent 提供架构检查技能与评审/提交斜杠指令 |
| `.invar/hooks/pre-tool-use.sh`、`.invar/hooks/post-tool-use.sh` 与 `.claude/settings.json` | 接入实时 T1（`PreToolUse` → `invar guard --pre-write`）、T2（`PostToolUse` → `invar check --profile edit`）与 T3（`Stop` → `invar check --profile fast --scope diff`） |
| `.invar/hooks/pre-commit` | 由 `--git-hooks` 生成的本地 Git 提交前脚本，可执行 `cp .invar/hooks/pre-commit .git/hooks/pre-commit` 启用 |

## 5 分钟实战：脚手架 + 触发并修复双门禁

下面我们在 `github.com/acme/cloudops` 中演示完整的「脚手架生成 → 触发未认领包拦截 → 触发孤儿适配器拦截 → 组合根装配通关」闭环。

### 1. 用 `hexagonal/component` 与 `hexagonal/adapter` 生成代码

先查看 PatternPack 决策契约与槽位说明，再落盘：

```bash
invar pack explain hexagonal/component
invar pack explain hexagonal/adapter

# 生成 billing 限界上下文（doc.go / domain.go / ports.go / service/service.go）
invar new hexagonal/component \
  -p component=billing \
  -p entity=Invoice

# 生成 stripe 适配器（doc.go / adapter.go / adapter_test.go）
invar new hexagonal/adapter \
  -p component=billing \
  -p provider=stripe
```

注意 `invar new` 的输出会清晰区分三类信息：

- **Protected Plumbing**（保护管道）：如 `internal/billing/doc.go`、`internal/billing/adapter/stripe/doc.go`，保持包边界语义与隔离约定。
- **Fill Slots**（可填槽位）：如 `SLOT-DOMAIN-ENTITY`（纯 stdlib 领域实体）、`SLOT-DOMAIN-PORTS`（1–3 方法消费方窄接口）、`SLOT-APP-SERVICE`、`SLOT-ADAPTER-IMPL`（必须含 `var _ Port = (*Adapter)(nil)` 且禁止 `func init()`）。
- **Wiring Checklist**（装配清单）：提醒你在 `.invar/architecture.yaml` 声明组件环，并将适配器显式装配进 `cmd/<binary>`。

### 2. 精确声明组件边界并亲手触发 `INV-ARCH-UNCLAIMED`

把 `.invar/architecture.yaml` 中的默认占位 `core` 组件替换为精确的 `billing` 六边形契约，并绑定 `hexagonal/component` 与 `hexagonal/adapter` 两个 PatternPack：

```yaml
apiVersion: invar.dev/v1alpha1
kind: ArchitectureMap
metadata:
  name: cloudops-architecture
spec:
  globalInvariants:
    noDependencyCycles: true
    requireFullUnitOwnership: true
    requireDirectDepRegistry: true
    compositionRoots: ["cmd/**"]
    publicUnits:
      paths: ["pkg/**"]
      forbidImports: ["cmd/**", "internal/**"]
  externalDependencies:
    foundationalAllowlist:
      - golang.org/x/**
  components:
    - name: billing
      root: internal/billing
      composedBy: ["cmd/acme-billing/**"]
      pattern: hexagonal
      rings:
        domain:
          paths: ["internal/billing"]
          purity: stdlib-only
        service:
          paths: ["internal/billing/service"]
          allowRings: ["domain"]
          purity: foundational-only
          requireReachableFromComposedBy: true
        adapter:
          paths: ["internal/billing/adapter/**"]
          allowRings: ["domain"]
          isolateSiblings: true
          requireReachableFromComposedBy: true
  archetypeBindings:
    - id: billing-component
      uses: hexagonal/component
      with:
        components: ["billing"]
        internalRoot: internal
        mustBeReachableFrom: ["cmd/acme-billing/**"]
    - id: billing-adapters
      uses: hexagonal/adapter
      with:
        adapterDirs: ["internal/billing/adapter/*"]
        mustBeReachableFrom: ["cmd/acme-billing/**"]
```

现在尝试在未认领路径 `internal/shadow/helper.go` 下写文件，立即运行 T1 写前门禁：

```bash
invar guard --pre-write internal/shadow/helper.go
echo "exit=$?"
```

你会看到 **`exit=1`** 并直接拦截，报错规则为 **`INV-ARCH-UNCLAIMED`**（`100% Unit Ownership across cmd/, internal/, and pkg/`）。未在 `.invar/architecture.yaml` 声明归属的目录根本无法通过 PreToolUse 写入。

### 3. 触发 `INV-ARCH-ORPHAN` 并在组合根完成显式装配

接着运行 T3 快速全图检查：

```bash
invar check --profile fast
```

此时由于尚未创建 `cmd/acme-billing/main.go` 引用 `internal/billing/service` 和 `internal/billing/adapter/stripe`，引擎会立即报出 **`INV-ARCH-ORPHAN`**（以及 PatternPack 侧的 `PACK-HEX-SERVICE-REACHABLE`、`PACK-HEX-ADAPTER-REACHABLE`），精准阻止「写完适配器却忘了接线」的经典低级故障。

创建薄组合根 `cmd/acme-billing/main.go`，用显式工厂 Map（零 `init()`）完成装配，并与刚生成的 `stripe.New(stripe.Config)`、`Describe().Kind` 校验及 `service.New` 签名保持完全一致：

```go
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"

	"github.com/acme/cloudops/internal/billing"
	"github.com/acme/cloudops/internal/billing/adapter/stripe"
	"github.com/acme/cloudops/internal/billing/service"
)

type memoryRepo struct{}

func (memoryRepo) Save(_ context.Context, _ billing.Invoice) error { return nil }
func (memoryRepo) GetByID(_ context.Context, id string) (billing.Invoice, error) {
	return billing.Invoice{ID: id}, nil
}

func main() {
	// 1. 显式工厂 Map 装配适配器（替代 func init() 隐式注册）
	factories := map[string]func(stripe.Config) (stripe.Port, error){
		stripe.Kind: func(cfg stripe.Config) (stripe.Port, error) {
			return stripe.New(cfg)
		},
	}
	adapter, err := factories[stripe.Kind](stripe.Config{Endpoint: "https://api.stripe.example"})
	if err != nil {
		slog.Error("init billing adapter failed", "error", err)
		os.Exit(1)
	}
	if adapter.Describe().Kind != stripe.Kind {
		slog.Error("unexpected adapter kind", "got", adapter.Describe().Kind, "want", stripe.Kind)
		os.Exit(1)
	}
	if err := adapter.Ping(context.Background()); err != nil {
		slog.Error("billing adapter ping failed", "error", err)
		os.Exit(1)
	}

	// 2. 装配领域应用服务（实际业务中可将 stripe.Adapter 实现为 billing.Repository）
	svc := service.New(memoryRepo{})
	if err := svc.Create(context.Background(), billing.Invoice{ID: "inv-001"}); err != nil {
		slog.Error("billing service smoke check failed", "error", fmt.Errorf("create invoice: %w", err))
		os.Exit(1)
	}
	slog.Info("acme-billing ready", "adapter", adapter.Describe().Kind)
}
```

> 以上示例在 `invar new` 落盘后无需改任何模板即可直接通过 `go build ./cmd/acme-billing`；后续正式开发时，只需在 `SLOT-ADAPTER-IMPL` 中把 `stripe.Adapter` 的 `Port` 替换为 `billing.Repository` 即可消除占位 `memoryRepo`。保存后重新执行 `invar check --profile fast`，所有孤儿诊断立即清零。

## 11 个内置 MCP 工具速查表

当你通过 `invar ide init` 配置好 `.mcp.json`（或手动运行 `invar mcp --transport streamable-http --addr 127.0.0.1:8089 --auth-token "$INVAR_MCP_TOKEN"`）后，Coding Agent 可直接调用以下 11 个确定性工具：

| MCP 工具名 | 关键参数 | 推荐调用时机 |
| :--- | :--- | :--- |
| `invar_arch_map` | `path` | T0：改动任何目录前，查询所属组件、环规则、SDK 围栏与自动触发的规范卡 |
| `invar_convention` | `topic`, `playbook` | T0：先传 `topic="overview"` 或具体卡名，命中 `whenToRead` 时再传 `playbook` 展开深度手册 |
| `invar_pattern_explain` | `pack`, `section` | T0：脚手架前阅读 `decisionContract`、`variants`、`actions` 与 `references` |
| `invar_new` | `pack`, `variant`, `action`, `params`, `dryRun`, `force` | T0/T1：确定性生成脚手架并执行幂等 `wiringPatches`，返回 `fillSlots` 与 `wiringFallbacks` |
| `invar_blueprint_apply` | `config`, `dryRun` | T0：依据 `.invar/blueprint.yaml` 初始化或扩充多服务并同步 `.invar/architecture.yaml` |
| `invar_code_map` | `workdir`、`query`、`relation`、`direction`、`depth`、`limit` | [查 Go 声明、调用、引用和实现](code-map.md) |
| `invar_feature_map` | `baseRef` | T0/T3：列出全部 FeatureMap 条目并基于逆向依赖图计算当前变更影响面 |
| `invar_rules_explain` | `ruleId` | T2/T3：查询任意诊断规则 ID 的根因、修复步骤与正反代码示例 |
| `invar_check` | `profile`, `scope`, `file` | T2/T3：执行 `edit` 单文件检查或 `fast` 全图静态检查 |
| `invar_verify` | `profile`, `scope`, `baseRef` | T3：执行静态不变量 + 构建/测试/Codegen 验证器，封存 `evidenceDigest` |
| `invar_arch_diff` | `baseRef` | 评审前：输出相对于 `baseRef`（默认 `HEAD`）的 `.invar/` 架构契约变更风险摘要 |

## 本地验证与门禁闭环

完成初始仓库与示例组件装配后，按以下顺序跑通本地四段式闭环：

```bash
# 1. 校验 .invar/ 所有 YAML 契约 Schema 与绑定合法性
invar policy validate

# 2. T0 视角检查目标路径的环边界与自动触发规范卡
invar arch map internal/billing/adapter/stripe
invar convention overview

# 3. T1 写前边界校验（合法路径应返回 exit 0）
invar guard --pre-write internal/billing/adapter/stripe/adapter.go

# 4. T2 单文件语义与架构检查
invar check --profile edit --file internal/billing/adapter/stripe/adapter.go

# 5. T3 全图静态检查 + 构建与竞态单测验证（含 evidenceDigest）
invar check --profile fast --scope full
invar verify --profile task --scope full
```

## 常见失败路径

1. **在 `internal/` 新建目录时被 `PreToolUse` 直接拦截**
   - **症状**：写入文件前命令返回退出码 `1`，提示 `unit is not claimed by any component or claimedPaths`。
   - **根因**：`requireFullUnitOwnership: true` 开启后，所有 `cmd/`、`internal/`、`pkg/` 包都必须显式声明归属。
   - **规则 ID**：`INV-ARCH-UNCLAIMED`。
   - **修复**：在 `.invar/architecture.yaml` 的 `components[].rings` 或 `globalInvariants.claimedPaths` 中注册该路径，或使用 `invar blueprint apply` / `invar new` 自动同步。

2. **新增的适配器或服务单测通过，但 `invar check --profile fast` 报不可达**
   - **症状**：提示 `unit is not reachable from any declared composition root`。
   - **根因**：组件环配置了 `requireReachableFromComposedBy: true` 或 PatternPack 绑定了 `arch.reachability`，但 `cmd/<binary>` 尚未导入装配该包。
   - **规则 ID**：`INV-ARCH-ORPHAN`（及 `PACK-HEX-ADAPTER-REACHABLE` / `PACK-HEX-SERVICE-REACHABLE`）。
   - **修复**：在对应的 `cmd/<binary>/main.go` 组合根中显式构造并注册该适配器或服务，切勿依赖空白导入 `init()`。

3. **尝试用 `//nolint` 屏蔽告警导致检查直接失败**
   - **症状**：给 Go 代码添加 `//nolint:errcheck` 后，T2 `edit` 检查立即报错。
   - **根因**：`.invar/config.yaml` 默认启用 `forbidInlineSuppressions: true`，防止 Agent 通过内联豁免绕过治理。
   - **规则 ID**：`INV-NO-ESCAPE-HATCH`。
   - **修复**：删除行内 `//nolint` 注释，直接修复根因问题；若确需临时架构豁免，走带过期时间的受审 Exception 机制（见第 11 章）。

4. **修改了 `.invar/architecture.yaml` 后在 CI 或锁策略模式报错**
   - **症状**：`invar guard --lock-policy` 或 `invar verify --lock-policy` 返回退出码 `1`。
   - **根因**：受限 Agent 会话开启了 `--lock-policy`，禁止未经 CODEOWNERS 审批私自放宽架构契约。
   - **规则 ID**：`INV-POLICY-LOCKED`。
   - **修复**：在受限编码任务中严禁修改 `.invar/`；架构契约演进需由架构师/人工评审后通过 `invar arch diff HEAD` 单独合入。

5. **执行 `invar check` 返回退出码 `2`（`INCOMPLETE`）而非 `1`**
   - **症状**：提示 YAML 字段未知（Strict Decode Error）或 `go.mod` 缺失。
   - **根因**：`.invar/*.yaml` 存在拼写错误的字段键，或工作区根目录尚未执行 `go mod init`。
   - **规则 ID**：无单一规则 ID（引擎 Fail-Closed `ExitIncomplete`）。
   - **修复**：运行 `invar policy validate` 定位精确行号并修正字段名，确认工作区存在合法 `go.mod`。

## 本章小结

- **安装与命令体系**：通过 `make install` 获取 `invar` 单二进制，覆盖 5 组 19 个子命令、`$PATH` 插件发现与 `0/1/2/3` Fail-Closed 退出码。
- **四段式闭环**：将治理前移至 T0（读图/脚手架）→ T1（`<10ms` 写前边界）→ T2（单文件即时不变量）→ T3（全图可达性 + 行为验证 + `evidenceDigest`）。
- **无损 IDE 接入**：`invar ide init --ide all --hooks --git-hooks` 一次打通 `.mcp.json`、锚点指令、Skills 与实时 Hooks，11 个 MCP 工具直接服务 Coding Agent。

[下一章：02丨开发 Web 与 RPC 服务（HTTP / Gin / Echo / gRPC / Kratos）](02-web-service.md)

提交、PR 和主分支分别验证什么，见[分层验证](layered-verification.md)。
