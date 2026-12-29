# Invar 架构契约、范式包、行为地图与报告规范（`v1alpha1`）

> **Code evolves. Architecture holds.**

本文档定义业务仓库固定 `.invar/` 目录与全局范式库 `~/.invar/packs/` 的完整配置契约、同源脚手架协议、语言无关 IR 以及诊断/架构 Diff 协议。

---

## 1. 统一固定的目录布局（Single Canonical Layout）

Invar 不使用模糊的单/多文件兼容模式，**所有受治理仓库统一以根目录 `.invar/` 为唯一契约入口**：

```text
<target-repo>/
├── .invar/
│   ├── config.yaml            # 语言驱动启用、策略锁、两级变速 Profile 定义
│   ├── architecture.yaml      # 100% 包归属、外部依赖报备台账、六边形拓扑与范式绑定
│   ├── features.yaml          # 功能地图：源码路径 -> 用户功能 -> 可复用验证驱动
│   ├── conventions/           # (可选) 项目补充编码规范卡 (支持软引导与 check 机检合一)
│   ├── policies/              # 细粒度语义不变量与禁逃生舱规则
│   ├── packs/                 # (可选) 本仓库专属定制的 PatternPack (含 templates/)
│   ├── exceptions.yaml        # 唯一合法豁免清单 (必填 approvedBy / reason / expiresAt)
│   └── baseline.json          # 存量技术债冻结指纹 (只减不增)
└── AGENTS.md                  # 由 `invar ide init` 维护精简锚点说明

~/.invar/
├── packs/                     # 个人/团队跨项目复用的“好设计武器库”
└── conventions/               # 个人/团队跨项目复用的编码规范卡片库
└── <namespace>/<pattern-name>/
    ├── pack.yaml              # 参数声明、硬不变量与可达性/Codegen 契约
    ├── card.md                # 1 页选型与填充指南
    ├── templates/             # `invar new` 新文件骨架模板 (不修改存量源码)
    └── testdata/              # 黄金测试集 (渲染 templates/ 后跑自身规则必须 100% PASS)
```

---

## 2. 引擎与两级变速 Profile 配置（`.invar/config.yaml`）

```yaml
apiVersion: invar.dev/v1alpha1
kind: Config
metadata:
  project: nora
spec:
  drivers:
    - language: go
      include: ["cmd/**", "internal/**", "pkg/**"]
      options:
        modulePath: github.com/LiangNing7/nora
        manifestFile: go.mod
        includeTests: false
    - language: manifest
      include: ["manifests/**", "pkg/apis/**/*.proto"]

  governance:
    trustedBaseRef: origin/main
    lockPolicyByDefault: true       # 日常任务默认锁死 .invar/；架构扩容需显式审批 arch diff
    forbidInlineSuppressions: true  # 封死逃生舱：严禁未登记的行内 nolint / ts-ignore / type:ignore
    maxAutoRepairRounds: 3

  profiles:
    # [T1] 写盘前极速预检（`invar guard --pre-write` 触发）：零编译开销 (<10ms)，仅校验路径归属、禁建文件与受保护基建/策略锁
    pre-write:
      timeout: 500ms
      analyzers: [arch.unclaimed, archetype.forbid-files, policy.lock]
      verifiers: []

    # [T2] 单文件落盘微纠偏（`PostToolUse` Hook 触发）：仅加载目标文件所属单一包 (<200ms)，只运行单步即错类规则，不报半成品孤岛/缺失错
    edit:
      timeout: 2s
      phase: per-edit
      analyzers: [arch.pure, arch.hex, arch.undeclared-dep, suppression.*, go.*]
      verifiers: []

    # 全量变更图检查（手动或快速复核）：含局部图可达性与伴生文件校验
    fast:
      timeout: 10s
      phase: completion
      analyzers: [arch.*, archetype.*, suppression.*, go.*]
      verifiers: []

    # [T3] 任务提交前合龙门禁（`Stop` Hook 触发）：追加 verify-codegen 零漂移校验、受影响构建测试与关联 Feature 快速验证
    task:
      timeout: 3m
      phase: completion
      analyzers: ["@fast"]
      verifiers: [codegen.verify, go.build-affected, go.test-affected, feature.affected-fast]

    # 可信合并门禁：挂载受保护分支策略执行全量分析、竞态测试与完整 Feature 校验
    ci:
      timeout: 15m
      scope: full
      phase: completion
      analyzers: ["@fast", external.golangci-lint]
      verifiers: [codegen.verify, go.build-all, go.test-race, feature.affected-ci]

    release:
      timeout: 30m
      scope: full
      phase: completion
      analyzers: ["@ci", external.govulncheck]
      verifiers: [codegen.verify, go.build-all, go.test-race, feature.all]

  # 可选：显式 Opt-in 形式化验证器配置（默认关闭；仅允许已知可配置 ID；默认对接 kitproj/go2lean v0.5.0）
  verifiers:
    formal.go2lean:
      enabled: false                 # 缺省为 false；需同时满足 enabled: true + ring 声明 formal.engine: go2lean + profile 列出 formal.go2lean 三重开关
      command: ["go2lean"]           # 支持字符串或字符串列表（如 ["go", "tool", "go2lean"]），无 shell 执行
      version: "v0.5.0"              # 可选：强校验 go2lean 版本，不匹配直接 FAIL（fail-closed）
      timeout: 5m                    # 单步超时上限（默认 5m，并受 profile 剩余 budget 约束）
      options:
        proveArgs: ["check"]         # 可选：覆盖证明子命令参数（默认 ["check"]，对应 kitproj/go2lean）
        diffArgs: ["run-diff"]       # 可选：覆盖差分测试子命令参数
        versionArgs: ["version"]     # 可选：覆盖版本探测参数
        lakeManifest: "lean/lake-manifest.json"  # 可选：显式指定 lake-manifest.json 路径
```

> **Verifier ID 强校验与版本兼容说明**：
> - `profiles.<p>.verifiers` 仅接受内置 ID（`codegen.verify`、`go.build-affected`、`go.test-affected`、`go.build-all`、`go.test-race`、`feature.affected-fast`、`feature.affected-ci`、`feature.all`）及可配置 ID（`formal.go2lean`）；拼写错误在编译阶段即阻断报错，并在编辑距离 ≤ 2 时给出相近建议。
> - `formal.go2lean` 严禁配置在 `pre-write`、`edit`、`fast` 或 `phase` 为 `pre-write` / `per-edit` 的 profile 中（编译报错）。
> - 因为 `DecodeStrictYAML` 启用了 `KnownFields(true)`，若仓库启用了 `spec.verifiers` 或 `rings.<r>.formal`，**旧版 `invar` 会直接编译报错而非假绿**；如需回滚至未支持该字段的旧版 `invar`，必须先从 `.invar/config.yaml` 与 `.invar/architecture.yaml` 移除对应字段。

---

## 3. 声明式架构拓扑契约（`.invar/architecture.yaml`）

`ArchitectureMap` 同时承担 **全仓包归属注册表**、**外部依赖白名单与圈定台账**、**双模范式绑定** 与 **六边形拓扑图** 四大职责：

```yaml
apiVersion: invar.dev/v1alpha1
kind: ArchitectureMap
metadata:
  name: nora-platform-architecture
  version: 1.0.0
spec:
  # 1. 全局覆盖与可达性铁律
  globalInvariants:
    noDependencyCycles: true
    requireFullUnitOwnership: true   # 铁律：cmd/*, internal/*, pkg/* 下任何未认领子目录报 INV-ARCH-UNCLAIMED
    requireDirectDepRegistry: true   # 铁律：go.mod 中任何未在 externalDependencies 报备的直接依赖报 INV-ARCH-UNDECLARED-DEP
    compositionRoots: ["cmd/**"]
    publicUnits:
      paths: ["pkg/**"]
      forbidImports: ["internal/**", "cmd/**"]

  # 2. 外部直接依赖台账（核心层白名单 + 基础设施/SDK 圈定）
  externalDependencies:
    # 允许进入 pure domain / application 核心层的纯基础库白名单（其余一切第三方库天然禁入核心层）
    foundationalAllowlist:
      - "k8s.io/apimachinery/**"
      - "github.com/google/uuid"
      - "golang.org/x/sync/**"
      - "golang.org/x/time/**"

    # 重型框架与第三方 SDK 严格圈定归属目录
    confined:
      - id: DEP-LARK-SDK
        packages: ["github.com/larksuite/oapi-sdk-go/**"]
        allowIn: ["cmd/**", "internal/channel/adapter/feishu/**", "internal/usercenter/provider/feishu/**"]
        rationale: "飞书 SDK 必须封闭在外部适配器包内。"
      - id: DEP-BBOLT
        packages: ["go.etcd.io/bbolt/**"]
        allowIn: ["cmd/na-runner/**", "internal/runtime/store/bolt/**"]
        rationale: "本地耐久存储引擎仅允许出现在 Runner 存储适配器内。"
      - id: DEP-POSTGRES-ORM
        packages: ["github.com/jackc/pgx/**", "gorm.io/**"]
        allowIn: ["cmd/**", "internal/*/store/**", "internal/*/model/**"]
        rationale: "关系型数据库驱动严禁越过 store 层进入业务编排与适配器。"

  # 3. Antrea 风格双模 K8s API 范式绑定（pkg/apis/<group> 100% 强制认领 + 域名后缀强分治）
  archetypeBindings:
    - id: BIND-CPA-APISERVER
      uses: k8s/apiserver-group
      with:
        groups: ["agent", "ai", "knowledge"]
        apisRoot: "pkg/apis"
        groupDomainPattern: "^[a-z0-9-]+\\.nora\\.io$"
        forbidDomainSuffix: ".k8s.nora.io"
        registryRoot: "internal/apiserver/registry"
        mustBeReachableFrom: ["cmd/na-apiserver/**"]
        forbidClientsIn: ["internal/runtime/**", "cmd/na-runner/**"]

    # 控制面 B / 底层 K8s 原生 CRD 组：强制使用 *.k8s.nora.io 域名后缀与单层版本结构
    - id: BIND-CPB-NATIVE-CRD
      uses: k8s/native-crd-group
      with:
        groups: []                   # 未来新增底层原生 CRD 组（如 sandbox）时在此登记
        apisRoot: "pkg/apis"
        groupDomainPattern: "^[a-z0-9-]+\\.k8s\\.nora\\.io$"
        crdManifestDir: "manifests/crd"
        mustBeReachableFrom: ["cmd/na-agent-controller/**"]

  # 4. 有界上下文组件认领 + 组合根图可达性防死代码
  components:
    - name: channel
      root: "internal/channel"
      composedBy: ["cmd/na-channel/**"]
      pattern: hexagonal
      rings:
        domain:
          paths: ["internal/channel", "internal/channel/identity", "internal/channel/lease"]
          purity: foundational-only  # 仅允许 stdlib + foundationalAllowlist
          # formal:                  # 可选：为纯净核心环显式开启形式化验证（当前仅支持 engine: go2lean）
          #   engine: go2lean
        application:
          paths: ["internal/channel/engine/**", "internal/channel/render/**", "internal/channel/manager/**"]
          allowRings: [domain]
          purity: foundational-only
        adapters:
          paths: ["internal/channel/adapter/**"]
          allowRings: [domain]
          isolateSiblings: true
          requireReachableFromComposedBy: true  # 铁律：新建 adapter/telegram 若未在 cmd/na-channel 注册，报 INV-ARCH-ORPHAN
        drivers:
          paths: ["internal/channel/driver/**"]
          allowRings: [domain]
          requireReachableFromComposedBy: true
        stores:
          paths: ["internal/channel/store/**", "internal/channel/model/**"]
          allowRings: [domain]
          requireReachableFromComposedBy: true
```

---

## 4. `PatternPack` 范式包与 Slot-Based 同源轻脚手架契约（`pack.yaml`）

`PatternPack` 把 **选型卡（`card.md`）+ 新文件模板（`templates/`）+ 槽位/基建角色契约（`slots` / `plumbing`）+ 静态/图/Codegen 不变量（`invariants`）** 合为一体，实现“生成时精准指明填空槽位，演进时永久锁死外围基建”：

```yaml
apiVersion: invar.dev/v1alpha1
kind: PatternPack
metadata:
  name: k8s/native-crd-group
  version: 1.0.0
  summary: "Antrea 风格底层 Kubernetes 原生 CRD 资源组规范 (*.k8s.<domain>)"
  languages: [go, manifest]
  cardFile: card.md
spec:
  params:
    groups:              { type: string_list, required: true }
    apisRoot:            { type: path, default: "pkg/apis" }
    groupDomainPattern:  { type: regex, required: true }
    crdManifestDir:      { type: path, default: "manifests/crd" }
    mustBeReachableFrom: { type: path_list, default: [] }

  # 1. 可选：供 `invar new k8s/native-crd-group -p group=sandbox -p kind=WarmPool` 生成新文件骨架
  scaffold:
    params:
      group:   { type: string, required: true }
      version: { type: string, default: "v1alpha1" }
      kind:    { type: pascal_ident, required: true }
    outputs:
      - template: templates/doc.go.tmpl
        to: "${apisRoot}/${group}/${version}/doc.go"
        role: plumbing
        skipIfExists: true
      - template: templates/register.go.tmpl
        to: "${apisRoot}/${group}/${version}/register.go"
        role: wiring
        skipIfExists: true
      - template: templates/types.go.tmpl
        to: "${apisRoot}/${group}/${version}/${kind_snake}_types.go"
        role: slot
      - template: templates/controller.go.tmpl
        to: "internal/controller/${group}/${kind_lower}/controller.go"
        role: slot
    # 明确区分“允许业务演进的填空槽位”与“受架构保护的固定基建”
    editableSlots:
      - id: SLOT-CRD-SCHEMA
        path: "${apisRoot}/${group}/${version}/${kind_snake}_types.go"
        symbols: ["${kind}Spec", "${kind}Status"]
        instruction: "定义资源 Spec/Status 字段与校验/kubebuilder 标签"
      - id: SLOT-RECONCILE-LOGIC
        path: "internal/controller/${group}/${kind_lower}/controller.go"
        symbols: ["Reconciler.SetupWithManager", "Reconciler.Reconcile"]
        instruction: "实现幂等调和逻辑、Finalizer 清理与 Status 更新"
    protectedPlumbing:
      paths:
        - "${apisRoot}/${group}/${version}/doc.go"
        - "cmd/*/app/controllers.go"
        - "cmd/*/app/scheme.go"
      policy: "生成后除合规注册新增资源外，严禁在槽位外绕过 Scheme/Manager 接线"
    wiringContract:
      steps:
        - "在 ${apisRoot}/${group}/${version}/register.go 的 AddKnownTypes 注册 ${kind} 与 ${kind}List"
        - "在控制器组合根注册该 Reconciler 与 Scheme（由 PACK-CRD-REACHABLE 强制验收）"
        - "运行 make codegen 生成 deepcopy 与 ${crdManifestDir} 下的 CRD YAML"

  invariants:
    - id: PACK-CRD-DOMAIN-SUFFIX
      kind: go.comment-marker
      match: { paths: ["${apisRoot}/{group:in(groups)}/{version:v*}/doc.go"] }
      requireMarkerRegex: "^// \\+groupName=${groupDomainPattern}$"
      rationale: "底层 K8s 原生 CRD 组必须采用约定的子域名后缀（如 *.k8s.nora.io），与自定义 APIServer 资源严格区分。"

    - id: PACK-CRD-NO-INTERNAL-HUB
      kind: archetype.forbid-files
      globs: ["${apisRoot}/{group:in(groups)}/*_types.go", "internal/apiserver/registry/{group:in(groups)}/**"]
      rationale: "原生 K8s CRD 严禁创建无版本内部 Hub 类型或注册进自定义 APIServer 存储。"

    - id: PACK-CRD-MANIFEST-EXISTS
      kind: archetype.companion-files
      forEach:
        glob: "${apisRoot}/{group:in(groups)}/{version:v*}/{kind}_types.go"
        excludeNames: ["common_types.go", "condition_types.go"]
      requireFiles:
        - "${crdManifestDir}/*_${kind_plural}.yaml"
      rationale: "每个原生 CRD Go 类型必须在 manifests/crd/ 下存在对应的 CRD 清单文件。"

    - id: PACK-CRD-REACHABLE
      kind: arch.reachability
      targets: ["${apisRoot}/{group:in(groups)}/{version:v*}"]
      reachableFrom: "${mustBeReachableFrom}"
      rationale: "新建 CRD 包必须被目标控制器入口实际引用，防止悬空死代码。"

  verifiers:
    - id: codegen.verify
      profiles: [task, ci, release]
      command: ["make", "verify-codegen"]
```

### 4.1 `invar new` / MCP `invar_new` 响应契约（`ScaffoldResult`）

当 Agent 执行 `invar new <pack> ... -o json` 或调用 MCP `invar_new` 时，Invar 除返回生成的文件列表外，直接返回结构化的 **`fillSlots`** 与 **`wiringChecklist`**，确保大模型只改该改的槽位，不乱改基建：

```json
{
  "pack": "k8s/native-crd-group",
  "createdFiles": [
    "pkg/apis/sandbox/v1alpha1/doc.go",
    "pkg/apis/sandbox/v1alpha1/register.go",
    "pkg/apis/sandbox/v1alpha1/warm_pool_types.go",
    "internal/controller/sandbox/warmpool/controller.go"
  ],
  "fillSlots": [
    {
      "id": "SLOT-CRD-SCHEMA",
      "path": "pkg/apis/sandbox/v1alpha1/warm_pool_types.go",
      "symbols": ["WarmPoolSpec", "WarmPoolStatus"],
      "instruction": "定义资源 Spec/Status 字段与校验/kubebuilder 标签"
    },
    {
      "id": "SLOT-RECONCILE-LOGIC",
      "path": "internal/controller/sandbox/warmpool/controller.go",
      "symbols": ["Reconciler.SetupWithManager", "Reconciler.Reconcile"],
      "instruction": "实现幂等调和逻辑、Finalizer 清理与 Status 更新"
    }
  ],
  "protectedPlumbing": [
    "pkg/apis/sandbox/v1alpha1/doc.go",
    "cmd/*/app/controllers.go",
    "cmd/*/app/scheme.go"
  ],
  "wiringChecklist": [
    "在 pkg/apis/sandbox/v1alpha1/register.go 的 AddKnownTypes 注册 WarmPool 与 WarmPoolList",
    "在控制器组合根注册该 Reconciler 与 Scheme（由 PACK-CRD-REACHABLE 强制验收）",
    "运行 make codegen 生成 deepcopy 与 manifests/crd 下的 CRD YAML"
  ]
}
```

---

## 4.5 编码规范卡片与软硬合一契约（`ConventionCard`）

吸收并升级 `harness` 的规范卡片体系，`ConventionCard` 将 **L4 语义编码修养（Skills）** 与 **L2 确定性机检算子（Hard Checks）** 统一在同一模型中，并通过 `triggers` 实现按目录/依赖自动挂载（避免暴露数十个独立 MCP 工具）：

```yaml
apiVersion: invar.dev/v1alpha1
kind: ConventionCard
metadata:
  name: go/error-and-context
  title: "Go 错误链、Context 生命周期与防御式编程规范"
  language: go
spec:
  # 智能触发条件：当 Agent 查询或编辑匹配的包时，invar_arch_map 自动推荐本卡片
  triggers:
    paths: ["cmd/**/*.go", "internal/**/*.go", "pkg/**/*.go"]
    imports: ["context", "errors", "fmt"]

  rules:
    # 1) 已“硬化”的确定性规则：携带 check 字段，由 invar check 直接执行阻断 (L2)
    - id: GO-ERR-001
      level: mandatory
      summary: "上层补充上下文必须使用 fmt.Errorf(\"...: %w\", err) 保留错误判别链"
      remediation: "将 %v / %s 替换为 %w，确保调用方 errors.Is / errors.As 正常工作。"
      check:
        analyzer: go.error-wrap

    - id: GO-CTX-001
      level: mandatory
      summary: "context.Context 必须作为函数首个参数传递，严禁存入 struct 字段"
      remediation: "将 ctx 移至方法签名首参，结构体仅保存长生命周期配置或依赖接口。"
      check:
        analyzer: go.context-usage

    - id: GO-SAFE-001
      level: mandatory
      summary: "禁止将带具体类型的 nil 指针直接赋值给 error 或业务 interface 返回（Typed-Nil 陷阱）"
      check:
        analyzer: go.typed-nil-return

    # 2) 纯语义设计修养：不带 check 字段，通过 invar convention 与 /invar-review Skill 引导 (L4)
    #    日后若提炼出确定性模式，直接补上 check 即可原地晋升为硬门禁
    - id: GO-IFACE-001
      level: recommended
      summary: "接口由消费方按最小需要定义（1~3 个方法），避免在实现包预先导出巨型接口"
```

---

### 4.6 可选知识资产

见[可加载样例](../conventions/common/release-motion.yaml)。旧版卡片和普通 Playbook 无须补字段。新资产挂在 `spec.playbooks[].asset` 下。以父卡 `metadata.name` 定位概念，`id` 定位资产，`title` 概括用途，`whenToRead` 说明适用条件。索引不含正文，显式展开时才返回内容。读取不会执行示例、验证命令或访问来源地址。

| 字段 | 契约 |
| --- | --- |
| `kind`、`domain` | `Reference` 或 `Demo`，另填领域。元数据 `language` 控制卡片机检，跨语言概念可省略 |
| `language`、`framework`、`runtime` | 资产实现语言、框架及运行环境分开。Demo 必填语言和运行环境 |
| `origin`、`source`、`version` | `original` 或 `third-party`、来源、固定资产修订。外部来源应写明上游版本、出处和许可限制 |
| `maintainer`、`limits` | 维护责任与适用边界。项目参数、业务验收和私有实现留在项目内 |
| `reference` | Demo 必须以 `{id, version}` 指向同卡的 Reference。版本完全相等，禁止活跃资产引用已弃用目标 |
| `maturity` | 由维护者选择下表状态。点击、推荐、收藏或执行一次测试都不会自动升级 |

| 成熟度 | 必要信息 |
| --- | --- |
| Candidate | 来源、发现原因和待验证的 `hypothesis` |
| Reviewed | `review` 说明实现、版本与适用性复核，`license` 说明许可 |
| Validated | 已复核并提供 `evidence`。版本和正文摘要匹配，状态 PASS |
| Reusable | 满足 Validated，再给出可重复运行的 `regression`、复用边界和维护方式 |
| Deprecated | `deprecatedReason`、`replacement` 和仍适用的历史范围。保留检索入口，勿作默认选项 |

`evidence` 含 `version`、`bodySHA256`（`sha256:` 加完整正文原始字节的十六进制摘要）、`environment`、`command`、`expected`、`actual` 和 `status`（PASS 或 FAIL）。失败记录不能声明 Validated 或 Reusable。正文变化后重新验证或降级。结构校验不能鉴别执行者、上游真实性和实际结论，复用前需复核证据和条件。

资产正文只选 `body` 或 `file`，文件相对卡片目录。显式 provider 继续限制为 `playbooks/*.md` 文件或内联正文，试点 HTML 随内置目录提供。加载和 lint 检查关联、版本、重复 ID 及证据，错误指向文件或卡片和资产。常规目录模式中名称完全相同的父卡跨层覆盖整组资产。同层重名或跨层仅大小写不同导致歧义时，加载会报告两个资产来源。使用旧二进制读取含新字段的项目卡会遇到严格解析错误，回退前隔离新增资产并保留原卡。

语义检查以当前阶段的有效策略、已绑定范式和项目检查声明为准。共享内置及个人卡按项目启用语言选择，内置规则还需启用 `enableBuiltinCardChecks`。单文件检查尊重目标路径与排除规则。建议级别的缺失分析器产生未运行警告，不计入已执行规则，启用 `failOnWarn` 时一并阻断。必需规则缺分析器时 `check` 和 `verify` 返回 `INCOMPLETE`（2），列出规则和分析器。仅配置语言或 profile 的筛选模式不会凭空生成一条检查规则。

## 5. 核心错误码字典与介入阶段调度（Built-in Invariant Codes & Phases）

为保证编码过程既**实时纠偏**又**不误打断正常多步开发节奏**，内置规则严格划分为三个执行阶段：`pre-write (T1)`、`per-edit (T2)` 与 `completion (T3)`：

| 标准规则码 | 名称 | 介入阶段 (`Enforcement Phase`) | 触发条件 |
|---|---|---|---|
| `INV-ARCH-UNCLAIMED` | 未认领孤立目录 | `pre-write (T1)` / `completion (T3)` | `cmd/*`、`internal/*`、`pkg/*` 出现未被 `architecture.yaml` 认领的包或 API Group（写盘前即拦截） |
| `INV-POLICY-LOCKED` | 锁策略态篡改契约 | `pre-write (T1)` / `completion (T3)` | 在 `--lock-policy` 模式下试图修改或已修改 `.invar/**`（写盘前即拦截） |
| `INV-PACK-FORBIDDEN-FILE` | 范式禁建文件 / 护栏篡改 | `pre-write (T1)` / `completion (T3)` | 写入违背绑定 `PatternPack` 的文件（如原生 CRD 组写内部 Hub）或擅改 `protectedPlumbing` |
| `INV-ARCH-UNDECLARED-DEP` | 未报备外部直接依赖 | `per-edit (T2)` / `completion (T3)` | 引入未在 `externalDependencies` 报备或未入 `go.mod` 台账的外部直接依赖 |
| `INV-ARCH-PURE` | 核心层白名单越界 | `per-edit (T2)` / `completion (T3)` | `domain` / `application` 引入了 `foundationalAllowlist` 之外的第三方包 |
| `INV-ARCH-HEX` | 六边形环向违规 | `per-edit (T2)` / `completion (T3)` | 违反 `domain ← ports ← application ← {adapters, drivers, stores}` 或同层横向穿透 |
| `INV-ARCH-CYCLE` | 包级依赖环 | `per-edit (T2)` / `completion (T3)` | 模块依赖图出现直接或传递循环引用 |
| `INV-NO-ESCAPE-HATCH` | 非法行内抑制符 | `per-edit (T2)` / `completion (T3)` | 源码中出现未在 `exceptions.yaml` 审批登记的行内 `//nolint`、`@ts-ignore` 等 |
| `INV-FORMAL-LEAN-TRUSTED` | 未登记形式化公理逃生舱 | `per-edit (T2)` / `completion (T3)` | 开启 `formal.go2lean` 且存在 opted-in ring 时，环内 Go 文件（含 `*_test.go`）出现未在 `exceptions.yaml` 登记的 `//lean:trusted` 指令（不可被行内注释抑制） |
| `INV-ARCH-ORPHAN` | 组合根不可达死代码 | `completion (T3)` | 新建 Adapter / Provider / API 包在任务收尾时仍未被对应 `cmd/<binary>` 或注册入口可达引用 |
| `INV-PACK-COMPANION-MISSING` | 伴生文件 / 产物缺失 | `completion (T3)` | `PatternPack` 要求配齐的伴生文件或 `manifests/crd/*.yaml` 在任务收尾时仍未补齐 |

> **为什么 `INV-ARCH-ORPHAN` 与 `INV-PACK-COMPANION-MISSING` 延后至 `completion (T3)`？**  
> 多文件协作天然存在先后顺序——Agent 刚写完第 1 个新文件（例如 `adapter/telegram/adapter.go`）正准备去 `cmd/na-channel` 注册时，中间态本来就是暂未接线或伴生尚未齐全的；将其保留在 `T3`（`Stop` Hook / `task` / `ci`）统一合龙，才能既零遗漏又零误扰。

---

## 6. 架构增量摘要协议（`invar arch diff` JSON / Markdown）

当任务需要合法扩展架构（如新增组件、引入新外部 SDK、绑定新 Group 或申请临时豁免）时，`invar arch diff origin/main` 生成如下高信噪比摘要，供 PR `CODEOWNERS` 或 Nora 飞书交互审批卡直接展示：

```json
{
  "schemaVersion": "invar.dev/v1alpha1",
  "kind": "ArchDiffReport",
  "baseRef": "origin/main",
  "hasChanges": true,
  "riskLevel": "medium",
  "changes": [
    {
      "action": "added",
      "category": "external_dependency",
      "subject": "github.com/go-telegram/bot",
      "detail": "confined to [cmd/**, internal/channel/adapter/telegram/**]"
    },
    {
      "action": "unchanged",
      "category": "exceptions",
      "detail": "0 active exceptions added"
    }
  ],
  "markdownSummary": "### Invar Architecture Delta\n- **+ External SDK**: `github.com/go-telegram/bot` → 严格圈定于 `internal/channel/adapter/telegram/**`\n- **Exceptions**: 无新增豁免\n- **Static & Reachability Check**: PASS (`cmd/na-channel` 已可达接入)"
}
```

---

## 7. 结构化验证证据协议（`Report v1alpha1`）

`invar check -o json` 与 `invar verify -o json` 输出标准 `Report`（其 `digests.evidenceDigest` 直接对接 Nora `TeamTask` 的 `Submission.VerificationDigest` 与 `FinalReport.VerificationDigest`）：

```json
{
  "schemaVersion": "invar.dev/v1alpha1",
  "runId": "inv_20261124T233500Z_8f2c11",
  "profile": "task",
  "scope": "diff",
  "status": "PASS",
  "exitCode": 0,
  "digests": {
    "invarVersion": "v0.1.0",
    "workspaceSnapshot": "sha256:4a8e910bc2...",
    "architectureDigest": "sha256:19d0f773a1...",
    "packsDigest": "sha256:7d31aa09bc...",
    "policyDigest": "sha256:c82b4410ef...",
    "trustedPolicyRef": "origin/main",
    "toolchainDigest": "sha256:9f86d08188...",
    "evidenceDigest": "sha256:e3b0c44298..."
  },
  "summary": {
    "unitsAnalyzed": 12,
    "rulesEvaluated": 19,
    "errors": 0,
    "warnings": 0,
    "baselined": 0,
    "verifiersPassed": 2,
    "verifiersFailed": 0,
    "verifiersSkipped": 1,
    "durationMs": 2460
  },
  "archDiff": {
    "hasChanges": false
  },
  "affectedFeatures": ["FEAT-CHANNEL-FEISHU"],
  "diagnostics": [],
  "verifications": [
    { "verifierId": "codegen.verify", "status": "PASS", "durationMs": 1840 },
    { "verifierId": "go.test-affected", "featureId": "FEAT-CHANNEL-FEISHU", "status": "PASS", "durationMs": 620 },
    {
      "verifierId": "formal.go2lean",
      "status": "SKIP",
      "proofKind": "formal",
      "output": "no-affected-formal-units",
      "durationMs": 0
    }
  ]
}
```

> **增量化兼容约定（`invar.dev/v1alpha1`）**：
> - `status: "SKIP"` 仅允许出现在单条 `verifications[]` 记录中，**永不作为顶层 `Report.status`**；`SKIP` 为中性结果，计入 `summary.verifiersSkipped`（为 0 时省略），不影响退出码，且必须在 `output` 给出跳过原因（如 `disabled`、`no-formal-rings`、`no-affected-formal-units`）。
> - `VerificationResult` 新增可选字段 `proofKind`（形式化验证为 `"formal"`）、`metrics`（`theoremsProved`、`differentialCases` 尽力解析，解析失败自动省略不影响 PASS/FAIL；`trustedCount` 统计作用域内全部 `//lean:trusted` 数量，含已豁免站点）及 `artifacts`。
> - `digests.toolchainDigest` 仅在形式化验证器实际执行时输出（为 `go2lean` 版本、Lean 工具链版本与 `lake-manifest.json` 哈希或 `"none"` 的 SHA-256），并参与 `evidenceDigest` 计算；未启用形式化验证时省略所有新增字段，与旧版 `evidenceDigest` 字节级完全一致。

## Direct provider packages (v1alpha1)

The [minimal producer and consumer](../internal/invar/compiler/testdata/provider) are executable fixtures. All documents have one YAML document, exact kind and apiVersion, strict fields and no inherited policy.

* `invar/manifest.yaml` is a PackageManifest. metadata.name is the namespace. spec.module is the Go import path. compatibility.moduleVersions lists **exact** supported versions (`local` only for a development build). Optional compatibility.conflicts lists alternate module paths that must not coexist. requires.capabilities accepts module-selection, protected-paths, wiring-patches and parameter-validation. Unknown requirements need an engine upgrade. exports.packs points at directories containing pack.yaml. exports.conventions points at YAML cards. IDs must equal metadata.name inside each asset and use the publisher namespace.
* Only relative, slash-separated file names are valid. A pack owns its cardFile (default card.md), references/*.md and templates/ used by outputs and wiring. A card owns playbooks/*.md relative to the card. Template inheritance, links, provider verifiers and implicit directory imports are forbidden. Set commands and component bindings in the consumer. Review generated code before execution.
* A module's `.invar/dependencies.yaml` (Dependencies) opts in. Empty spec.dependencies keeps generic packs. Each name selects at least one exact pack or convention. source is a local Git directory, a credential-free HTTPS Git URL, or the module path for same-version Go sources. path defaults to invar. version is auto (selected Go version), a tag or a commit. In a multi-module checkout use -C for each target module. Missing declarations retain legacy selection.
* `.invar/dependencies.lock` (DependencyLock) fixes sorted requests, selected module versions, go.mod digest, immutable revisions, capability lists and SHA-256 of every reachable file. Prepare via `deps sync`, review before committing. Only `deps update NAME` replaces one request. `deps sync --locked` may populate INVAR_CACHE (default user cache under invar), never write the lock. Use --trusted-policy-ref REF for baseline preparation. Other catalog operations are offline.
* Set INVAR_WORK to an explicit Workspace file for local development. Relative workspace filenames resolve from the target module. spec.replace maps selected names to export directories relative to the file. Unset to return to locked inputs. Workspaces never authorize lock writes or trusted verification. Local code selection and local pack selection are separate. A local source does not establish published compatibility.
* `blueprint apply` supports ordered spec.steps (pack, optional variant, action and params). A steps-only document leaves project policy in the consumer's hands. JSON reports include origin, output digests, slots, patches and protected files. Preview never writes. Review a changed plan before applying it.

For a failing example use [bad.yaml](../internal/invar/compiler/testdata/provider/bad.yaml). Changing the export ID, pointing a reference outside its pack, adding a verifier, or requesting an unknown capability must also fail before scaffold writes.


### Provider input validation

Use the parameter-validation capability for scaffold parameters with `pattern` (a whole-string Go regular expression), `reserved` (disallowed exact values), `go_package` (the normalized package identifier must be importable) or `go_import` (a valid Go import path). Use `requiredFiles` for prerequisites and `requiredContent` for literal checks after placeholder expansion. A required wiring patch must render nonempty content. External `pack test` returns STATIC after syntax and asset checks. The consumer separately authorizes and runs application tests.

CLI check, verify, deps and policy validate reject an explicitly empty --trusted-policy-ref. MCP invar_check and invar_verify accept the same revision as trustedPolicyRef. Historical diffs use the committed go.mod. Trusted verification compares the baseline lock to the candidate go.mod.
