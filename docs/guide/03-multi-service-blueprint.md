# 03丨用 Blueprint 声明式编排受治多服务仓库

真实生产系统很少只有一个孤零零的 Web 进程。以我们的演示平台 **`github.com/acme/cloudops`** 为例，随着业务演进，一个仓库里很快会同时存在对外 REST/RPC 网关（`acme-apiserver`）、后台异步任务执行器（`acme-jobserver`）、Kafka 事件消费服务（`acme-mqserver`）、运维 CLI（`acme-cli`）以及 Kubernetes Operator（`acme-operator`）。

传统多服务脚手架通常用一份静态账本文件（如 `PROJECT`）记录「曾经生成过什么」——它只在生成瞬间有用，后续既不管各服务是否互相串包，也不会自动给新服务补上构建/容器/部署与治理配置。Invar 的 **Blueprint（`.invar/blueprint.yaml`）** 则是「生而受治（Born-Governed）」的声明式拓扑规范：**一次 `invar blueprint apply` 原子输出业务代码、工程基建与实时同步的 `.invar/architecture.yaml` 治理契约**，从第一条 Commit 就锁死全仓库架构。

## `.invar/blueprint.yaml` 完整 Schema 解析

一份完整的 `.invar/blueprint.yaml` 由 `metadata`（全局模块、镜像、构建与部署策略）和 `spec.services`（多二进制拓扑）两部分构成：

```yaml
apiVersion: invar.dev/v1alpha1
kind: Blueprint
metadata:
  name: acme
  modulePath: github.com/acme/cloudops
  shortDescription: "Acme CloudOps multi-service platform"
  author: "Acme Platform Team"
  email: "platform@acme.io"
  image:
    registryPrefix: ghcr.io/acme
    dockerfileMode: multi-stage   # none | runtime-only | multi-stage | combined
    distrolessMode: auto          # always | never | auto
  deploymentMethod: kubernetes    # none | docker | kubernetes | systemd
  makefileMode: structured        # none | unstructured | structured
spec:
  services:
    - name: apiserver
      binaryName: acme-apiserver
      archetype: webserver
      transport: gin              # http | gin | echo | grpc | kratos
      starterKind: Cluster
    - name: rpcapi
      binaryName: acme-rpcapi
      archetype: webserver
      transport: kratos
      starterKind: Tenant
    - name: jobserver
      binaryName: acme-jobserver
      archetype: jobserver
      starterKind: ProvisionTask
    - name: mqserver
      binaryName: acme-mqserver
      archetype: mqserver
      starterKind: AuditEvent
    - name: cli
      binaryName: acme-cli
      archetype: clitool
      starterKind: ClusterStatus
    - name: mcp
      binaryName: acme-mcp
      archetype: mcpserver
      groups: [ops]
      starterKind: InspectCluster
    - name: controller
      binaryName: acme-controller-manager
      archetype: controller-manager
      runtime: portable           # portable | controller-runtime
      domain: acme.io
      apiVersion: v1alpha1
      groups: [compute]
      starterKind: Workload
    - name: operator
      binaryName: acme-operator
      archetype: operator
      runtime: controller-runtime # portable | controller-runtime
      domain: k8s.acme.io
      apiVersion: v1alpha1
      groups: [sandbox]
      starterKind: WarmPool
```

### 全局基建选项矩阵

| 配置项 | 可选值 | 生成产物 |
| :--- | :--- | :--- |
| `metadata.makefileMode` | `none` \| `unstructured` \| `structured` | `structured` 生成模块化 `Makefile` + `scripts/make-rules/{golang,invar[,proto]}.mk`；`unstructured` 生成单文件 `Makefile`（含 `proto`/`verify-proto` 若存在 gRPC/Kratos 服务） |
| `metadata.image.dockerfileMode` | `none` \| `runtime-only` \| `multi-stage` \| `combined` | `multi-stage` 为每个二进制生成 `build/docker/<bin>/Dockerfile`；`combined` 生成共享 `ARG BINARY` 的单文件 `build/docker/Dockerfile`；`runtime-only` 仅打包预编译 `_output/<bin>` |
| `metadata.image.distrolessMode` | `always` \| `never` \| `auto` | `always`/`auto` 默认使用 `gcr.io/distroless/static-debian12:nonroot`；`never` 切换为 `debian:bookworm-slim` |
| `metadata.deploymentMethod` | `none` \| `docker` \| `kubernetes` \| `systemd` | 自动跳过 `clitool`；分别生成 `manifests/docker-compose.yaml`、`manifests/deploy/<bin>.yaml`（含 `runAsNonRoot: true`）或 `manifests/systemd/<bin>.service` |

### 8 种 `spec.services` Archetype 与默认值规则

`validateBlueprint` 会自动补齐缺省值并执行严格校验（重复 `name` 或 `binaryName` 直接拒绝）：

| `archetype` | 可选子模式 | 默认 `domain` | 自动映射的 PatternPack |
| :--- | :--- | :--- | :--- |
| `webserver` | `transport`: `http`（默认）\| `gin` \| `echo` \| `grpc` \| `kratos` | `<project>.io` | `service/{http,gin,echo,grpc,kratos}-resource` |
| `jobserver` | — | `<project>.io` | `worker/async-job` |
| `mqserver` | — | `<project>.io` | `event/mq-consumer` |
| `mcpserver` | — | `<project>.io` | `mcp/tool-namespace` |
| `clitool` | — | `<project>.io` | `cli/kubectl-command` |
| `apiserver` | `groups`（默认 `[core]`）、`apiVersion`（默认 `v1alpha1`） | `<project>.io` | `k8s/apiserver-group` |
| `controller-manager` | `runtime`: `portable`（默认）\| `controller-runtime` | `<project>.io` | `k8s/controller` |
| `operator` | `runtime`: `portable`（默认）\| `controller-runtime` | `k8s.<project>.io` | `k8s/native-crd-group` |

## `invar blueprint apply` 的四阶段原子管道

执行 `invar blueprint apply` 时，引擎按严格顺序推进 4 个阶段，并在 `--dry-run` 模式下通过内存 OverlayFS 完整演练而不修改磁盘：

```mermaid
flowchart TD
    BP[".invar/blueprint.yaml\nStrict YAML 校验 + 缺省值补齐"]
    S1["阶段 1：模块依赖\n生成 / 保留 go.mod\n(按 transport/runtime 推导 Go 版本与 require)"]
    S2["阶段 2：逐服务代码与锚点装配\n写 extraFiles -> 渲染 PatternPack 起始切片\n-> 执行 wiringPatches -> 生成 cmd/<bin>/main.go & configs/<bin>.yaml"]
    S3["阶段 3：工程基建产物\nMakefile / scripts/make-rules/*.mk\nbuild/docker/.../Dockerfile\nmanifests/{deploy,docker-compose,systemd}"]
    S4["阶段 4：生而受治同步 (Born-Governed Sync)\n生成 .invar/config.yaml\n增量 Upsert 同步 .invar/architecture.yaml"]

    BP --> S1 --> S2 --> S3 --> S4
    S4 --> Check["首日即通过\ninvar check --profile fast\ninvar verify --profile task"]
```

## 实战演练：从零编排到增量扩容

### 步骤 1：生成起步清单并预览计划

```bash
mkdir -p ~/workspace/cloudops-multi && cd ~/workspace/cloudops-multi
git init

# 1. 生成起步 .invar/blueprint.yaml
invar blueprint init \
  --name acme \
  --module github.com/acme/cloudops

# 2. 先用 --dry-run 预览将创建与同步的全部文件（零磁盘改动）
invar blueprint apply --dry-run
```

起步清单默认包含一个 `webserver`（`acme-webserver`）和一个 `controller-manager`（`acme-controller-manager`）。你可以根据实际需要编辑 `.invar/blueprint.yaml`——例如先将 `apiserver` 设为 `transport: http`（或 `gin`），并加入一个 `jobserver`（`acme-jobserver`），然后正式应用：

```bash
# 3. 正式应用 Blueprint，可选 -o json 供自动化脚本解析
invar blueprint apply
```

> **零外部基础设施边界**：当 `spec.services` 仅使用 `http`、`jobserver`、`mqserver`、`mcpserver`、`clitool` 或 `portable` 运行时，`invar blueprint apply` 产出的全仓库代码**无需拉取任何外网 Go 模块**，立即可执行 `go build ./...`、`go test -race ./...` 与 `invar check --profile fast`。若启用 `gin`/`echo`/`grpc`/`kratos` 或 `controller-runtime`，则需先执行 `go mod tidy`（gRPC/Kratos 还需 `make proto`）拉齐外部模块。

### 步骤 2：可视化全仓库拓扑与提交基线

```bash
# 渲染项目归一化 ProjectGraph IR 为 Mermaid 架构图
invar arch graph --format mermaid

# 运行首日全图门禁验证
invar check --profile fast --scope full

# 建立初始 Git 基线，方便后续通过 arch diff 审视架构增量
git add . && git commit -m "chore: bootstrap cloudops blueprint"
```

### 步骤 3：增量追加新服务并审计架构 Diff

两周后，平台新增事件消费需求，需要在同一仓库引入 `acme-mqserver`。你只需向 `.invar/blueprint.yaml` 的 `spec.services` 追加一段声明：

```yaml
    - name: mqserver
      binaryName: acme-mqserver
      archetype: mqserver
      starterKind: BillingEvent
```

再次执行 `invar blueprint apply`（**不加 `--force`**）：

```bash
invar blueprint apply
```

此时 Invar 会展现极佳的增量幂等特性：

1. **已存在的业务文件全部安全跳过**（`SkippedExisting`），绝不覆盖你已在 `apiserver` 或 `jobserver` 槽位里写好的业务代码；
2. **仅脚手架新服务**：自动生成 `cmd/acme-mqserver/main.go`、`configs/acme-mqserver.yaml`、`internal/mqserver/...` 以及对应的 Dockerfile 和 Kubernetes Deployment 清单；
3. **自动增量 Upsert `.invar/architecture.yaml`**：将 `cmd/acme-mqserver/**` 合并进 `compositionRoots`，追加 `mqserver` 组件环（`consumers` 开启 `isolateSiblings: true`）与 `mqserver-mq-consumers` 绑定，同时完整保留你先前手工调优的其他组件配置。

接着运行 `invar arch diff HEAD` 审视本次架构契约变更：

```bash
invar arch diff HEAD
```

输出会生成结构化的 Markdown 风险摘要（包含新增的 `component`、`archetype_binding`、受影响的 `external_dependency` 与风险等级 `low`/`medium`/`high`），可直接贴入 PR Description 或飞书 CODEOWNERS 评审卡片：

```markdown
## Invar Architecture Diff (base: `HEAD`)
- Risk Level: `medium`
- `[added] component`: `mqserver` (root=`internal/mqserver`, composedBy=`[cmd/acme-mqserver/**]`)
- `[added] archetype_binding`: `mqserver-mq-consumers` (uses=`event/mq-consumer`)
```

## 自动同步的 `.invar/architecture.yaml` 与 `.invar/config.yaml` 解剖

理解 `blueprint.Apply` 在阶段 4 究竟同步了什么，有助于你在 Day-2 自信地扩展契约：

- **`.invar/config.yaml`**：
  - 自动配置 `go`（`./...`）与 `manifest` 驱动；当 Blueprint 中存在 `grpc` 或 `kratos` 服务时，自动将 `manifest.include` 扩展为 `["manifests/**", "pkg/api/**/*.proto"]`；
  - 当包含外部重型依赖（`gin`/`echo`/`grpc`/`kratos`/`controller-runtime`）时，自动放宽 `fast` Profile 超时至 `45s` 并启用 `[arch.*, archetype.*, suppression.*, go.*, manifest.*]`。
- **`.invar/architecture.yaml`**：
  - **严格全局不变量**：强制开启 `noDependencyCycles: true`、`requireFullUnitOwnership: true` 与 `requireDirectDepRegistry: true`。
  - **组件级 `upsertComp`**：按组件名增量合并 `composedBy`；已有组件不会重置你手工微调过的环定义。
  - **外部依赖精准围栏（`upsertConfined`）**：例如同时存在 Gin 与 Kratos 服务时，会分别写入 `INV-GIN-CONFINED`、`INV-KRATOS-CONFINED` 与 `INV-GRPC-CONFINED`，并将 Protobuf/Kubernetes 基础库自动合并进 `foundationalAllowlist`。
  - **PatternPack 绑定（`upsertBind`）**：将每个服务绑定到对应 Pack 的不变量与 `mustBeReachableFrom: ["cmd/<binaryName>/**"]`，确保新增的每一个 Handler、Watcher、Consumer 或 Controller 都受 `INV-ARCH-ORPHAN` 守护。

以包含 `acme-apiserver`（`transport: gin`）和 `acme-jobserver`（`archetype: jobserver`）的仓库为例，`invar blueprint apply` 自动同步出的 `.invar/architecture.yaml` 关键结构如下：

```yaml
apiVersion: invar.dev/v1alpha1
kind: ArchitectureMap
metadata:
  name: acme-architecture
spec:
  globalInvariants:
    noDependencyCycles: true
    requireFullUnitOwnership: true
    requireDirectDepRegistry: true
    compositionRoots:
      - cmd/acme-apiserver/**
      - cmd/acme-jobserver/**
  externalDependencies:
    confined:
      - id: INV-GIN-CONFINED
        packages: ["github.com/gin-gonic/gin", "github.com/gin-gonic/gin/**"]
        allowIn: ["cmd/acme-apiserver/**", "internal/apiserver/server/**", "internal/apiserver/handler/**"]
  components:
    - name: apiserver
      root: internal/apiserver
      composedBy: ["cmd/acme-apiserver/**"]
      pattern: hexagonal
      rings:
        domain:  { paths: ["internal/apiserver/model/**"], purity: stdlib-only }
        biz:     { paths: ["internal/apiserver/biz/**"], allowRings: ["domain"], purity: foundational-only }
        store:   { paths: ["internal/apiserver/store/**"], allowRings: ["domain"] }
        handler: { paths: ["internal/apiserver/handler/**"], allowRings: ["domain", "biz"], requireReachableFromComposedBy: true }
        server:  { paths: ["internal/apiserver/server/**"], allowRings: ["domain", "biz", "store", "handler"], requireReachableFromComposedBy: true }
    - name: jobserver
      root: internal/jobserver
      composedBy: ["cmd/acme-jobserver/**"]
      pattern: hexagonal
      rings:
        watchers: { paths: ["internal/jobserver/watcher/**"], isolateSiblings: true, requireReachableFromComposedBy: true }
        runtime:  { paths: ["internal/jobserver/runtime/**"], allowRings: ["watchers"], requireReachableFromComposedBy: true }
  archetypeBindings:
    - id: apiserver-gin-resources
      uses: service/gin-resource
      with: { serviceRoot: internal/apiserver, mustBeReachableFrom: ["cmd/acme-apiserver/**"] }
    - id: jobserver-async-jobs
      uses: worker/async-job
      with: { workerRoot: internal/jobserver, mustBeReachableFrom: ["cmd/acme-jobserver/**"] }
```

## 通过 MCP `invar_blueprint_apply` 让 Agent 安全扩容

在 AI 协作流程中，当用户提出「帮我在当前平台里加一个 Kratos 订单服务」时，Coding Agent 无需手写几十个样板文件，标准动作只有三步：

1. 在 `.invar/blueprint.yaml` 中添加新服务条目；
2. 先调用 MCP 工具 `invar_blueprint_apply(dryRun=true)` 确认影响清单与零误覆盖；
3. 调用 `invar_blueprint_apply(dryRun=false)` 落盘并自动同步 `.invar/architecture.yaml`，随后用 `invar_arch_diff` 汇报契约变更并用 `invar_verify` 闭环验证。

> **注意**：`invar_blueprint_apply` MCP 工具刻意将 `force` 固定为 `false`，从协议层杜绝 Agent 误覆盖已有业务槽位。

## 本地验证与门禁闭环

```bash
# 1. 验证 .invar/ 全部契约合法性
invar policy validate

# 2. 检查当前工作区相对 HEAD 的架构契约增量
invar arch diff HEAD

# 3. 静态全图检查（确保多服务之间零越界跨包、零未认领包、零孤儿组件）
invar check --profile fast --scope full

# 4. 使用生成的 Makefile 构建全部二进制并跑竞态测试
make build
make test

# 5. 执行完整 T3 任务验证并封存 evidenceDigest
invar verify --profile task --scope full
```

## 常见失败路径

1. **编辑 `.invar/blueprint.yaml` 新增服务后运行 `apply` 报字段非法**
   - **症状**：命令返回退出码 `2`，提示 `yaml: unmarshal errors: field ... not found` 或 `unsupported webserver transport`。
   - **根因**：Blueprint 解析使用 `DecodeStrictYAML` 严格解码，拼错键名（如把 `binaryName` 写成 `binary_name`）或传了不在枚举内的 `transport`/`runtime` 会立即失败。
   - **规则 ID**：Blueprint Schema 严格解码校验（`ExitIncomplete`）。
   - **修复**：核对 `camelCase` 字段名与枚举值（`transport`: `http|gin|echo|grpc|kratos`；`runtime`: `portable|controller-runtime`），先跑 `invar blueprint apply --dry-run` 确认通过。

2. **增量新增服务后，`Makefile` 的 `BINS` 列表没有自动把新二进制加进去**
   - **症状**：运行 `make build` 时旧二进制正常编译，但新加的 `acme-mqserver` 不在 `BINS` 中。
   - **根因**：`invar blueprint apply` 默认跳过已存在的 `Makefile` / `scripts/make-rules/golang.mk` 以免覆盖你手工定制的构建规则。
   - **规则 ID**：FileManager 非破坏性写入策略（`OpSkipped`）。
   - **修复**：手动将新 `binaryName` 追加到 `BINS ?=`（或确认无手工定制后针对性合并 `invar blueprint apply --dry-run` 预览差异）。

3. **在 `apiserver` 与 `jobserver` 之间直接互相 `import internal/...`**
   - **症状**：`invar check --profile edit` 报跨组件越界导入。
   - **根因**：Blueprint 为每个服务创建了独立的 `components` 单元，`internal/<svcA>` 不允许直接导入 `internal/<svcB>` 的私有环。
   - **规则 ID**：`INV-ARCH-HEX` / `INV-ARCH-ISO`。
   - **修复**：跨服务共享的契约类型或客户端放到 `pkg/`（例如 `pkg/api/`），或通过 RPC / 数据库任务表 / MQ 事件解耦，禁止 `internal/` 间直接穿透。

4. **两个服务误配了相同的 `name` 或 `binaryName`**
   - **症状**：`invar blueprint apply` 拒绝执行并提示 `duplicate service name` 或 `duplicate service binaryName`。
   - **根因**：每个服务在 `internal/<name>` 与 `cmd/<binaryName>` 下独占目录命名空间。
   - **规则 ID**：`validateBlueprint` 拓扑唯一性校验（`ExitIncomplete`）。
   - **修复**：为不同服务分配唯一的 `name`（小写扁平标识）和 `binaryName`（如 `acme-apiserver`、`acme-rpcapi`）。

5. **给多服务仓库加入 gRPC/Kratos 服务后直接跑 `invar check` 报缺少伴生文件**
   - **症状**：`invar check --profile fast` 报 `PACK-GRPC-PROTO-COMPANIONS` 或 `PACK-KRATOS-PROTO-COMPANIONS` 错误。
   - **根因**：Blueprint 写入了起始 `.proto` 文件，但不会替你调用外部 `protoc` 编译器生成 `.pb.go`。
   - **规则 ID**：`PACK-GRPC-PROTO-COMPANIONS` / `PACK-KRATOS-PROTO-COMPANIONS`。
   - **修复**：执行 `make proto && go mod tidy` 生成 Go 绑定文件后重跑 `invar check --profile fast`。

## 本章小结

- **生而受治的多服务编排**：`.invar/blueprint.yaml` 用一份声明同时驱动 8 种后端服务原型、构建/容器/部署产物以及 `.invar/architecture.yaml` 架构契约，彻底告别静态被动账本。
- **安全的增量扩容**：重复运行 `invar blueprint apply` 跳过已有业务文件、仅脚手架新服务并增量 Upsert 架构契约；配合 `invar arch diff HEAD` 让每一次服务拓扑演进都可审查。
- **自动化协作闭环**：`invar arch graph --format mermaid` 提供全局拓扑可视化，MCP `invar_blueprint_apply` 让 Coding Agent 在零覆盖风险下完成多服务扩容。

[下一章：04丨开发状态驱动的异步任务服务（JobServer）](04-async-job-service.md)
