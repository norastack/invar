# 05丨开发事件驱动的消息队列服务（MQServer）

消息队列服务解决一个非常具体的架构问题：**上游不想等待下游完成所有副作用，下游也不想被上游的突发流量打穿**。当 `acme-webserver` 创建完一笔订单，只需要把"订单已创建"这条领域事实写入事件流即可返回；计费、审计、搜索索引和通知服务各自按自己的消费节奏处理。

代价同样明确：系统从"一次同步调用"退化为"一条最终一致的事件链路"。**分区内有序性、重复投递幂等、毒丸消息隔离、消费位点（offset）提交时机**，每一项都必须在架构层定死，否则上线后就会演变成难以复现的数据丢失或消费组假死。

本章基于统一演练仓库 `github.com/acme/cloudops`，用 `invar blueprint apply` 落地 `acme-mqserver`，用 `invar new event/mq-consumer --action add-consumer` 增量扩展第二个 topic 消费者，并深入拆解 Invar 如何把**后置提交（Post-Process Offset Commit）**、`event_id` 幂等门控和死信路由做成零外部依赖即可在 `go test -race` 下验证的受治运行时。

---

## 1. 何时选 MQServer：`JobServer` 与 `MQServer` 的边界

`jobserver`（上一章的 `worker/async-job`）和 `mqserver`（本章的 `event/mq-consumer`）都能做异步解耦，但两者承载的契约完全不同。Invar 内置规范卡 `go/async-and-mq` 中的 `GO-ASYNC-001` 给出了直接的判别准则：

| 对比维度 | `JobServer`（`worker/async-job`） | `MQServer`（`event/mq-consumer`） |
| :--- | :--- | :--- |
| 核心语义 | **命令 / 任务队列**：上游提交一个待执行任务 | **事件流 / 领域广播**：上游宣告"某件事已经发生" |
| 上游关注点 | 关心执行结果，需要凭 `job_id` 查询状态与回执 | 不关心谁消费、消费几次，生产与消费完全解耦 |
| 消费模型 | 单任务竞争认领（`Pending` 状态表 + 重试预算） | 多消费组独立广播，各组自行推进分区 `offset` |
| 顺序保障 | 按创建时间 / 优先级轮询，不保证实体级严格顺序 | 同一分区内按 `offset` 严格串行有序（实体 ID 作分区键） |
| 失败处理 | 持久化 `retry_count` 与 `last_error`（`GO-JOB-001`） | 瞬时错误扣留 `offset` 等待重投；毒丸路由 `DeadLetterSink`（`GO-MQ-001`） |
| 典型场景 | 导出大报表、批量同步集群元数据、发送定时摘要 | 订单生命周期同步、支付账务对账、跨服务审计与搜索索引更新 |

> **选型底线**：如果上游需要查询"这个任务成功了没有"，用 `JobServer`；如果把需要回执的任务塞进 MQ，最终还得自己维护一张状态表，复杂度翻倍。反过来，高频领域事件且存在多个下游订阅方时，用 `MQServer`，避免任务表无限膨胀。

---

## 2. 脚手架拓扑与事件消费全链路

下面的流程图把 `event/mq-consumer` 的两个生命周期阶段合在一张图里：上半段是 `blueprint apply` 与 `invar new` 如何通过锚点补丁（`wiringPatches`）完成增量接线；下半段是运行时从 `Broker` 拉取记录到安全提交 `offset+1` 的完整执行链。

```mermaid
flowchart TD
    subgraph S1["阶段一：脚手架与受控增量接线"]
        BP[".invar/blueprint.yaml (archetype: mqserver)"] -->|"invar blueprint apply"| INIT["生成 runtime/broker.go + runtime/wiring.go + consumer/order"]
        ADD["invar new event/mq-consumer --action add-consumer -p kind=Payment"] -->|"生成 consumer/payment + payment_runtime_test.go"| PATCH["幂等写入 wiring.go 锚点 (mq-imports / mq-register)"]
        INIT --> WIRE["cmd/acme-mqserver/main.go -> runtime.NewEngine(...)"]
        PATCH --> WIRE
    end

    subgraph S2["阶段二：分区串行运行时与后置 Offset 提交"]
        BRK["runtime.Broker (Topic -> Partition -> Offset Log)"] -->|"DrainOnce 按分区顺序取 nextPending"| ENG["runtime.Engine"]
        ENG -->|"RecordHandler(ctx, rec)"| HND["Consumer.HandleRecord"]
        HND -->|"JSON 解析 / Validate 失败"| DLQ["DeadLetterSink (记录原因并放行位点)"]
        HND -->|"AlreadyProcessed(event_id) == true"| SKIP["幂等跳过副作用 (返回 nil)"]
        HND -->|"EventCreated / Updated / Deleted"| BIZ["Slot 业务处理 + onEvent Hook"]
        HND -->|"未知 EventType"| DLQ
        BIZ -->|"瞬时失败返回 error"| HOLD["扣留 offset (本轮跳出分区，下轮重投同一 offset)"]
        BIZ -->|"成功"| MARK["IdempotencyStore.MarkProcessed(event_id)"]
        MARK --> COMMIT["Engine 提交 Broker.commit(topic, pid, offset+1)"]
        SKIP --> COMMIT
        DLQ -->|"DLQ 写入成功"| COMMIT
    end
```

在 `github.com/acme/cloudops` 中，这条链路同时受到 `.invar/architecture.yaml` 里两层环约束的保护：
- `consumers` 环（`internal/mqserver/consumer/**`）：开启 `isolateSiblings: true` 和 `requireReachableFromComposedBy: true`。`consumer/order` 与 `consumer/payment` 彼此正交隔离，禁止横向互相导入，且每个消费者包都必须从 `cmd/acme-mqserver/**` 可达。
- `runtime` 环（`internal/mqserver/runtime/**`）：声明 `allowRings: [consumers]`，负责汇聚所有 topic 消费者、承载 broker 引擎与接线锚点。

---

## 3. 从 Blueprint 起步与增量追加消费者

### 3.1 在 `.invar/blueprint.yaml` 中声明 `mqserver`

在 `github.com/acme/cloudops` 根目录的 `.invar/blueprint.yaml` 里新增 `mqserver` 服务（以 `Order` 作为首个 starter 消费者）：

```yaml
apiVersion: invar.dev/v1alpha1
kind: Blueprint
metadata:
  name: acme
  modulePath: github.com/acme/cloudops
  shortDescription: "Acme CloudOps multi-service platform"
  image:
    registryPrefix: ghcr.io/acme
    dockerfileMode: multi-stage
    distrolessMode: auto
  deploymentMethod: kubernetes
  makefileMode: structured
spec:
  services:
    - name: mqserver
      binaryName: acme-mqserver
      archetype: mqserver
      starterKind: Order
```

执行应用命令（可先加 `--dry-run` 预览）：

```bash
invar blueprint apply --dry-run
invar blueprint apply
```

`invar blueprint apply` 会自动以默认动作 `--action bootstrap-service` 调用内置 Pack `event/mq-consumer`，并同步 `.invar/architecture.yaml`：

```text
cmd/acme-mqserver/main.go                    # 监听 SIGINT/SIGTERM，启动 runtime.NewEngine + eng.Run
configs/acme-mqserver.yaml                   # brokers 与 groupId 默认配置
internal/mqserver/runtime/broker.go          # 受保护 plumbing：内存分区 Broker、幂等存储、DLQ 与 Engine
internal/mqserver/runtime/wiring.go          # 接线锚点文件（mq-imports / mq-register）
internal/mqserver/runtime/order_runtime_test.go # 零外部依赖的端到端 -race 运行时测试
internal/mqserver/consumer/order/doc.go      # 受保护 plumbing
internal/mqserver/consumer/order/envelope.go # Fill Slot: SLOT-EVENT-ENVELOPE
internal/mqserver/consumer/order/handler.go  # Fill Slot: SLOT-EVENT-HANDLER
internal/mqserver/consumer/order/handler_test.go
build/docker/acme-mqserver/Dockerfile
manifests/deploy/acme-mqserver.yaml
```

### 3.2 T0 契约检查与增量追加第二个 Topic（`Payment`）

按照 T0 规范，在写新消费者之前先检查目录架构上下文与 Pack 决策契约：

```bash
invar arch map internal/mqserver
invar pack explain event/mq-consumer
```

`invar pack explain event/mq-consumer` 会明确列出 `decisionContract`：
- 当 `internal/mqserver/runtime/wiring.go` 尚不存在时，选 `--action bootstrap-service`。
- 当 `internal/mqserver/runtime/wiring.go` 已存在时，选 `--action add-consumer`——保留既有 `broker.go` 与 `wiring.go`，仅生成新的消费者包并幂等修补锚点。

现在为支付事件追加第二个消费者 `Payment`（`modulePath` 会从 `go.mod` 自动识别，无需手填）：

```bash
invar new event/mq-consumer \
  --action add-consumer \
  -p kind=Payment \
  -p mqRoot=internal/mqserver
```

CLI 会输出精准的变更清单、可编辑槽位与受保护骨架：

```text
Scaffolded PatternPack "event/mq-consumer" (variant= action=add-consumer)
  CREATED  internal/mqserver/consumer/payment/doc.go
  CREATED  internal/mqserver/consumer/payment/envelope.go
  CREATED  internal/mqserver/consumer/payment/handler.go
  CREATED  internal/mqserver/consumer/payment/handler_test.go
  CREATED  internal/mqserver/runtime/payment_runtime_test.go
  PATCHED  internal/mqserver/runtime/wiring.go

Fill Slots (Code evolves here):
  - [SLOT-EVENT-ENVELOPE] internal/mqserver/consumer/payment/envelope.go (PaymentPayload, EventType)
  - [SLOT-EVENT-HANDLER] internal/mqserver/consumer/payment/handler.go (Consumer.onCreated, Consumer.onUpdated, Consumer.onDeleted)

Protected Plumbing (Architecture holds here):
  - internal/mqserver/runtime/broker.go
  - internal/mqserver/consumer/payment/doc.go
```

打开被自动修补的 `internal/mqserver/runtime/wiring.go`，可以看到 `mq-imports` 与 `mq-register` 两个锚点内已经有序追加了 `payment`，且重复执行同一条 `invar new` 命令会命中 `dedupKey`（`payment.TopicName`），实现严格幂等、零重复代码：

```go
package runtime

import (
	"context"
	"fmt"

	// +invar:wiring:begin mq-imports
	"github.com/acme/cloudops/internal/mqserver/consumer/order"
	"github.com/acme/cloudops/internal/mqserver/consumer/payment"
	// +invar:wiring:end mq-imports
)

func NewEngine(broker *Broker, idem *MemoryIdempotencyStore, dlq *MemoryDeadLetterSink) (*Engine, error) {
	if broker == nil {
		return nil, fmt.Errorf("mq runtime: broker is required")
	}
	eng := NewBrokerEngine(broker)
	// +invar:wiring:begin mq-register
	// ... orderConsumer 注册在前，paymentConsumer 幂等追加在后 ...
	// +invar:wiring:end mq-register
	return eng, nil
}
```

> **Fill Slots vs Protected Plumbing**：业务代码只演进在 `envelope.go` 和 `handler.go` 的 Slot 中；`runtime/broker.go` 的后置提交语义与 `wiring.go` 的锚点结构属于受保护骨架，不能为了"图快"拆成异步 goroutine 抢先提交 offset。

---

## 4. 深潜：为什么"先提交再异步处理"会静默丢消息

很多 Go Kafka 消费模板为了追求吞吐，习惯这样写消费循环：

```go
// 反模式：每条记录丢进 goroutine 异步跑，主循环立刻批量提交 offset
fetches.EachRecord(func(r *kgo.Record) {
    go e.process(ctx, r)
})
_ = client.CommitUncommittedOffsets(ctx) // 致命问题：处理尚未完成，位点已前进！
```

这会直接把系统拖进 **"at-most-once"（最多一次）静默丢消息陷阱**，带来三种灾难性后果：
1. **进程崩溃即丢失**：`CommitUncommittedOffsets` 返回成功后进程被 OOMKill 或发版重启，goroutine 中尚未写库的订单消息永远不会再被 Kafka 重投。
2. **下游瞬时抖动即跳过**：数据库超时导致 `e.process` 返回错误，但该批次的 offset 已经提交，失败记录既不会重投也没有死信，静默蒸发。
3. **乱序覆盖状态**：如果把提交挪进并发 goroutine 内部，分区 0 的 `offset=11`（`order.updated`）可能先于 `offset=10`（`order.created`）完成并提交，Kafka 认为 `<=11` 全部消费完毕，直接跳过失败的 `offset=10`。

下面的时序图直观对比了这两种提交语义的差异：

```mermaid
sequenceDiagram
    autonumber
    participant B as Broker (Partition 0)
    participant Bad as 反模式引擎 (异步抢先提交)
    participant Good as Invar runtime.Engine (分区串行后置提交)
    participant DB as 下游存储 / IdempotencyStore

    Note over B,DB: 场景：offset=10 处理时下游数据库瞬时超时
    B->>Bad: Poll offset=10
    Bad-->>Bad: spawn goroutine 处理 offset=10
    Bad->>B: 立即 CommitUncommittedOffsets(11)
    Bad->>DB: 写入失败 (timeout) -> 无法重投，消息永久丢失！

    B->>Good: nextPending(topic, p=0) -> offset=10
    Good->>DB: HandleRecord(offset=10) -> 瞬时超时返回 err
    Good--xB: 扣留 commit，立即 break 停止推进 Partition 0
    B->>Good: 下次 DrainOnce 重投 offset=10
    Good->>DB: HandleRecord(offset=10) 成功 -> MarkProcessed(event_id)
    Good->>B: Broker.commit(topic, p=0, offset=11)
```

### 4.1 `runtime/broker.go` 如何从结构上锁死后置提交

查看生成的 `internal/mqserver/runtime/broker.go` 中 `Engine.DrainOnce` 的核心实现：

```go
for _, topic := range topics {
    handler := handlers[topic]
    for _, pid := range e.broker.partitionIDs(topic) {
        for {
            if err := ctx.Err(); err != nil {
                return processed, err
            }
            rec, ok := e.broker.nextPending(topic, pid)
            if !ok {
                break
            }
            if err := handler(ctx, rec); err != nil {
                if firstErr == nil {
                    firstErr = fmt.Errorf("consume topic %s partition %d offset %d: %w", topic, pid, rec.Offset, err)
                }
                break // 关键：本分区立即停止推进，offset 不提交，避免越过失败记录
            }
            e.broker.commit(topic, pid, rec.Offset+1)
            processed++
        }
    }
}
```

注意两个工程细节：
- **严格分区顺序**：同一分区内只有 `handler(ctx, rec)` 返回 `nil`，才会推进 `pl.committed = rec.Offset + 1`；一旦出错立即 `break`，绝不跳过失败记录。
- **分区间独立容错**：`break` 只跳出当前分区的内层循环，不会因为 Partition 0 的一条瞬时错误把其他健康分区卡死，同时 `firstErr` 以 `%w` 向上传递供告警日志记录。

### 4.2 `HandleRecord` 的四道安全门控与业务 Slot 填充

在 `internal/mqserver/consumer/order/handler.go` 中，每条记录都会依次通过四道确定性门控：
1. **信封解码与校验（`json.Unmarshal` + `env.Validate`）**：JSON 损坏或缺少 `event_id` / `payload.entity_id` 属于不可重试的毒丸消息——若配置了 `DeadLetterSink`，写入死信并返回其结果（放行 offset，避免毒丸卡死整个分区）。
2. **`event_id` 幂等门控（`IdempotencyStore.AlreadyProcessed`）**：后置提交保证至少一次（at-least-once），因此在"业务成功但提交前进程崩溃"时会触发重复投递；提前查 `event_id` 命中则直接返回 `nil`，跳过副作用并推进位点。
3. **类型分发与未知版本兜底**：`EventCreated` / `EventUpdated` / `EventDeleted` 路由到对应业务方法；遇到未来版本或非法 `EventType` 时走 `default` 分支路由到 `DeadLetterSink`，拒绝静默丢弃。
4. **成功后置标记（`MarkProcessed`）**：只有业务方法和可选的 `onEvent` 回调全部返回 `nil`，才调用 `MarkProcessed(ctx, env.EventID)` 并递增 `processed` 原子计数器。

在 `SLOT-EVENT-ENVELOPE`（`internal/mqserver/consumer/order/envelope.go`）与 `SLOT-EVENT-HANDLER`（`internal/mqserver/consumer/order/handler.go`）中填入真实的订单领域逻辑：

```go
// internal/mqserver/consumer/order/envelope.go (SLOT-EVENT-ENVELOPE)
type OrderPayload struct {
	EntityID    string `json:"entity_id"`    // 必填：同时作为 Kafka 分区键
	Version     int64  `json:"version"`      // 单调递增版本号，防止乱序覆盖
	TenantID    string `json:"tenant_id"`
	AmountCents int64  `json:"amount_cents"`
	Status      string `json:"status"`
}
```

```go
// internal/mqserver/consumer/order/handler.go (SLOT-EVENT-HANDLER)
// 通过依赖接口解耦下游仓储，保持 consumer 包对具体数据库/Kafka SDK 零耦合
type OrderProjectionStore interface {
	UpsertOrder(ctx context.Context, p OrderPayload) error
	MarkDeleted(ctx context.Context, entityID string, version int64) error
}

func (c *Consumer) onCreated(ctx context.Context, env EventEnvelope) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.proj == nil {
		return nil
	}
	// 瞬时数据库错误直接以 %w 返回：Engine 扣留 offset，等待下次重投
	if err := c.proj.UpsertOrder(ctx, env.Payload); err != nil {
		return fmt.Errorf("upsert created order %s (v%d): %w", env.Payload.EntityID, env.Payload.Version, err)
	}
	return nil
}
```

### 4.3 零外部依赖的 `-race` 运行时端到端证明

`event/mq-consumer` 为每个消费者自动生成 `internal/mqserver/runtime/<kind>_runtime_test.go`（如 `order_runtime_test.go` 和 `payment_runtime_test.go`），在**不启动 Kafka、不启动 Redis/Postgres** 的前提下，通过 `go test -race -count=1 ./...` 一次性验证 5 条核心契约：
1. **分区内严格有序**：连续发布 `EventCreated -> EventUpdated -> EventDeleted`，验证 `CommittedOffset == 3`、`PendingCount == 0`。
2. **重复 `event_id` 幂等跳过**：重发同一 `EventID`，验证位点推进到 `4`、DLQ 为空且 `ProcessedCount()` 不重复增长。
3. **毒丸与未知类型路由死信**：发布畸形 JSON `{malformed-json` 与未知事件类型 `order.unsupported`，验证位点推进到 `6` 且 `dlq.Entries()` 精确捕获 2 条带原因的记录。
4. **瞬时故障扣留位点与重试收敛**：利用 `Consumer.SetEventHook` 注入首次失败，验证首次 `DrainOnce` 返回错误且 `CommittedOffset` 死死停在 `0`；二次重试成功后位点推进到 `1`、`ProcessedCount() == 1`；再次重投同一 `event_id` 时被幂等门控拦截。
5. **实时轮询与优雅退出**：在 goroutine 中启动 `eng.Run(runCtx, 5*time.Millisecond)`，发布实时事件等待位点推进后取消 `runCtx`，验证 `Run` 干净返回 `nil` 且无竞态条件。

---

## 5. 诚实边界：从内存 Runtime 切换到生产 Kafka 适配器

必须明确区分脚手架已交付的**零基础设施本地闭环**与**生产环境必须补齐的外部适配器**：

- **脚手架已开箱即用**：进程内分区日志 `runtime.Broker`、内存版 `MemoryIdempotencyStore` / `MemoryDeadLetterSink`、完整的分区串行后置提交语义、`go test -race` 端到端测试、以及所有架构门禁。
- **上线生产前需补齐**：真实 Kafka/RocketMQ 客户端适配器、持久化 `IdempotencyStore`（PostgreSQL 唯一键表或带 TTL 的 Redis）、写往 `<topic>.dlq` 的真实 `DeadLetterSink`、消费者重平衡回调（`OnPartitionsRevoked` 排空在途记录）、以及 OpenTelemetry `traceparent` 跨进程传播。

### 5.1 用 `externalDependencies.confined` 隔离 Kafka SDK

切忌把 `github.com/twmb/franz-go/pkg/kgo` 或 `github.com/IBM/sarama` 直接引入 `internal/mqserver/consumer/**`。在 `.invar/architecture.yaml` 中添加一条受限依赖围栏，把 Kafka SDK 严格锁死在 `runtime` 环与组合根中：

```yaml
spec:
  externalDependencies:
    confined:
      - id: INV-KAFKA-CONFINED
        packages:
          - github.com/twmb/franz-go/**
          - github.com/IBM/sarama/**
        allowIn:
          - cmd/acme-mqserver/**
          - internal/mqserver/runtime/**
        rationale: "Kafka SDK 必须封装在 runtime 适配器层，禁止泄漏进 consumer 领域处理包。"
```

接着在 `internal/mqserver/runtime/kafka_adapter.go` 中实现基于 `franz-go`（禁用自动提交 `kgo.DisableAutoCommit()`）的分区串行消费循环，直接复用所有既有的 `consumer.HandleRecord`：

```go
// internal/mqserver/runtime/kafka_adapter.go（生产适配器示意）
func (a *KafkaAdapter) ConsumeLoop(ctx context.Context) error {
	for {
		fetches := a.client.PollFetches(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if errs := fetches.Errors(); len(errs) > 0 {
			for _, fe := range errs {
				slog.WarnContext(ctx, "kafka fetch error", "topic", fe.Topic, "partition", fe.Partition, "error", fe.Err)
			}
		}
		// 严格按分区串行消费：单条成功才 CommitRecords，失败则停止推进该分区
		fetches.EachPartition(func(p kgo.FetchTopicPartition) {
			handler, ok := a.handlers[p.Topic]
			if !ok {
				return
			}
			for _, rec := range p.Records {
				err := handler(ctx, Record{
					Topic:     rec.Topic,
					Partition: rec.Partition,
					Offset:    rec.Offset,
					Key:       rec.Key,
					Value:     rec.Value,
				})
				if err != nil {
					slog.WarnContext(ctx, "handler failed; withholding offset",
						"topic", rec.Topic, "partition", rec.Partition, "offset", rec.Offset, "error", err)
					return // 跳出当前分区，下一轮 Poll 仍从该 offset 重投
				}
				if commitErr := a.client.CommitRecords(ctx, rec); commitErr != nil {
					slog.ErrorContext(ctx, "commit record failed",
						"topic", rec.Topic, "partition", rec.Partition, "offset", rec.Offset, "error", commitErr)
					return
				}
			}
		})
	}
}
```

因为所有消费者依赖的都是纯接口 `IdempotencyStore`、`DeadLetterSink` 和标准结构体 `Record`，从内存 `Broker` 切换到 `KafkaAdapter` 时，`consumer/order` 和 `consumer/payment` **一行代码都不需要改**。

---

## 6. Day-2 架构治理与自动化门禁

`event/mq-consumer` 在 `.invar/architecture.yaml` 绑定后，以下规则会在 T1/T2/T3 自动执行，无需人工 Code Review 盯防：

| 规则 ID | 检查机制 | 阶段 | 强制语义 |
| :--- | :--- | :--- | :--- |
| `PACK-MQ-NO-PANIC` | `go.no-panic` | T2 / T3 | 禁止 `consumer/**/*.go` 与 `runtime/**/*.go` 调用 `panic`、`os.Exit` 或 `log.Fatal*`，防止单条毒丸消息拖垮整个消费组 |
| `PACK-MQ-COMPANION-TEST` | `archetype.companion-files` | T3 | 每个 `consumer/<kind>/handler.go` 必须配对 `handler_test.go`，覆盖幂等与死信路径 |
| `PACK-MQ-REACHABLE` | `arch.reachability` | T3 | 每个 `consumer/*` 包必须从 `cmd/acme-mqserver/**` 可达，杜绝写了消费者却漏注册 topic |
| `INV-ARCH-HEX` | 环边界 + `isolateSiblings` | T2 / T3 | 禁止 `consumer/order` 横向导入 `consumer/payment`，禁止 `consumer` 反向依赖 `runtime` |
| `INV-KAFKA-CONFINED` | `externalDependencies.confined` | T2 / T3 | 禁止 `consumer/**` 直接导入 Kafka SDK |
| `GO-ERR-001` | `go.error-wrap` | T2 / T3 | `fmt.Errorf` 包装错误必须使用 `%w`，保留瞬时故障与 `context.Canceled` 的错误链 |
| `INV-NO-ESCAPE-HATCH` | 逃生舱拦截 | T2 / T3 | 禁止通过 `//nolint` 绕过门禁 |

---

## 本地验证与门禁闭环

每次新增消费者或修改业务 Slot 后，按 T1 → T2 → T3 完整跑通本地验证（零外部 Kafka 依赖即可全绿）：

```bash
# T1: 预写边界校验（确认新路径已被 .invar/architecture.yaml 认领）
invar guard --pre-write internal/mqserver/consumer/payment/handler.go

# T2: 单文件编辑期语义检查（毫秒级捕获 panic、错误链截断、跨环导入）
invar check --profile edit --file internal/mqserver/consumer/payment/handler.go

# T3: 全量静态架构图 + Pack 不变量检查（可达性、伴生测试、同级隔离）
invar check --profile fast --scope full

# 编译与全量竞态测试（覆盖 Order + Payment 的后置提交、幂等、DLQ、实时轮询）
go build ./...
go test -race -count=1 -v ./internal/mqserver/...

# T3 最终验收：静态门禁 + 受影响构建与测试，生成加密 evidenceDigest
invar verify --profile task --scope full
```

若需要本地验证二进制启动与信号优雅退出：

```bash
go run ./cmd/acme-mqserver
# 预期输出包含：starting mqserver binary=acme-mqserver topics="[order.events.v1 payment.events.v1]"
# 按 Ctrl+C 触发 SIGINT，进程干净退出（退出码 0）
```

---

## 常见失败路径

1. **新增消费者后无消费日志，T3 门禁拦截**
   - **现象**：手工复制了 `internal/mqserver/consumer/invoice/` 目录，本地单测全绿，但运行时 `KnownTopics()` 里没有 `invoice.events.v1`。
   - **根因**：未通过 `invar new event/mq-consumer --action add-consumer` 生成，导致 `internal/mqserver/runtime/wiring.go` 缺少该包导入与 `eng.Register` 调用。
   - **规则 ID**：`PACK-MQ-REACHABLE` / `INV-ARCH-ORPHAN`
   - **修复**：运行 `invar new event/mq-consumer --action add-consumer -p kind=Invoice -p mqRoot=internal/mqserver`，或按提示在 `wiring.go` 的 `mq-imports` 与 `mq-register` 锚点间完成注册。

2. **两个消费者互相复用结构体触发跨包拦截**
   - **现象**：在 `consumer/payment/handler.go` 中直接 `import ".../consumer/order"` 复用 `OrderPayload`，编辑期检查立刻报错。
   - **根因**：`consumers` 环开启了 `isolateSiblings: true`，阻止同级消费者横向耦合形成网状依赖。
   - **规则 ID**：`INV-ARCH-HEX`
   - **修复**：将跨事件共享的领域契约提取到独立的公共包（并在 `.invar/architecture.yaml` 注册归属），不要在 `consumer/*` 之间交叉导入。

3. **遇到无法解析的消息直接 `panic` 或跳过测试文件**
   - **现象**：在 `handler.go` 中写了 `panic("unexpected event")` 或删除了 `handler_test.go`。
   - **根因**：消费端 panic 会导致整个 `acme-mqserver` 进程重启并引发消费组频繁 Rebalance；缺少单测无法验证幂等与死信行为。
   - **规则 ID**：`PACK-MQ-NO-PANIC`、`PACK-MQ-COMPANION-TEST`
   - **修复**：将不可恢复的格式/类型错误路由至 `c.dlq.PublishDeadLetter(...)`，瞬时故障返回 `%w` 包装的 `error`；补齐 `handler_test.go`。

4. **把 Kafka SDK 放进 `consumer/` 导致单测无法脱离集群运行**
   - **现象**：在 `consumer/order/handler.go` 中导入 `github.com/twmb/franz-go/pkg/kgo` 读取 `*kgo.Record`。
   - **根因**：违反依赖围栏，`consumer` 层与具体 MQ 传输 SDK 耦合。
   - **规则 ID**：`INV-KAFKA-CONFINED`（或 `INV-ARCH-UNDECLARED-DEP`）
   - **修复**：在 `internal/mqserver/runtime/` 完成 `*kgo.Record` 到 `order.Record` 的字段映射，`consumer` 层保持纯 stdlib 结构体签名。

5. **同实体更新与删除事件出现状态回滚**
   - **现象**：下游数据库偶尔把已删除的订单又改回 `Updated` 状态。
   - **根因**：生产端未把 `OrderPayload.EntityID` 设为消息 `Key`，同一订单的不同事件落入不同分区导致跨分区乱序消费。
   - **规则 ID**：`GO-MQ-002`（`go/async-and-mq` 规范卡）
   - **修复**：生产端强制使用 `EntityID` 作为分区键，并在消费端存储层结合 `Version` 做乐观并发检查（仅接受 `incoming.Version > stored.Version`）。

---

## 本章小结

- **选型边界清晰**：需要任务回执与状态追踪用 `JobServer`；领域事件广播与多下游解耦用 `MQServer`。
- **后置提交是可靠性底线**：`event/mq-consumer` 通过 `runtime/broker.go` 的分区串行循环锁死了"先成功处理、再提交 `offset+1`"的 at-least-once 语义，并用 `event_id` 幂等门控和 `DeadLetterSink` 兜住重复投递与毒丸消息。
- **受控增量接线与零外部依赖验证**：`--action add-consumer` 通过 `mq-imports` / `mq-register` 锚点幂等扩展多 topic，`*_runtime_test.go` 在 `go test -race` 下无需外部 Kafka 即可验证完整状态机。
- **架构护栏常态化**：`PACK-MQ-NO-PANIC`、`PACK-MQ-COMPANION-TEST`、`PACK-MQ-REACHABLE` 与 `INV-ARCH-HEX` 在 Day-2 持续防止遗漏接线、同级耦合和毒丸崩溃。

[下一章：06丨构建 kubectl 风格的工程化命令行工具（CLITool）](06-kubectl-style-cli.md)
