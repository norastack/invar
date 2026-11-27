# 09丨开发聚合控制器管理器（kube-controller-manager 风格）

声明式 API Server 解决了“把期望状态安全持久化”的问题，但让期望状态真正落地的引擎是**控制器（Controller）**。控制器的第一性原理是**水平触发（Level-Triggered）**：它不假设自己收到过每一条历史事件，也不把 `Reconcile` 当成“收到 Created 就建、收到 Updated 就改”的事件回调；每次唤醒都从本地 Informer 缓存读取对象的最新完整快照，计算当前现实与 `Spec` 之间的差值，幂等地推进一步，再通过 `/status` 子资源持久化观测结果。

但在工程实践里，很多团队犯的第一个架构错误就是**用同一套“带 Finalizer + 外部清理 + 轮询”的万能模板去写所有控制器**。结果只读观测控制器平白无故卡住命名空间删除，纯 K8s 子资源控制器和内建 GC 打架，多副本聚合控制器因为没有全量快照规划而出现副本抖动。

本章在 `github.com/acme/cloudops` 中构建 `acme-controller-manager`，展示 Invar 如何通过 `k8s/controller` 的 **4 种行为变体（`observer` / `owned-resource` / `external-lifecycle` / `aggregate`）**、基于 `// +invar:wiring:*` 锚点的幂等自动接线、版本化双层 `k8s/component-config`，以及 `go.k8s-reconciler` 静态门禁，打造可长期演进的聚合控制器管理器。

---

## 为什么不存在“万能控制器骨架”：4 种行为变体决策

执行 T0 探勘，先查看 `k8s/controller` 的 `decisionContract` 与选型表：

```bash
invar pack explain k8s/controller
invar pack explain k8s/controller --section controller-patterns
invar pack explain k8s/controller --section reconcile-and-testing
invar convention k8s/controller-and-operator --playbook reconcile-contract
```

`k8s/controller` 强制你在敲代码前根据**事实来源、对象归属与删除前义务**选择最小匹配的变体：

| 变体（`--variant`） | 典型业务场景（`acme-controller-manager`） | 是否需要 Finalizer | 是否生成 `provider.go` | 核心调谐机制 |
| :--- | :--- | :--- | :--- | :--- |
| **`observer`** | 观测引用的 Secret / 成员健康态并汇总 `Status`（如 `SecretWatch`） | **否** | 否 | 反向索引 `FieldIndexer` + `Watches()`，零子资源写操作 |
| **`owned-resource`** | 维护固定有界集合的 K8s 子资源（如 `Gateway` → ConfigMap + Deployment） | **否**（依赖 `ownerReferences` GC） | 否 | 确定性子资源命名 + `SetControllerReference` + `Owns()` |
| **`external-lifecycle`**（默认） | 管控外部云资源 / 跨平面运行时（如 `Cluster` 调谐云厂商 VPC/节点） | **是**（先落盘 Finalizer 再建外部资源） | **是**（`ProviderRegistry`） | Observe-First + 两阶段 Finalizer + `RequeueAfter` 轮询 + 确认消失后移除 Finalizer |
| **`aggregate`** | 维护可变数量子集（扩缩容、滚动发布预算、有状态序号、批处理计数，如 `NodePool`） | 仅在需要 Job 式完成态记账时使用 | 否 | 全量索引快照 → 确定性有界计划 → 期望追踪 / 记账 |

> **关键不变量（`K8S-CTRL-002`）**：`Status.ObservedGeneration` 表达的是“控制器已观测并评估过该版本 `Spec`”，它与 `Ready=True` 或资源完全收敛相互独立；`Finalizer` 仅用于保护**具体的删除前义务**（外部资源确认消失或批处理完成态记账），纯靠 Kubernetes 垃圾回收即可清理的子资源绝不要画蛇添足地加 Finalizer。

### 聚合控制器管理器拓扑与锚点接线全景

```mermaid
flowchart TD
    subgraph Entry["cmd/acme-controller-manager/ 组合根"]
        MAIN["main.go (SetupSignalHandler + app.Config)"] --> MGR["app/manager.go (ctrl.NewManager + healthz/readyz + RecoverPanic)"]
        MGR --> SCH["app/scheme.go (+invar:wiring scheme-imports / scheme-register)"]
        MGR --> REG["app/controllers.go (ControllerDescriptor + controller-descriptors)"]
    end

    subgraph Variants["internal/controller/compute/* （4 类 Reconciler 变体）"]
        V1["observer (只读索引聚合)"]
        V2["owned-resource (OwnerRef + Owns)"]
        V3["external-lifecycle (两步 Finalizer + ProviderRegistry)"]
        V4["aggregate (全量快照有界计划)"]
    end

    subgraph CompCfg["k8s/component-config （双层启动配置）"]
        SCFG["internal/controller/apis/config/ (共享配置 + 本地镜像结构体)"]
        DCFG["internal/controller/compute/apis/config/ (域内 v1beta1 + latest.Default)"]
    end

    REG --> V1 & V2 & V3 & V4
    SCFG -. "注入域内子配置块（禁止跨组 import）" .-> MGR
    DCFG -. "独立校验与转换" .-> V3
    V1 & V2 & V3 & V4 --> PATCH["r.client.Status().Patch (独立 /status 写路径)"]
```

---

## 蓝图引导与 `runtime: controller-runtime` vs `portable`

在 `.invar/blueprint.yaml` 中为 `acme-controller-manager` 声明 `archetype: controller-manager`。Invar 支持两种运行时模式：
- **`runtime: controller-runtime`**：直接生成真实的 `sigs.k8s.io/controller-runtime` 装配代码（`cmd/acme-controller-manager/app/{manager,scheme,controllers}.go`、`manager_wiring_test.go`、`envtest_test.go`）以及带 `// +invar:wiring:*` 锚点的 `pkg/apis/` 起始类型，并自动在 `go.mod` 与 `.invar/architecture.yaml` 的 `foundationalAllowlist` 中登记 `k8s.io/apimachinery/**`、`k8s.io/client-go/**`、`sigs.k8s.io/controller-runtime/**` 和 `github.com/go-logr/**`。
- **`runtime: portable`**（默认）：生成零外部依赖的纯标准库接口（`ResourceClient`、`StatusWriter`），适合无外网环境验证架构与状态机核心，或封装非 K8s 自定义控制循环。

真实 Kubernetes 生产项目直接选用 `runtime: controller-runtime`：

```yaml
# .invar/blueprint.yaml 片段（追加至 spec.services）
    - name: controller
      binaryName: acme-controller-manager
      archetype: controller-manager
      runtime: controller-runtime
      domain: acme.io
      apiVersion: v1alpha1
      groups: [compute]
      starterKind: Cluster
```

运行 `invar blueprint apply` 后，`cmd/acme-controller-manager/app/` 下会生成三份职责清晰的核心装配文件：

1. **`app/manager.go`**：构建 `ctrl.NewManager`，统一配置 `Scheme`、`Metrics`、`HealthProbeBindAddress`、`/healthz` & `/readyz` 探针、`LeaderElectionID: "acme-controller-manager.invar.dev"`，并开启 `RecoverPanic: &recoverPanic`（默认 `MaxConcurrentReconciles: 1`，避免盲目高并发打爆下游 API）。
2. **`app/scheme.go`**：内含 `scheme-imports` 与 `scheme-register` 两个锚点，把所有受监控的 GroupVersion 装入 `runtime.Scheme`。
3. **`app/controllers.go`**：定义 `ControllerDescriptor`（封装规范名 `Name`、`SetupWithManager` 与用于单测注入的 `NewReconcilerFunc`），并通过 `controller-imports` 和 `controller-descriptors` 锚点自动汇聚所有控制器。

```go
// cmd/acme-controller-manager/app/controllers.go（blueprint 生成的受控锚点文件）
type ControllerDescriptor struct {
	Name              string
	SetupWithManager  func(ctx context.Context, mgr ctrl.Manager, opts controller.Options) error
	NewReconcilerFunc func(cl client.Client) reconcile.Reconciler
}

func NewControllerDescriptors() []ControllerDescriptor {
	return []ControllerDescriptor{
		// +invar:wiring:begin controller-descriptors
		{
			Name: clusterctrl.ControllerName,
			SetupWithManager: func(ctx context.Context, mgr ctrl.Manager, opts controller.Options) error {
				return clusterctrl.NewReconciler(mgr.GetClient(), nil).SetupWithManager(ctx, mgr, opts)
			},
			NewReconcilerFunc: func(cl client.Client) reconcile.Reconciler {
				return clusterctrl.NewReconciler(cl, nil)
			},
		},
		// +invar:wiring:end controller-descriptors
	}
}
```

### 增量追加控制器与幂等 `wiringPatches`

现在按不同变体向 `acme-controller-manager` 追加多个控制器（假设 `pkg/apis/compute/v1alpha1/` 中已定义对应 Kind）：

```bash
# 1. 追加一个只读观测型控制器（无 Finalizer、无 Provider）
invar new k8s/controller \
  --variant=observer \
  -p group=compute -p kind=SecretWatch -p version=v1alpha1 -p domain=acme.io \
  -p controllerRoot=internal/controller -p binaryName=acme-controller-manager \
  -p runtime=controller-runtime -p modulePath=github.com/acme/cloudops

# 2. 追加一个可变副本聚合控制器（NodePool）
invar new k8s/controller \
  --variant=aggregate \
  -p group=compute -p kind=NodePool -p version=v1alpha1 -p domain=acme.io \
  -p controllerRoot=internal/controller -p binaryName=acme-controller-manager \
  -p runtime=controller-runtime -p modulePath=github.com/acme/cloudops
```

`invar new k8s/controller` 在生成 `internal/controller/compute/<kind>/{doc,controller,status,controller_test}.go` 后，会自动执行 4 条幂等 `wiringPatches`（通过 `dedupKey` 防重复写入）：
- `ctrl-scheme-import` & `ctrl-scheme-register` → 写入 `cmd/acme-controller-manager/app/scheme.go`；
- `ctrl-pkg-import` & `ctrl-descriptor-register` → 写入 `cmd/acme-controller-manager/app/controllers.go`。

**优雅降级（`WiringFallbacks`）**：如果你在存量仓库（没有 `// +invar:wiring:*` 锚点）中运行 `invar new`，Invar 不会粗暴覆盖或静默跳过，而是在 `ScaffoldResult.WiringFallbacks` 中逐条列出待手工接线的精确步骤，随后由 `PACK-CTRL-REACHABLE` 门禁确保最终接入组合根。

---

## 深入 Reconcile 状态机与 `Status().Patch` 隔离

以默认的 `external-lifecycle` 变体（`Cluster` 控制器）为例，模板把一次调谐切分为三个幂等分支，并留出 `SLOT-RECONCILE-STATE-MACHINE`、`SLOT-PROVIDER-BACKENDS` 与 `SLOT-STATUS-DERIVATION` 供业务填充：

```go
// internal/controller/compute/cluster/controller.go
func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	obj := &computev1alpha1.Cluster{}
	if err := r.client.Get(ctx, req.NamespacedName, obj); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	// 分支 1（删除）：必须先确认外部资源清理成功，再移除 Finalizer
	if !obj.DeletionTimestamp.IsZero() {
		if controllerutil.ContainsFinalizer(obj, FinalizerName) {
			if err := r.cleanupExternal(ctx, obj); err != nil {
				return ctrl.Result{}, fmt.Errorf("cleanup cluster %s: %w", req.NamespacedName.String(), err)
			}
			controllerutil.RemoveFinalizer(obj, FinalizerName)
			if err := r.client.Update(ctx, obj); err != nil {
				return ctrl.Result{}, fmt.Errorf("remove finalizer %s: %w", req.NamespacedName.String(), err)
			}
		}
		return ctrl.Result{}, nil
	}

	// 分支 2（首次观测）：在触发任何外部副作用之前，先将 Finalizer 持久化到 API Server 并立即返回
	if !controllerutil.ContainsFinalizer(obj, FinalizerName) {
		controllerutil.AddFinalizer(obj, FinalizerName)
		if err := r.client.Update(ctx, obj); err != nil {
			return ctrl.Result{}, fmt.Errorf("attach finalizer %s: %w", req.NamespacedName.String(), err)
		}
		return ctrl.Result{}, nil
	}

	// 分支 3（正常调谐）：先拍 DeepCopy 快照，执行 observe-first 调谐，再通过 Status().Patch 局部写回
	statusBase := obj.DeepCopy()
	res, generationObserved, recErr := r.reconcile(ctx, obj)
	if generationObserved {
		obj.Status.ObservedGeneration = obj.Generation
	}
	if err := r.client.Status().Patch(ctx, obj, client.MergeFrom(statusBase)); err != nil {
		return ctrl.Result{}, fmt.Errorf("patch status %s: %w", req.NamespacedName.String(), err)
	}
	return res, recErr
}
```

这段代码的三个工程细节直接决定了生产稳定性：
1. **挂完 Finalizer 立刻 `return nil`**：把“声明清理承诺”和“创建云资源”拆成两次独立调谐。即使进程在创建云资源瞬间崩溃，Finalizer 已经落盘，用户删除对象时不会泄漏云上孤儿实例。
2. **使用 `Status().Patch(..., client.MergeFrom(statusBase))` 而非 `Status().Update`**：`MergeFrom` 只提交变更的 `status` 差分字段，极大降低与并发元数据更新或其余控制器的 `409 Conflict` 冲突率。
3. **非阻塞异步等待**：外部资源正在创建时返回 `ctrl.Result{RequeueAfter: 5 * time.Second}`，释放当前 Worker 处理队列中的其他对象，绝不在 `Reconcile` 内调用 `time.Sleep`。

---

## 版本化双层 `ComponentConfig`（`k8s/component-config`）

随着控制器数量增长，命令行 Flag 会迅速膨胀失控。Kubernetes `kube-controller-manager` 采用**版本化配置对象（ComponentConfig）**管理启动参数（并发度、同步周期、下游端点等）。

Invar 的 `k8s/component-config` PatternPack 提供 `shared`（全局管理器配置）与 `domain`（按业务域拆分的配置）两种变体：

```bash
# 1. 每个 controller-manager 二进制执行一次：初始化全局共享配置
invar new k8s/component-config \
  --variant=shared \
  -p domain=acme.io -p controllerRoot=internal/controller \
  -p modulePath=github.com/acme/cloudops

# 2. 为 compute 业务域建立独立的版本化配置树
invar new k8s/component-config \
  --variant=domain \
  -p group=compute -p domain=acme.io -p controllerRoot=internal/controller \
  -p modulePath=github.com/acme/cloudops
```

执行后分别生成 `internal/controller/apis/config/` 与 `internal/controller/compute/apis/config/`，完整包含内部 `types.go`、`v1beta1/{types,defaults,conversion,register}.go`、`scheme/`、`latest/latest.go` 与 `validation/`。并在 `.invar/architecture.yaml` 绑定 `k8s/component-config` 后由 6 条不变量自动守卫：
- **`PACK-COMPCFG-NOT-SERVED`**：禁止导入 `k8s.io/apiserver/**`——ComponentConfig 只是启动配置文件 Schema，绝不是对外提供的 REST API。
- **`PACK-COMPCFG-NO-CROSS-GROUP-IMPORT`**：共享配置 `internal/controller/apis/config/**` **禁止**跨组导入 `*/internal/controller/*/apis/config/**`（因为 `conversion-gen` 无法跨配置组生成转换），必须声明**本地镜像结构体（local mirror struct）**并在 `cmd/acme-controller-manager` 装配阶段仅把对应域的子配置块传递给该控制器。
- **`PACK-COMPCFG-INTERNAL-NO-JSON` / `PACK-COMPCFG-VERSIONED-JSON`**：内部配置零 `json` 标签，`v1beta1` 显式 `json` 标签且指针化带默认值的可选标量（`K8S-CTRL-003`），确保 `latest.Default() → decode → Validate` 不覆盖用户显式配置的零值。

---

## Day-2 治理：`go.k8s-reconciler` 静态捕获 6 类控制器陷阱

`go.k8s-reconciler`（同时绑定到 `K8S-CTRL-001` 与 `PACK-CTRL-RECONCILER-SAFETY`）并非简单的正则匹配，而是基于 `go/types` 与 AST 语义流分析，在每次 T2 编辑检查时直接拦截以下 6 类高发线上故障：

1. **阻塞 Worker 队列**：在控制器包内调用 `time.Sleep(...)` → 强制改用 `ctrl.Result{RequeueAfter: ...}`。
2. **篡改主资源 `Spec`**：分析器自动从 `SetupWithManager` 的 `.For(&T{})` 与 `Reconcile` 的首个 `Get` 调用中推断主控类型 `T`，禁止对 `obj.Spec` 任何字段赋值或自增。
3. **写完 `Status` 误调根 `Client.Update/Patch`**：检测同一函数内修改 `obj.Status.*` 之后若调用了根 `client.Update(ctx, obj)` 而非 `client.Status().Update/Patch`，立即报错（否则开启 `/status` 子资源后状态更新会被 API Server 静默丢弃）。
4. **重复订阅风暴**：在 `ctrl.NewControllerManagedBy(mgr)` 链上对同一类型同时注册 `.Owns(&T{})` 和 `.Watches(&T{}, ...)` → 立即拦截。
5. **全局 `WithEventFilter` 吞事件陷阱**：在带有 `.Owns(...)` 或 `.Watches(...)` 的 Builder 链上挂载全局 `.WithEventFilter(predicate.GenerationChangedPredicate{})`，会把主资源的 Generation 过滤错误地套用到子资源（例如 Secret/Pod 更新并不改变 Generation）导致子事件被静默丢弃 → 强制改用按输入粒度挂载的 `builder.WithPredicates(...)`。
6. **Watch Map 函数全缓存 `O(N)` 扫描**：检测传给 `EnqueueRequestsFromMapFunc` / `TypedEnqueueRequestsFromMapFunc` 的映射函数内调用 `client.List(...)` 时，若未传递 `client.MatchingFields` 或 `client.MatchingLabels`（需在 Manager 启动前通过 `mgr.GetFieldIndexer().IndexField(...)` 建索引），直接拦截，防止大规模集群事件引发 CPU 雪崩。

### 双层测试架构：`fake.Client` 接线单测 + 可选 `envtest` 集成测试

`blueprint` 在 `runtime: controller-runtime` 模式下，会直接随 `cmd/acme-controller-manager/app/` 生成两套互为补充的自动化测试，彻底厘清“零基础设施测试”与“真实控制面资产测试”的边界：

```go
// 1. cmd/acme-controller-manager/app/manager_wiring_test.go（零外部依赖，默认必跑）
cl := fake.NewClientBuilder().
	WithScheme(scheme).
	WithStatusSubresource(starter). // 关键：启用 /status 子资源语义，与真实集群对齐
	WithObjects(starter).
	Build()

rec := target.NewReconcilerFunc(cl)
// 两轮调谐分别覆盖：Turn 1 挂载 Finalizer → Turn 2 执行业务逻辑并 Status().Patch
_, err = rec.Reconcile(ctx, ctrl.Request{NamespacedName: key})
_, err = rec.Reconcile(ctx, ctrl.Request{NamespacedName: key})
// 断言 got.Status.ObservedGeneration == 2 && got.Status.Phase == "Ready"
```

```go
// 2. cmd/acme-controller-manager/app/envtest_test.go（配置 KUBEBUILDER_ASSETS 时自动激活）
if os.Getenv("KUBEBUILDER_ASSETS") == "" {
	t.Skip("KUBEBUILDER_ASSETS not set; install envtest assets via setup-envtest ...")
}
testEnv := &envtest.Environment{
	CRDDirectoryPaths: []string{filepath.Join("..", "..", "..", "manifests", "crd")},
}
cfg, err := testEnv.Start() // 拉起真实本地 etcd + kube-apiserver
// 启动 mgr.Start(ctx) + WaitForCacheSync(ctx)，通过真实 Informer Watch 断言最终收敛
```

这种双层设计保证日常 `go test -race ./...` 和 `invar verify --profile task` 在无网、无集群环境下毫秒级通过，同时随时可通过设置 `KUBEBUILDER_ASSETS` 解锁真实 `kube-apiserver` 的 Watch、Finalizer 与 `/status` 子资源集成回归。

### `controller-manager` 与 `Operator` 边界速览

虽然两者底层共享 `controller-runtime` 的 `Manager`、缓存、工作队列与 `go.k8s-reconciler` 门禁，但在架构定位上泾渭分明：

| 维度 | `controller-manager`（本章） | `Operator`（第 10 章） |
| :--- | :--- | :--- |
| **典型宿体** | 平台内部多域聚合控制面（如 `acme-controller-manager`） | 面向终端集群独立分发、安装和升级的应用扩展（如 `acme-operator`） |
| **API 归属** | 消费已有 `acme-apiserver` 或核心集群 API（`*.acme.io`） | 自带原生 CRD YAML + 最小权限 RBAC + Deployment 交付套件（`*.k8s.acme.io`） |
| **权限与缓存范围** | 常需集群级 ClusterRole 与跨命名空间 Informer 缓存 | 推荐最小权限 Role/ClusterRole 与 `DefaultNamespaces` 缓存收敛 |

---

## 本地验证与门禁闭环

`blueprint` 为 `runtime: controller-runtime` 自动生成了**双层自动化测试**，清晰区分零依赖验证与真实 `kube-apiserver` 验证：

1. **零基础设施验证（`cmd/acme-controller-manager/app/manager_wiring_test.go`）**：使用 `fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(starter).WithObjects(starter).Build()`，无需任何外部二进制，直接验证 `BuildScheme()`、`NewControllerDescriptors()` 注册表、两轮 `Reconcile`（挂载 Finalizer + `Status().Patch`）及 `ObservedGeneration == Generation` 断言。
2. **可选真实 API Server 集成测试（`cmd/acme-controller-manager/app/envtest_test.go`）**：检测环境变量 `KUBEBUILDER_ASSETS`；未配置时自动 `t.Skip`，配置后拉起真实本地 `etcd` + `kube-apiserver`，运行完整 `mgr.Start(ctx)` Informer 缓存同步与异步状态收敛测试。

```bash
# 第一层：零基础设施验证（CI / 本地默认必跑）
invar check --profile fast
go test -race -count=1 ./internal/controller/... ./cmd/acme-controller-manager/...
invar verify --profile task

# 第二层（可选）：配置 KUBEBUILDER_ASSETS 运行真实 envtest 集成测试
# go install sigs.k8s.io/controller-runtime/tools/setup-envtest@latest
# export KUBEBUILDER_ASSETS="$(setup-envtest use -p path)"
# go test -v -race -count=1 ./cmd/acme-controller-manager/app -run TestManagerEnvtestLiveReconciliation
```

---

## 常见失败路径

1. **Reconcile 修改了 `Status`，单元测试过关但接入真实集群后 `status` 始终为空**
   - **根因**：代码调用了 `r.client.Update(ctx, obj)` 而非 `r.client.Status().Patch(...)`，或单测使用 `fake.NewClientBuilder()` 时漏加 `.WithStatusSubresource(obj)` 掩盖了子资源隔离行为。
   - **拦截规则**：`K8S-CTRL-001` / `PACK-CTRL-RECONCILER-SAFETY`（`go.k8s-reconciler`）。
   - **修复**：统一改为 `statusBase := obj.DeepCopy()` + `r.client.Status().Patch(ctx, obj, client.MergeFrom(statusBase))`，并在 `fake` Client 中始终启用 `WithStatusSubresource`。

2. **子资源 Secret/Deployment 变更后，父资源控制器完全不触发 Reconcile**
   - **根因**：在 `SetupWithManager` 中使用了全局 `.WithEventFilter(predicate.GenerationChangedPredicate{})`，该过滤条件误伤了没有 `Generation` 变更的子资源事件。
   - **拦截规则**：`K8S-CTRL-001`（`go.k8s-reconciler` builder 检查）。
   - **修复**：删除全局 `WithEventFilter`，改为 `.For(&Cluster{}, builder.WithPredicates(predicate.GenerationChangedPredicate{}))` 按输入精确绑定谓词。

3. **新增控制器目录 `internal/controller/compute/backup`，编译全绿但上线后该控制器从未启动**
   - **根因**：手建控制器包后忘记接入 `cmd/acme-controller-manager/app/controllers.go` 的 `NewControllerDescriptors()`。
   - **拦截规则**：`PACK-CTRL-REACHABLE` / `INV-ARCH-ORPHAN`。
   - **修复**：使用 `invar new k8s/controller` 自动通过 `// +invar:wiring:*` 锚点注入，或补全 `ControllerDescriptor` 并运行 `invar check --profile fast` 验证可达性。

4. **二级 `Watches` 在千级对象规模下拖垮控制器 CPU**
   - **根因**：`EnqueueRequestsFromMapFunc` 映射函数内执行了无过滤条件的全量 `r.client.List(ctx, &list)` 扫描。
   - **拦截规则**：`K8S-CTRL-001`（`go.k8s-reconciler` mapper 检查）。
   - **修复**：在 `SetupWithManager` 中先调用 `mgr.GetFieldIndexer().IndexField(...)` 建立反向索引，再于映射函数中传入 `client.MatchingFields{indexKey: obj.GetName()}`。

5. **共享 `ComponentConfig` 直接 import 了域内 `compute/apis/config` 导致 `conversion-gen` 报错**
   - **根因**：试图跨配置组直接复用结构体，破坏了 Kubernetes 配置组独立转换边界。
   - **拦截规则**：`PACK-COMPCFG-NO-CROSS-GROUP-IMPORT`。
   - **修复**：在 `internal/controller/apis/config/` 内声明本地镜像结构体，由组合根显式映射后传给域内控制器。

---

## 本章小结

- 控制器不是“一招鲜”的模板：先用 `invar pack explain k8s/controller` 判定 `observer`、`owned-resource`、`external-lifecycle` 还是 `aggregate`，再决定是否引入 Finalizer 与 `ProviderRegistry`。
- `invar blueprint apply`（`runtime: controller-runtime`）与 `invar new k8s/controller` 通过 `// +invar:wiring:*` 锚点将 Scheme、ControllerDescriptor 与 `fake`/`envtest` 双层测试闭环落地，并兼容存量仓库的 `WiringFallbacks`。
- `k8s/component-config` 提供解耦的双层版本化启动配置，而 `go.k8s-reconciler` 在编辑期即拦截 `time.Sleep`、篡改 `Spec`、根 `Update` 丢状态、`Owns+Watches` 重复订阅、全局 `WithEventFilter` 吞事件与无索引 `List` 扫描。

[下一章：10丨开发可交付的 Kubernetes Operator（CRD + RBAC + E2E）](10-kubernetes-operator.md)
