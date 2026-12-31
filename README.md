# Invar

[v0.2.0](https://github.com/norastack/invar/releases/tag/v0.2.0) · [安装与升级](docs/guide/01-getting-started.md) · [代码地图](docs/guide/code-map.md)

> **Code evolves. Architecture holds.**  
> 代码高频演进，架构边界恒定。

**Invar** 是个人与团队可长期维护的跨语言工程知识库、架构范式库、确定性生成与工程治理工具。Go 是主要实现栈。Kubernetes 与 Protobuf 有专门的检查，原生 JavaScript 提供可离线复验的交互示例。每项能力分别标明[可解释、可检索、可生成、静态检查和运行验证的范围](docs/invar-architecture.md#工程知识与能力矩阵)。

`ConventionCard` 记录原则，`Playbook` 按需展开。需要复核依据或体验机制时，同一概念可关联多个版本化 Reference 和 Demo。选择适用范式后，`PatternPack` 生成结构。项目在实际执行分析器和验证器后才能取得对应检查结果。见[拖动与释放示例及经验复用](docs/guide/11-governance-and-conventions.md#从概念找到参考和演示)。

已有仓库可沿用内置、个人（`~/.invar/`）、项目（`.invar/`）三层目录。希望从基础库按版本引入范式时，参阅[外部规范接入、离线准备与回退](docs/providers/README.md)和[本地跨仓验收记录](docs/providers/results.md)。

---

## 工程架构：参考 `harness` 成熟子系统划分，100% 极简纯净自研

Invar 吸收本地 `harness` CLI 已验证成熟的六大架构与交互设计，同时融合渐进式披露的架构记忆体系，**零 CGO、不耦合重型脚手架或外部框架**，直接依赖见 [go.mod](go.mod)：

| 借鉴自 `harness` 与 Skills 的成熟设计 | Invar 的纯净自研实现与硬约束升维 |
|---|---|
| 分组命令自注册表 + `$PATH` `<bin>-<subcmd>` 插件机制 | 零重型依赖自研实现，可接入独立安装的 `invar-lang-*` 构图插件，严格落地 `0/1/2/3` 门禁退出码 |
| 抽象文件系统管理器（`fsx`）+ `embed.FS` 模板渲染管线 | 自带磁盘与内存双实现 `FS`：支撑 `invar new <pack>` 多变体/动作生成、`--dry-run` 及按实际能力报告的 `pack test` 校验 |
| 多传输层 MCP（`stdio`/`streamable-http`/`sse`）+ 确定性工具表 | 100% 标准库 `net/http` + JSON-RPC 2.0 自研实现，字典序暴露 **13 个**高信噪比架构记忆、蓝图、生成与门禁工具 |
| `ide init`（`.mcp.json` 无损合并 + Skill + `AGENTS.md` HTML 锚点） | 在软引导之上**新增全生命周期四段式拦截 Hooks**（`T0 立轨 → T1 PreToolUse 写前预拦 → T2 PostToolUse 单步秒查 → T3 Stop/Git 收尾合龙`），写中实时纠偏 |
| 三层架构记忆目录 + 渐进式深潜（`ConventionCard` + `Playbooks`） | 打通 `builtin` → `~/.invar/`（个人跨项目记忆）→ `.invar/` 三层覆盖：`T0` 仅返回轻量摘要与触发目录省 Token，按需展开两段式装配、有状态退出、Hub-Spoke、控制器契约等深潜 Playbook |
| Slot-Based `PatternPack`（`DecisionContract` + 固定基建 + 槽位填空） | **升级为多变体/多动作 Slot-Based Fill-in-the-Blank + Plumbing Lock**（详见[实测拆解](docs/harness-scaffold-anatomy.md)）：生成 90% 确定性基建与 `fillSlots` 清单，`invar check` 在 Day-2~N 永久锁死外围 `Protected Plumbing` |

---

## 九大核心机制

1. **三层可执行架构记忆（`builtin` → `~/.invar` → `.invar`）**：一次提炼好架构（`Card + Playbook + Pack + Rule`），通过 `~/.invar/` 自动跨项目、跨 Agent（Claude Code / Codex / Cursor / Antigravity）永久生效，彻底替代零散的工程类 Skills。
2. **语言无关架构 IR + 可插拔驱动**：内核在统一的 `ProjectGraph IR` 上求值拓扑与范式不变量；内置 **Go（`go/packages` + `go/types` + 领域语义分析器）** 与 **K8s/CRD/Manifest 驱动**，并通过 `invar-lang-*` JSON-over-stdio 协议扩展多语言。
3. **17 个内置 `PatternPack`、锚点式受控接线（`wiringPatches`）与同源生成门禁同构（Generator-Gate Isomorphism）**：内置 Go 应用两段式装配与四层有状态退出（`go/cmd-app`）、单包显式注册六边形适配器（`hexagonal/adapter`）、Web/RPC 全栈范式（`service/http-resource`、`service/gin-resource`、`service/echo-resource`、`service/grpc-resource`、`service/kratos-resource`）、可运行异步任务/MQ 消费引擎（`worker/async-job`、`event/mq-consumer`）、Kubernetes 聚合层 APIServer（`k8s/apiserver-group`）、版本化 `ComponentConfig`（`k8s/component-config`）、四变体真实 `controller-runtime` 控制器（`k8s/controller`）、原生 CRD Operator（`k8s/native-crd-group`）、黑盒收敛 E2E（`k8s/e2e-spec`）等 17 套生产级范式包；支持对 Plumbing 接线文件内的 `// +invar:wiring:<slot>` 区块做幂等增量修补与无锚点优雅降级，`invar pack test` 对每个变体做同构性闭环验证。
4. **100% 包归属铁律（`INV-ARCH-UNCLAIMED`）**：`cmd/*`、`internal/*`、`pkg/*` 拒绝任何未被契约认领的“法外之地”，倒逼“先立架构，再写业务”。
5. **组合根图可达性防漏接（`INV-ARCH-ORPHAN`）**：新建 Adapter / API / Controller 子包若只写了实现与单测、却漏注册进对应 `cmd/<binary>` 组合根，静态图可达性分析直接拦截死代码。
6. **核心层白名单纯净度 + 新依赖强制报备（`INV-ARCH-UNDECLARED-DEP`）**：核心领域层仅放行标准库与基础白名单；`go.mod` 每新增一个第三方直接依赖都必须明确声明其圈定目录。
7. **封死行内逃生舱（`INV-NO-ESCAPE-HATCH`）**：绝不提供 `// invar:ignore` 源码注释豁免，默认拦截未登记的 `//nolint` / `@ts-ignore` / `# type: ignore`；唯一合法豁免通道是受保护且必填到期时间的 `.invar/exceptions.yaml`。
8. **变速验证与 `FeatureMap` 行为地图**：`edit` / `fast` 模式毫秒级静态秒查；`task` / `ci` 模式执行 `codegen.verify`、`go test -race` 并按 `.invar/features.yaml` 反向依赖图触发受影响特性验证，产出可密码学核验的 `evidenceDigest`。
9. **策略锁与 `invar arch diff` 架构增量审批**：日常迭代锁死 `.invar/`（配合 `--trusted-policy-ref` 防 Agent 篡改契约）；合法架构演进时输出高信噪比的架构增量摘要供人类或协作平台审批。

---

## 内置架构记忆目录速览

| 领域 | 内置 `PatternPack`（共 17 个） | 内置 `ConventionCard`（共 11 张）与深潜 `Playbooks` | 代表性机器强检分析器 |
|---|---|---|---|
| **前端交互** | 暂无 | `common/release-motion`（`release-model`、`release-demo`） | 暂无 JS 分析器，可单独运行示例模型测试 |
| **Go 应用装配与六边形架构** | `go/cmd-app`（`daemon-two-phase` / `oneshot-command`）、`hexagonal/component`、`hexagonal/adapter`、`service/http-resource`、`service/gin-resource`（`bootstrap-service` / `add-resource`）、`service/echo-resource`（`bootstrap-service` / `add-resource`）、`service/grpc-resource`（`bootstrap-service` / `add-rpc`）、`service/kratos-resource`（`bootstrap-service` / `add-rpc`） | `go/architecture-and-assembly`（含 `two-phase-assembly`、`stateful-shutdown`、`adapter-and-package-layout`）、`go/error-and-context`、`go/concurrency-and-safety`、`go/interfaces-and-testing`、`go/logging-and-security` | `go.automaxprocs-import`、`go.options-hygiene`、`go.no-init-func`、`go.interface-assertion`、`go.error-wrap`、`go.no-panic`、`go.typed-nil`、`go.slog-kv`、`manifest.proto-contract` |
| **Kubernetes 全栈控制面** | `k8s/apiserver-group`（`bootstrap-group` / `add-kind`）、`k8s/component-config`（`domain` / `shared`）、`k8s/controller`（`observer` / `owned-resource` / `external-lifecycle` / `aggregate`）、`k8s/native-crd-group`、`k8s/e2e-spec` | `k8s/apiserver-and-crd`（含 `hub-spoke-and-rest`）、`k8s/controller-and-operator`（含 `reconcile-contract`） | `go.k8s-strategy`（含 `ResetObjectMetaForStatus`）、`go.k8s-table-cells`、`go.k8s-reconciler`、`go.exported-doc`、`go.generated-header`、`go.e2e-hygiene`、`manifest.k8s-rbac-binding` |
| **CLI、MCP 与异步事件** | `cli/kubectl-command`、`mcp/tool-namespace`、`worker/async-job`、`event/mq-consumer` | `go/cli-and-mcp`、`go/async-and-mq`、`common/git-and-refactoring` | `go.stdio-hygiene`、`arch.*` 全套图拓扑与伴生文件门禁 |

---

## [Code Map · 查找 Go 接口与使用方](docs/guide/code-map.md)

首次 `invar init` 生成 Git 管理的代码地图。打开 `docs/codemap/index.html` 浏览节点图，用 `invar codemap graph --format entries` 查找入口。开发中 `invar codemap <符号>` 与 `invar_code_map` 只读已保存的版本。测试通过后执行一次 `invar codemap update`，PR 和 CI 使用 `invar codemap check` 检测漂移。六份 JSON 与离线 HTML 随代码评审，业务说明由当前 Codex 或 Claude Code 会话按[语义分析流程](docs/guide/code-map.md)生成，终端单独运行时保留待办。

## CLI 快速预览

```bash
# 1. 初始化 .invar/ 契约目录（或从 blueprint 一键生成受治多服务骨架）并注入 AI IDE Hooks
invar init --preset hexagonal-go
invar ide init --ide all --hooks --git-hooks

# 2. 按需查阅三层架构记忆卡片/深潜 Playbook，或沉淀个人全局架构记忆 (~/.invar/)
invar convention overview
invar convention go/architecture-and-assembly --playbook two-phase-assembly
invar convention common/release-motion --playbook release-model
# 取得个人全局写入授权后才执行 invar convention init custom/team-rpc --global
invar convention lint

# 3. 查阅范式包决策契约，按变体/动作同源生成骨架并执行全变体同构性验证
invar pack explain k8s/controller --section reconcile-and-testing
invar new k8s/controller --variant external-lifecycle -p group=agent -p kind=Sandbox
invar new go/cmd-app --variant daemon-two-phase -p binary=na-runner -p service=runner
invar pack test

# 4. 四段式写中介入与提交前完整行为验证 (T1 -> T2 -> T3 -> CI)
invar guard --pre-write internal/audit/svc.go
invar check --profile edit --file internal/channel/engine/dispatcher.go
invar verify --profile task
invar verify --profile ci --trusted-policy-ref origin/main -o json
```

---

## 文档导航

完整用户手册与设计规范见 [`docs/`](docs/README.md)：

- **[Invar 实战用户指南（11 章完整手册）](docs/guide/README.md)**：从安装与四段式工作流出发，逐章演练 Web/RPC（`http`/`gin`/`echo`/`grpc`/`kratos`）、多服务 Blueprint、JobServer、MQServer、CLITool、MCPServer、APIServer、Controller-Manager、Kubernetes Operator 以及三层架构治理与 CI 门禁。
- **[Invar 总体架构设计 (`v1.0`)](docs/invar-architecture.md)**：设计哲学、`harness` 吸收边界、语言无关 IR、核心约束机制、CLI/MCP 与演进路线图。
- **[Harness 填空式代码架构深度拆解](docs/harness-scaffold-anatomy.md)**：实测拆解 `harness create` 六大原型、`PROJECT` 状态机、两类接线方式、90% 固定基建 vs 10% LLM 填空槽位及 Day-2 闭环升级方案。
- **[架构契约、范式包、行为地图与报告规范 (`v1alpha1`)](docs/contracts-and-schemas.md)**：`.invar/` 与 `~/.invar/` 全套 Schema、`PatternPack`、`ConventionCard`、`ArchDiffReport` 与 `Report` 协议。
- **[Nora × Invar 双场景全景规范](docs/dogfooding-nora.md)**：当下“用 Invar 完善 Nora”与未来“在 Nora Agent 中驱动 Invar 写需求”的双场景完整闭环及自举验收矩阵。

## License

[MIT](LICENSE)
