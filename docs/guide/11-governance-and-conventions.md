# 11丨架构治理、三层规范记忆与 CI 确定性门禁体系

前十章我们用 `invar blueprint` 和 `invar new` 搭起了 `github.com/acme/cloudops` 的完整后端矩阵——Web 服务、异步 Job、MQ 消费者、CLI、MCP、聚合 API Server、控制器管理器与 Kubernetes Operator。但进入 Day-2 演进阶段后，真正的挑战才刚开始：**为什么一个“能编译、单测全绿”的仓库，在多名工程师与多个 AI Agent 并行迭代半年后，依然会迅速腐化为难以修改的泥球？**

原因很简单：AI Agent 写代码速度极快，但它天生偏向“局部最优与平均风格”。没有机器可执行的架构约束，它会在 `handler` 里直接拼 SQL 绕过 `biz`，在 `pkg/` 公共包里反向导入 `internal/`，在 `internal/` 下随意新建无人认领的 `utils/` 影子目录，在库代码里随手写 `panic()` 或 `//nolint:all` 把告警一遮了之。单看一个 PR 都能编译通过，但六个月后改动任何接口都会牵一发而动全身。

Invar 的核心理念是 **Code evolves. Architecture holds.** ——不靠口头约定或冗长 Wiki，而是把工程规范拆解为**三层可查询的规范记忆**、**T0–T3 + CI 确定性门禁流水线**，以及**可审计、防篡改的结构化验证证据链**。

---

## 治理体系全景：三层记忆 × 四阶段门禁 × 四大产物

```mermaid
flowchart TB
    subgraph Memory["三层规范与模式记忆（就近覆盖，渐进展开）"]
        L1["Tier 1: Built-in (11 张内建 ConventionCard + 17 个 PatternPack)"]
        L2["Tier 2: Personal / Org Global (~/.invar/conventions/ + ~/.invar/packs/)"]
        L3["Tier 3: Repository-Local (.invar/architecture.yaml, config.yaml, policies/, conventions/, packs/, features.yaml)"]
        L1 --> L2 --> L3
    end

    subgraph Gates["T0 → T3 + CI 确定性门禁链路"]
        T0["T0 探勘: invar arch map / invar convention / invar pack explain"]
        T1["T1 写前边界 (<10ms): invar guard --pre-write (INV-ARCH-UNCLAIMED / INV-POLICY-LOCKED)"]
        T2["T2 编辑期检查: invar check --profile edit --file (INV-ARCH-HEX/PURE/ISO/CYCLE + go.* 语义)"]
        T3["T3 交付验收: invar verify --profile task (INV-ARCH-ORPHAN + 受影响编译/测试/Feature)"]
        CI["CI 不可绕过门禁: invar verify --profile ci --trusted-policy-ref origin/main -o json"]
        T0 --> T1 --> T2 --> T3 --> CI
    end

    subgraph Artifacts["四大可审计治理产物"]
        A1["Report (JSON / SARIF) · ExitCode: 0/1/2/3 (Fail-Closed)"]
        A2["ArchDiffReport (invar arch diff 契约变更与风险定级)"]
        A3["FeatureMap 影响面 (invar feature affected 反向依赖爆炸半径)"]
        A4["evidenceDigest (SHA-256 绑定快照 + 架构 + 策略 + 诊断 + 校验)"]
    end

    Memory --> Gates
    Gates --> Artifacts
```

Invar 门禁遵循严格的 **Fail-Closed 退出码契约**：`0`（PASS）、`1`（存在违规 Violation）、`2`（配置/环境不完整 Incomplete）、`3`（超时 Timeout）。无论是 IDE Hook、MCP Tool 还是 CI 流水线，任何配置残缺或异常都会显式失败，绝不静默放行。

---

## 三层规范记忆：渐进式 `ConventionCard` 与自定义 `PatternPack`

### 1. 按需加载的 `ConventionCard` 与 `Playbook`

直接把几万字的规范文档塞进系统提示词只会稀释 AI 注意力。Invar 采用**两级渐进披露**：
- **Card（索引层）**：短小精悍，包含 `triggers`（按路径或 import 自动激活）、规则 ID/级别与绑定的静态分析器。调用 `invar arch map <dir>`（或 MCP `invar_arch_map`）时自动返回命中的卡片。
- **Playbook（按需展开层）**：每张卡片只列出 `whenToRead` 触发条件；仅当任务真正匹配时，才展开对应 Playbook 全文。

```bash
# 列出三层合并后的全部 ConventionCard（overview 与 list 等价）
invar convention list

# 阅读某张卡片摘要、规则 ID 与可用 Playbook 列表
invar convention go/architecture-and-assembly

# 按需展开特定 Playbook（如两阶段装配或优雅停机）
invar convention go/architecture-and-assembly --playbook two-phase-assembly

# 创建团队/个人规范卡片（加 --global 写入 ~/.invar/conventions/，否则写入 .invar/conventions/）
invar convention init acme/billing-rules
# 只有得到个人全局写入授权才执行 invar convention init myteam/go-style --global

# 校验所有已加载卡片的格式、规则 ID 唯一性、Playbook 完整度及 analyzer 绑定合法性
invar convention lint
```

对于 AI 编码代理（Claude Code、Cursor、Windsurf、Codex 等），无需把整套规范复制进 Prompt：直接运行 `invar mcp`（支持 `--transport=stdio | streamable-http | sse`），即可把上述全部治理能力以原生 MCP 工具暴露给 Agent：
- **T0 认知**：`invar_arch_map`、`invar_convention`、`invar_pattern_explain`、`invar_rules_explain`、`invar_feature_map`；
- **确定性生成**：`invar_blueprint_apply`、`invar_new`；
- **T2/T3 验收与契约审查**：`invar_check`、`invar_verify`、`invar_arch_diff`。

配合 IDE 侧的 PreToolUse / PostToolUse Hook 调用 `invar guard --pre-write` 与 `invar check --profile edit --file`，人类工程师与 AI Agent 共享完全同一套确定性约束。

### 从概念找到参考和演示

用户说“拖动更有阻力感”，先问拖动时还是松手后。若只要松手减速，保留拖动阶段，检查减速、终点、无回弹与中断。用现有入口检查依据。

```bash
invar convention common/release-motion -o json
invar convention common/release-motion --playbook release-model
invar convention common/release-motion --playbook release-demo
invar convention lint
```

MCP 使用 `invar_convention(topic="common/release-motion", playbook="release-demo")`，多工作区明确指定 `workdir`。按 `spec.playbooks[].asset` 检查语言、运行环境、来源、版本、成熟度及证据。当前项目需要的检查必须另外执行。没有 Invar 时，noraflow 仍可解释和调研，列出尚缺的验证。

获准后，把[仓内自有 HTML](../../conventions/common/playbooks/release-motion.html) 单独复制到临时目录并离线打开。选择“只改松手后”，拖动绿点，松手后再次按住，观察旧动画是否停止。用“重播对比”重放固定输入，切换拖动阻力，调整时长和慢放后复位。不要运行来源不明的命令或外部内容。确认前只在对话或获准的临时目录记录观察。

从 Invar 源码根目录运行 `node conventions/common/playbooks/release-motion.test.js`。它直接读取示例模型，检查两种方向、不同时间、边界与中断。已在 Linux Node.js v24.14.0 验证模型，并在 Chromium 147.0.7727.15 离线回放拖动、释放、终点、中断与复位。未覆盖其他浏览器、移动设备或主观手感。

### 积累与复用

noraflow 从验收版本、编号和实际环境发起查询，记录返回的资产 ID、适用范围、证据版本和缺口。验收或复盘时，可从用户选定的交互、调研、架构、性能优化或修复中提议 Candidate。先确认权属、脱敏、验证、复用范围和写入授权，再按[成熟度契约](../contracts-and-schemas.md#46-可选知识资产)更新对应卡。未经授权只提建议，个人或跨项目写入另需明确授权。通用曲线和反例可入库，业务目标与选定参数留在项目 PRD。

严重问题或漏检立即处理，其他同根因问题到第二次独立事件就治理。用故障 ID 和相同证据去重，多次重跑只算一次。优先让类型、接口或框架消除非法状态，再考虑统一生成、分析器和回归测试。需人工评审时记录无法自动化的原因。修复后复跑原故障和恢复用例，注明负责人和剩余风险。

### 2. 自定义 `PatternPack` 与生成-门禁同构（`invar pack test`）

如果团队沉淀出高频可复用结构（例如带审计日志的支付适配器或内部定时任务模板），可封装为仓库级或全局 `PatternPack`：

```bash
# 初始化自定义 PatternPack（加 --global 写入 ~/.invar/packs/）
invar pack init acme/audit-adapter
# 只有得到个人全局写入授权才执行 invar pack init myteam/grpc-gateway --global

# 验证生成-门禁同构（Generator-Gate Isomorphism）
invar pack test
invar pack test acme/audit-adapter -o json
```

`invar pack test` 使用隔离的临时项目。需要额外 Go 模块的变体只检查模板、适用的接线以及编辑期清单约束，文本中的 NOT RUN 与 JSON 的 `notRun` 列出未执行的 Go 分析、构建、测试和完成阶段检查。外部 provider 返回 STATIC，仅验证目录。消费项目必须另行执行必需检查。

---

## 核心架构不变量与唯一合法豁免通道

执行 `invar rules list` 可查看仓库当前生效的全部内建规则、Card 语义规则、Pack 规则与自定义 Policy 规则。下表浓缩了架构治理中最关键的 9 条内建硬红线：

| 规则 ID | 生效阶段 | 核心约束与工程价值 |
| :--- | :--- | :--- |
| **`INV-ARCH-UNCLAIMED`** | pre-write | `cmd/`、`internal/`、`pkg/` 下 100% 目录必须被 `.invar/architecture.yaml` 认领，消灭无人维护的 `utils/` 影子包 |
| **`INV-ARCH-HEX`** | per-edit | 强制六边形/分层环依赖方向（如 `handler → biz → domain`，严禁 `handler` 越层直连 `store` 或 `domain` 反向依赖外层） |
| **`INV-ARCH-PURE`** | per-edit | 核心环纯度（`stdlib-only` 仅允许 Go 标准库；`foundational-only` 仅允许白名单基础库，隔离框架侵入） |
| **`INV-ARCH-ISO`** | per-edit | 同级兄弟包隔离（`isolateSiblings: true`，如不同 MQ 消费者、不同语言 Driver、不同域控制器间严禁互相 import） |
| **`INV-ARCH-CYCLE`** | per-edit | 全仓库零包/单元级循环依赖 |
| **`INV-ARCH-ORPHAN`** | completion | 声明为 `requireReachableFromComposedBy: true` 的适配器、Handler、Controller、API 必须从 `cmd/*` 组合根可达 |
| **`INV-ARCH-UNDECLARED-DEP`** | per-edit | 直接外部依赖登记与 SDK 围栏（`externalDependencies.confined`，例如把 Gin/gRPC 锁死在 `server/**` 与 `handler/**`） |
| **`INV-NO-ESCAPE-HATCH`** | per-edit | **封死逃生舱**：严禁行内抑制符（`//nolint`、`@ts-ignore`、`# type: ignore`），杜绝静默掩盖违规 |
| **`INV-POLICY-LOCKED`** | pre-write | 启用 `--lock-policy` 时禁止 Agent 篡改 `.invar/` 规则文件来“绕过考题” |

### 唯一合法豁免：带强制到期时间的 `.invar/exceptions.yaml`

工程中偶有无法当场重构的合理例外，Invar 禁止用 `//nolint` 偷偷跳过，只允许在 `.invar/exceptions.yaml` 中提交可审计、可自动失效的审批记录（`id`、`ruleId`、`approvedBy`、`reason` 与 RFC3339 格式的 `expiresAt` 均为强制必填，由 `invar policy validate` 严格校验）：

```yaml
# .invar/exceptions.yaml
apiVersion: invar.dev/v1alpha1
kind: ExceptionList
metadata:
  name: acme-exceptions
spec:
  exceptions:
    - id: EXC-2026-001
      ruleId: GO-LOG-001
      path: internal/legacy/import_bridge.go
      approvedBy: "@arch-team"
      reason: "第三方遗留 SDK 仅接受 stdlib *log.Logger，等待 v2 升级替换"
      expiresAt: "2026-12-31T23:59:59Z"
      trackingIssue: "CLOUDOPS-418"
```

一旦超过 `expiresAt`，`invar check` / `invar verify` 会自动重新将其作为阻塞错误暴露，确保技术债不会无限期沉睡。

---

## 存量仓库平滑接入（Brownfield）与影响面追踪

### 1. Brownfield 基线快照：`invar baseline snapshot`

存量项目引入 Invar 时，往往已有上百条历史违规，不可能一夜清零。使用基线快照机制，可立即实现**“存量冻结不阻塞，新增违规零容忍”**：

```bash
# 先预览将被冻结的存量诊断指纹数量
invar baseline snapshot --dry-run

# 生成 .invar/baseline.json 并提交至仓库
invar baseline snapshot
```

Invar 对每条诊断计算**对行号不敏感的 SHA-256 指纹**（`ComputeFingerprint(ruleID, unit, relPath, symbol)`）。因此即使你在旧文件上方插入了 20 行注释，历史指纹依然稳定匹配且计入 `summary.baselined`（不阻断门禁）；而任何新引入的违规或改动后的新符号都会立刻拦截。

### 2. FeatureMap 与反向依赖爆炸半径（`.invar/features.yaml`）

在大型多服务仓库里，改了一个底层 `pkg/` 或共享组件，到底影响哪些业务特性、应该跑哪些定向验证？`.invar/features.yaml` 将代码路径、特性归属与分级验证命令绑定在一起：

```yaml
# .invar/features.yaml
apiVersion: invar.dev/v1alpha1
kind: FeatureMap
metadata:
  name: acme-features
spec:
  features:
    - id: FEAT-COMPUTE-CONTROL-PLANE
      title: Compute Aggregated APIServer & Controller Manager
      owners: ["pkg/apis/compute/**", "internal/apiserver/registry/compute/**", "internal/controller/compute/**"]
      verifiers:
        - profile: task
          command: ["go", "test", "-race", "-count=1", "./pkg/apis/compute/...", "./internal/controller/compute/..."]
        - profile: ci
          command: ["go", "test", "-race", "-count=1", "./cmd/acme-controller-manager/..."]
    - id: FEAT-WORKLOAD-OPERATOR
      title: Workload Native CRD Operator & Manifests
      owners: ["pkg/apis/workload/**", "internal/controller/workload/**", "manifests/**"]
      verifiers:
        - profile: task
          command: ["go", "test", "-race", "-count=1", "./internal/controller/workload/...", "./cmd/acme-operator/..."]
```

修改代码后，Invar 会沿着 `ProjectGraph` 反向依赖图计算直接与传递受影响特性：

```bash
# 查看所有注册特性
invar feature list

# 计算相对于 origin/main 的变更爆炸半径（含传递依赖）
invar feature affected --base origin/main -o json
```

在 `invar verify --profile task` 期间，引擎仅精准触发 `affectedFeatures` 对应的 `task` 级验证器，实现本地秒级定向验收；在 CI 中则切换为全量 `ci` 级验证器。

---

## PR 架构契约评审与防篡改 CI 门禁

### 1. 结构化架构变更单：`invar arch diff`

AI Agent 或开发者修改 `.invar/` 架构契约（新增组件、放宽 SDK 围栏、添加例外项）属于高风险操作。在 PR 中运行：

```bash
invar arch diff origin/main -o markdown
```

`invar arch diff` 会对比基准分支与当前工作区的 `.invar/` 契约，输出包含 `riskLevel`（`none` / `low` / `medium` / `high`）和逐条 `ArchChange`（`component`、`external_dependency`、`archetype_binding`、`isolation_group`、`exception`）的 Markdown 摘要，直接作为 PR 评论或 CODEOWNERS 审批依据。

### 2. 防篡改 CI：`--trusted-policy-ref` 与 `evidenceDigest`

试想一个安全场景：某个 PR 偷偷删掉了 `.invar/architecture.yaml` 中的一条隔离规则，同时提交了越层耦合的业务代码。如果 CI 直接读取 PR 分支里的 `.invar/`，门禁就会被绕过！

解决办法是在 CI 中强制传入 **`--trusted-policy-ref origin/main`**（从受信任主干分支直接读取 `.invar/` 契约来校验当前 PR 代码），并输出结构化 JSON 报告与防伪 SHA-256 `evidenceDigest`：

```yaml
# .github/workflows/invar-ci.yml
name: Invar Architecture & Quality Gate

on:
  pull_request:
    branches: [main]

jobs:
  invar-gate:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with:
          fetch-depth: 0

      - uses: actions/setup-go@v5
        with:
          go-version-file: go.mod

      - name: Validate .invar contracts & conventions
        run: |
          invar policy validate --trusted-policy-ref origin/main
          invar convention lint
          invar pack test

      - name: Surface architectural contract delta
        run: invar arch diff origin/main -o markdown >> "$GITHUB_STEP_SUMMARY"

      - name: Execute tamper-proof T3/CI verification gate
        run: |
          invar verify \
            --profile ci \
            --base origin/main \
            --trusted-policy-ref origin/main \
            -o json > invar-report.json
```

对应 `scripts/make-rules/invar.mk` 统一本地与 CI 入口：

```makefile
.PHONY: invar.check invar.verify invar.diff invar.lint
invar.check:
	invar check --profile fast

invar.verify:
	invar verify --profile task

invar.diff:
	invar arch diff origin/main -o markdown

invar.lint:
	invar policy validate && invar convention lint && invar pack test
```

生成的 `invar-report.json` 中，`digests.evidenceDigest` 将 `status`、`workspaceSnapshot`、`architectureDigest`、`packsDigest`、`policyDigest`、`trustedPolicyRef`、`diagnostics` 与 `verifications` 统一哈希封存，可直接作为发布审批或自动化任务平台的可信验收凭据。

---

## Go 工程高频踩坑 Top 5（Good vs Bad）

以下 5 类缺陷全部已内置进 Invar 的 `go.*` 确定性语义分析器，T2 编辑期即可当场拦截：

| 踩坑点 & 规则 ID | Bad（被 Invar 拦截） | Good（推荐写法） |
| :--- | :--- | :--- |
| **1. `automaxprocs` 子包空导入** (`GO-ASM-001`) | `_ "go.uber.org/automaxprocs/maxprocs"`（子包无 `init()`，容器内 `GOMAXPROCS` 静默失效） | `_ "go.uber.org/automaxprocs"`（在 `cmd/*/main.go` 导入根包） |
| **2. 隐式 `init()` 注册适配器** (`GO-ADP-001`) | 在适配器包里写 `func init() { registry.Register(...) }`，导致死代码与启动顺序不可控 | 在 `cmd/*` 组合根用显式 `map[string]Factory` 装配，并附 `var _ Port = (*Impl)(nil)` 编译期断言 |
| **3. 丢失错误链或返回 typed-nil 接口** (`GO-ERR-001` / `GO-SAFE-001`) | `fmt.Errorf("load: %v", err)` 或 `var p *MyErr; return p`（`err != nil` 永远为真！） | `fmt.Errorf("load: %w", err)`；无错误时显式 `return nil` |
| **4. 结构化日志失衡或泄露明文凭据** (`GO-LOG-001` / `GO-SEC-001`) | `log.Println(...)` 或 `slog.Info("auth", "userId", id, "api_key", rawKey)`（驼峰 key + 明文秘钥） | `slog.Info("auth", "user_id", id, "api_key", redact(rawKey))`（偶数对 + `snake_case` + 脱敏） |
| **5. `Options` 提前启资源或库内 `panic`** (`GO-ASM-002` / `GO-PANIC-001`) | 在 `Options.Validate()` 里 `net.Listen` / 起 goroutine，或在 `internal/` 中 `panic(err)` / `os.Exit(1)` | `Options` 严格零副作用（仅解码与校验）；`internal/` 与 `pkg/` 始终向上返回包装后的 `error` |

---

## 本地验证与门禁闭环

```bash
# 1. 校验三层契约、规范卡与 PatternPack 同构性（零外部基础设施）
invar policy validate
invar convention lint
invar pack test

# 2. 查看仓库完整架构拓扑图（支持 mermaid / json）
invar arch graph --format mermaid

# 3. 执行本地编辑期与交付期闭环验收
invar check --profile fast
invar feature affected --base HEAD
invar verify --profile task -o json

# 4. 模拟 CI 锁定策略与防篡改校验（当且仅当工作区存在 git 基准分支时）
# invar guard --lock-policy --pre-write .invar/architecture.yaml   # 预期返回退出码 1 (INV-POLICY-LOCKED)
# invar verify --profile ci --trusted-policy-ref origin/main -o json
```

---

## 常见失败路径

1. **AI Agent 遇到规则报错后，在代码里加上 `//nolint` 或直接删改 `.invar/architecture.yaml`**
   - **根因**：缺乏逃生舱封堵和策略防篡改锁，导致 Agent “把报错消掉”而不是“把架构修对”。
   - **拦截规则**：`INV-NO-ESCAPE-HATCH`、`INV-POLICY-LOCKED`（`--lock-policy`）以及 CI 侧 `--trusted-policy-ref origin/main`。
   - **修复**：在 IDE PreToolUse Hook 中开启 `invar guard --lock-policy`，CI 中强制使用 `--trusted-policy-ref`；确实需要架构变更时走单独 PR 经 `invar arch diff` 评审合入。

2. **`.invar/exceptions.yaml` 写入临时豁免后，CI 突然报错退出码 `2`（Incomplete）**
   - **根因**：豁免项缺失 `approvedBy`/`reason`/`expiresAt` 字段，或 `expiresAt` 未采用标准 RFC3339 格式（如写成 `2026-12-31` 而非 `2026-12-31T23:59:59Z`）。
   - **拦截规则**：`invar policy validate` 严格 Schema 与时间戳校验。
   - **修复**：按 RFC3339 补全 `expiresAt` 与必填审计字段，或直接清理已到期技术债并删除该豁免条目。

3. **在 `internal/` 下新建了工具目录 `internal/shared/helper`，立刻被写前拦截**
   - **根因**：`requireFullUnitOwnership: true` 要求 `cmd/`、`internal/`、`pkg/` 下 100% 单元显式归属到组件环或 `claimedPaths`，阻止任意蔓延的杂物目录。
   - **拦截规则**：`INV-ARCH-UNCLAIMED`（T1 `invar guard --pre-write`）。
   - **修复**：评估该能力应归属哪个既有组件环（或 `pkg/` 公共契约），若确需新设共享域，先在 `.invar/architecture.yaml` 中明确定义环纯度与依赖边界。

4. **修改自定义 `PatternPack` 模板后，业务开发用 `invar new` 生成的代码过不了 `invar check`**
   - **根因**：模板更新未同步适配 Pack 内声明的 `invariants`，破坏了生成-门禁同构性。
   - **拦截规则**：`invar pack test`。
   - **修复**：将 `invar pack test` 纳入 `.invar/features.yaml` 与 CI 必跑步骤，每次改完模板即时回归验证。

5. **存量项目首次启用 `invar check --profile fast` 爆出数百条历史告警无法落地**
   - **根因**：未建立历史债基线，直接用新标准阻断存量仓库的日常迭代。
   - **拦截规则**：多项 `INV-ARCH-*` / `GO-*` 历史诊断。
   - **修复**：先运行 `invar baseline snapshot` 冻结存量指纹到 `.invar/baseline.json`，实现“旧债逐个偿还、新代码 100% 达标”的平滑迁移。

---

## 本章小结

- **三层规范记忆**（`builtin` → `~/.invar/` → `.invar/`）让团队沉淀的 `ConventionCard`、按需 `Playbook` 与自定义 `PatternPack` 同时服务于工程师与 AI Agent，并通过 `invar convention lint` 和 `invar pack test` 持续自检。
- **T0–T3 本地闭环**覆盖了写前边界（`invar guard`）、编辑期语义/环纯度检查（`invar check`）、定向特性验收（`invar feature affected` + `invar verify`），配合 `invar baseline snapshot` 与带到期时间的 `.invar/exceptions.yaml` 兼顾存量演进与原则底线。
- **CI 防篡改门禁**通过 `invar arch diff`、`--trusted-policy-ref origin/main` 与 SHA-256 `evidenceDigest`，把“架构不腐化”从主观 Code Review 升级为可审计的确定性工程基础设施。

[返回：Invar 实战用户指南总览](README.md)
