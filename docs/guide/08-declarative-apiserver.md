# 08丨开发声明式聚合 API Server（kube-apiserver 风格）

声明式 API 的本质不是“用 YAML 替代 JSON 调接口”，而是将**期望状态（`Spec`）**与**观测状态（`Status`）**彻底解耦：用户或上层系统只向主资源端点声明目标状态，控制循环异步驱动现实向目标收敛，并通过独立的 `/status` 子资源端点回写观测结果。`kube-apiserver` 之所以能撑起整个 Kubernetes 控制面，在于它把资源注册、版本转换、默认值填充、准入校验、策略隔离（`Strategy`）、表格渲染与持久化（`etcd`）抽象为可复用的框架，业务方只需聚焦资源模型与不变量。

在 `github.com/acme/cloudops` 多服务平台中，本章将使用 Invar 的 `blueprint`（`archetype: apiserver`）与 `k8s/apiserver-group` PatternPack，构建 `acme-apiserver`（域后缀 `acme.io`），并通过 `bootstrap-group` 与 `add-kind` 两个生命周期动作演进 `compute.acme.io/v1alpha1` 资源组，同时追踪 Day-2 治理阶段 Invar 如何通过 `go.k8s-strategy`、`go.k8s-table-cells`、`go.exported-doc`、`go.generated-header` 与 `INV-ARCH-ORPHAN` 锁死声明式 API 的每一条工程边界。

---

## 声明式 API 的三大支柱与架构选型

一个生产级声明式资源必须立稳三根支柱：

1. **`Spec` / `Status` 写路径物理隔离**：客户端调用 `PUT/PATCH /apis/compute.acme.io/v1alpha1/namespaces/{ns}/clusters/{name}` 只能改 `Spec` 与用户元数据，无法伪造 `Status`；控制器调用 `.../clusters/{name}/status` 只能写 `Status`，无法篡改 `Spec`、`Labels`、`Finalizers` 或 `OwnerReferences`。
2. **`metadata.generation` 与 `status.observedGeneration` 收敛契约**：主端点在创建时将 `Generation` 置为 `1`，之后仅在 `Spec` 语义变化时递增 `Generation`；控制器处理完对应版本后将 `Status.ObservedGeneration` 推进至该值。业务层**严禁**将 `metadata.resourceVersion` 用作业务版本号或乐观锁（对应规范 `K8S-API-002`，因 `etcd` 压缩、迁移或状态写入均会改变 `resourceVersion`）。
3. **Hub-and-Spoke 多版本无损转换**：外部多版本 Spoke（`v1alpha1`、`v1beta1`、`v1`）负责线协议序列化与默认值填充，内部无版本 Hub（`pkg/apis/compute/`）作为所有校验、`Strategy` 与存储的唯一规范表示，避免版本间 `O(N^2)` 两两转换爆炸。

### 聚合 API Server vs 原生 CRD 选型矩阵

Kubernetes 扩展声明式 API 存在两条路径，切忌因“更底层”而盲目选择聚合 API Server：

| 维度 | 聚合 API Server（`k8s/apiserver-group`） | 原生 CRD + Operator（`k8s/native-crd-group`） |
| :--- | :--- | :--- |
| **域名约定** | `<group>.<domain>`（如 `compute.acme.io`） | `<group>.k8s.<domain>`（如 `workload.k8s.acme.io`） |
| **存储与部署** | 独立进程 + 独立 `etcd` 前缀（`/registry/acme.io`）或自定义存储后端 | 复用宿主集群 `kube-apiserver` 与 `etcd`，零额外存储运维 |
| **类型拓扑** | 强制内部 Hub + 外部 Spoke + `defaults.go` + `fuzzer` + `roundtrip_test.go` | 仅外部版本化类型 + OpenAPI v3 CRD YAML（**禁止**内部 Hub） |
| **定制能力** | 任意自定义 `Strategy`、子资源（`/status`、`/scale`、`/exec`）、自定义 `TableConvertor`、独立扩缩容 | 受限于 OpenAPI v3 Schema / CEL 校验与通用存储语义 |
| **Invar 反混用门禁** | `PACK-APISERVER-NO-CRD-MANIFEST`（禁止生成 `manifests/crd/*<group>*.yaml`） | `PACK-CRD-NO-INTERNAL-HUB`（禁止创建内部 Hub 或 `internal/apiserver/registry/`） |
| **适用场景** | 平台级独立控制面、超大规模高频对象、非 etcd/定制存储语义 | 面向集群交付的应用扩展、运维自动化（详见第 10 章） |

### 请求链路与脚手架/门禁双通路

```mermaid
flowchart LR
    subgraph ReqPath["运行时请求链路（kubectl / Clientset）"]
        direction TB
        C["Client / kubectl apply"] --> G["GenericAPIServer (AuthN / AuthZ / Admission)"]
        G --> P["RESTStorageProvider (ResourceEnabled 门控)"]
        P --> M["Main REST Store (clusters)"]
        P --> S["StatusREST Store (clusters/status)"]
        M --> MS["Strategy (清/保 Status, 递增 Generation)"]
        S --> SS["StatusStrategy (保 Spec + ResetObjectMetaForStatus)"]
        MS --> E[("genericregistry.Store / etcd (/registry/acme.io/...)")]
        SS --> E
    end

    subgraph GenPath["Invar 脚手架与门禁链路（T0 → T3）"]
        direction TB
        T0["T0: invar arch map + invar pack explain k8s/apiserver-group"] --> BP["invar blueprint apply (同步 architecture.yaml)"]
        BP --> NEW["invar new k8s/apiserver-group (--action=bootstrap-group | add-kind)"]
        NEW --> CODEGEN["代码生成与单测 (deepcopy/conversion/defaults/openapi + roundtrip_test)"]
        CODEGEN --> GATE["T2/T3 门禁 (go.k8s-strategy / go.k8s-table-cells / go.exported-doc / INV-ARCH-ORPHAN)"]
    end

    GenPath -. "生成并守卫类型、Strategy 与 Wiring" .-> P
```

---

## T0 探勘与蓝图引导：构建受治理的 `acme-apiserver`

遵循 Invar 四阶段工作流，动手前先在 T0 阶段查阅契约与 Decision Contract，而不是凭记忆堆目录：

```bash
# 1. 查看 k8s/apiserver-group 的 Decision Contract、动作、Editable Slots 与不变量
invar pack explain k8s/apiserver-group

# 2. 按需展开详细设计参考（Hub-Spoke 设计 / k8s.io/apiserver 生产接线）
invar pack explain k8s/apiserver-group --section crd-api-design
invar pack explain k8s/apiserver-group --section apiserver-rest-wiring

# 3. 查阅自动触发的 ConventionCard 及其 Playbook
invar convention k8s/apiserver-and-crd
invar convention k8s/apiserver-and-crd --playbook hub-spoke-and-rest
```

`invar pack explain k8s/apiserver-group` 的 `decisionContract` 会在编码前强迫你明确三个不可逆事实：
- `action`：全新 API 组（`bootstrap-group`）还是向已有组追加 Kind（`add-kind`）？
- `scope_and_gc`：命名空间级还是集群级，删除策略是 `DeleteDependents` 还是 `OrphanDependents`？
- `optional_scalars`：哪些可选标量（`int32`、`bool`、`string`）存在合法零值且带默认值，必须在外部 Spoke 中**指针化**？

### 使用 `.invar/blueprint.yaml` 一次性落地服务与架构契约

在 `github.com/acme/cloudops` 仓库中配置 `.invar/blueprint.yaml`（可与 Web/Job/MQ 服务并存，此处聚焦 `apiserver` 服务）：

```yaml
apiVersion: invar.dev/v1alpha1
kind: Blueprint
metadata:
  name: acme
  modulePath: github.com/acme/cloudops
  shortDescription: "Acme CloudOps declarative control plane"
  image:
    registryPrefix: ghcr.io/acme
    dockerfileMode: multi-stage
    distrolessMode: auto
  deploymentMethod: kubernetes
  makefileMode: structured
spec:
  services:
    - name: apiserver
      binaryName: acme-apiserver
      archetype: apiserver
      domain: acme.io
      apiVersion: v1alpha1
      groups: [compute]
      starterKind: Cluster
```

执行蓝图应用（支持先 `--dry-run` 预览）：

```bash
invar blueprint apply --dry-run
invar blueprint apply
```

`invar blueprint apply` 做了两件传统一次性脚手架做不到的事：
1. **原子生成完整初始切片**：调用内置 `k8s/apiserver-group`（`bootstrap-group` 动作）创建 `pkg/apis/compute/`、`internal/apiserver/registry/compute/`、`cmd/acme-apiserver/main.go`、`configs/acme-apiserver.yaml`、`Makefile`、`build/docker/acme-apiserver/Dockerfile` 与 `manifests/deploy/acme-apiserver.yaml`。
2. **同步“生而受治理”的 `.invar/architecture.yaml`**：自动将 `cmd/acme-apiserver/**` 注册为 `compositionRoots`，认领 `pkg/apis/**` 与 `internal/apiserver` 组件，并绑定 `apiserver-apiserver-groups` 规则包（`uses: k8s/apiserver-group`，`groupDomainPattern: '[a-z0-9]+\.acme\.io'`，`mustBeReachableFrom: ["cmd/acme-apiserver/**"]`）。

### 增量演进：使用 `--action=add-kind` 追加同组资源

当需要向已有 `compute` 组追加第二个资源 `NodePool` 时，**切忌**重复运行 `bootstrap-group` 或手工复制黏贴。先用 `invar arch map` 确认边界，再使用 `--action=add-kind`：

```bash
invar arch map pkg/apis/compute
invar new k8s/apiserver-group \
  --action=add-kind \
  -p group=compute \
  -p version=v1alpha1 \
  -p kind=NodePool \
  -p domain=acme.io \
  -p apisRoot=pkg/apis \
  -p registryRoot=internal/apiserver/registry \
  -p modulePath=github.com/acme/cloudops
```

`--action=add-kind` 只生成 Kind 级文件（`node_pool_types.go`、`validation_node_pool.go`、`node_pool_conversion.go`、`nodepool/strategy.go`、`nodepool/storage/storage.go` 等），自动跳过已存在的组级 Plumbing（`doc.go`、`register.go`、`install/install.go`、`fuzzer/fuzzer.go`、`rest/storage_compute.go`），并输出清晰的 `wiringChecklist`：
1. 在 `pkg/apis/compute/register.go` 与 `pkg/apis/compute/v1alpha1/register.go` 的 `addKnownTypes` 中追加 `&NodePool{}` 与 `&NodePoolList{}`；
2. 在 `pkg/apis/compute/v1alpha1/defaults.go` 中补充 `SetDefaults_NodePool`，按需更新 `fuzzer/fuzzer.go`；
3. 在 `internal/apiserver/registry/compute/rest/storage_compute.go` 中将 `"nodepools"` 与 `"nodepools/status"` 挂载到 `ResourceEnabled` 门控映射中；
4. 重新执行代码生成（切勿手写 `zz_generated.*`）。

---

## 深入核心骨架：Fill Slots 与 Protected Plumbing

`k8s/apiserver-group` 将产物严格划分为 **Protected Plumbing**（`doc.go` 组级标记头、Hub/Spoke 物理隔离结构、`/status` 元数据复位机制——禁止随意破坏）与 **6 个 Editable Slots**（业务逻辑演进区）。

### 1. Hub-and-Spoke 类型与指针化默认值（`SLOT-INTERNAL-HUB-TYPES` / `SLOT-VERSIONED-SPOKE-TYPES`）

内部 Hub 类型位于 `pkg/apis/compute/cluster_types.go`，用于内存态校验与存储，**严禁**携带 `json:` 或 `protobuf:` 标签（由 `PACK-APISERVER-INTERNAL-NO-JSON` 强制检查）：

```go
// pkg/apis/compute/cluster_types.go
package compute

// Cluster is the unversioned internal Hub representation.
type Cluster struct {
	ObjectMeta
	// Spec defines the desired state of Cluster.
	Spec ClusterSpec
	// Status defines the observed state of Cluster.
	Status ClusterStatus
}

// ClusterSpec defines desired state in canonical internal form.
type ClusterSpec struct {
	// Replicas is the desired control-plane node count.
	Replicas int32
	// AutoUpgrade controls whether minor version patches roll out automatically.
	AutoUpgrade bool
	// Description summarizes the desired Cluster intent.
	Description string
}
```

外部 Spoke 类型位于 `pkg/apis/compute/v1alpha1/cluster_types.go`，面向线协议与 OpenAPI 发现，**必须**具备显式 `json:` 标签（`PACK-APISERVER-VERSIONED-JSON`），且每个导出类型、常量、函数与结构体字段都需以精确标识符开头的文档注释（`PACK-APISERVER-EXPORTED-DOCS`）：

```go
// pkg/apis/compute/v1alpha1/cluster_types.go
package v1alpha1

// ClusterSpec defines desired state for Cluster.
type ClusterSpec struct {
	// Replicas is the desired control-plane node count; nil defaults to 3, while 0 explicitly scales to zero.
	// +optional
	Replicas *int32 `json:"replicas,omitempty"`
	// AutoUpgrade controls automatic minor patching; nil defaults to true, while false explicitly disables it.
	// +optional
	AutoUpgrade *bool `json:"autoUpgrade,omitempty"`
	// Description summarizes the desired configuration.
	// +optional
	Description string `json:"description,omitempty"`
}
```

为什么 `Replicas` 和 `AutoUpgrade` 在 Spoke 里是 `*int32`/`*bool`，在 Hub 里却是 `int32`/`bool`？因为用户显式传入 `replicas: 0` 或 `autoUpgrade: false` 时，非指针类型在反序列化后无法区分“未填”与“显式填零值”。配合永久存在的 `pkg/apis/compute/v1alpha1/defaults.go`（`PACK-APISERVER-COMPANION-HUB` 强制要求存在）：

```go
// pkg/apis/compute/v1alpha1/defaults.go
package v1alpha1

// SetDefaults_ClusterSpec applies defaults to ClusterSpec without clobbering explicit zero values.
func SetDefaults_ClusterSpec(spec *ClusterSpec) {
	if spec.Replicas == nil {
		defaultReplicas := int32(3)
		spec.Replicas = &defaultReplicas
	}
	if spec.AutoUpgrade == nil {
		enabled := true
		spec.AutoUpgrade = &enabled
	}
}
```

> **提示（生产 `k8s.io/apimachinery` 接入）**：`k8s/apiserver-group` 默认生成零第三方依赖的可编译骨架，确保无外网也能通过 `go test` 与 `invar pack test`。接入真实 `k8s.io/apiserver` 时，按 `invar pack explain k8s/apiserver-group --section crd-api-design` 嵌入 `metav1.TypeMeta` / `metav1.ObjectMeta`、保留 `// +genclient` 与 `// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object` 标记，并运行 `deepcopy-gen`、`defaulter-gen`、`conversion-gen`、`client-gen`、`lister-gen`、`informer-gen`、`openapi-gen`。

### 2. 内部校验、Fuzzer 与 RoundTrip 测试（`SLOT-DEFAULTS-AND-VALIDATION` / `SLOT-HUB-CONVERSION`）

所有创建、更新、不可变字段和 `/status` 合法性规则统一写在内部 Hub 的 `pkg/apis/compute/validation/validation_cluster.go` 中。接入 `k8s.io/apimachinery/pkg/util/validation/field` 时返回聚合 `field.ErrorList`，一次性向调用方暴露所有非法字段路径，避免“改一个错再报下一个错”：

```go
// 生产 k8s.io/apimachinery 风格示例（对应 validation_cluster.go 的 SLOT-DEFAULTS-AND-VALIDATION）
func ValidateClusterUpdate(obj, old *compute.Cluster) field.ErrorList {
	allErrs := ValidateCluster(obj)
	allErrs = append(allErrs, apivalidation.ValidateImmutableField(
		obj.Spec.NetworkCIDR, old.Spec.NetworkCIDR, field.NewPath("spec", "networkCIDR"),
	)...)
	return allErrs
}
```

而 `pkg/apis/compute/fuzzer/fuzzer.go` 与 `pkg/apis/compute/install/roundtrip_test.go`（由 `PACK-APISERVER-GROUP-COMPANIONS` 强制伴生）构成多版本转换的黄金防线：每次新增字段后，运行 `go test ./pkg/apis/compute/install/...`，随机构造 Hub 对象执行 `Hub → Spoke → Hub` 往返转换并做深度等价断言。任何漏写转换逻辑或丢字段的 Bug 都会在毫秒级单元测试中直接暴露。

### 3. Strategy 与 `/status` 隔离（`SLOT-REST-STRATEGY`）

`internal/apiserver/registry/compute/cluster/strategy.go` 是声明式写语义的真正守护者。Invar 内置的 `go.k8s-strategy` AST 分析器会在每次编辑时逐项验证下述不变量：

```go
// internal/apiserver/registry/compute/cluster/strategy.go
func (Strategy) GetResetFields() []string { return []string{"status"} }

func (Strategy) PrepareForCreate(_ context.Context, obj *compute.Cluster) {
	obj.Status = compute.ClusterStatus{} // 禁止客户端创建时伪造观测状态
	obj.Generation = 1                   // 声明式期望版本号从 1 起步
}

func (Strategy) PrepareForUpdate(_ context.Context, obj, old *compute.Cluster) {
	obj.Status = old.Status // 主端点更新严禁覆盖控制器回写的 Status
	obj.Generation = old.Generation
	if !reflect.DeepEqual(old.Spec, obj.Spec) {
		obj.Generation = old.Generation + 1
	}
}

func (StatusStrategy) GetResetFields() []string { return []string{"metadata", "spec"} }

func (StatusStrategy) PrepareForUpdate(_ context.Context, obj, old *compute.Cluster) {
	obj.Spec = old.Spec // /status 子资源更新严禁篡改用户声明的 Spec
	compute.ResetObjectMetaForStatus(&obj.ObjectMeta, &old.ObjectMeta)
}
```

注意 `StatusStrategy.PrepareForUpdate` 中的 `ResetObjectMetaForStatus`（在真实 `k8s.io/apimachinery` 中对应 `metav1.ResetObjectMetaForStatus`）：缺少这一行时，仅拥有 `clusters/status` 权限的控制器或组件可以通过 `/status` 端点偷偷修改 `Labels`、`Annotations`、`Finalizers` 或 `OwnerReferences`，直接击穿多租户标签隔离与 GC 级联删除语义。

### 4. Storage 子包、`TableConvertor` 与 `RESTStorageProvider`（`SLOT-REST-STORAGE`）

`PACK-APISERVER-STORAGE-SUBPACKAGE` 强制每个 `<kind>/strategy.go` 配对独立的 `<kind>/storage/storage.go` 子包：

- **`StatusREST.Destroy()` 必须为空操作（no-op）**：因为 `StatusREST` 复用主 `REST` 持有的底层 `genericregistry.Store`（即 `statusStore := ptr.Clone(store)`），若两个端点的 `Destroy()` 同时关闭底层 `etcd` 存储连接会引发 double-close 竞态。
- **`TableConvertor` 的 `DeepCopyJSONValue` 类型安全**：`kubectl get clusters` 通过 `metav1.TableRow.Cells` 渲染表格。Kubernetes 序列化路径会调用 `runtime.DeepCopyJSONValue`，该函数**仅支持** `string`、`int64`、`bool`、`float64`、`json.Number`、`[]any`、`map[string]any` 与 `nil`。一旦塞入 `int`、`int32` 或未强转的自定义枚举类型（如 `ClusterPhase`），**编译完全通过，但在第一次 `kubectl get` 时直接触发 runtime panic**！

```go
// internal/apiserver/registry/compute/cluster/storage/storage.go
func (r *REST) ConvertToTable(items []compute.Cluster) []TableRow {
	rows := make([]TableRow, 0, len(items))
	for _, item := range items {
		rows = append(rows, TableRow{
			// 必须显式转为 string(...) 和 int64(...)，通过 go.k8s-table-cells 静态门禁
			Cells: []any{item.Name, string(item.Status.Phase), int64(item.Generation)},
		})
	}
	return rows
}
```

最后，在组级 `internal/apiserver/registry/compute/rest/storage_compute.go` 中以 `ResourceEnabled` 门控同时注册 `"clusters"` 与 `"clusters/status"`，并在 `cmd/acme-apiserver/main.go` 组合根中导入 `_ "github.com/acme/cloudops/pkg/apis/compute/install"`、注入 `computerest.RESTStorageProvider{}` 与 `GetOpenAPIDefinitions`，确保所有新资源从组合根可达（`PACK-APISERVER-REACHABLE` / `INV-ARCH-ORPHAN`）。

---

## Day-2 架构治理：Invar 静态门禁全览

代码写完并不是结束；后续团队成员或 AI Agent 每次新增字段、改 `Strategy` 或加自定义列，Invar 的 T1/T2/T3 门禁都会自动拦截退化：

| 规则 ID | 触发阶段 | 分析器 | 守卫的真实线上事故 |
| :--- | :--- | :--- | :--- |
| `PACK-APISERVER-GROUP-MARKER` | completion | `go.comment-marker` | `doc.go` 缺少 `// +groupName=<group>.acme.io`，导致 codegen 与 OpenAPI 组名错乱 |
| `PACK-APISERVER-INTERNAL-NO-JSON` | completion | `go.struct-tags` | 内部 Hub 误加 `json:` 标签，破坏 Hub-Spoke 边界 |
| `PACK-APISERVER-VERSIONED-JSON` | completion | `go.struct-tags` | 外部 Spoke 漏写 `json:` 标签，线协议退化为 Go 大驼峰字段名 |
| `K8S-API-001` / `PACK-APISERVER-STRATEGY-ISOLATION` | per-edit / completion | `go.k8s-strategy` | 漏清 `Status`、漏保 `Spec`、漏调 `ResetObjectMetaForStatus` 或 `GetResetFields` 缺失 |
| `K8S-API-005` / `PACK-APISERVER-TABLE-CELLS` | per-edit / completion | `go.k8s-table-cells` | `TableRow.Cells` 传入 `int`/`int32`/命名枚举导致 `kubectl get` 运行期 panic |
| `K8S-API-004` / `PACK-APISERVER-GENERATED-HEADER` | per-edit / completion | `go.generated-header` | AI Agent 手写伪造 `zz_generated.*.go`，缺失 `// Code generated ... DO NOT EDIT.` 头 |
| `PACK-APISERVER-EXPORTED-DOCS` | completion (warn) | `go.exported-doc` | 导出字段或类型缺注释导致 `kubectl explain` 描述空白 |
| `PACK-APISERVER-NO-CRD-MANIFEST` | pre-write / completion | `archetype.forbid-files` | 把聚合 APIServer 组误生成原生 CRD YAML，造成集群 API 路由冲突 |
| `PACK-APISERVER-COMPANION-HUB` / `GROUP-COMPANIONS` / `STORAGE-SUBPACKAGE` | completion | `archetype.companion-files` | 漏建内部 Hub、`defaults.go`、`fuzzer`、`roundtrip_test.go`、`validation/` 或 `storage/` |
| `PACK-APISERVER-REACHABLE` / `INV-ARCH-ORPHAN` | completion | `arch.reachability` | 新增 API 版本或 Storage 游离于 `cmd/acme-apiserver/**` 之外形成孤岛代码 |

---

## 本地验证与门禁闭环

验证分为**零外部基础设施验证**（本地与 CI 默认必跑）和**可选本地 `etcd` / 集群集成验证**两层：

```bash
# 第一层：零基础设施验证（无需 etcd 或 Kubernetes 集群）
invar guard --pre-write internal/apiserver/registry/compute/nodepool/strategy.go
invar check --profile edit --file internal/apiserver/registry/compute/nodepool/strategy.go
invar check --profile fast
go test -race -count=1 ./pkg/apis/compute/... ./internal/apiserver/registry/compute/...
invar verify --profile task

# 第二层（可选，接入真实 k8s.io/apiserver + 本地 etcd 进程时执行）
# 1. 运行代码生成并校验无漂移（需本地安装 deepcopy-gen / conversion-gen / defaulter-gen / openapi-gen）
# ./hack/update-codegen.sh
# 2. 启动本地 etcd 与 acme-apiserver 后，通过 kubectl 验证 CRUD 与 /status 隔离：
# kubectl --server=https://127.0.0.1:6443 --insecure-skip-tls-verify explain cluster.spec
# kubectl --server=https://127.0.0.1:6443 --insecure-skip-tls-verify get clusters -n default
```

---

## 常见失败路径

1. **`kubectl get clusters` 运行期直接 panic：`cannot deep copy int32`**
   - **根因**：在 `ConvertToTable` 中直接向 `TableRow.Cells` 追加了 `item.Spec.Replicas`（`int32`）或自定义 `ClusterPhase` 枚举类型，而 `runtime.DeepCopyJSONValue` 不接受非 `int64`/`string` 标量。
   - **拦截规则**：`K8S-API-005` / `PACK-APISERVER-TABLE-CELLS`（`go.k8s-table-cells`）。
   - **修复**：在装入 `Cells` 前显式强转 `int64(item.Spec.Replicas)` 与 `string(item.Status.Phase)`。

2. **客户端 `PUT` 更新 `Spec` 时顺带改写了 `Status`，或 `/status` 写入误清了 `Finalizers`**
   - **根因**：`Strategy.PrepareForUpdate` 未赋值 `obj.Status = old.Status`，或 `StatusStrategy.PrepareForUpdate` 未调用 `ResetObjectMetaForStatus(&obj.ObjectMeta, &old.ObjectMeta)` 及未在 `GetResetFields()` 中声明 `metadata` 与 `spec`。
   - **拦截规则**：`K8S-API-001` / `PACK-APISERVER-STRATEGY-ISOLATION`（`go.k8s-strategy`）。
   - **修复**：补齐双端 Strategy 隔离赋值与 `GetResetFields()`，并用 `strategy_test.go` 验证主写与 `/status` 写互不污染。

3. **同组追加第二个 Kind（`NodePool`）后，`roundtrip_test` 或启动期报 `no kind is registered`**
   - **根因**：执行 `--action=add-kind` 后忘记按 `wiringChecklist` 将 `&NodePool{}` / `&NodePoolList{}` 追加进 `pkg/apis/compute/register.go` 与 `v1alpha1/register.go`，或未在 `storage_compute.go` 中挂载。
   - **拦截规则**：`PACK-APISERVER-REACHABLE` / `INV-ARCH-ORPHAN`（未接入组合根时拦截）+ `roundtrip_test.go`。
   - **修复**：同步补齐 Hub/Spoke 两个 `register.go` 与 `rest/storage_compute.go`，并运行 `go test ./pkg/apis/compute/install/...`。

4. **AI Agent 为图省事手工创建或修改 `zz_generated.deepcopy.go`**
   - **根因**：跳过 codegen 脚本直接手写 `zz_generated.*`，遗漏标准头部或与最新字段脱节。
   - **拦截规则**：`K8S-API-004` / `PACK-APISERVER-GENERATED-HEADER`（`go.generated-header`）。
   - **修复**：删除手写文件，执行仓库 codegen 脚本重新生成，并在 CI 中对比 codegen 漂移。

5. **聚合 API 组下误放了 `manifests/crd/compute_clusters.yaml` 或新建未认领包 `internal/apiserver/helper`**
   - **根因**：混淆了聚合 APIServer 与原生 CRD 的交付边界，或未在 `.invar/architecture.yaml` 声明目录归属。
   - **拦截规则**：`PACK-APISERVER-NO-CRD-MANIFEST` / `INV-ARCH-UNCLAIMED`。
   - **修复**：聚合 APIServer 资源通过 `APIService` 而非 CRD 注册，删除冗余 CRD 清单；新增内部子包前先检查 `invar guard --pre-write`。

---

## 本章小结

- 声明式 API Server 的可靠性建立在 **Hub/Spoke 分离**、`Generation` vs `ObservedGeneration` 契约，以及 **主端点与 `/status` 端点 `Strategy` 双向隔离** 之上。
- 通过 `.invar/blueprint.yaml`（`archetype: apiserver`）与 `invar new k8s/apiserver-group --action=bootstrap-group|add-kind`，`acme-apiserver` 从第一行代码起即拥有完整伴生件（`defaults.go`、`validation/`、`fuzzer/`、`roundtrip_test.go`、`storage/`）与 `.invar/architecture.yaml` 约束绑定。
- Day-2 演进期间，`go.k8s-strategy`、`go.k8s-table-cells`、`go.generated-header`、`go.exported-doc` 与 `INV-ARCH-ORPHAN` 把最隐蔽的运行期 panic、元数据越权和孤岛 API 提前转化为毫秒级确定性拦截。

[下一章：09丨开发聚合控制器管理器（kube-controller-manager 风格）](09-controller-manager.md)
