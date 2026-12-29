# Invar：面向 Coding Agent 的确定性架构不变量与代码治理引擎

> **Code evolves. Architecture holds.**  
> 代码高频演进，架构边界恒定。

**文档版本**：v1.0 Design Baseline | **更新日期**：2026-11-24 | **状态**：架构设计定稿（经 `/grill-me` 全场景对齐）

---

## 1. 核心理念、思想溯源与定位

在 Coding Agent（Claude Code、Codex、Cursor、OpenCode，以及自主 Agent 平台 Nora）能够高频生成海量业务代码的时代，软件工程的核心瓶颈已不再是“写代码的速度”，而是**“如何在代码极速演进时，防止系统架构腐化为不可维护的 Slop”**。

**Invar**（取自 *Invariant* 架构不变量，亦指热膨胀系数近乎为零的殷钢合金）是一个**独立的、CLI 优先、语言无关内核、与具体大模型和 Agent Harness 解耦的确定性架构守护、范式生成与行为验证引擎**。

### 1.1 思想溯源：Grok Bot（Lauren Tan）工程实践的六大核心洞察

SpaceX / xAI Grok Bot 首席工程师 Lauren Tan（`@poteto`）在《All Code Is Slop (Except Mine)》中总结了支撑团队每月交付数千个 AI 生成 PR 且保持极低回滚率的实战经验，构成了 Invar 的设计基石：

1. **现有代码库才是 Agent 真正的“长期记忆”（Software Garden as Memory）**：大模型对仓库既有代码的模仿权重远高于 `AGENTS.md`。留存一处脏捷径就会被后续 Agent 当成“项目惯例”指数级复制；治理的核心是用硬约束修剪代码库本身。
2. **用框架结构与依赖图硬墙替代文字警告（如 *Dune* 框架）**：每次人工纠正过的架构错误，都必须转化为编译错误、依赖图阻断或范式契约，绝不退化为往 Markdown 里加一行软提示。
3. **封死“逃生舱”（Zero Escape Hatches）**：Agent 极擅长写一句注释或 `// nolint` 为破坏架构找借口。因此 **Invar 绝不提供源码行内 `// invar:ignore` 豁免语法**，并严格拦截未授权的 `//nolint`、`@ts-ignore`、`# type: ignore`。
4. **报错信息即“根因修复说明书”**：每条报错必须直接指明违反了哪条拓扑边或范式契约，并给出推荐替代的合法 Port / API。
5. **功能地图 + 可复用驱动器（Feature Map & Reusable Drivers）**：通过结构化功能地图与可复用验证工具，让 Agent 精确知道改完某段代码后该跑哪个工具验证真实端到端行为，告别盲猜与单测幻觉。
6. **审查“验证证据”而非逐行盯语法 Diff（倒置信任金字塔）**：人类与上层审查者聚焦核阅**架构增量摘要（`arch diff`）与验证证据包（`evidenceDigest`）**，而非淹没在几千行样板代码里。

### 1.2 倒置信任金字塔：五层工程治理优先级

| 优先级 | 治理层级 | 工程手段 | 可证明边界 |
|---|---|---|---|
| **L1** | **结构消解与同源骨架** | `internal/` 可见性、窄 Port 接口、`invar new` 范式包模板骨架生成 | 从起点消除非法路径与目录幻觉 |
| **L2** | **确定性架构与静态不变量** | 100% 包归属、组合根可达性、白名单纯净度、新依赖必报备、双模范式契约 | 确定性阻断跨层污染、死代码与缝合怪设计 |
| **L3** | **功能地图与分级行为验证** | 两级变速 Codegen 零漂移门禁 + `FeatureMap` 驱动受影响测试/E2E/状态机验证 | 证明生成物同步且真实运行行为未退化 |
| **L4** | **渐进式范式卡与根因诊断** | 事前提供 `PatternPack` 选型卡片，事后输出带正反范式的精准修复指引 | 最小化上下文消耗、降低 Agent 自愈轮次 |
| **L5** | **架构 Diff 与证据审查** | 基于 `invar arch diff` 审批合法架构扩容、签发强制到期豁免、核阅验证证据 | 人类牢牢掌控系统边界与业务建模方向 |

---

## 2. 参考本地 `harness` 子系统架构，独立纯净自研（解耦外部重型依赖）

Invar 在工程实现上遵循**“架构模式借鉴，代码独立纯净自研”**的原则：充分吸收本地 `harness` CLI 已验证成熟的模块划分与 AI IDE 协同设计（不必从零摸索 CLI/MCP/IDE 组织形态），但**不基于 `harness create` 或 `osbuilder` 模板生成代码，也不耦合 `onexstack`、`k8s.io/kubectl` 或 `LiangNing7/goutils`**。

### 2.1 为什么保持极简独立依赖（不耦合 `goutils` / `onexstack`）？

经核查，`onexstack` 与 `LiangNing7/goutils` 均属于面向业务微服务的聚合型单 Module 库（其 `go.mod` 包含 Gin、Kratos、GORM、Casbin、Etcd、Consul、Kafka、Mongo、Redis 及特定版本锁定的 `client-go` / `x/tools`）。若将其引入作为治理底座的 `invar`：
1. 会污染 `invar` 的模块依赖图并锁死关键分析库（如 `golang.org/x/tools`）版本；
2. 会拖慢容器镜像构建并阻碍外部团队或非微服务项目无负担接入 `pkg/engine`。

因此，`invar` 全仓直接外部依赖严格收敛在 **7 个纯工具链核心包**以内：`spf13/cobra`、`golang.org/x/tools`、`golang.org/x/mod`、`golang.org/x/sync`、`gopkg.in/yaml.v3`、`bmatcuk/doublestar/v4`、`mark3labs/mcp-go`（HTTP 传输与版本信息等均直接使用 Go 标准库 `net/http`、`embed`、`io/fs` 自包含实现）。

### 2.2 对标 `harness` 的六大子系统与范式借鉴升维矩阵

| 参考的 `harness` 子系统设计 | 借鉴的核心架构思想（无需从零摸索） | `invar` 的独立自研实现与核心升维 |
|---|---|---|
| **1. 命令树与外部插件机制**<br/>（参考 `harness/cmd`） | 分组命令自注册（`Register(Group, Constructor)`）、`Complete/Validate/Run` 三段式、`IOStreams` 读写流注入，以及 `$PATH` 下 `<bin>-<subcmd>` 外部插件发现 | 用 ~150 行零依赖 Go 代码自研实现（不引重型 `kubectl` 包）：利用 `exec.LookPath("invar-lang-" + lang)` 原生承载跨语言扩展插件，严格落地门禁退出码（`0/1/2/3`） |
| **2. 多传输层 MCP 与工具注册表**<br/>（参考 `harness/mcp` + `mcpauth`） | `Namespace_Name` 字典序并发安全工具注册表（保证 LLM 工具列表缓存稳定）+ 单二进制同时支持 `stdio` / `sse` / `streamable-http` + Bearer Token 鉴权中间件 | 基于标准库 `net/http` + `mark3labs/mcp-go` 干净实现，零 Web/ORM 依赖，聚焦暴露 8 个高信噪比架构治理工具 |
| **3. 多 IDE 无损配置注入器**<br/>（参考 `harness/cmd/ide`） | 多端适配（`claude`/`codex`/`opencode`/`crush`/`cursor`）、`.mcp.json` 无损键值合并、Slash Commands、路由 Skill、`CLAUDE.md`/`AGENTS.md`/`.mdc` HTML 锚点块、`--global`/`--dry-run`/`--force` | 独立实现该幂等合并引擎，并在软引导之上**新增第 6 类核心资产：全生命周期强制拦截 Hooks**（`PreToolUse` 写盘前预拦、`PostToolUse` 单步秒查、`Stop` 合龙验证，以及 Git `pre-commit`/`pre-push`） |
| **4. 分级卡片与检查器双层架构**<br/>（参考 `harness/convention/{card,check}`） | `card` 按 `Mandatory / Recommended / Reference` 三级合并加载内置与本地自定义卡片按需披露；`check` 对带机检定义的条目执行确定性扫描 | 保留三级卡片与单文件轻量 `text/regexp/ast` 检查器设计，在此架构上**核心扩建跨语言 `ProjectGraph IR` 图求值器、`go/packages+types` 语义检查器与两级变速 Verifier**，默认翻转为 **Fail-Closed** |
| **5. 抽象文件系统与模板渲染管线**<br/>（参考 `harness/file` + `tpl`） | 通过抽象文件系统封装 `FileManager`（统一防覆盖、`--force`、变更轨迹输出）与内嵌模板渲染 | 基于 Go 标准库 `embed.FS` + 自定义轻量读写 `FS` 接口（含内存沙箱实现）自研：同时驱动 `invar init`、`invar new <pack>`、`--dry-run` 以及 `invar pack test` 的内存态“模板渲染 → 规则自检” |
| **6. 两阶段“基建生成 + 窄槽位填空”范式**<br/>（参考 `harness create` 实测解剖，详见 [harness-scaffold-anatomy.md](harness-scaffold-anatomy.md)） | 一阶立仓生成底盘 + `PROJECT` 状态，二阶增量（`api`/`crd`/`controller`/`mcp`/`cmd`/`job`）吐出全套分层骨架并接线，LLM 仅填极窄 `// TODO` 槽位 | 将该范式升级为 **Slot-Based Architecture（90% 确定性基建锁死 + 10% 受控槽位填空）**：`invar new` 显式向 Agent 返回 `fillSlots` 填空清单，同时用 `invar check` 在 Day-2~N 永久锁死外围基建（`Protected Plumbing`），真正落实 **“Code evolves [in slots]. Architecture holds [in plumbing].”** |

### 2.3 `harness` 代码规范 Skills 的审计结论与“三层融入法”

对本地 `harness` 全部 **47 个 `convention` 子命令（共约 160 条细则）及 IDE Skills（`harness-conventions.md`、`onex-review.md`、`onex-commit.md`）** 逐一盘点后发现：其中 9 个主题为空白占位，部分强绑定 OneX 内部私有库，且 **98% 的条目纯靠文字叮嘱，仅有 3 条（`error-wrap`、`no-panic`、`no-log-stdlib`）真正实现了 AST 检查**，同时在 MCP 中注册了 47 个独立工具造成上下文膨胀。

Invar 不丢弃这些宝贵的编码经验，而是通过**“去私有化提纯 + 机检硬化 + 触发式按需路由”**三步将其无缝融入倒置信任金字塔：

1. **第一层：能机检的全部“硬化”下沉至 L2（Soft Skill → Hard Check）**  
   将 `harness` 原本仅写在 Markdown 文字里、但完全具备确定性判定条件的规则直接升级为 `invar check` 内置语义检查器：
   - `error-return`：`fmt.Errorf` 强制 `%w` 包装错误链、非入口包严禁 `panic`；
   - `logging` / `slog` / `klog`：业务与控制面代码禁调标准库 `log.Print/Fatal` 与裸 `fmt.Println`，拦截日志键名直接打印敏感凭据；
   - `context`：`context.Context` 必须作为首参传递，严禁存入结构体字段；
   - `safety` & `security`：拦截返回带类型 `nil` 指针导致的非空接口陷阱（Typed-Nil Interface Trap）、禁在安全/ID 路径使用 `math/rand`、拦截硬编码密钥与 `.env`/`.pem` 入库。
2. **第二层：真正的语义设计智慧提纯为 L4 `ConventionCard`（按路径/依赖自动触发，收敛为 1 个 MCP 工具）**  
   对于确实无法靠静态语法判定的编码修养（如 `structs-interfaces` 消费方定义窄接口、`concurrency` 何时同步何时并发、`database` 事务边界、`testing` 表驱动用例设计、`refactoring` 安全重构步骤、`commit` 提交规范）：
   - **去私有化**：剔除 `onexstack-reuse`、空白占位卡等私有噪音，提炼为中立、跨语言分目录组织的通用精品卡片集（`conventions/common/*`、`conventions/go/*`，支持 `~/.invar/conventions/` 与 `.invar/conventions/` 扩展）；
   - **拒绝 MCP 工具爆炸**：不再注册几十个 `convention_*` 工具，而是收敛为 **单一 `invar_convention(topic)` 工具**；
   - **路径与依赖智能挂载（Smart Triggering）**：每张规范卡声明触发条件（如检测到包引入 `pgx`/`gorm` 自动提示关联 `go/database` 卡，修改 `*_test.go` 自动提示 `go/testing` 卡），在 Agent 调用 `invar_arch_map` 时顺带精准推送相关的 2～3 张卡片；
   - **保留并升级 IDE Skills 与工作流命令**：`invar ide init` 生成 `invar-conventions` 路由 Skill，以及**“先跑确定性 `invar check` 硬门禁，再按关联卡片做语义自审”**的 `/invar-review` 与 `/invar-commit` 斜杠命令。
3. **第三层：统一卡片内的“软规范 → 硬规则”原地演进通道**  
   沿用 `harness`“同一规则条目既含人类说明又可挂 `check:` 机检算子”的数据模型：新总结的工程教训第一天只需花 1 分钟写成一条 `Mandatory` 文字规则卡投入使用；一旦发现 Agent 仍有违犯，直接在该条目下补一行 `check:` 绑定分析器，原地晋升为 L2 硬门禁。

```mermaid
flowchart LR
    subgraph Ref["借鉴自 harness 的六大成熟架构与范式（独立极简重写，零包袱）"]
        B1["分组 CLI 注册表 + $PATH 插件发现 (invar-lang-*)"]
        B2["多传输层 MCP (stdio/sse/http) + 字典序工具注册表"]
        B3["多 IDE 无损配置合并 (.mcp.json + Skill + HTML 锚点)"]
        B4["抽象 FS 文件管理器 (支持内存态 dry-run) + embed 模板管线"]
        B5["分级规则卡片 (card) + 可扩展检查器调度框架 (check)"]
        B6["两阶段基建骨架 + 窄槽位填空 (90% Plumbing / 10% Slot)"]
    end

    subgraph CoreNew["Invar 独有的确定性硬约束内核"]
        N1["pkg/ir 语言无关架构图 + Go/Manifest 驱动"]
        N2["100% 包归属 + 组合根可达性 + go.mod 依赖报备 + arch diff"]
        N3["Slot-Based PatternPack (fillSlots 清单 + Protected Plumbing 锁死)"]
        N4["两级变速 Verifier + FeatureMap + 强制 Lifecycle Hooks"]
    end

    B1 --> N1
    B2 & B3 --> N4
    B4 & B6 --> N3
    B5 --> N2
```

---

## 3. 总体架构：语言无关 IR 内核 + 八大硬核治理机制

### 工程知识与能力矩阵

扩展按职责分层。通用知识层用规范卡、指南、Reference 与 Demo 保存原则和适用证据。范式层按 PatternPack 的选择条件、模板和接线契约生成、装配。适配层将具体语言、框架或运行时转成可用的图、文件或调用约定。验证层只报告当前范围内实际运行的分析器、测试和证据，每个必需项都需可复查。

| 范围 | 讲解 | 检索 | 生成 | 静态检查 | 运行验证 |
| --- | --- | --- | --- | --- | --- |
| 通用知识 | 原则、边界、失效场景 | 卡片、指南、证据索引 | 需另有 Pack | 仅资产契约可 lint | 读取时不运行 |
| Go | 装配、错误处理等 | Go 卡片与 Pack | 已声明变体 | `golang` 通过包、类型信息及 Go 语义分析器 | 按 profile、工具链和实际日志核对构建与测试 |
| Kubernetes、Protobuf | 控制器及模式约束 | 相关卡片与 Pack | 已有 Go/Kubernetes、RPC 范式 | `manifest` 处理 YAML/RBAC 和 proto 契约，Go API 语义由 Go 驱动负责 | 代码生成工具、集群及黑盒测试须单独具备 |
| HTML/CSS/JavaScript 试点 | 拖动与松手 | `common/release-motion` | 无前端 Pack | 无 JS 分析器 | 单独执行 Node 示例测试。浏览器及主观体验另记 |
| 其他语言、TypeScript、React、Vue | 按实际知识 | 可按技术栈登记 | 未交付专用 Pack | 无内置分析器 | 未提供专用验证器 |

`external` 通过 `invar-driver/v1alpha1` 的 `build_graph` 子进程协议抽取图。需另行安装实现，显式 `command` 优先。图可用于通用依赖检查，当前协议不提供语言语义检查。若项目要求特定语义规则，缺少驱动或实现会得到 `INCOMPLETE`。检查失败仍可通过 `convention` 查询知识。知识条目中的历史结果不得用于推断当前项目通过。

接入新栈先提供真实消费场景、适用版本和离线正反例。需要生成时给出模板、填充点、接线与回退方案。需要构图时证明路径、依赖、增量范围及协议兼容。需要语义分析时接入执行接口、分析器登记和缺失检测，分别验证正常、错误和无工具场景。运行验证应可复跑且记录环境与修订。保留旧 Go 样例，失败时隔离新资产并复验兼容性。

### 3.1 语言无关内核与可插拔语言驱动

为支撑未来无缝扩展至 TypeScript、Python、Rust 及跨语言 Schema 产物，Invar 在**契约求值内核**与**语言前端**之间定义标准化的 **`ProjectGraph IR`**（`Unit` 模块单元、`DependencyEdge` 依赖边、`Symbol` 类型/函数/标签、`Artifact` 伴生与生成产物）：

```mermaid
flowchart TD
    subgraph Contracts["固定契约入口（<repo>/.invar/ + ~/.invar/packs/）"]
        Cfg["config.yaml"]
        Arch["architecture.yaml<br/>100% 包归属 · 依赖报备 · 六边形 · 范式绑定"]
        Packs["PatternPacks<br/>card.md + pack.yaml + templates/ + testdata/"]
        Feat["features.yaml<br/>路径 -> 功能 -> 验证驱动"]
        Pol["policies/*.yaml & exceptions.yaml"]
    end

    subgraph Core["Invar 语言无关治理内核（Pure Go, CGO_ENABLED=0）"]
        Scaf["Pack Template Scaffolder<br/>(invar new 同源骨架生成)"]
        Comp["Contract Compiler & Arch Differ<br/>(拓扑展开 · 策略锁 · invar arch diff)"]
        IR["Universal Architecture IR<br/>(Units · Edges · Symbols · Artifacts)"]
        Eval["Deterministic Graph & Archetype Evaluator<br/>(分层 · 白名单纯净度 · 可达性防孤岛 · 禁逃生舱)"]
        Verify["Two-Speed Verifier & Feature Runner<br/>(fast 静态秒查 / task & ci codegen+测试+驱动)"]
        Rep["Evidence & Card Reporter<br/>(Text / JSON / SARIF / evidenceDigest)"]
    end

    subgraph Drivers["可插拔语言与产物驱动层"]
        GoDrv["内置 Go Driver<br/>(go/packages + go/types + go.mod)"]
        SchemaDrv["内置 Manifest/Schema Driver<br/>(K8s YAML / CRD / Proto)"]
        ExtDrv["外部语言子进程协议 (invar-lang-*)<br/>按需接入构图实现"]
    end

    Packs --> Scaf
    Contracts --> Comp
    GoDrv & SchemaDrv & ExtDrv --> IR
    Comp & IR --> Eval
    Comp & Feat --> Verify
    Eval & Verify --> Rep
```

### 3.2 经 `/grill-me` 敲定的八大硬核约束机制

1. **统一固定 `.invar/` 目录契约**  
   所有受治理仓库统一采用根目录 `.invar/`（不再做单/多文件二义性兼容），消除 Agent、Hook 与 CI 的路径猜测成本。
2. **Slot-Based `PatternPack` 同源轻脚手架与“基建锁死—槽位演进”闭环（`invar new <pack>`）**  
   - 吸收自 `harness create` 的核心洞见（完整六大原型实测剖析见 [harness-scaffold-anatomy.md](harness-scaffold-anatomy.md)）：大模型写代码之所以容易腐化，是因为让它每次从头手写跨层基建；如果先把 **90% 固定基建（Plumbing）** 确定性生成并锁死，只把 **10% 业务域逻辑（`Editable Slots`）** 交给大模型填空，就能把 *"Code evolves. Architecture holds."* 落到每一行代码上——**业务代码在 `Editable Slots`（领域类型、校验规则、`biz` / `Reconcile` / `Strategy` 逻辑）自由演进，外围架构在 `Protected Plumbing`（组合根注入、传输与存储接线、注册表、六边形环边界）恒定不动**；
   - 每个 `PatternPack` 同时包含 `card.md`（选型卡）、`pack.yaml`（硬规则 + `editableSlots`/`protectedPlumbing`/`wiringContract` 角色声明）、可选 `templates/`（新文件参数化骨架）与 `testdata/`；
   - `invar pack test` 在合成项目复验内置范式，离线限制与外部 provider 的校验范围见[用户指南](guide/11-governance-and-conventions.md)。
   - `invar new`（及 MCP 工具 `invar_new`）只确定性生成新文件并返回结构化 **`fillSlots` 清单**（精确告知 Agent 只需编辑哪 2～3 个文件/函数，以及需要完成哪几处注册接线），不脆弱地硬改已有源码；已有入口文件的组装注册交给 Agent 完成，并由第 4 条 `INV-ARCH-ORPHAN` 图可达性兜底验收。
3. **100% 包归属铁律（`INV-ARCH-UNCLAIMED`）**  
   `cmd/*`、`internal/*`、`pkg/*` 下的每一个子系统目录都必须在 `architecture.yaml` 中被显式认领（绑定组件角色或范式包）。任何未被契约认领的“野目录/法外之地”直接触发 `error` 阻断，倒逼**“先定义架构，再写业务代码”**。
4. **组合根图可达性防漏接（`INV-ARCH-ORPHAN` / Graph Reachability）**  
   在统一 IR 依赖图上强制校验：新建的 Adapter、Provider、Controller 或 API 资源包必须从对应的组合根（`cmd/<binary>`）或注册表可达；若 Agent 写完子包且单测全绿，但**忘了注册进主程序导致沦为死代码**，`fast` 检查在百毫秒内直接报孤岛包错误拦截。
5. **核心层白名单纯净度 + 新增外部依赖强制归属报备（`INV-ARCH-UNDECLARED-DEP`）**  
   - `domain` 与 `application` 层采用严格**白名单纯净度**（仅允许标准库与显式声明的基础库），任何新 `go get` 的第三方库在第 0 秒就天然无法进入核心层；
   - `go.mod`（及其他语言的依赖清单）每新增一个直接依赖，必须在 `architecture.yaml` 的 `externalDependencies` 中显式声明其类别（全局基础库 vs 圈定在指定 Adapter/Store 目录），杜绝隐式依赖腐化。
6. **Antrea 风格双模 K8s API 分治**  
   参考 CNCF Karmada 与 Antrea 最佳实践：统一保留 `pkg/apis/<group>/` 根目录以兼容 K8s `code-generator`，实行 **Group 级 100% 强制认领 + Group 内绝对纯洁（严禁同组混装）+ 域名后缀强隔离**——例如自定义控制面 APIServer 资源组强制使用 `*.nora.io`（绑定 `k8s/apiserver-group`），而底层原生 K8s CRD 资源组强制使用 `*.k8s.nora.io`（绑定 `k8s/native-crd-group`）。
7. **两级变速 Codegen 零漂移门禁**  
   - `fast` 模式（编辑后秒级反馈）：仅静态秒查伴生文件是否存在、Struct Tag 与 `+groupName` / `+kubebuilder` 注解是否合规，绝不卡顿开发节奏；
   - `task`（任务提交前）与 `ci` 模式：强制执行受控的 `verify-codegen` / CRD Manifest 零漂移核验。
8. **策略锁与 `invar arch diff` 架构增量审批制**  
   - 日常缺陷修复与功能迭代默认锁死 `.invar/`（工作区擅改契约即阻断，CI 通过 `--trusted-policy-ref origin/main` 防篡改）；
   - 当任务确需新建组件或引入新外部 SDK 时，允许同 PR 提交 `.invar/` 变更，由 `invar arch diff origin/main` 自动生成几行高信噪比的**架构拓扑增量摘要**（新增了哪个组件、新引入了哪个 SDK 圈定在哪一层、有无新增例外），交由人类 `CODEOWNERS`（或飞书审批卡）一眼拍板。

---

## 4. CLI 命令体系、退出码与精简 MCP 协议

### 4.1 CLI 命令全景

```bash
# 1. 初始化、契约校验与架构增量审阅
invar init [--preset hexagonal-go]          # 初始化标准 .invar/ 目录结构
invar policy validate                       # 校验配置、100% 归属设定、PatternPack 参数与过期例外
invar arch graph [--format mermaid|json]    # 导出声明拓扑与实际依赖对比图
invar arch diff [base-ref]                  # 输出人类一眼可读的架构契约变更摘要 (组件/SDK/范式/例外增减)

# 2. 范式包管理与同源骨架创建 (PatternPack & Scaffolding)
invar pack list                             # 列出内置、全局 (~/.invar/packs) 与项目 (.invar/packs) 范式包
invar pack explain <pack>                   # 查看 1 页选型判据卡与标准文件清单
invar pack init <name> / pack test <path>   # 沉淀新发现的好设计并执行“模板渲染 -> 规则自检”同源测试
invar new <pack> [-p key=val ...]           # 按范式包确定性生成新文件骨架（不碰已有注册文件）

# 3. 规则卡片与功能地图查询
invar rules list / explain <RULE_ID>        # 查看生效规则与根因修复指南
invar feature affected [--scope diff]       # 查看当前代码修改波及的业务功能与验证驱动命令

# 4. 确定性门禁与分级行为验证 (Fail-Closed: 0=PASS, 1=FAIL, 2=INCOMPLETE, 3=TIMEOUT)
invar guard --pre-write <path>             # [T1] 写盘前零编译极速预检 (<10ms)：拦野目录、禁建文件与受保护基建篡改
invar check --profile edit --file <path>    # [T2] 单文件落盘后单包增量秒查 (<200ms)：仅查单步即错类不变量
invar check [--profile fast] [--scope diff] [--lock-policy] [-o text|json|sarif]
invar verify --profile task                 # [T3] 静态不变量(含可达性/伴生文件) + verify-codegen + 受影响测试 + Feature 驱动
invar verify --profile ci --trusted-policy-ref origin/main -o json

# 5. AI IDE 强制闭环、MCP 与自演化
invar ide init [--ide claude|codex|cursor|opencode|all] [--hooks] [--dry-run]  # 注入 PreToolUse / PostToolUse / Stop 与 Git Hooks
invar mcp [--transport stdio|streamable-http] [--workdir .]
invar baseline snapshot
invar evolve import / replay
```

### 4.2 精简高信噪比 MCP 工具集（`invar mcp`）

| MCP Tool 名称 | 调用时机与核心用途 |
|---|---|
| `invar_arch_map` | 动工前读取目标仓库/子目录的分层拓扑、允许依赖白名单、绑定的范式及**按路径/依赖自动触发的编码规范卡索引** |
| `invar_convention` | 按需读取提纯后的编码规范卡（`overview` 或 `go/concurrency`、`go/error-handling` 等，1 个工具替代 `harness` 的 47 个工具） |
| `invar_pattern_explain` | 新建资源/模块前查阅指定 `PatternPack`（如 `k8s/apiserver-group` vs `k8s/native-crd-group`）选型卡 |
| `invar_new` | 受控调用 `invar new <pack>` 在工作区内确定性生成合规新文件骨架 |
| `invar_feature_map` | 查询当前改动波及的功能特性及对应的验证驱动命令 |
| `invar_rules_explain` | 命中违规时按 `ruleId` 拉取详细根因修复范式 |
| `invar_check` | 触发毫秒/秒级 `fast` 全图检查（含包归属、依赖报备、可达性与六边形隔离） |
| `invar_verify` | 任务结束前执行 `task` 级完整验证（含 Codegen 漂移检查与关联测试），产出 `evidenceDigest` |
| `invar_arch_diff` | 当任务涉及合法架构扩容时，生成结构化架构变更摘要供提交审批 |

### 4.3 `T0 → T1 → T2 → T3` 四段式实时介入闭环（写中纠偏，拒绝写完返工）

如果等到 Agent 写完十几个文件、数百行代码后再全量报错要求推倒重写，不仅浪费海量 Token，还极易在“打补丁式重写”中引入次生腐化。Invar 通过 **四段式全程介入 + 规则阶段分级调度**，把错误消灭在动笔前和第 1 个文件落盘的那一轮工具调用内：

```mermaid
flowchart LR
    T0["T0 · 动笔前立轨<br/>invar_arch_map + invar_new<br/>铺好 90% 基建 + 给精确 fillSlots"]
    T1["T1 · 写盘前预拦截 (<10ms)<br/>PreToolUse Hook<br/>invar guard --pre-write <path>"]
    T2["T2 · 单文件落盘微纠偏 (<200ms)<br/>PostToolUse Hook<br/>invar check --profile edit --file <path>"]
    T3["T3 · 收尾完整性合龙<br/>Stop Hook / verify --profile task<br/>查图可达性 + 伴生齐全 + Codegen + 测试"]

    T0 --> T1 --> T2 --> T3
```

1. **`T0` 动笔前立轨**：Agent 编辑目标目录前调用 `invar_arch_map` 获取白名单 Port 与自动触发的 `ConventionCard`；新建模块时优先调用 `invar_new` 确定性铺好 90% 外围基建并拿到精确的 `fillSlots` 填空坐标。
2. **`T1` 落盘前预拦截（`PreToolUse` Hook，`<10ms` 零编译开销）**：在 Claude Code / Codex / `na-runner` 真正把文件写入磁盘前触发 `invar guard --pre-write <path>`，基于 `.invar/` 契约直接拦截：
   - 往未认领目录新建文件（`INV-ARCH-UNCLAIMED`）—— 不等写完一整套代码才喊停；
   - 在错配的 K8s 范式下建错文件（如在 `k8s/native-crd-group` 下新建无版本内部 Hub `*_types.go`）；
   - 擅改受保护基建（`Protected Plumbing`）或在 `--lock-policy` 模式下私改 `.invar/**`。
3. **`T2` 单文件落盘微纠偏（`PostToolUse` Hook，`<200ms`）**：单文件写入后立即触发 `invar check --profile edit --file <path>`，仅对目标文件所属的单一 Go 包做增量解析，将“单步即错类”错误拦截在第 1 个文件的那几行改动里；同时因 Go 语义分析器兼容标准 `go/analysis`，可在 Cursor / VS Code / Antigravity 中同步对接 LSP 实时标红。
4. **`T3` 收尾完整性合龙（`Stop` Hook / `invar verify --profile task`）**：仅在 Agent 准备交卷时统一核验跨文件整体完成度（如新包是否已从组合根可达、伴生文件是否配齐、`verify-codegen` 是否零漂移、`FeatureMap` 关联测试是否通过）。

#### 关键防误拦机制：单步即错（Per-Edit）vs 完工合龙（Completion）

为防止 Agent 在多步编码中间态（刚写完 Adapter 第 1 个文件、正准备去 `cmd/` 注册）遭到无谓打断，Invar 严格按介入阶段调度不同类别的不变量：

| 介入阶段 | 调度方式 | 强制拦截的不变量类别 | 工程理由 |
|---|---|---|---|
| **写前 `T1` + 单步 `T2`**<br/>（即时阻断） | `PreToolUse` (`guard --pre-write`) + `PostToolUse` (`--profile edit`) | **单步即错类（Per-Edit）**：未认领目录、范式禁建文件、跨层非法 `import`、核心层白名单越界、未报备外部依赖、非法 Struct Tag、裸 `panic`、`%w` 错误链、行内逃生舱 | 写下第 1 行即错；当场修正仅需改 1～3 行，放过则必然传染后续所有文件 |
| **收尾 `T3`**<br/>（交卷验收） | `Stop` Hook / `invar verify --profile task` | **完工合龙类（Completion）**：组合根图可达性（`INV-ARCH-ORPHAN`）、伴生文件齐全性（`archetype.companion-files`）、`codegen.verify` 零漂移、关联构建与单测 | 多文件协同本就有先后顺序，在任务收尾统一合龙既保证零漏网又零误扰 |

---

## 5. Nora × Invar 双场景全景设计（从“锻造 Nora”到“Nora 驱动 Invar”）

Invar 与 Nora 的结合横跨两个截然不同但前后相承的阶段（详细落地清单见 [nora-two-scenarios.md](dogfooding-nora.md)）：

### 5.1 场景一（当下）：Nora 作为“被治理的目标项目”——用 Invar 打磨完善 Nora 自身

在当前研发 Nora 的阶段，你与本地 Coding Agent（Claude Code / Codex / Cursor）是开发者，`../nora` 是受 `.invar/` 保护的目标代码库：
- **消除样板并补齐盲区**：用一份 `nora/.invar/architecture.yaml` 接管原有的 4 份手写 `architecture_test.go`，并将 `apiserver`、`controller`、`team`、`gateway` 全部纳入 **100% 包归属铁律**；
- **锁死双平面与双模 API**：强制 `*.nora.io` 走 `k8s/apiserver-group`，预置 `*.k8s.nora.io` 走 `k8s/native-crd-group`，且 `na-runner` 零控制面 A 依赖；
- **提速 Nora 新功能开发**：通过 `nora/.invar/packs/` 定制渠道适配器、Runtime Adapter、控制面资源骨架，`invar new` 秒建新包，`INV-ARCH-ORPHAN` 确保绝不漏注册进 `cmd/na-*`。

### 5.2 场景二（成型后）：Nora 本身作为“自主 Coding Agent 平台”——内置 Invar 交付任意业务需求

当 Nora 建设完毕投入使用后，**Nora 自身就是接收人类需求去写代码的自主多 Agent 系统**（飞书 `na-channel` → `na-apiserver` → `na-team` Leader/Worker → `na-runner` Pod）。此时当用户向 Nora 提需求开发任意目标仓库 `repo-X` 时，Invar 作为 **Nora 运行时内置的架构免疫与质量验证器官** 工作：

```mermaid
sequenceDiagram
    autonumber
    participant U as 人类用户 (飞书卡片 / API)
    participant CH as na-channel
    participant TM as na-team (Leader Agent)
    participant RN as na-runner Pod (Worker + /usr/local/bin/invar)
    participant Repo as 目标业务仓库 repo-X (Git Worktree)

    U->>CH: 提研发需求（如“给订单系统新增微信支付渠道”或“新建后台服务”）
    CH->>TM: 创建 TeamTask (pending)
    alt repo-X 尚无 .invar/ (新项目或首次接入)
        TM->>RN: 先派发架构立项任务：invar init + 选定 PatternPack 生成初始 .invar/
        RN-->>U: 输出初始架构拓扑图，经飞书卡片确认立项基准
    end
    TM->>RN: 派发编码 Assignment (锁定基准契约 CommitSHA)
    RN->>Repo: Worker 调 invar_arch_map / invar_new 生成骨架并编写业务代码
    loop Worker 内部自愈闭环 (最多 3 轮，不打扰用户)
        RN->>RN: Turn 结束前自动跑 invar check --profile fast
        RN->>Repo: 若触发越界/漏接线/未报备依赖，按根因卡自动修复
    end
    opt 需求确需扩容架构 (如新增 SDK 或新子系统，触发 POLICY_MODIFIED)
        RN->>RN: 生成 invar arch diff 摘要
        RN-->>CH: 挂起 InteractionReference，推送 5 行架构增量至飞书三按钮审批卡
        U->>CH: 点击“批准架构变更”
        CH-->>RN: 恢复执行并授权新契约摘要
    end
    RN->>RN: 强制执行 invar verify --profile task (含 codegen 与 FeatureMap 验证)
    RN-->>TM: 提交 Submission (携带 CommitSHA + VerificationDigest)
    TM->>TM: Leader 独立复验 VerificationDigest 与架构证据，审阅业务语义
    TM-->>CH: TeamTask Completed (附上 FinalReport + 验证证据摘要)
```

---

## 6. 仓库目录结构（参考 `harness` 子系统分层，100% 纯净自研实现）

代码库目录设计吸收 `harness` 清晰的子系统边界（`cmd`、`convention/{card,check}`、`ide`、`mcp`、`file`、`tpl`），但完全独立编写，不依赖任何脚手架生成冗余包或业务微服务库：

```text
invar/
├── cmd/
│   └── invar/
│       └── main.go                  # 极简入口
├── pkg/
│   ├── ir/                          # 语言无关架构中间表示 (ProjectGraph, Unit, Edge, Symbol, Artifact)
│   ├── engine/                      # 可嵌入只读治理与对比引擎 API (零重型依赖)
│   └── report/                      # 结构化 Report、ArchDiff 与 EvidenceDigest 协议 (纯标准库)
├── internal/
│   └── invar/
│       ├── cmd/                     # [参考 harness/cmd] 根命令、$PATH 插件发现 (invar-*)、all 注册与分组子命令
│       │   ├── util/                # Group Registry, IOStreams, Complete/Validate/Run 辅助与退出码映射
│       │   ├── init/                # invar init (.invar/ 初始化)
│       │   ├── new/                 # invar new <pack> 参数化新文件骨架生成
│       │   ├── convention/          # 架构与编码卡片按需查询 (overview / <topic>)
│       │   ├── pack/                # invar pack (list / explain / init / test)
│       │   ├── arch/                # invar arch (graph / diff)
│       │   ├── feature/             # invar feature (list / affected)
│       │   ├── check/               # invar check (edit/fast 确定性静态门禁)
│       │   ├── guard/               # invar guard --pre-write (T1 落盘前零编译极速预检)
│       │   ├── verify/              # invar verify (T3 task/ci/release 两级变速验证门禁)
│       │   ├── ide/                 # [参考 harness/ide 并增强] 无损写 .mcp.json + Skill + 锚点 + 强制 Hooks
│       │   ├── mcp/                 # 启动 stdio / sse / streamable-http MCP 服务
│       │   ├── completion/          # Shell 自动补全
│       │   └── version/             # 自包含 ldflags 版本信息输出 (零外部耦合)
│       ├── convention/              # [参考 harness/convention/{card,check} 架构并升维]
│       │   ├── card/                # 内置 embed.FS + ~/.invar/packs + .invar/ 三级卡片合并加载与渲染
│       │   └── check/               # 轻量 text/regexp/ast + 核心 graph / archetype / gosemantic 检查器
│       ├── compiler/                # .invar/ 契约编译、100% 包归属、go.mod 依赖报备与 arch diff 计算
│       ├── driver/                  # golang (go/packages+types) · manifest (YAML/CRD/Proto) · external (invar-lang-*)
│       ├── feature/                 # features.yaml 解析与变更波及功能推导
│       ├── verifier/                # verify-codegen、受控构建测试与 Feature 驱动运行器
│       ├── mcpserver/               # [参考 harness/mcp] 多传输层服务、Bearer 鉴权中间件与字典序工具注册表
│       ├── fsx/                     # [参考 harness/file] 磁盘与内存双实现 FS 抽象 (支撑 dry-run 与内存态 pack test)
│       └── tpl/                     # [参考 harness/tpl] embed.FS 内置资产与安全模板渲染器
├── packs/                           # 官方内置范式包 (通过 embed.FS 编译进单二进制)
├── schemas/                         # v1alpha1 JSON Schemas
├── docs/                            # 正式架构设计、契约规范与双场景蓝图
├── .invar/                          # Invar 自身仓库自举契约
├── Makefile
└── go.mod                           # 极简依赖：cobra, x/tools, x/mod, x/sync, yaml.v3, doublestar/v4 (MCP 纯标准库实现)
```

---

## 7. 分阶段路线图（Roadmap）

| 阶段 | 核心交付范围 | 客观验收标准 |
|---|---|---|
| **P0：参考 `harness` 架构极简立仓 + 核心引擎 + 守护 Nora 自身** | 独立搭起精简版 CLI / `fsx` / `card+check` 骨架（零重型外部包袱）；实现 `pkg/ir`、`.invar/` 编译器（100% 包归属、图可达性、`go.mod` 依赖报备、`arch diff`）、Go/Manifest 驱动、双模 K8s 范式包、`invar new` 与 `check` / `verify` | 1. `invar` 自身 `.invar/` 自举全绿且直接依赖不超过 8 个核心包；<br/>2. 在 `../nora` 完整接管 4 套手写架构测试并覆盖全部 8 大组件，故障注入精准返回 `exit 1` |
| **P1：AI IDE 内环 + FeatureMap** | 完成 `features.yaml` 推导与驱动执行、`~/.invar/packs` 全局库与 `pack test` 同源测试、`invar ide init --hooks` 与 `invar mcp`、`baseline.json` 与到期豁免 | 本地 Claude Code / Codex 在开发 `../nora` 新模块时实现“调 `invar new` 建骨架 → 违规 1s 自动拦截自愈 → `verify` 通过”闭环 |
| **P2：场景二（Nora 平台内置 Invar）+ 多语言驱动** | 将 `invar` 封装进 Nora Coding Harness 镜像：打通 `na-runner` Turn 内自愈、`invar arch diff` 飞书交互审批卡、`na-team` `VerificationDigest` 独立复验；落地首款 `invar-lang-ts` / `python` 驱动 | 用户通过飞书向 Nora 派发真实业务仓库开发需求时，Nora 自动完成架构守护、跨界飞书审批与携带验证摘要的可信交付 |
| **P3：自演化闭环与形式化验证** | 打通 Nora `ReviewDecisionReturned` / 人工 PR Review → `invar evolve` 候选范式/规则生成与历史快照回放；扩展状态机属性/TLA+ 验证器 | 重复出现的人工打回意见可转化为经审批的新 `PatternPack` 或确定性规则 |

---

## 8. 参考资料

1. Lauren Tan (`@poteto`), *All Code Is Slop (Except Mine)*, AI Engineer CODE 2026: https://ai.engineer/talks/O_zcc6Xl12g-all-code-is-slop-except-mine
2. Karmada & Antrea Kubernetes API 架构实践（Aggregated APIServer vs Native CRDs under `pkg/apis/`）
3. Go `golang.org/x/tools/go/packages` & `go/types`: https://pkg.go.dev/golang.org/x/tools/go/packages
4. Model Context Protocol (MCP) Specification: https://modelcontextprotocol.io/specification/
5. 本地参考工程：OneX `harness` CLI（`~/.local/bin/harness`）与 `Nora` 双平行控制面架构基线（`../nora/docs/architecture-baseline.md`）
