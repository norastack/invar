# 10丨开发可交付的 Kubernetes Operator（CRD + RBAC + E2E）

如果说第 9 章的 `controller-manager` 是平台内部的“多域控制引擎”，那么 **Kubernetes Operator** 就是把领域运维知识打包为**可安装、可升级、可卸载的集群原生扩展**：用户安装一个 Operator，同时获得 CustomResourceDefinition（CRD）、Reconciler 控制器、最小权限 RBAC、Deployment 运行时清单与端到端收敛验证。

传统 Operator 脚手架（或仅生成 Go 骨架的模板）通常会留下 **4 个显著的交付缺口**，导致开发者在“代码能编译”到“集群可上线”之间反复踩坑：
1. **缺少 CRD OpenAPI v3 清单**：缺少 `subresources.status` 或 Schema 字段不全导致 `kubectl apply` 静默裁剪字段；
2. **缺少最小权限 RBAC 清单**：开发图省事直接绑 `cluster-admin` 或通配符 `*`，或者漏配 `/status` 与 `/finalizers` 权限导致线上反复 `403 Forbidden`；
3. **缺少生产级 Deployment 与容器交付清单**：无非 root 安全上下文、无健康探针、无 Leader Election 开关；
4. **缺少分层测试与黑盒 E2E 套件**：要么只有内存单测漏掉 `subresources.status` 与 Watch，要么在 E2E 测试里写满脆弱的 `time.Sleep` 或偷 import `internal/` 代码。

本章在 `github.com/acme/cloudops` 中构建 `acme-operator`（原生 CRD 域名 `workload.k8s.acme.io`），完整演练 Invar 如何借助 `blueprint`（`archetype: operator`）、`k8s/native-crd-group` 的 **5 条 `wiringPatches`**、`manifest.k8s-rbac-binding` 静态清单元数据校验与 `k8s/e2e-spec` 黑盒收敛测试，一次性补齐这 4 个交付缺口。

---

## Operator 成熟度模型与交付架构

评估一个 Operator 是否真正“可交付”，不应只看它能否在 Happy Path 下创建资源，而要看它在成熟度阶梯上的真实位置：

- **Level 1（基础安装）**：声明式安装/升级 CRD、应用最小权限 RBAC 与 Deployment；
- **Level 2（无缝升级与调谐）**：可靠感知 `Spec` 变化，支持 CRD 版本演进与存量对象平滑迁移；
- **Level 3（全生命周期与异常恢复）**：完整处理 `Provider` 后端抖动、超时终止、Finalizer 确认清理与 Pod 驱逐后的 Leader Election 切换；
- **Level 4/5（深度可观测与自治）**：暴露 Prometheus 指标、Kubernetes Events、精准的 `Conditions`/`ObservedGeneration`，支持自动扩缩容与自愈。

### `k8s/native-crd-group` 5 条自动接线与清单门禁全景

```mermaid
flowchart LR
    subgraph Scaffold["invar new k8s/native-crd-group (--action=bootstrap-group | add-crd)"]
        API["pkg/apis/workload/v1alpha1/ (batch_job_types.go + register.go)"]
        CTRL["internal/controller/workload/batchjob/ (controller.go + status.go + test)"]
        CRD["manifests/crd/workload_batchjobs.yaml"]
        RBAC["manifests/rbac/workload_batchjobs_rbac.yaml"]
    end

    subgraph Patches["5 条幂等 wiringPatches（+invar:wiring）"]
        P1["1. crd-known-types → register.go"]
        P2["2. operator-scheme-import → app/scheme.go"]
        P3["3. operator-scheme-register → app/scheme.go"]
        P4["4. operator-controller-import → app/controllers.go"]
        P5["5. operator-controller-descriptor → app/controllers.go"]
    end

    subgraph Verify["Invar 多语言联合门禁（Go + Manifest）"]
        G1["Go 驱动: PACK-CRD-DOMAIN-SUFFIX / NO-INTERNAL-HUB / RECONCILER-SAFETY / REACHABLE"]
        G2["Manifest 驱动: PACK-CRD-MANIFEST-EXISTS / manifest.k8s-rbac-binding"]
        G3["E2E 驱动: k8s/e2e-spec (PACK-E2E-NO-INTERNAL-IMPORT / PACK-E2E-NO-SLEEP)"]
    end

    API --> P1 & P2 & P3
    CTRL --> P4 & P5
    P1 & P2 & P3 & P4 & P5 --> BIN["cmd/acme-operator/"]
    API & CTRL & BIN --> G1
    CRD & RBAC --> G2
    BIN -. "黑盒部署至 kind / 集群" .-> G3
```

---

## 蓝图初始化与增量追加 CRD（`bootstrap-group` / `add-crd`）

先在 T0 阶段查阅 `k8s/native-crd-group` 的契约，确认域名后缀（`*.k8s.acme.io`）与运行时选项：

```bash
invar pack explain k8s/native-crd-group
```

在 `.invar/blueprint.yaml` 中加入 `acme-operator` 服务（`archetype: operator`，`runtime: controller-runtime`）：

```yaml
# .invar/blueprint.yaml 片段（追加至 spec.services）
    - name: operator
      binaryName: acme-operator
      archetype: operator
      runtime: controller-runtime
      domain: k8s.acme.io
      apiVersion: v1alpha1
      groups: [workload]
      starterKind: BatchJob
```

运行 `invar blueprint apply`：
- 自动生成 `pkg/apis/workload/v1alpha1/{doc,register,batch_job_types}.go`、`internal/controller/workload/batchjob/{controller,status,controller_test}.go`、`cmd/acme-operator/{main.go,app/{manager,scheme,controllers,manager_wiring_test,envtest_test}.go}`；
- 自动产出交付清单：`manifests/crd/workload_batchjobs.yaml`、`manifests/rbac/workload_batchjobs_rbac.yaml`、`manifests/deploy/acme-operator.yaml` 与 `build/docker/acme-operator/Dockerfile`；
- 在 `.invar/config.yaml` 中自动启用 `manifest` 语言驱动（`include: ["manifests/**"]`），并在 `.invar/architecture.yaml` 中绑定 `k8s/native-crd-group`（强制域名匹配 `[a-z0-9]+\.k8s\.acme\.io`）。

### 使用 `--action=add-crd` 增量追加同组第二个 CRD

接着为同一个 `workload` 组追加 `CronSchedule` CRD 及控制器：

```bash
invar new k8s/native-crd-group \
  --action=add-crd \
  -p group=workload \
  -p version=v1alpha1 \
  -p kind=CronSchedule \
  -p domain=k8s.acme.io \
  -p binaryName=acme-operator \
  -p runtime=controller-runtime \
  -p modulePath=github.com/acme/cloudops
```

与 `bootstrap-group` 相比，`--action=add-crd` 完整保留现有的 `doc.go` 与 `register.go`，仅生成 `CronSchedule` 的类型、Reconciler、单测、CRD YAML、RBAC YAML，并原子执行全部 **5 条幂等 `wiringPatches`**：
1. **`crd-known-types`**：向 `pkg/apis/workload/v1alpha1/register.go` 的 `// +invar:wiring:begin known-types` 块追加 `&CronSchedule{}` 和 `&CronScheduleList{}`；
2. **`operator-scheme-import`**：向 `cmd/acme-operator/app/scheme.go` 幂等补齐包导入（同组已存在时由 `dedupKey` 自动去重）；
3. **`operator-scheme-register`**：向 `app/scheme.go` 幂等注册 `workloadv1alpha1.AddToScheme(scheme)`；
4. **`operator-controller-import`**：向 `cmd/acme-operator/app/controllers.go` 导入 `cronschedulectrl`；
5. **`operator-controller-descriptor`**：向 `app/controllers.go` 追加 `CronSchedule` 的 `ControllerDescriptor`。

> **架构防混用提示**：原生 CRD 由宿主集群 `kube-apiserver` 直接托管，不需要也不应该存在内部 Hub 类型。如果你误在 `pkg/apis/workload/batch_job_types.go` 或 `internal/apiserver/registry/workload/` 下建文件，`PACK-CRD-NO-INTERNAL-HUB` 会立即在预写或检查阶段阻断。

---

## 深入 4 项生产级交付要素

### 1. CRD Schema 与 `subresources.status`

`k8s/native-crd-group` 生成的 `manifests/crd/workload_batchjobs.yaml` 默认启用了关键的 `subresources.status: {}`：

```yaml
# manifests/crd/workload_batchjobs.yaml
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: batchjobs.workload.k8s.acme.io
spec:
  group: workload.k8s.acme.io
  names:
    kind: BatchJob
    listKind: BatchJobList
    plural: batchjobs
    singular: batchjob
  scope: Namespaced
  versions:
    - name: v1alpha1
      served: true
      storage: true
      subresources:
        status: {}
      schema:
        openAPIV3Schema:
          type: object
          properties:
            spec:
              type: object
              properties:
                replicas:     { type: integer, format: int32, minimum: 0 }
                suspend:      { type: boolean }
                providerType: { type: string }
                image:        { type: string }
            status:
              type: object
              properties:
                observedGeneration: { type: integer, format: int64 }
                phase:              { type: string }
                readyReplicas:      { type: integer, format: int32 }
                reason:             { type: string }
                message:            { type: string }
```

**工程实践要点**：
- 脚手架初始模板使用 `x-kubernetes-preserve-unknown-fields: true` 保证零外部工具即可启动验证；进入生产前务必通过 `controller-gen crd paths=./pkg/apis/... output:crd:artifacts:config=manifests/crd` 同步完整结构化 OpenAPI v3 Schema 与校验规则，防止用户拼错字段名被静默接受或被 API Server 静默裁剪。
- 开启 `subresources.status: {}` 后，API Server 会自动在 `spec` 变更时递增 `metadata.generation` 并隔离 `/status` 写路径；若缺失此声明，Reconciler 的 `r.client.Status().Patch(...)` 会在真实集群直接报 `404 Not Found`。
- `PACK-CRD-MANIFEST-EXISTS` 保证 `pkg/apis/workload/v1alpha1/` 下每一个资源 Go 类型文件在 `manifests/crd/` 中都存在对应 `*_batchjobs.yaml` 清单，杜绝“改了代码忘了交 CRD”。

### 2. 最小权限 RBAC 与 `manifest.k8s-rbac-binding` 跨清单校验

脚手架生成的 `manifests/rbac/workload_batchjobs_rbac.yaml` 严守最小权限原则，零 `*` 通配符，并且显式拆出主资源、`/status`、`/finalizers` 与 `events` 四组权限：

```yaml
# manifests/rbac/workload_batchjobs_rbac.yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: batch-job-operator-role
rules:
  - apiGroups: ["workload.k8s.acme.io"]
    resources: ["batchjobs"]
    verbs: ["get", "list", "watch", "update", "patch"]
  - apiGroups: ["workload.k8s.acme.io"]
    resources: ["batchjobs/status"]
    verbs: ["get", "update", "patch"]
  - apiGroups: ["workload.k8s.acme.io"]
    resources: ["batchjobs/finalizers"]
    verbs: ["update"]
  - apiGroups: [""]
    resources: ["events"]
    verbs: ["create", "patch"]
```

很多 Operator 上线踩的经典坑是：**`ClusterRole`、`ServiceAccount`、`ClusterRoleBinding` 和 `Deployment` 分散在多个 YAML 文件里，改名后互相脱节**（比如 `Deployment` 引用了不存在的 `serviceAccountName`，或 `ClusterRoleBinding` 绑定了未声明的 `ClusterRole` / 漏写 subject 的 `namespace`）。

在 `.invar/policies/k8s-manifests.yaml` 中激活 Invar 内置的 `manifest.k8s-rbac-binding` 分析器，可在离线提交阶段一次性打通全部 `manifests/**/*.yaml` 的交叉引用检查：

```yaml
# .invar/policies/k8s-manifests.yaml
apiVersion: invar.dev/v1alpha1
kind: PolicyBundle
metadata:
  name: acme-k8s-manifest-policies
spec:
  rules:
    - id: ACME-K8S-RBAC-BINDING
      title: Verify RBAC RoleRef, ServiceAccount subjects, and Workload serviceAccountName integrity
      severity: error
      status: active
      phase: completion
      analyzer: manifest.k8s-rbac-binding
      match:
        paths: ["manifests/**/*.yaml"]
      rationale: "Prevent dangling ClusterRole/Role references, missing ServiceAccount namespaces, or undeclared Deployment serviceAccountName."
      remediation: "Ensure every ServiceAccount, Role/ClusterRole, Binding, and Deployment serviceAccountName stays consistent across manifests/."
```

同时在代码评审清单中坚持两条红线：绝不给 Operator 分配 `cluster-admin` 或 `verbs: ["*"]` / `resources: ["*"]`；新增 `Owns` 或外部子资源操作时同步补齐对应 `/status` 与 `/finalizers` 权限。

### 3. `Status().Patch` 与 `Provider` 执行后端解耦

Operator 的 `Reconciler` 保持与第 9 章一致的三段式水平触发结构（`cleanupExternal` 先于移除 Finalizer → 首次挂 Finalizer 后立即返回 → `Status().Patch` 持久化观测状态）。面对多种底层执行引擎（例如 `BatchJob` 既可以跑在本地 Kubernetes Job/Pod 上，也可以提交给外部训练集群或云批处理服务），切忌在 `Reconcile` 里写巨型 `if/else`：

```go
// internal/controller/workload/batchjob/provider.go
type Provider interface {
	Ensure(ctx context.Context, obj *workloadv1alpha1.BatchJob) (Observation, error)
	Cleanup(ctx context.Context, obj *workloadv1alpha1.BatchJob) error
}
```

将后端执行抽象为消费端自有接口 `Provider`，通过显式 `map[string]Provider` 工厂注册表在组合根装配（遵循 `GO-ADP-001`，禁用隐式 `func init()` 副作用注册）。这样：
- Reconciler 状态机只管生命周期收敛与 `ObservedGeneration`/`Conditions` 推导，零下游 SDK 耦合；
- 当 `Provider.Ensure` 遇到网络抖动等**瞬时错误**时，返回 `ctrl.Result{RequeueAfter: 15 * time.Second}, err` 交给限速队列退避重试，绝不直接将任务误判为终态 `Failed`。

### 4. 高可用、缓存范围与安全安装/升级顺序

将 `acme-operator` 部署到生产集群时，需在 `cmd/acme-operator/app/manager.go` 与交付清单中显式处理三件事：

1. **Leader Election 与多副本高可用**：`acme-operator` 默认以 `replicas: 2` 运行，通过环境变量 `LEADER_ELECT=true` 开启基于 `coordination.k8s.io/v1` `Lease` 的选主（`LeaderElectionID: "acme-operator.invar.dev"`），确保同一时刻仅一个 Active 实例写集群，并在主节点被驱逐时秒级接管。
2. **命名空间级缓存收敛（`DefaultNamespaces`）**：默认 Informer Cache 会 List/Watch 全集群对象，在大集群中内存开销巨大。若 Operator 只需管控指定租户命名空间，在 `ctrl.Options` 中配置 `cache.Options{DefaultNamespaces: map[string]cache.Config{"acme-prod": {}}}` 并配合命名空间级 `Role`/`RoleBinding`，把权限与内存双双收窄。
3. **CRD 安装、升级与安全卸载顺序**：
   - **安装**：先 `kubectl apply -f manifests/crd/` 并等待 `Established=True`，再部署 `manifests/rbac/` 与 `manifests/deploy/acme-operator.yaml`；否则 Manager 启动时 Informer 找不到资源会持续报错。
   - **版本升级**：从 `v1alpha1` 演进到 `v1` 时，保持旧版本 `served: true`，新增版本按需配置 Conversion Webhook 与 `storage: true`，迁移存量对象后再下线旧版本。
   - **安全卸载**：先删除现存 CR 实例让运行中的 Operator 执行 Finalizer 外部资源清理，确认 CR 清空后再停掉 Operator Deployment，最后才删 CRD——切忌先停 Operator 再删 CR，否则带 Finalizer 的对象会永久卡在 `Terminating`。

---

## 黑盒控制面 E2E 测试（`k8s/e2e-spec`）

单元测试和 `envtest` 能验证状态机和 API 校验，但无法替代真实集群中 **RBAC + CRD Schema + Deployment 探针 + 真实控制器循环** 的端到端联调。使用 `k8s/e2e-spec` 生成黑盒 E2E 套件：

```bash
invar pack explain k8s/e2e-spec
invar new k8s/e2e-spec \
  -p group=workload \
  -p kind=BatchJob \
  -p e2eRoot=test/e2e \
  -p modulePath=github.com/acme/cloudops
```

生成 `test/e2e/suite_helper.go`（Protected Plumbing）与 `test/e2e/batch_job_e2e_test.go`（`SLOT-E2E-CONVERGENCE-SPEC`）：

```go
// test/e2e/batch_job_e2e_test.go
func TestE2EBatchJobConvergence(t *testing.T) {
	if e2e.RequireKubeconfig() == "" {
		t.Skip("skipping live cluster E2E spec: KUBECONFIG is not set")
	}

	ctx := context.Background()
	// 1. 为每个用例创建隔离 Namespace，并在 t.Cleanup 中幂等清理（容忍 NotFound）
	// 2. 通过公开 clientset/client 创建 BatchJob CR
	// 3. 轮询直到 ObservedGeneration >= Generation 且 Phase == "Ready"，严禁 time.Sleep
	err := e2e.PollUntilConverged(ctx, 200*time.Millisecond, 30*time.Second, func(ctx context.Context) (bool, error) {
		return checkBatchJobConverged(ctx, ns, "e2e-smoke-job")
	})
	if err != nil {
		t.Fatalf("BatchJob failed to converge: %v", err)
	}
}
```

`k8s/e2e-spec` 在静态检查期即用两条硬门禁锁死测试质量：
- **`PACK-E2E-NO-INTERNAL-IMPORT`**：禁止 `test/e2e/**` 导入 `*/internal/apiserver/**` 或 `*/internal/controller/**`，确保测试严格走外部黑盒契约；
- **`PACK-E2E-NO-SLEEP` / `K8S-CTRL-004`（`go.e2e-hygiene`）**：禁止在 `test/e2e/**/*.go` 中出现 `time.Sleep(...)`，根治慢且不稳定的 Flaky E2E。

---

## 本地验证与门禁闭环

```bash
# 第一层：零基础设施验证（静态架构 + Manifest RBAC 绑定 + fake Client 接线测试）
invar check --profile fast
go test -race -count=1 ./pkg/apis/workload/... ./internal/controller/workload/... ./cmd/acme-operator/...
invar verify --profile task

# 第二层（可选）：本地 envtest 验证真实 kube-apiserver + CRD subresources.status
# export KUBEBUILDER_ASSETS="$(setup-envtest use -p path)"
# go test -v -race -count=1 ./cmd/acme-operator/app -run TestManagerEnvtestLiveReconciliation

# 第三层（可选）：kind 本地集群黑盒 E2E 验证
# kind create cluster --name acme-e2e
# kubectl apply -f manifests/crd/
# kubectl wait --for=condition=Established crd/batchjobs.workload.k8s.acme.io --timeout=60s
# kubectl apply -f manifests/rbac/ -f manifests/deploy/acme-operator.yaml
# KUBECONFIG="$HOME/.kube/config" go test -v -count=1 ./test/e2e/...
```

---

## 常见失败路径

1. **Operator 在真实集群调用 `Status().Patch` 持续报 `404 Not Found` 或 `403 Forbidden`**
   - **根因**：CRD YAML 遗漏 `subresources: { status: {} }` 导致 `/status` 端点不存在；或 RBAC `ClusterRole` 只给了 `batchjobs` 权限而漏配 `batchjobs/status` 与 `batchjobs/finalizers`。
   - **拦截规则**：`PACK-CRD-MANIFEST-EXISTS` + `envtest_test.go` 真实 API Server 验证。
   - **修复**：确保 CRD 开启 `subresources.status: {}` 并在 `manifests/rbac/*_rbac.yaml` 中保留三段式最小权限声明。

2. **部署后 Pod 启动即报错或无权限，`ServiceAccount` 与 `ClusterRoleBinding` 名称漂移**
   - **根因**：重命名 Operator 二进制或 `ServiceAccount` 时只改了 `Deployment`，遗漏更新 `ClusterRoleBinding` 的 `subjects` 或漏写 `subject.namespace`。
   - **拦截规则**：`manifest.k8s-rbac-binding`（Manifest 驱动语义分析）。
   - **修复**：在 `.invar/policies/` 启用 `manifest.k8s-rbac-binding` 并对齐 `ServiceAccount`、`RoleBinding`/`ClusterRoleBinding` 与 `Deployment.spec.template.spec.serviceAccountName`。

3. **原生 CRD 组使用 `workload.acme.io`（漏掉 `.k8s.` 子域）或误建了内部 Hub 类型**
   - **根因**：混淆聚合 APIServer 与原生 CRD 的组命名空间，容易与同集群 `acme-apiserver` 的 API Group 发生冲突。
   - **拦截规则**：`PACK-CRD-DOMAIN-SUFFIX` / `PACK-CRD-NO-INTERNAL-HUB`。
   - **修复**：原生 CRD 统一归口到 `*.k8s.acme.io`，删除多余的内部 Hub 文件与 APIServer registry 目录。

4. **E2E 测试在 CI 上偶发超时失败，或引入了对内部控制器包的白盒依赖**
   - **根因**：测试在 `Create` 后写了固定 `time.Sleep(3 * time.Second)` 等待调谐，或直接 import `internal/controller/workload/batchjob` 在进程内强行调用 `Reconcile`。
   - **拦截规则**：`PACK-E2E-NO-SLEEP` / `K8S-CTRL-004`（`go.e2e-hygiene`）与 `PACK-E2E-NO-INTERNAL-IMPORT`。
   - **修复**：改用 `e2e.PollUntilConverged` / `wait.PollUntilContextTimeout` 轮询 `ObservedGeneration >= Generation`，仅通过公开 API / Clientset 与集群交互。

5. **卸载 Operator 后集群里残留大量永久 `Terminating` 的 CR**
   - **根因**：运维先删了 Operator Deployment 再删 CR，导致没有控制器来移除 CR 上的 `Finalizer`。
   - **拦截规则**：运维流程缺陷（配合 `cleanupExternal` 幂等清理单测与卸载手册防呆）。
   - **修复**：严格按“先删 CR 等待清空 → 停 Operator → 最后删 CRD”的顺序执行卸载；紧急排障前先确认外部云资源已人工清理，再移除 Finalizer。

---

## 本章小结

- `k8s/native-crd-group`（`bootstrap-group` / `add-crd`）一次性补齐传统 Operator 脚手架缺失的 **CRD YAML、最小权限 RBAC、Deployment 清单与 5 条幂等 `wiringPatches`**，并配套 `fake` + `envtest` 双层测试。
- 通过 `manifest.k8s-rbac-binding` 跨清单绑定检查、`go.k8s-reconciler` 控制器安全检查与 `PACK-CRD-NO-INTERNAL-HUB` 边界保护，Go 代码与 Kubernetes YAML 在同一套 Invar 门禁下保持一致。
- 借助 `k8s/e2e-spec` 的黑盒客户端隔离与轮询收敛门禁（`go.e2e-hygiene`），Operator 的控制面端到端验证不再依赖脆弱的 `time.Sleep`。

[下一章：11丨架构治理、三层规范记忆与 CI 确定性门禁体系](11-governance-and-conventions.md)
