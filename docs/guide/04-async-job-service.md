# 04丨开发状态驱动的异步任务服务（JobServer）

Web 服务是「请求驱动」的——调用方发来一次 HTTP/RPC 请求，期望在几十到几百毫秒内拿到同步响应；而大量后台工作（例如集群异步初始化、账单批量对账、超期订单自动关闭、长耗时报告导出）既不能卡住接口响应，也需要持久化的状态追踪与失败重试。这类任务的核心模型是**状态驱动（State-Driven）**：上游把任务以 `Pending` 状态写入持久化存储后立即返回任务 ID，后台进程周期性扫描待处理批次，执行幂等逻辑并推进状态机到 `Succeeded` 或 `Failed`。

> **JobServer vs MQServer 选型边界（`GO-ASYNC-001`）**：
> - 当调用方需要**按任务 ID 查询执行状态、进度、重试次数与最终错误**，或需要对单类长任务做定时/批处理扫表时，选择本章的 **JobServer（`worker/async-job`）**；
> - 当上游只需把「某件领域事实已发生」广播给多个解耦下游（搜索索引、审计、通知），由各下游独立消费时，选择下一章的 **MQServer（`event/mq-consumer`）**。

## 传统异步任务脚手架的两个经典陷阱

在缺乏架构门禁的传统 Go 模板中，异步任务服务最常踩中两颗生产暗雷：

1. **全表扫描陷阱**：Watcher 里随手调用 `store.ListAll(ctx)` 把整张任务表（包括几十万条历史 `Succeeded`/`Failed` 记录）拉进内存后再 `if job.Status == "Pending"` 过滤，业务跑两周就直接拖垮数据库与进程内存。
2. **注释掉的注册导入陷阱**：为了「避免刚生成的空白 Watcher 直接上线运行」，传统脚手架把新 Watcher 在聚合文件 `watcher/all/all.go` 里的导入默认写成注释 `//_ ".../watcher/order"`。工程师（尤其是 Coding Agent）补完业务逻辑、跑通单测后常常忘了取消注释，结果代码合入主干、CI 全绿，生产环境该任务却**一行都没执行**。

Invar 的 `worker/async-job` PatternPack 从设计与门禁两端把这两颗雷彻底拆掉：

- **强制 `Pending` 有界批查询契约**：`JobStore.ListPending(ctx, limit, maxRetries)` 在接口层就锁死了 `Status == Pending`、`RetryCount < MaxRetries` 与 `BatchSize` 上限，并由规范卡 `go/async-and-mq`（`GO-JOB-001`）持续校验。
- **标记锚点自动接线 + 可达性硬门禁**：`runtime/wiring.go` 通过 `// +invar:wiring:begin job-imports/job-register` 自动注册，且 `PACK-JOB-REACHABLE`（`INV-ARCH-ORPHAN`）在 T3 强制检查每一个 `watcher/*` 子包必须从 `cmd/<jobserver>` 组合根可达——只要敢注释掉注册，门禁立即失败！

## `worker/async-job` 运行时架构与状态机

```mermaid
flowchart LR
    subgraph Wiring["脚手架与幂等装配"]
        Cmd["cmd/acme-jobserver/main.go\n(signal.NotifyContext)"]
        Wire["runtime/wiring.go\n// +invar:wiring:begin job-imports\n// +invar:wiring:begin job-register"]
        Runner["runtime/runner.go\nRunner.Run(ctx) 周期 Ticker\nRunOnceAll(ctx) 确定性排序轮询"]
        Cmd --> Wire --> Runner
    end

    subgraph Watcher["watcher/<kind>/watcher.go (IsolateSiblings)"]
        Poll["ListPending(ctx, BatchSize, MaxRetries)\n仅拉取 Pending 且 RetryCount < MaxRetries"]
        Sem["有界并发信号量\nsem := make(chan struct{}, Concurrency)"]
        Slot["SLOT-JOB-PROCESSOR\nprocessJob(ctx, job) 幂等业务逻辑"]
        OK["MarkSucceeded(ctx, id)\nStatus = Succeeded"]
        Retry{"RetryCount + 1 >= MaxRetries?"}
        Wait["MarkFailed(..., terminal=false)\n保留 Pending + 记录 retry_count/last_error"]
        Term["MarkFailed(..., terminal=true)\nStatus = Failed (终态不再轮询)"]

        Poll --> Sem --> Slot
        Slot -->|"nil"| OK
        Slot -->|"err != nil"| Retry
        Retry -->|"否"| Wait
        Retry -->|"是"| Term
    end

    Runner -->|"RunOnce(ctx)"| Poll
```

## 实战：构建 `acme-jobserver` 并增量扩展 Watcher

### 步骤 1：初始化 JobServer 底座与首个 Watcher

如果你已通过第 03 章的 Blueprint 声明了 `archetype: jobserver`，`internal/jobserver` 骨架已自动就位；若在现有仓库中独立引入，先用 `invar pack explain` 检视契约，再以 `--action=bootstrap-service` 初始化：

```bash
invar pack explain worker/async-job

# 初始化 Runner 运行时、wiring.go 锚点与首个 ProvisionTask watcher
invar new worker/async-job \
  --action=bootstrap-service \
  -p kind=ProvisionTask \
  -p workerRoot=internal/jobserver \
  -p modulePath=github.com/acme/cloudops
```

生成目录结构清晰地隔离了管道与槽位：

```text
internal/jobserver/
├── runtime/
│   ├── runner.go                        # [plumbing] Runner 周期调度器（PollInterval、RunOnceAll、Run）
│   ├── wiring.go                        # [wiring]   job-imports / job-register 幂等锚点
│   └── provision_task_runtime_test.go   # [slot]     完整端到端并发/批大小/重试状态机测试
└── watcher/
    └── provisiontask/
        ├── doc.go                       # [plumbing] 包边界文档
        ├── watcher.go                   # [slot]     JobStore 接口、MemoryJobStore、有界并发 Watcher、SLOT-JOB-PROCESSOR
        └── watcher_test.go              # [slot]     伴生单元测试（PACK-JOB-COMPANION-TEST 强约束）
```

### 步骤 2：增量追加第二个 Watcher（`add-watcher`）

当业务需要新增 `BillingReconcile` 对账任务时，运行 `--action=add-watcher`：

```bash
invar new worker/async-job \
  --action=add-watcher \
  -p kind=BillingReconcile \
  -p workerRoot=internal/jobserver \
  -p modulePath=github.com/acme/cloudops
```

`internal/jobserver/runtime/wiring.go` 会被自动幂等 Patch，同时注册两个彼此隔离的 Watcher（`watchers` 环开启了 `isolateSiblings: true`，`provisiontask` 与 `billingreconcile` 之间禁止互相 import）：

```go
package runtime

import (
	"fmt"

	// +invar:wiring:begin job-imports
	"github.com/acme/cloudops/internal/jobserver/watcher/provisiontask"
	"github.com/acme/cloudops/internal/jobserver/watcher/billingreconcile"
	// +invar:wiring:end job-imports
)

// NewRunner constructs a Runner wired with all registered async job watchers.
func NewRunner(cfg RunnerConfig) (*Runner, error) {
	r := NewEmptyRunner(cfg)
	// +invar:wiring:begin job-register
	provisionTaskStore := provisiontask.NewMemoryJobStore()
	provisionTaskWatcher := provisiontask.NewWatcher(provisionTaskStore, provisiontask.Config{
		Concurrency: 4,
		BatchSize:   50,
		MaxRetries:  3,
	})
	if err := r.Register("provisiontask", provisionTaskWatcher.RunOnce); err != nil {
		return nil, fmt.Errorf("register %s watcher: %w", "provisiontask", err)
	}
	billingReconcileStore := billingreconcile.NewMemoryJobStore()
	billingReconcileWatcher := billingreconcile.NewWatcher(billingReconcileStore, billingreconcile.Config{
		Concurrency: 4,
		BatchSize:   50,
		MaxRetries:  3,
	})
	if err := r.Register("billingreconcile", billingReconcileWatcher.RunOnce); err != nil {
		return nil, fmt.Errorf("register %s watcher: %w", "billingreconcile", err)
	}
	// +invar:wiring:end job-register
	return r, nil
}
```

### 步骤 3：理解有界调度核心并填充 `SLOT-JOB-PROCESSOR`

在动手写业务逻辑之前，先看清楚 `internal/jobserver/watcher/provisiontask/watcher.go` 中 `RunOnce` 的确定性执行管道：

```go
func (w *Watcher) RunOnce(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// 1. 仅查询 Status == Pending 且 RetryCount < MaxRetries，严格受 BatchSize 限制
	jobs, err := w.store.ListPending(ctx, w.cfg.BatchSize, w.cfg.MaxRetries)
	if err != nil {
		return fmt.Errorf("list pending provisiontasks: %w", err)
	}
	if len(jobs) == 0 {
		return nil
	}

	// 2. 用带缓冲通道 sem 限制每轮最大并发数，ctx 取消时先排空在途协程
	sem := make(chan struct{}, w.cfg.Concurrency)
	var wg sync.WaitGroup
	for _, job := range jobs {
		job := job
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return ctx.Err()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			if procErr := w.processJob(ctx, job); procErr != nil {
				nextRetry := job.RetryCount + 1
				terminal := nextRetry >= w.cfg.MaxRetries
				_ = w.store.MarkFailed(ctx, job.ID, nextRetry, procErr.Error(), terminal)
				return
			}
			_ = w.store.MarkSucceeded(ctx, job.ID)
		}()
	}
	wg.Wait()
	return nil
}
```

而在进程入口侧，`blueprint.Apply` 生成的 `cmd/acme-jobserver/main.go` 保持极简，只负责监听系统信号并启动 `runtime.Runner`（`Runner.Run` 启动后立即执行一次 `RunOnceAll`，随后按 `PollInterval` 周期轮询并在 `ctx.Done()` 时返回 `nil` 干净退出）：

```go
ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
defer stop()

runner, err := jobrt.NewRunner(jobrt.RunnerConfig{PollInterval: time.Second})
if err != nil {
	slog.Error("init jobserver runner failed", "binary", "acme-jobserver", "error", err)
	os.Exit(1)
}
slog.Info("starting jobserver", "binary", "acme-jobserver", "watchers", runner.KnownWatchers())
if err := runner.Run(ctx); err != nil {
	slog.Error("jobserver exited", "binary", "acme-jobserver", "error", err)
	os.Exit(1)
}
```

有了这层受保护的调度底座，你只需在 `SLOT-JOB-PROCESSOR` 槽位里专注编写幂等业务逻辑：

```go
// SLOT(SLOT-JOB-PROCESSOR): Implement idempotent ProvisionTask execution logic.
func (w *Watcher) processJob(ctx context.Context, job JobRecord) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if job.Payload == "" {
		return fmt.Errorf("provision task %s: empty payload", job.ID)
	}
	// 调用幂等下游 API（如按 job.ID 作为幂等键创建集群），绝不 panic/os.Exit
	// 返回非 nil error 时，RunOnce 会自动递增 RetryCount 并持久化 LastError；
	// 达到 MaxRetries 后自动将任务置为终态 StatusFailed。
	return nil
}
```

> **零外部依赖 vs 生产持久化边界**：脚手架自带线程安全的 `MemoryJobStore`，无需安装 MySQL/PostgreSQL/Redis 即可直接跑通 `go test -race -count=1 ./...` 与本地进程联调。上线生产时，只需为 `JobStore` 窄接口（仅 `ListPending`、`MarkSucceeded`、`MarkFailed` 3 个方法）提供一个 SQL 实现（配合 `WHERE status = 'Pending' AND retry_count < ? ORDER BY id LIMIT ?` 与 `FOR UPDATE SKIP LOCKED`），在 `runtime/wiring.go` 或组合根替换注入即可，Watcher 调度逻辑零改动。

## 解剖端到端验证：`TestProvisionTaskJobRuntimeEndToEnd`

脚手架生成的 `internal/jobserver/runtime/provision_task_runtime_test.go` 不是敷衍的空测试，而是三段式实跑验证：

1. **真实装配烟雾验证**：调用默认 `runtime.NewRunner(RunnerConfig{PollInterval: 5 * time.Millisecond})`，断言 `"provisiontask"` 存在于 `KnownWatchers()`，拉起 `wiredRunner.Run(smokeCtx)` 后取消上下文并确认零错误干净退出。
2. **有界批大小、并发上限与重试终态验证**：配置 `Concurrency: 2`、`BatchSize: 3`、`MaxRetries: 2`，通过 `watcher.SetProcessor(...)` 注入带原子计数器的探针函数，压入 5 条任务后执行 `RunOnceAll`：
   - 第一轮断言精确只处理 3 条（`BatchSize` 生效），且峰值并发 `maxInFlight` 落在 `[1, 2]`（`Concurrency` 生效）；
   - 压入必败任务 `fail-job`：首次失败后断言仍为 `StatusPending`、`RetryCount == 1`、`LastError != ""`；第二次失败达到 `MaxRetries=2`，断言进入终态 `StatusFailed`；
   - 第四次再跑 `RunOnceAll`，断言 `failAttempts == 2`——终态任务绝不会被重复轮询。
3. **实时 Ticker 排空与优雅取消**：启动 `runner.Run(runCtx)`，确认新入队的 `live-1`/`live-2` 自动流转至 `StatusSucceeded`，取消 `runCtx` 后 `Run` 无泄漏退出。

## 进阶组合：与 `go/cmd-app` 两阶段组装与优雅退出配合

当 `acme-jobserver` 进入生产环境、需要同时管理数据库连接池、分布式锁/租约或健康探针端口时，推荐结合 `go/cmd-app --variant daemon-two-phase` 与规范卡 `go/architecture-and-assembly` 的两份按需 Playbook 来编写 `cmd/acme-jobserver` 入口：

```bash
# 展开两阶段组装与四层优雅关闭深度 Playbook
invar convention go/architecture-and-assembly -p two-phase-assembly
invar convention go/architecture-and-assembly -p stateful-shutdown

# 使用 daemon-two-phase 变体生成薄入口与 LIFO 回滚 Server
invar new go/cmd-app \
  --variant=daemon-two-phase \
  -p binary=acme-jobserver \
  -p service=jobapp \
  -p modulePath=github.com/acme/cloudops
```

组合后的启动与退出契约同时受 3 条机器规则强制保护：

- **容器 CPU 配额对齐（`PACK-CMD-AUTOMAXPROCS` / `GO-ASM-001`）**：若在 `main.go` 启用 `automaxprocs`，必须空白导入根包 `_ "go.uber.org/automaxprocs"`，严禁误导入无 `init()` 的子包 `_ "go.uber.org/automaxprocs/maxprocs"`。
- **无资源选项阶段（`PACK-CMD-OPTIONS-PURE` / `GO-ASM-002` + `PACK-CMD-OPTIONS-ASSERT`）**：`cmd/acme-jobserver/app/options/options.go` 的 `Complete`/`Validate`/`Config` 阶段只做配置解码与交叉校验，禁止起协程、开监听或连数据库，并包含编译期接口断言。
- **两阶段 LIFO 回滚与幂等关闭**：`internal/jobapp/server.go` 先执行无资源的 `resolveInputs(cfg)`，再进入带命名返回值 `(_ *Server, err error)` 的 `newServer`——每打开一个存储连接或探针监听器就立刻将清理函数压入 `cleanups` 切片；只要中途任意一步失败，`defer` 自动按 LIFO 逆序回滚，绝不泄漏文件句柄或数据库连接。退出时 `Server.Run` 退出并调用 `sync.Once` 保护的 `Server.Close()`，先取消 `Runner` 上下文等待在途任务 `wg.Wait()` 排空，再逆序关闭底层存储：

```mermaid
sequenceDiagram
    participant Main as cmd/acme-jobserver
    participant Opts as Options (无资源阶段)
    participant Srv as internal/jobapp.Server
    participant Res as DB/租约 & Runner

    Main->>Opts: Complete() -> Validate() -> Config()
    Main->>Srv: NewServer(ctx) -> resolveInputs(cfg)
    Srv->>Res: 打开 DB/租约 -> append(cleanups, closeDB)
    Srv->>Res: 初始化 Runner -> append(cleanups, stopRunner)
    alt 启动中途任意步骤失败 (err != nil)
        Srv-->>Res: defer 按 LIFO 逆序执行 cleanups 零泄漏回滚
    else 启动成功
        Main->>Srv: Server.Run(ctx) 驱动 Runner.Run(ctx)
        Main->>Srv: 收到 SIGTERM / ctx.Done()
        Srv->>Res: Runner 停止新轮询并等待在途 wg.Wait() 排空
        Srv->>Res: Close() (sync.Once) 按 LIFO 释放探针与 DB 连接
    end
```

## 本地验证与门禁闭环

```bash
# 1. 运行 Watcher 单元单测与 Runtime 端到端竞态测试（零外部基础设施）
go test -race -count=1 ./internal/jobserver/...

# 2. 编译 jobserver 二进制
go build -o _output/acme-jobserver ./cmd/acme-jobserver

# 3. 执行 T2/T3 静态架构不变量（验证无 panic、伴生单测齐全、所有 Watcher 可达）
invar check --profile fast --scope full
invar verify --profile task --scope full
```

## 常见失败路径

1. **新建了 Watcher 却忘记（或注释掉了）`runtime/wiring.go` 中的注册**
   - **症状**：Watcher 单元测试通过，但 `invar check --profile fast` 报错退出码 `1`。
   - **根因**：`worker/async-job` 通过 `arch.reachability` 检查每个 `watcher/*` 必须能从 `cmd/<jobserver>` 组合根到达。
   - **规则 ID**：`PACK-JOB-REACHABLE`（对应内置 `INV-ARCH-ORPHAN`）。
   - **修复**：使用 `invar new worker/async-job --action=add-watcher` 自动注册，或确保 `runtime/wiring.go` 正常注册该 Watcher 且 `cmd/acme-jobserver/main.go` 调用了 `runtime.NewRunner`。

2. **在 `processJob` 里遇到非法 Payload 时调用 `panic()` 或 `log.Fatal()`**
   - **症状**：保存 `watcher.go` 后 T2 门禁直接阻断。
   - **根因**：单条坏任务触发 `panic` 会直接击穿整个 JobServer 进程，连带中断同进程内其他正常任务。
   - **规则 ID**：`PACK-JOB-NO-PANIC` / `GO-PANIC-001`。
   - **修复**：改为返回带上下文的 `fmt.Errorf("...: %w", err)`，交由 `Watcher.RunOnce` 持久化 `retry_count` 与 `last_error`，耗尽重试后自动进入终态 `StatusFailed`。

3. **手工复制了一个 `watcher/<newkind>/watcher.go` 但未提供对应单测**
   - **症状**：`invar check --profile fast` 报缺失伴生文件。
   - **根因**：异步任务的状态流转与重试边界必须由确定性单元测试兜底。
   - **规则 ID**：`PACK-JOB-COMPANION-TEST`（对应 `INV-PACK-COMPANION-MISSING`）。
   - **修复**：为该目录补齐 `watcher_test.go`（验证 `Pending -> Succeeded`、`Pending -> Failed` 与重试上限），或直接通过 `invar new worker/async-job --action=add-watcher` 生成全套文件。

4. **两个不同业务的 Watcher 互相 `import` 共享工具函数**
   - **症状**：`internal/jobserver/watcher/billingreconcile` 导入 `internal/jobserver/watcher/provisiontask` 后门禁报错。
   - **根因**：Blueprint 为 `jobserver` 的 `watchers` 环开启了 `isolateSiblings: true`，防止后台任务间隐式耦合。
   - **规则 ID**：`INV-ARCH-ISO`。
   - **修复**：将公共数据模型或辅助逻辑提取到独立的共享环（并在 `.invar/architecture.yaml` 中显式声明），保持各 Watcher 之间完全隔离。

5. **给 `cmd/acme-jobserver/main.go` 加 `automaxprocs` 时导入了错误子包**
   - **症状**：T2 编辑检查报错，提示 blank import 是静默空操作。
   - **根因**：误写了 `_ "go.uber.org/automaxprocs/maxprocs"`，该子包不含 `init()`，容器环境下 `GOMAXPROCS` 仍读取宿主机核数导致剧烈调度抖动。
   - **规则 ID**：`PACK-CMD-AUTOMAXPROCS` / `GO-ASM-001`。
   - **修复**：改为导入根包 `_ "go.uber.org/automaxprocs"`。

## 本章小结

- **状态驱动与有界执行**：`worker/async-job` 将 `Pending` 过滤、`BatchSize` 批上限、`Concurrency` 信号量与 `MaxRetries` 终态状态机内建于标准管道，从结构上根除全表扫描与无界协程雪崩。
- **杜绝「假上线」注册漏网**：通过 `// +invar:wiring:begin job-imports/job-register` 自动接线配合 `PACK-JOB-REACHABLE` 与 `PACK-JOB-COMPANION-TEST`，保证每个 Watcher 都真实挂载、不 Panic 且具备端到端并发与重试测试。
- **生产生命周期护航**：结合 `go/cmd-app --variant daemon-two-phase` 与 `two-phase-assembly` / `stateful-shutdown` Playbook，可在零泄漏下完成数据库/租约装配与排空退出。

[下一章：05丨开发分区安全的事件消费服务（MQServer）](05-mq-service.md)
