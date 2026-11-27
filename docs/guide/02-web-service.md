# 02丨开发 Web 与 RPC 服务（HTTP / Gin / Echo / gRPC / Kratos）

Web 与 RPC 服务是后端仓库中最高频的交付单元，也是架构腐化最快的重灾区：需求一急，Handler 里就开始出现 SQL 查询；为了方便返回错误，Biz 层直接 `import "net/http"` 或 `google.golang.org/grpc/status`；每加一个新资源都要手工改 `server/router.go`，极易漏挂载路由或在多人并行时制造合并冲突。

Invar 为 Web 与 RPC 提供了 **5 套内置 PatternPack**，覆盖纯标准库 HTTP、Gin、Echo、Proto-First gRPC 以及 Kratos 双协议（HTTP + gRPC）。本章继续以 **`github.com/acme/cloudops`** 为例，拆解 5 种传输层的选型、六边形环约束、增量资源装配（`// +invar:wiring:begin/end`）与 Day-2 门禁体系。

## 5 种传输层全景对比

| 传输层 (`transport`) | PatternPack | 生命周期 Action | 协议与端点风格 | 外部依赖围栏规则 | 独有门禁 / 验证器 | 零外设本地运行能力 |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| `http` | `service/http-resource` | 默认单动作 | 标准库 `net/http` `ServeMux`（`/v1/<plural>`） | 零外部模块 | `PACK-HTTP-{NO-STORE-BYPASS,BIZ-PURE-TRANSPORT,REACHABLE}` | 100% 离线直接 `go test -race` |
| `gin` | `service/gin-resource` | `bootstrap-service` / `add-resource` | Gin REST CRUD（`/api/v1/<plural>`）+ `/healthz` `/readyz` | `INV-GIN-CONFINED` | `PACK-GIN-*` + `ginModeOnce` 防竞态 | 需 `go mod tidy` 拉取 Gin，零 DB 跑通 `httptest` 环回 |
| `echo` | `service/echo-resource` | `bootstrap-service` / `add-resource` | Echo v4 REST CRUD（`/api/v1/<plural>`）+ `/healthz` `/readyz` | `INV-ECHO-CONFINED` | `PACK-ECHO-*` + `HideBanner/HidePort` | 需 `go mod tidy` 拉取 Echo，零 DB 跑通 `httptest` 环回 |
| `grpc` | `service/grpc-resource` | `bootstrap-service` / `add-rpc` | Proto3 Unary RPC + `grpc_health_v1.Health` | `INV-GRPC-CONFINED` | `PACK-GRPC-PROTO-{SYNTAX,COMPANIONS}` + `make verify-proto` | 需 `protoc` + `protoc-gen-go` + `protoc-gen-go-grpc`，零 DB 跑通真实 TCP RPC |
| `kratos` | `service/kratos-resource` | `bootstrap-service` / `add-rpc` | Proto3 + `google.api.http` 同时暴露 HTTP & gRPC | `INV-KRATOS-CONFINED` + `INV-GRPC-CONFINED` | `PACK-KRATOS-PROTO-COMPANIONS`（`requireHTTPCompanion: true`）+ `make verify-proto` | 需额外安装 `protoc-gen-go-http`，零 DB 跑通跨协议环回测试 |

## 架构分层与脚手架装配图

无论选择哪种传输层，Invar 都在 `.invar/architecture.yaml` 中强制同一条单向依赖路径——`server` 与 `handler`/`service` 负责协议适配与装配，`biz` 保持传输无关，`model` 仅允许 Go 标准库：

```mermaid
flowchart TB
    subgraph Scaffold["脚手架与幂等 Wiring 阶段"]
        Boot["invar new service/<tx>-resource\n--action=bootstrap-service"]
        Add["invar new service/<tx>-resource\n--action=add-resource / add-rpc"]
        Wiring["server/wiring.go\n// +invar:wiring:begin <tx>-imports\n// +invar:wiring:begin <tx>-register"]
        Boot -->|"生成 Protected Plumbing\nserver/ + middleware/ + wiring.go"| Wiring
        Add -->|"生成 Fill Slots\nmodel / store / biz / handler / test\n并按 dedupKey 幂等 Patch"| Wiring
    end

    subgraph Runtime["请求路径与六边形环边界 (INV-ARCH-HEX / PURE)"]
        Cmd["cmd/acme-<bin>/main.go\n(Composition Root)"]
        Srv["server 环\nserver/*.go (允许全部内环)"]
        Hdl["handler / service 环\n(仅允许 domain + biz\n禁导 store)"]
        Biz["biz 环 (foundational-only)\n(仅允许 domain\n禁导 http/gin/echo/grpc/kratos)"]
        Store["store 环\n(仅允许 domain)"]
        Model["domain 环 (stdlib-only)\nmodel/*.go"]

        Cmd --> Srv
        Srv --> Hdl
        Srv --> Biz
        Srv --> Store
        Hdl --> Biz
        Hdl --> Model
        Biz --> Model
        Store --> Model
    end

    Wiring -.->|"驱动装配与可达性\n(PACK-*-REACHABLE)"| Srv
```

> **提示**：在 `http` 传输层下，`biz` 环的 `allowRings` 为 `[domain, store]`；而在 `gin`、`echo`、`grpc`、`kratos` 四套带独立 `server/` 底座的传输层下，`biz` 仅依赖 `domain`（通过消费方 `Store` 接口解耦），具体实现由 `server/wiring.go` 注入，测试隔离更干净。

## 场景一：零依赖 `http-resource` 快速垂直切片

如果服务只需轻量内网 REST API、不想引入第三方 Web 框架，`service/http-resource` 是最轻量的选择（零外部依赖，支持 Go 1.22+ `http.ServeMux` 方法路由）：

```bash
invar new service/http-resource \
  -p kind=Cluster \
  -p serviceRoot=internal/gateway \
  -p modulePath=github.com/acme/cloudops
```

该命令生成 5 个槽位文件：

- `internal/gateway/model/cluster.go`（`SLOT-RESOURCE-MODEL`）：纯标准库领域实体。
- `internal/gateway/store/cluster.go`（`SLOT-RESOURCE-STORE`）：内存示例存储与哨兵错误。
- `internal/gateway/biz/cluster/cluster.go` + `cluster_test.go`（`SLOT-RESOURCE-BIZ`）：业务校验与用例编排。
- `internal/gateway/handler/cluster.go`（`SLOT-RESOURCE-HANDLER`）：挂载 `POST /v1/clusters` 与 `GET /v1/clusters/{id}`。

在 `cmd/acme-gateway/main.go` 中将 `store.NewClusterStore()` → `cluster.NewService(st)` → `handler.NewClusterHandler(svc).RegisterRoutes(mux)` 装配到 `http.ServeMux`，即可直接运行 `go test -race ./...` 与 `invar check --profile fast`。

## 场景二：生产级 REST 框架（`gin-resource` 与 `echo-resource`）

`service/gin-resource` 与 `service/echo-resource` 拥有完全对称的两阶段动作设计（`bootstrap-service` 与 `add-resource`），开箱自带结构化底座与实跑环回测试。

### 1. 初始化 Gin 服务底座（`bootstrap-service`）

```bash
# 查看决策契约与可用参数
invar pack explain service/gin-resource

# 首次建服务底座 + 第一个资源 Cluster
invar new service/gin-resource \
  --action=bootstrap-service \
  -p kind=Cluster \
  -p serviceRoot=internal/apiserver \
  -p modulePath=github.com/acme/cloudops
```

`bootstrap-service` 生成三类职责分明的文件：

1. **Protected Plumbing（受保护共享管道，切勿随意删改）**：
   - `internal/apiserver/server/http.go`：封装 `server.New(server.Config{Addr, ReadinessCheck})`、`Handler()` 与带 5 秒优雅排空的 `ListenAndServe(ctx)`。特别地，Gin 版本内置了 `var ginModeOnce sync.Once` 包裹 `gin.SetMode(gin.ReleaseMode)`，彻底根除并行 `go test -race` 修改 Gin 全局模式变量触发的数据竞争；Echo 版本则在 `echo.New()` 后自动关闭 `HideBanner` 与 `HidePort`。
   - `internal/apiserver/server/middleware.go`：统一挂载 `RequestIDMiddleware`（自动透传或生成 `X-Request-ID`）、`SlogRequestMiddleware`（按状态码分级别输出 `snake_case` 结构化日志）与 `RecoveryMiddleware`（捕获 Handler Panic 并返回 500 JSON）。同时注册 `GET /healthz` 与 `GET /readyz`。
2. **Wiring 装配文件（`role: wiring`）**：
   - `internal/apiserver/server/wiring.go`：内置 `gin-imports` 与 `gin-register` 两个锚点，由 `invar new` 自动打补丁。
3. **Editable Slots（业务填槽区）**：
   - `model/cluster.go`、`store/cluster.go`、`biz/cluster/cluster.go`（+ `_test.go`）、`handler/cluster.go`（完整 `POST`/`GET /:id`/`GET`/`DELETE /:id` 四接口，映射 `ErrClusterNotFound` → 404、`ErrInvalidCluster` → 400），以及实时环回测试 `server/cluster_http_test.go`（用 `httptest.NewServer(srv.Handler())` 验证探针、`X-Request-ID`、非法 JSON 400、CRUD 全链路与删除后 404）。

### 2. 增量追加第二个 REST 资源（`add-resource`）

业务扩展需要新增 `NodePool` 资源时，无需触碰 `server/http.go` 或 `middleware.go`，只需指定 `--action=add-resource`：

```bash
invar new service/gin-resource \
  --action=add-resource \
  -p kind=NodePool \
  -p serviceRoot=internal/apiserver \
  -p modulePath=github.com/acme/cloudops
```

此时 `internal/apiserver/server/wiring.go` 会被自动幂等更新为：

```go
package server

import (
	"github.com/gin-gonic/gin"

	"github.com/acme/cloudops/internal/apiserver/handler"
	"github.com/acme/cloudops/internal/apiserver/store"
	// +invar:wiring:begin gin-imports
	"github.com/acme/cloudops/internal/apiserver/biz/cluster"
	"github.com/acme/cloudops/internal/apiserver/biz/nodepool"
	// +invar:wiring:end gin-imports
)

func registerRoutes(engine *gin.Engine) {
	v1 := engine.Group("/api/v1")
	// +invar:wiring:begin gin-register
	clusterStore := store.NewClusterStore()
	clusterBiz := cluster.NewService(clusterStore)
	handler.NewClusterHandler(clusterBiz).RegisterRoutes(v1)
	nodePoolStore := store.NewNodePoolStore()
	nodePoolBiz := nodepool.NewService(nodePoolStore)
	handler.NewNodePoolHandler(nodePoolBiz).RegisterRoutes(v1)
	// +invar:wiring:end gin-register
}
```

如果团队更偏好 Echo v4，只需将 Pack 名替换为 `service/echo-resource`，对应的锚点为 `echo-imports` / `echo-register`，框架围栏规则为 `INV-ECHO-CONFINED`（将 `github.com/labstack/echo/v4` 严格限制在 `cmd/<bin>/**`、`server/**` 与 `handler/**`，严禁泄露进 `biz/` 或 `model/`）。

下面节选 `service/gin-resource` 保护管道 `server/http.go` 中的核心片段，可以看到 `ginModeOnce` 防竞态保护与 5 秒上下文优雅关停是如何在第一天就固定下来的：

```go
// ginModeOnce guards Gin's package-global mode variable so concurrent tests under -race never race.
var ginModeOnce sync.Once

func New(cfg Config) *Server {
	addr := cfg.Addr
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	ginModeOnce.Do(func() {
		gin.SetMode(gin.ReleaseMode)
	})

	engine := gin.New()
	engine.Use(RequestIDMiddleware(), SlogRequestMiddleware(), RecoveryMiddleware())
	registerProbeRoutes(engine, cfg) // GET /healthz & GET /readyz
	registerRoutes(engine)           // 指向 server/wiring.go 锚点

	return &Server{
		addr:   addr,
		engine: engine,
		httpServer: &http.Server{
			Addr:              addr,
			Handler:           engine,
			ReadHeaderTimeout: 10 * time.Second,
		},
	}
}
```

## 场景三：Proto-First gRPC 服务（`grpc-resource`）

面向内部微服务间强契约通信，`service/grpc-resource` 采用 Proto-First 工作流，并内置 `manifest.proto-contract` 契约校验器与 `codegen.verify` 漂移检测：

```bash
# 1. 初始化 gRPC 底座 + 第一个 RPC 资源 Cluster
invar new service/grpc-resource \
  --action=bootstrap-service \
  -p kind=Cluster \
  -p serviceRoot=internal/rpcserver \
  -p protoRoot=pkg/api \
  -p apiPackage=rpcserver \
  -p apiVersion=v1 \
  -p modulePath=github.com/acme/cloudops

# 2. 增量追加第二个 RPC 资源 NodePool
invar new service/grpc-resource \
  --action=add-rpc \
  -p kind=NodePool \
  -p serviceRoot=internal/rpcserver \
  -p protoRoot=pkg/api \
  -p apiPackage=rpcserver \
  -p apiVersion=v1 \
  -p modulePath=github.com/acme/cloudops
```

关键架构设计点：

- **统一拦截器与标准健康探针**：`server/grpc.go` 串联 `RecoveryUnaryInterceptor()` 与 `RequestIDAndLogUnaryInterceptor()`（提取 incoming metadata `x-request-id`），并注册标准 `grpc_health_v1.Health`；调用 `srv.GracefulStop()` 时会先置状态为 `NOT_SERVING` 再排空在途 RPC。
- **双阶段 Proto 契约不变量**：
  - T2 编辑期（`PACK-GRPC-PROTO-SYNTAX`）：校验 `pkg/api/rpcserver/**/*.proto` 必须声明 `syntax = "proto3"` 与 `option go_package`。
  - T3 完成期（`PACK-GRPC-PROTO-COMPANIONS`）：检查每个服务 `.proto` 同目录下必须存在生成的 `*.pb.go` 与 `*_grpc.pb.go`；同时通过 `codegen.verify` 验证器执行 `make verify-proto`，防止手工改了 `.proto` 却忘记重跑 `make proto`。
- **框架围栏与真机环回测试**：`INV-GRPC-CONFINED` 将 `google.golang.org/grpc/**` 锁在 `cmd/<bin>/**`、`server/**`、`handler/**` 与 `pkg/api/**`，同时在 `foundationalAllowlist` 放行 `google.golang.org/protobuf/**`。生成的 `server/cluster_rpc_test.go` 在 `127.0.0.1:0` 上真实拉起 gRPC Server，验证 `Health.Check == SERVING`、`InvalidArgument`、`Create/Get` 与 `NotFound`。

> **外部工具前提**：编译并运行 gRPC / Kratos 生成代码需要本机安装 `protoc`、`protoc-gen-go` 与 `protoc-gen-go-grpc`（Kratos 还需 `protoc-gen-go-http`），并在执行 `make proto` 后运行 `go mod tidy` 与 `go test -race ./...`。

## 场景四：Kratos v2 双协议服务（`kratos-resource`）

当你希望**只写一份 `.proto` 和一套 `Service -> Biz -> Store` 实现，同时对外暴露 RESTful HTTP 与内部 gRPC**，选择 `service/kratos-resource`：

```bash
invar new service/kratos-resource \
  --action=bootstrap-service \
  -p kind=Cluster \
  -p serviceRoot=internal/kratosapi \
  -p protoRoot=pkg/api \
  -p apiPackage=kratosapi \
  -p apiVersion=v1 \
  -p modulePath=github.com/acme/cloudops
```

`bootstrap-service` 会自动在 `third_party/protobuf/google/api/` 下铺好 `annotations.proto`、`http.proto` 与 `descriptor.proto`（无需手动满网找 googleapis 依赖），并在 `pkg/api/kratosapi/v1/cluster.proto` 中声明 `google.api.http` 绑定：

```protobuf
service ClusterService {
  rpc CreateCluster(CreateClusterRequest) returns (CreateClusterResponse) {
    option (google.api.http) = {
      post: "/v1/clusters"
      body: "*"
    };
  }

  rpc GetCluster(GetClusterRequest) returns (GetClusterResponse) {
    option (google.api.http) = {
      get: "/v1/clusters/{id}"
    };
  }
}
```

Kratos 架构下有四个工程亮点值得注意：

1. **单实现双接口断言**：`internal/kratosapi/service/cluster.go` 同时声明编译期断言 `var _ v1.ClusterServiceServer = (*ClusterService)(nil)` 与 `var _ v1.ClusterServiceHTTPServer = (*ClusterService)(nil)`，统一使用 `kratos/v2/errors`（如 `kerrors.BadRequest` / `kerrors.NotFound`）让 HTTP 与 gRPC 自动映射标准状态码。
2. **双服务器统一挂载**：`server/wiring.go` 里的 `kratos-register` 锚点同时调用 `v1.RegisterClusterServiceServer(grpcSrv, ...)` 和 `v1.RegisterClusterServiceHTTPServer(httpSrv, ...)`，两者共享同一个 `Store` 与 `Biz` 实例。
3. **跨协议环回测试与线程安全日志**：`server/server.go` 用 `initKratosLoggerOnce sync.Once` 桥接 Kratos 日志到 `slog` 防止并发竞态；生成的 `server/cluster_kratos_test.go` 在同一 `Bundle` 上验证「通过 HTTP `POST /v1/clusters` 创建 → 通过 gRPC `GetCluster` 读回」以及反向读写一致性。
4. **更严格的伴生与围栏校验**：`PACK-KRATOS-PROTO-COMPANIONS` 启用了 `requireGRPCCompanion: true` 与 `requireHTTPCompanion: true`（强制要求 `.pb.go`、`_grpc.pb.go`、`_http.pb.go` 三件套齐全），同时激活 `INV-KRATOS-CONFINED` 与 `INV-GRPC-CONFINED` 双围栏。

生成的 `internal/kratosapi/service/cluster.go` 槽位通过双接口断言与 `kerrors` 映射把同一套 Biz 无缝暴露给 HTTP 与 gRPC：

```go
type ClusterService struct {
	v1.UnimplementedClusterServiceServer
	biz *cluster.Service
}

var (
	_ v1.ClusterServiceServer     = (*ClusterService)(nil)
	_ v1.ClusterServiceHTTPServer = (*ClusterService)(nil)
)

func mapClusterError(err error) error {
	switch {
	case errors.Is(err, model.ErrClusterInvalid):
		return kerrors.BadRequest("INVALID_ARGUMENT", err.Error())
	case errors.Is(err, model.ErrClusterNotFound):
		return kerrors.NotFound("NOT_FOUND", err.Error())
	default:
		return kerrors.InternalServer("INTERNAL", "internal server error")
	}
}
```

## 深入机制：幂等 Wiring 锚点与优雅 `WiringFallbacks`

`invar new` 之所以能放心在高频迭代与存量手写仓库中反复执行，核心在于 `internal/invar/fsx/wiring.go` 的受控补丁引擎：

1. **精确边界**：引擎只识别成对出现的 `// +invar:wiring:begin <anchor>` 与 `// +invar:wiring:end <anchor>`，绝不通过脆弱的正则或 AST 猜测去改写手写代码。
2. **基于 `dedupKey` 的严格幂等**：写入前检查该区块内容是否已包含 `dedupKey`（如 `NewNodePoolHandler` 或 `RegisterNodePoolServiceHTTPServer`）。若已存在则返回 `UNCHANGED`，重复运行 10 次也不会出现重复 import 或重复注册。
3. **损坏即 Fail-Closed**：如果文件中出现重复的 `begin`/`end` 标记或顺序倒置（`end` 在 `begin` 之前），补丁引擎直接报错中止，防止污染源码。
4. **手写仓库的优雅降级（`WiringFallbacks`）**：如果目标文件不存在（`MISSING_FILE`）或手写 `wiring.go` 中没有对应锚点（`MISSING_ANCHOR`），`invar new` **不会报错中断**，而是把该条补丁的 `fallbackStep` 收集进 `ScaffoldResult.WiringFallbacks` 与 `WiringChecklist`。使用 `-o json` 可看到清晰的降级指引：

```json
{
  "pack": "service/gin-resource",
  "action": "add-resource",
  "createdFiles": [
    "internal/apiserver/model/node_pool.go",
    "internal/apiserver/store/node_pool.go",
    "internal/apiserver/biz/nodepool/node_pool.go",
    "internal/apiserver/handler/node_pool.go"
  ],
  "wiringFallbacks": [
    "Import \"github.com/acme/cloudops/internal/apiserver/biz/nodepool\" in internal/apiserver/server/wiring.go",
    "Register handler.NewNodePoolHandler(nodepool.NewService(store.NewNodePoolStore())) onto v1 router group in internal/apiserver/server/wiring.go"
  ]
}
```

## 本地验证与门禁闭环

对于 Proto 类服务（`grpc` / `kratos`），先生成绑定代码，再执行全链路验证；纯 HTTP/Gin/Echo 服务跳过步骤 1 即可：

```bash
# 1. (仅 gRPC / Kratos) 生成 Protobuf 绑定并检查零漂移
make proto
make verify-proto

# 2. 整理依赖并运行 Biz 单测 + 实时环回 HTTP/gRPC/Kratos 集成测试
go mod tidy
go test -race -count=1 ./...

# 3. 执行 T2/T3 静态架构不变量与完整行为验证
invar check --profile fast --scope full
invar verify --profile task --scope full
```

## 常见失败路径

1. **在 Handler / Service 中直接导入 `store` 包做快速查询**
   - **症状**：保存文件后 T2/T3 门禁立即阻断。
   - **根因**：违反 `Handler/Service -> Biz -> Store` 单向分层约定。
   - **规则 ID**：`PACK-HTTP-NO-STORE-BYPASS` / `PACK-GIN-NO-STORE-BYPASS` / `PACK-ECHO-NO-STORE-BYPASS` / `PACK-GRPC-NO-STORE-BYPASS` / `PACK-KRATOS-NO-STORE-BYPASS`（同时触发 `INV-ARCH-HEX`）。
   - **修复**：在 `biz/<kind>` 中补充只读用例方法并通过接口注入 `Store`，`handler/` 仅依赖 `biz/` 与 `model/`。

2. **在 `biz/` 层引入 `net/http`、Gin/Echo Context 或 gRPC `status.Error`**
   - **症状**：`invar check --profile edit` 在编辑 `biz/` 文件时报错。
   - **根因**：传输层框架泄露进业务核心，导致同一套 Biz 无法在 HTTP、gRPC 与异步任务间复用。
   - **规则 ID**：`PACK-*-BIZ-PURE-TRANSPORT`、`INV-ARCH-PURE` 及对应的 `INV-{GIN,ECHO,GRPC,KRATOS}-CONFINED`。
   - **修复**：在 `model/` 定义领域哨兵错误（如 `ErrClusterNotFound`），`biz/` 只返回领域错误，状态码映射全部留在 `handler/` 或 `service/`。

3. **修改了 `.proto` 文件却忘了运行 `make proto`**
   - **症状**：本地 `go test` 可能还在用旧绑定编译，但 `invar verify --profile task` 失败。
   - **根因**：`.pb.go` / `_grpc.pb.go` / `_http.pb.go` 缺失或与 `.proto` 定义产生代码生成漂移。
   - **规则 ID**：`PACK-GRPC-PROTO-COMPANIONS` / `PACK-KRATOS-PROTO-COMPANIONS`，以及 `codegen.verify`（`make verify-proto`）。
   - **修复**：确认 `protoc` 及对应 Go 插件在 `$PATH` 中，执行 `make proto && make verify-proto` 后重新提交生成文件。

4. **用 `invar new` 给手写仓库追加资源后，启动服务却返回 404**
   - **症状**：新资源的 `handler/` 和 `biz/` 已生成，但 HTTP 请求 404，且 `invar check --profile fast` 报不可达。
   - **根因**：手写仓库中没有 `// +invar:wiring:begin <tx>-register` 锚点，触发了 `WiringFallbacks`，但未按清单手动挂载。
   - **规则 ID**：`PACK-*-REACHABLE` / `INV-ARCH-ORPHAN`。
   - **修复**：按照 `invar new` 输出的 `WiringFallbacks` 手动注册到路由器，或在 `server/wiring.go` 中补齐成对 `// +invar:wiring:begin/end` 锚点以开启后续自动装配。

5. **误删了 `server/wiring.go` 中某一半的锚点注释**
   - **症状**：再次运行 `invar new ... --action=add-resource` 时报 `malformed wiring anchor`。
   - **根因**：补丁引擎检测到孤立的 `begin` 或 `end` 标记，按 Fail-Closed 策略拒绝盲改。
   - **规则 ID**：脚手架补丁错误（`fsx.PatchAnchor` 校验失败）。
   - **修复**：恢复成对的 `// +invar:wiring:begin <anchor>` 与 `// +invar:wiring:end <anchor>` 注释行，重新执行 `invar new`。

## 本章小结

- **一套分层覆盖 5 种传输**：`http`、`gin`、`echo`、`grpc`、`kratos` 全部共享 `model (stdlib-only) <- biz (foundational-only) <- handler/service <- server` 六边形边界与框架围栏。
- **两阶段动作 + 幂等锚点**：`bootstrap-service` 建底座，`add-resource` / `add-rpc` 增量扩资源；`// +invar:wiring:begin/end` 保证重复运行零重复代码，无锚点仓库自动退化为 `WiringFallbacks`。
- **真机环回测试与 Proto 防漂移**：Gin/Echo/gRPC/Kratos 均自带零外部 DB 即可执行的实跑环回测试，Proto 服务通过 `manifest.proto-contract` 与 `make verify-proto` 杜绝契约与生成码脱节。

[下一章：03丨用 Blueprint 声明式编排受治多服务仓库](03-multi-service-blueprint.md)
