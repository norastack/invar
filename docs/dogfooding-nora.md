# Nora × Invar 双场景全景规范：从“锻造 Nora”到“Nora 驱动 Invar”

> **Code evolves. Architecture holds.**

Nora 与 Invar 并非单一的调用关系，而是分属**工程演进的两个阶段、两种完全不同的角色场景**：

- **场景一（当下 · Nora 是“被治理的目标仓库”）**：在你研发和完善 `../nora` 的过程中，Invar 作为外部工程治理工具，帮你守住双平行控制面、六边形架构与双模 K8s API 边界，加速扩建 Nora 自身能力。
- **场景二（成型后 · Nora 本身就是“接需求写代码的自主 Agent 平台”）**：当 Nora 投入生产、人类通过飞书或 API 向 Nora 派发任意业务系统的开发需求时，Invar 作为预装在 Nora 运行时内的**架构免疫与验证引擎**，保障 Nora 交付出去的每一行代码都架构稳固、证据可查。

---

## 场景一：当下如何用 Invar 完善与扩建 Nora 自身（Nora as Target Repo）

### 1.1 全仓 100% 包归属接管（消除盲区与重复测试）

接入 `nora/.invar/` 后，一次性替代原有的 4 份手写 `architecture_test.go`（约 520 行样板代码），并将此前未受静态门禁保护的其余 4 大组件全部纳入 **100% 包归属铁律（`INV-ARCH-UNCLAIMED`）**：

| Nora 子系统路径 | 组合根（`composedBy`） | 绑定的架构模式 / 边界铁律 |
|---|---|---|
| `internal/apiserver/**` | `cmd/na-apiserver` | 自定义控制面存储与准入层；禁引 `internal/runtime`、`internal/channel` |
| `internal/controller/controllermanager/**` | `cmd/na-controller-manager` | 控制面 A 底座（GC/Namespace/AIWorkload）；严禁直接操作控制面 B Runner Pod |
| `internal/controller/agent/**` | `cmd/na-agent-controller` | 双平面唯一桥接器（控制面 A + `ProviderCluster` 控制面 B） |
| `internal/runtime/**` | `cmd/na-runner` | 六边形隔离（`domain` / `ports` / `host` / `adapter/*` / `store/bolt`）；**零控制面 A 客户端依赖** |
| `internal/channel/**` | `cmd/na-channel` | 六边形隔离（`domain` / `engine` / `adapter/*` / `driver/*` / `store/*`）；飞书 SDK 圈定 |
| `internal/context/**` | `cmd/na-context` | `knowledge` 与 `memory` 正交零互引（仅在 `assembler` 汇聚）；核心层白名单纯净度 |
| `internal/usercenter/**` | `cmd/na-usercenter` | 六边形隔离（`biz` 零 ORM/Casbin/Kratos/HTTP 依赖，`provider/*` 彼此正交） |
| `internal/team/**`, `internal/gateway/**` | `cmd/na-team`, `cmd/na-gateway` | 编排与流式代理层；禁直连底层存储引擎 |
| `pkg/apis/{agent,ai,knowledge}` | `cmd/na-apiserver` | 绑定 `k8s/apiserver-group`（强制 `*.nora.io` 域名 + Hub-Spoke 双层类型 + `strategy.go`） |
| `pkg/apis/<future-k8s-group>` | `cmd/na-agent-controller` | 绑定 `k8s/native-crd-group`（强制 `*.k8s.nora.io` 域名 + 单层版本 + `manifests/crd/`） |

### 1.2 在 Nora 中执行“四大新建动作”的标准闭环

当你或本地 Coding Agent（Claude Code / Codex / Cursor）继续完善 Nora 时，四类高频新建任务的工作流如下：

1. **新建控制面 A 业务资源**（例如在 `agent.nora.io` 新增 `Harness` 资源）
   - 执行 `invar new k8s/apiserver-resource -p group=agent -p kind=Harness` 生成内部无 Tag Hub 类型、外部 `v1alpha1` 类型、`validation` 与 `strategy` 骨架；
   - Agent 填充业务字段、注册进 `install.go` 与 `storage_agent.go`；
   - 编辑期间 `fast` 秒查内部类型零 `json:` tag、无孤岛包（`INV-ARCH-ORPHAN`）；提交前 `task` 强制跑通 `make verify-codegen` 与 `roundtrip_test.go`。
2. **新建控制面 B 底层原生 CRD**（例如新增底层容器预热池 `WarmPool`）
   - 在 `architecture.yaml` 的 `k8s/native-crd-group` 登记 `sandbox` 组（触发 `invar arch diff` 显式可见）；
   - 执行 `invar new k8s/native-crd-group -p group=sandbox -p kind=WarmPool`，自动带入 `+groupName=sandbox.k8s.nora.io`（Antrea 风格域名隔离）；
   - 若 Agent 误写内部 Hub 类型、误注册进 `na-apiserver` 或漏生成 `manifests/crd/*.yaml`，`invar check` 秒级拦截。
3. **新建外部渠道或 Runtime 适配器**（例如 `internal/channel/adapter/telegram` 或 `internal/runtime/adapter/claudecode`）
   - 执行 `invar new nora/channel-adapter -p name=telegram` 生成合规包骨架与接口静态断言；
   - 若 `go get` 引入了新 Telegram SDK：核心层白名单机制天然阻止该 SDK 混入 `engine/`，且 `INV-ARCH-UNDECLARED-DEP` 强制在 `architecture.yaml` 将该 SDK 圈定在 `adapter/telegram/**` 内；
   - 若写完单测忘了在 `cmd/na-channel` 注入注册，`INV-ARCH-ORPHAN` 立即捕获死代码。
4. **新建第 9 个独立服务组件**（例如 `cmd/na-audit` + `internal/audit`）
   - 若直接建目录写代码，`INV-ARCH-UNCLAIMED` 立即阻断，倒逼先在 `architecture.yaml` 声明 `audit` 组件的六边形分层与组合根，连同几行清晰的 `invar arch diff` 供你拍板。

---

## 场景二：Nora 成型后作为“自主 Agent 平台”如何使用 Invar 写业务需求（Nora as Agent Host）

当 Nora 自身建设完成并上线运行后，用户会在飞书群（`na-channel`）或外部系统向 Nora 发送研发任务（例如：*“帮我在电商仓库 `order-svc` 新增退款状态机与飞书通知”*，或 *“帮我从零初始化一个新的计费微服务 `billing-svc`”*）。

此时，Invar 直接对接 Nora 已有的核心组件与 API 字段，形成**四阶受控自主研发流水线**：

### 2.1 组件职责分工（零侵入复用 Nora 现有控制面模型）

| Nora 组件 | 与 Invar 的协同职责 | 对接的真实 Nora 机制 / 字段 |
|---|---|---|
| `Agent.Spec.HarnessRef` | 在 Coding 类运行时镜像中只读预装 `/usr/local/bin/invar` 与团队共享范式库 `/opt/invar/packs` | `pkg/apis/agent/v1alpha1/agent_types.go` (`HarnessRef`) |
| `na-runner` (`Codex Adapter`) | 会话启动时自动挂载 `invar mcp --workdir <worktree>`；每轮 Turn 结束前自动跑 `fast` 检查驱动内部自愈 | `internal/runtime/host` + `internal/runtime/adapter/codex` |
| `na-channel` + `InteractionReference` | 当业务需求必须扩容架构（触发 `.invar/` 修改）时，将 `invar arch diff` Markdown 渲染进飞书三按钮审批卡请求人类授权 | `TeamTaskStatus.Interaction` (`Kind: "permission"`) + 飞书流式交互卡 |
| `na-team` (`Leader` / `Worker`) | Worker 提交前强制跑 `invar verify --profile task`，将 `evidenceDigest` 写入 `Submission`；Leader 基于验证报告做验收而非盲看全量 Diff | `Submission.VerificationDigest` & `FinalReport.VerificationDigest` |
| `na-context` (`Memory` & `KB`) | 将团队自定义 `PatternPack` 说明同步至 `KnowledgeBase`；将人工打回（`ReviewDecisionReturned`）的高频架构问题沉淀为候选演进素材 | `AgentSpec.Context` (`kb_*` / `mem_*`) |

### 2.2 面对两类目标业务仓库的自适应策略

1. **目标仓库已包含 `.invar/`（受治理存量项目）**
   - `na-runner` 检出 Git Worktree 后，自动记录基准提交的契约哈希（`trustedPolicyRef`），默认开启 `--lock-policy` 模式。
   - Worker Agent 先调 `invar_arch_map` 与 `invar_feature_map` 摸清目标项目的架构红线与关联验证脚本，再动手编码。
2. **目标仓库尚无 `.invar/`（从零新建项目或首次接入的老项目）**
   - **绝不允许裸写业务代码！** `na-team` 的 Leader Agent 在首个 `Assignment` 先执行**“架构立项（Architecture Bootstrap）”**：
     - 新项目：调用 `invar init --preset <pack>` 生成 `.invar/architecture.yaml` 与 `features.yaml`；
     - 老项目：初始化契约后运行 `invar baseline snapshot` 冻结历史技术债，确保本次新需求绝不添新债；
   - 立项契约可通过飞书卡片让用户确认（或由 Leader 审定锁定基准），随后派发 Worker 在刚性轨道内实现具体业务功能。

### 2.3 Worker 自愈内环、飞书跨界审批与 Leader 证据验收全流程

1. **静默内环自愈（不刷屏打扰用户）**：Worker 在编码过程中若不慎跨层调用、漏接组合根或用错 Struct Tag，`na-runner` 在沙箱内跑 `invar check --profile fast` 捕获结构化根因卡，直接作为下一轮内部工具反馈让模型自动修正（上限 `maxAutoRepairRounds=3`）。
2. **合法架构扩容的飞书审批（Human-in-the-Loop）**：若用户的需求本身要求引入新第三方 SDK（如微信支付 SDK）或新建子系统，Worker 更新 `.invar/architecture.yaml` 后，`na-runner` 调用 `invar arch diff` 生成 3～5 行精简架构增量说明，通过 `TeamTaskStatus.Interaction` 挂起任务并在飞书卡片弹出按钮（`批准架构变更` / `驳回并重设方案`）。用户一键批准后，新契约摘要即成为当前任务的合法基准。
3. **硬门禁封签提交（`VerificationDigest`）**：Worker 准备提交 `Submission` 时，`na-runner` 独立执行 `invar verify --profile task`（静态全绿 + Codegen 零漂移 + `FeatureMap` 受影响功能测试通过）。未通过则禁止生成 `Submission`；通过则把报告存入运行产物并将 `evidenceDigest` 写入 `Submission.VerificationDigest`。
4. **Leader 基于证据高效审单**：`na-team` 的 Leader Agent 收到 `awaiting_review` 提交后，首先独立校验 `VerificationDigest` 为真且架构零违规，从而把宝贵的上下文注意力集中在**“业务逻辑是否真正满足用户原始需求（`RequestBody`）”**上，大幅降低多 Agent 协作的 Token 开销与漏审率。

---

## 附：Invar 自身仓库自举铁律与 P0 故障注入验收标准

### A. Invar 自举六条铁律（守护极简零耦合底座与跨语言内核边界）

1. `pkg/ir` 与 `pkg/report` 仅依赖 Go 标准库，零第三方耦合；全仓 `go.mod` 直接依赖严格限制在核心工具链包以内（严禁混入 `goutils`、`onexstack`、`gorm`、`gin`、`k8s.io/kubectl` 等重型微服务/业务依赖）。
2. `internal/invar/compiler`、`fsx`、`tpl`、`convention/check/graph` **严禁 import `go/packages` 或 `go/ast`**，强制通过 `pkg/ir` 保持跨语言纯粹性。
3. `internal/invar/driver/{golang,manifest,external}` 彼此正交隔离，零横向互引；外部语言扩展通过自研轻量 `$PATH` 插件发现机制（`invar-lang-*`）加载。
4. `internal/invar/fsx` 统一封装磁盘与内存双实现读写接口，除 `cmd/` 入口注入真实磁盘实现外，模板生成与 `pack test` 一律面向抽象 `FS` 以保障内存态零副作用自检。
5. `os/exec` 严格圈定在 `verifier/**`、`driver/external/**` 与 `workspace/git.go`；`internal/invar/mcpserver` 仅能调用只读或受控引擎接口。
6. 全仓开启 100% 包归属、组合根可达性、零裸 `panic` 与零未登记 `//nolint`。

### B. P0 故障注入验收矩阵（在 `../nora` 实测）

| 注入故障类型 | 预期拦截规则码 | 预期退出码与诊断效果 |
|---|---|---|
| 在 `internal/audit` 新建未登记目录 | `INV-ARCH-UNCLAIMED` | `exit 1`，提示先在 `architecture.yaml` 认领组件架构模式 |
| 新建 `adapter/telegram` 但未接入 `cmd/na-channel` | `INV-ARCH-ORPHAN` | `exit 1`，指出孤岛包未从组合根可达 |
| `go get` 新库未写入 `externalDependencies` | `INV-ARCH-UNDECLARED-DEP` | `exit 1`，要求明确归入白名单或圈定具体适配器目录 |
| 在 `internal/usercenter/biz` 引入 `gorm` 或 `pgx` | `INV-ARCH-PURE` | `exit 1`，给出通过 Repository Port 解耦的根因修复指引 |
| 在 `pkg/apis/agent/agent_types.go`（内部 Hub）加 `json:` tag | `PACK-K8S-API-INTERNAL-NO-WIRE-TAGS` | `exit 1`，阻止序列化标签污染内部版本 |
| 原生 CRD 组 `doc.go` 未使用 `*.k8s.nora.io` 后缀 | `PACK-CRD-DOMAIN-SUFFIX` | `exit 1`，强制执行 Antrea 风格双模域名隔离 |
| 锁策略态擅改 `.invar/architecture.yaml` 删规则 | `INV-POLICY-LOCKED` | `exit 1`（或 `--trusted-policy-ref` 直接按基准分支拦截） |
| 配置文件 YAML 语法损坏 | — | `exit 2 (INCOMPLETE)`，严格 Fail-Closed 绝不静默放行 |
