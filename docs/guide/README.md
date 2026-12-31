# Invar 实战用户指南

> **Code evolves [in slots]. Architecture holds [in plumbing].**
>
> 代码在槽位（Slots）中高频演进，架构在管道（Plumbing）与门禁（Gates）中保持不变。

这套指南面向需要长期维护生产级 Go / 云原生后端仓库的工程师与 AI Coding Agent 协作团队。全系列以统一的演示仓库 **`github.com/acme/cloudops`**（项目名 `acme`，二进制前缀 `acme-*`，API 域名 `acme.io` / `k8s.acme.io`）为主线，手把手拆解如何用 Invar 完成从「零架构初始化」到「多服务 Blueprint 编排」、再到「Web / RPC / 异步任务 / MQ / CLI / MCP / Kubernetes 控制面」全栈演进，并将每一条架构约束变成机器可执行的确定性门禁。

## 为什么需要 Invar

传统脚手架只管「Day-0 生成」，不管「Day-2 演进」；纯 Prompt 规范（`AGENTS.md` / `CLAUDE.md`）则会在长上下文、多轮迭代或多人协作中迅速漂移——Handler 绕过 Biz 直连 Store、新建的 Watcher/Adapter 忘了挂载进 `cmd/` 成为孤儿代码、AI 为了绕过检查顺手加上 `//nolint`、Proto 改了却忘记重新生成绑定文件。

Invar 将**声明式架构契约**（`.invar/`）、**槽位式 PatternPack 脚手架与幂等 Wiring 锚点**（`// +invar:wiring:begin/end`）以及 **T0 → T1 → T2 → T3 四段式确定性门禁**合并为同一套引擎：

- **生成与检查** 　`invar pack test` 复验合成项目中的范式。需要额外模块时，注意 NOT RUN 列出的未执行项，生成后仍需在消费项目复验。
- **增量演进不破坏手写代码**：`invar new <pack> --action=...` 只在显式标记的 `// +invar:wiring:begin/end` 区块内按 `dedupKey` 幂等追加注册代码；遇到无锚点的手写仓库则优雅降级为 `WiringFallbacks` 清单。
- **Fail-Closed 门禁与可审计证据**：退出码严格区分 `0`（通过）、`1`（架构/规范违规）、`2`（配置或运行不完整）、`3`（超时），并封存 `evidenceDigest` 用于评审与 CI 准入。

```mermaid
flowchart LR
    T0["T0 读图与脚手架\ninvar arch map / convention\ninvar blueprint apply / invar new"]
    T1["T1 写前边界 (<10ms)\ninvar guard --pre-write"]
    T2["T2 写后单文件检查\ninvar check --profile edit"]
    T3["T3 完成态闭环\ninvar check --profile fast\ninvar verify --profile task"]
    CI["CI 锁策略准入\ninvar verify --profile ci --lock-policy\ninvar arch diff HEAD"]

    T0 --> T1 --> T2 --> T3 --> CI
```

## 统一演示仓库约定（`github.com/acme/cloudops`）

为了让你能把 11 章内容串联成一座完整的生产级多服务仓库，全系列统一采用以下命名与域名约定：

| 维度 | 统一值 | 说明 |
| :--- | :--- | :--- |
| Go Module | `github.com/acme/cloudops` | 全系列源码 `import` 与 `go.mod` 路径 |
| 项目名 / 二进制前缀 | `acme` / `acme-*` | 如 `acme-apiserver`、`acme-jobserver`、`acme-mqserver`、`acme-cli`、`acme-operator` |
| 聚合 APIServer / Controller 域名 | `acme.io` | 如 `compute.acme.io/v1alpha1` |
| 原生 CRD / Operator 域名 | `k8s.acme.io` | 遵循 `*.k8s.<domain>` 规范，如 `sandbox.k8s.acme.io/v1alpha1` |

## 门禁退出码与执行 Profile 速查

| Profile | 阶段 | 默认超时 | 核心职责 | 典型触发方式 |
| :--- | :--- | :---: | :--- | :--- |
| `pre-write` | `pre-write` (T1) | `500ms` | 拦截未认领影子包、禁用文件与锁策略修改 | `invar guard --pre-write <path>`（PreToolUse Hook） |
| `edit` | `per-edit` (T2) | `5s` | 单文件环方向、纯度、禁 `//nolint` 与 Go 语义规则 | `invar check --profile edit --file <path>`（PostToolUse Hook） |
| `fast` | `completion` (T3) | `15s`（外部重型框架 `45s`） | 全图可达性（`INV-ARCH-ORPHAN`）、伴生文件与所有静态规则 | `invar check --profile fast`（Stop Hook / pre-commit） |
| `task` | `completion` (T3) | `3m` | `@fast` + 增量 `codegen.verify`、`go build`/`go test` 与受影响 Feature | `invar verify --profile task`（提交前） |
| `ci` | `completion` (T3) | `15m` | 全仓 `@fast` + 全量 `go build`/`go test -race` + `evidenceDigest` | `invar verify --profile ci --scope full`（流水线） |

Fail-Closed 退出码：`0` = `PASS`，`1` = `FAIL`（违规或验证失败），`2` = `INCOMPLETE`（配置/解析/驱动异常），`3` = `TIMEOUT`。

## 环境前提与快速安装

- **必需**：Go `1.24+`（启用 Gin/Echo/gRPC/Kratos Blueprint 时推荐 `1.25+`，启用 `controller-runtime` 时推荐 `1.26+`）、Git、`make`（可选）。
- **按需工具**（仅在对应章节使用，不阻断基础测试）：`protoc`、`protoc-gen-go`、`protoc-gen-go-grpc`、`protoc-gen-go-http`（Kratos）、`setup-envtest`（Kubernetes 集成测试）。

```bash
# 方式一：在 Invar 源码仓库根目录编译并安装到 ~/.local/bin/invar
make install

# 方式二：直接用 go build 安装到自定义 PATH 目录
CGO_ENABLED=0 go build -trimpath -o ~/.local/bin/invar ./cmd/invar

# 确认安装成功并检查版本与子命令分组
export PATH="$HOME/.local/bin:$PATH"
invar version
invar --help
```

## 11 章阅读路线图

| 章节 | 标题 | 核心 PatternPack / Archetype | 你将掌握的能力 |
| :--- | :--- | :--- | :--- |
| 第 01 章 | [Invar 安装、配置与四段式工作流入门](01-getting-started.md) | `hexagonal/component`、`hexagonal/adapter` | 安装 CLI、19 个命令与退出码、`invar init`、`invar ide init`、T0–T3 闭环与 11 个 MCP 工具 |
| 第 02 章 | [开发 Web 与 RPC 服务（HTTP / Gin / Echo / gRPC / Kratos）](02-web-service.md) | `service/{http,gin,echo,grpc,kratos}-resource` | 5 种传输层选型、六边形环边界、Proto 契约校验、幂等 `wiringPatches` 与 `WiringFallbacks` |
| 第 03 章 | [用 Blueprint 声明式编排受治多服务仓库](03-multi-service-blueprint.md) | `.invar/blueprint.yaml`（8 种 Archetype） | 一份清单原子生成多二进制、Makefile/Docker/K8s 产物并自动同步 `.invar/architecture.yaml` |
| 第 04 章 | [开发状态驱动的异步任务服务（JobServer）](04-async-job-service.md) | `worker/async-job`、`go/cmd-app` | `Pending` 有界批轮询、并发/重试状态机、杜绝静默漏注册与两阶段 LIFO 优雅退出 |
| 第 05 章 | [开发分区安全的事件消费服务（MQServer）](05-mq-service.md) | `event/mq-consumer` | `EventEnvelope`、`event_id` 幂等去重、处理后提交 Offset、死信路由与顺序保障 |
| 第 06 章 | [开发 kubectl 风格的 CLI 工具](06-kubectl-style-cli.md) | `cli/kubectl-command`、`go/cmd-app` | `Complete -> Validate -> Run` 生命周期、可注入 `IOStreams`、stdout 纯净度与退出码规范 |
| 第 07 章 | [开发模型上下文协议服务（MCPServer）](07-mcp-server.md) | `mcp/tool-namespace` | JSON Schema 校验、业务 `isError` 包装、`stdio` 防 stdout 污染与流式 HTTP/SSE 托管 |
| 第 08 章 | [开发 Kubernetes 聚合 APIServer](08-declarative-apiserver.md) | `k8s/apiserver-group` | Hub-and-Spoke 多版本转换、`/status` Strategy 隔离、Storage 子包与表格渲染安全 |
| 第 09 章 | [开发声明式 Controller Manager](09-controller-manager.md) | `k8s/controller`、`k8s/component-config` | 4 类控制器变体、水平触发 Reconcile、`Status().Patch` 隔离与版本化 ComponentConfig |
| 第 10 章 | [开发原生 CRD 与 Kubernetes Operator](10-kubernetes-operator.md) | `k8s/native-crd-group`、`k8s/e2e-spec` | `*.k8s.<domain>` 原生 CRD、`controller-runtime` / `portable` 双运行时、最小权限 RBAC 与黑盒 E2E |
| 第 11 章 | [长期治理、规范卡与自定义扩展体系](11-governance-and-conventions.md) | 3 层 Catalog、Baseline、Policy、FeatureMap | 存量仓库 Baseline 接入、自定义 PatternPack/ConventionCard、CI 锁策略与 `arch diff` 评审 |

## 全景能力矩阵

### 1. Blueprint 8 种服务原型（Archetypes）

| Archetype | 可选参数 | 绑定 PatternPack | 自动同步的核心治理约束 |
| :--- | :--- | :--- | :--- |
| `webserver` | `transport`: `http` \| `gin` \| `echo` \| `grpc` \| `kratos` | `service/{http,gin,echo,grpc,kratos}-resource` | `Handler/Service -> Biz -> Store` 单向依赖、框架 SDK 围栏（`INV-*-CONFINED`）、Proto 伴生校验 |
| `jobserver` | — | `worker/async-job` | `watchers` 同级隔离、`PACK-JOB-REACHABLE`、`PACK-JOB-NO-PANIC`、`PACK-JOB-COMPANION-TEST` |
| `mqserver` | — | `event/mq-consumer` | `consumers` 同级隔离、`PACK-MQ-REACHABLE`、`PACK-MQ-NO-PANIC`、`PACK-MQ-COMPANION-TEST` |
| `mcpserver` | — | `mcp/tool-namespace` | `tools` 同级隔离、`PACK-MCP-STDOUT-PURE`、`PACK-MCP-NO-PANIC`、`PACK-MCP-REACHABLE` |
| `clitool` | — | `cli/kubectl-command` | `commands` 同级隔离、`PACK-CLI-IOSTREAMS`、`PACK-CLI-NO-EXIT`、`PACK-CLI-REACHABLE` |
| `apiserver` | `domain`、`groups`、`apiVersion` | `k8s/apiserver-group` | Hub-Spoke 伴生文件、Strategy Spec/Status 隔离、无 CRD 清单混用、RESTStorage 可达 |
| `controller-manager` | `runtime`: `portable` \| `controller-runtime` | `k8s/controller` | Reconciler 安全检查（禁止主对象写 Status / `time.Sleep`）、Controller 注册可达 |
| `operator` | `runtime`: `portable` \| `controller-runtime` | `k8s/native-crd-group` | `*.k8s.<domain>` 域后缀、禁止内部 Hub、CRD/RBAC 伴生清单、Reconciler 安全与可达 |

### 2. 17 个内置 PatternPack

| 类别 | PatternPack 名称 | 核心用途 |
| :--- | :--- | :--- |
| 六边形与入口（3） | `hexagonal/component`、`hexagonal/adapter`、`go/cmd-app` | 限界上下文、无 `init()` 显式工厂适配器、两阶段 LIFO 守护进程/单次命令入口 |
| Web / RPC（5） | `service/http-resource`、`service/gin-resource`、`service/echo-resource`、`service/grpc-resource`、`service/kratos-resource` | 5 种传输协议的垂直资源切片、中间件/拦截器底座与幂等路由装配 |
| 异步与事件（2） | `worker/async-job`、`event/mq-consumer` | 状态驱动批轮询 JobRunner 与分区顺序安全 MQ Consumer Engine |
| CLI 与 AI（2） | `cli/kubectl-command`、`mcp/tool-namespace` | `Complete/Validate/Run` 子命令与 JSON-RPC 2.0 MCP 工具命名空间 |
| Kubernetes（5） | `k8s/apiserver-group`、`k8s/component-config`、`k8s/controller`、`k8s/native-crd-group`、`k8s/e2e-spec` | 聚合 APIServer、版本化配置、4 变体控制器、原生 CRD Operator 与黑盒 E2E |

### 3. 11 张内置 ConventionCard 与按需 Playbook

| ConventionCard | 规则数（机检数） | 内置按需 Playbook | 触发关注点 |
| :--- | :---: | :--- | :--- |
| `common/release-motion` | 0 (0) | `release-model`、`release-demo` | [拖动、释放与中断](11-governance-and-conventions.md#从概念找到参考和演示) |
| `common/git-and-refactoring` | 4 (0) | `production-references` | 槽位纪律、组合根装配、`arch diff` 契约评审 |
| `go/architecture-and-assembly` | 3 (3) | `two-phase-assembly`、`stateful-shutdown`、`adapter-and-package-layout` | `automaxprocs` 根导入、无资源 `Options`、无 `init()` 适配器 |
| `go/async-and-mq` | 4 (0) | — | `JobServer` vs `MQServer` 分界、Pending 批查、处理后提交 Offset |
| `go/cli-and-mcp` | 7 (1) | `cli-streaming-and-tui` | `IOStreams` 注入、MCP `stdio` 禁止写 `os.Stdout` |
| `go/concurrency-and-safety` | 3 (1) | — | 非 `main` 禁 `panic`/`os.Exit`、goroutine 生命周期绑定 `ctx` |
| `go/error-and-context` | 4 (3) | — | `%w` 错误链保留、`ctx` 首参不入结构体、防 typed-nil |
| `go/interfaces-and-testing` | 2 (0) | — | 消费方 1–3 方法窄接口、确定性无竞态单测 |
| `go/logging-and-security` | 3 (2) | — | `slog` 平衡 `snake_case` 键值、密钥脱敏与外呼超时 |
| `k8s/apiserver-and-crd` | 5 (3) | `hub-spoke-and-rest` | REST `/status` 隔离、禁手改生成文件、TableCell JSON 安全 |
| `k8s/controller-and-operator` | 4 (2) | `reconcile-contract` | `Status().Patch` 隔离、Finalizer 契约、黑盒 E2E 禁 `time.Sleep` |

### 4. 11 个内置 MCP 工具（供 Coding Agent 调用）

| 阶段 | MCP 工具 | 对应 CLI | 核心职责 |
| :--- | :--- | :--- | :--- |
| T0 读图与选型 | `invar_arch_map`、`invar_convention`、`invar_pattern_explain` | `invar arch map`、`invar convention`、`invar pack explain` | 读取组件环边界、触发规范卡/Playbook 与 Pack 决策契约 |
| 脚手架与编排 | `invar_new`、`invar_blueprint_apply` | `invar new`、`invar blueprint apply` | 槽位脚手架 + 幂等锚点装配、多服务 Blueprint 同步 |
| T2 / T3 校验 | `invar_check`、`invar_verify` | `invar check`、`invar verify` | 静态不变量评估、代码生成漂移检查、构建与 `-race` 测试 |
| [代码地图](code-map.md) | `invar_code_map` | `invar codemap` | 开发期只读 Git 快照，验收后更新，CI 校验 |
| 诊断与评审 | `invar_rules_explain`、`invar_feature_map`、`invar_arch_diff` | `invar rules explain`、`invar feature`、`invar arch diff` | 规则根因解释、变更影响面分析、架构契约 Diff 摘要 |

## 推荐阅读方式

- **首次接触 Invar**：按顺序阅读第 01 → 02 → 03 章，建立四段式门禁、Web/RPC 垂直切片与多服务 Blueprint 的完整心智模型。
- **按业务形态直达**：已完成第 01 章后，可根据服务类型直接跳转到第 04 章（异步任务）、第 05 章（MQ）、第 06 章（CLI）、第 07 章（MCP）或第 08–10 章（Kubernetes 控制面）。
- **团队落地与治理定制**：在项目进入多人/多 Agent 协作前，务必通读第 11 章配置 Baseline、自定义规则与 CI 策略锁定。

现在开始实战：[第 01 章：Invar 安装、配置与四段式工作流入门](01-getting-started.md)。
