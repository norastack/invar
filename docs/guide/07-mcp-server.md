# 07丨构建面向 AI Agent 的 MCP 工具服务（MCPServer）

MCP（Model Context Protocol）解决的是 **"AI Coding Agent 如何以标准化协议发现并安全调用你的工程系统"**。没有 MCP 之前，每接入一个 IDE 或 Agent，都要重复手写胶水脚本与提示词约定；有了 MCP 之后，服务端只需通过 JSON-RPC 2.0 暴露一组带 JSON Schema 契约的工具，Claude Code、Cursor、Codex 等客户端即可统一发现并调用。

但把现有 REST/gRPC 接口原封不动套一层 JSON-RPC 暴露给大模型，往往在上线第一天就翻车。本章基于演练仓库 `github.com/acme/cloudops` 构建 **`acme-mcpserver`**，同时对照剖析 **Invar 自身内置的纯标准库 10 工具 MCP 服务端**（`internal/invar/mcpserver/server.go`），完整覆盖：面向 LLM 的工具设计、三传输层与鉴权架构、`PACK-MCP-STDOUT-PURE` 防帧污染门禁、多 IDE 接入配置以及零依赖 `printf` 管道调试。

---

## 1. 为 LLM 设计 API 与为人类设计 API 的本质差异

人类工程师可以读源码、翻 Swagger 文档、看报错栈；**LLM 在调用工具时只能看到三个字段：`name`、`description`、`inputSchema`**。这决定了 MCP 工具设计必须遵循三条反直觉的纪律：

1. **工具数量克制与命名空间隔离**：每次对话都会把 `tools/list` 的完整 Schema 塞进模型上下文。把 80 个细粒度 CRUD 接口全挂上去，既浪费 Token 又会显著拉低模型选错工具的概率。推荐按业务域拆分为 `<namespace>_<verb_noun>`（例如 `cluster_inspect`、`release_get_status`），注册表按名称字典序确定性排序（`sort.Strings`），且工具名一旦发布保持稳定。
2. **LLM 级 `InputSchema`**：不要只写 `"type": "string"`。必填项明确列入 `required`，有限集合写清 `enum`，字段 `description` 里写明单位、格式与语义边界（例如"集群标识名，如 `prod-cn-east`，非内部 UUID"）。把约束前置到 Schema，比事后在 handler 里报错省去一整轮推理消耗。
3. **严格区分业务错误（`isError: true`）与协议错误（JSON-RPC `error`）**：
   - **协议错误**（`-32700` Parse Error、`-32601` Method Not Found、`-32602` Invalid Params / 未知工具名）：由框架层通过 JSON-RPC `error` 对象返回，表示客户端发出的请求本身违反协议。
   - **业务错误**（参数为空、资源不存在、权限不足、下游超时）：由工具正常返回 JSON-RPC `result`，但设置 `"isError": true` 并附上**可行动的错误文案**（例如 `"release_get_status: 'app' is required"`），让模型在下一轮自主修正参数重试，而不是中断整个 MCP 会话（规范卡 `go/cli-and-mcp` 中的 `GO-MCP-002`）。

---

## 2. 三传输架构与 `tools/call` 交互闭环

下面的架构图对应 Invar 自身 `internal/invar/mcpserver/server.go` 的真实纯标准库实现，也是 `acme-mcpserver` 演进为多传输生产服务时的参考蓝图：

```mermaid
flowchart TD
    subgraph T["传输接入层 (Protocol Version 2024-11-05)"]
        STDIO["stdio: stdin/stdout NDJSON (单行 JSON-RPC, 8MB Scanner)"]
        SHTTP["streamable-http: POST /mcp 或 / (无状态请求-响应)"]
        SSE["sse: GET /sse (推 endpoint/message) + POST /message?sessionId=..."]
    end

    SHTTP --> AUTH["可选 Bearer 鉴权中间件 (crypto/subtle.ConstantTimeCompare)"]
    SSE --> AUTH
    STDIO --> DISP["HandleJSONRPC(ctx, raw) — JSON-RPC 2.0 分发器"]
    AUTH -->|"鉴权通过 + 8MB LimitReader"| DISP

    DISP -->|"initialize / ping"| META["返回 protocolVersion, capabilities.tools, serverInfo"]
    DISP -->|"无 id 通知 (如 notifications/initialized)"| NOOP["返回 nil (stdio 不写字节 / HTTP 返回 202)"]
    DISP -->|"tools/list"| REG["确定性排序注册表 (sort.Strings)"]
    DISP -->|"tools/call"| REG

    REG --> NS1["tool/cluster (cluster_inspect)"]
    REG --> NS2["tool/release (release_get_status)"]
    NS1 -.->|"isolateSiblings: true 禁止横向互引"| NS2
    NS1 -->|"日志严格走 slog + os.Stderr"| ERR["os.Stderr (绝不污染 stdout)"]
```

下面这条时序图展示一次完整会话里，**业务自纠（`isError: true`）** 与 **协议错误（`-32602`）** 的分流路径：

```mermaid
sequenceDiagram
    autonumber
    participant C as AI Client (Claude Code / Cursor / Codex)
    participant S as MCP Server (HandleJSONRPC)
    participant H as Tool Handler (release_get_status)

    C->>S: {"id":1, "method":"initialize", ...}
    S-->>C: {"id":1, "result":{"protocolVersion":"2024-11-05", "capabilities":{"tools":{"listChanged":false}}}}
    C->>S: {"method":"notifications/initialized"} (无 id 通知)
    Note right of S: 通知不回响应字节
    C->>S: {"id":2, "method":"tools/list"}
    S-->>C: {"id":2, "result":{"tools":[...]}}

    C->>S: {"id":3, "method":"tools/call", "params":{"name":"release_get_status", "arguments":{"app":""}}}
    S->>H: ExecuteGetStatus(ctx, rawArgs)
    H-->>S: CallResult{IsError: true, Text: "release_get_status: 'app' is required"}
    S-->>C: {"id":3, "result":{"isError":true, "content":[{"type":"text","text":"..."}]}}
    Note over C: 模型读取 isError 文本并补全参数重试

    C->>S: {"id":4, "method":"tools/call", "params":{"name":"release_get_status", "arguments":{"app":"billing","cluster":"prod-cn-east"}}}
    S->>H: ExecuteGetStatus(ctx, rawArgs)
    H-->>S: CallResult{IsError: false, Text: "{\"status\":\"healthy\",...}"}
    S-->>C: {"id":4, "result":{"isError":false, "content":[{"type":"text","text":"..."}]}}

    C->>S: {"id":5, "method":"tools/call", "params":{"name":"unknown_tool"}}
    S-->>C: {"id":5, "error":{"code":-32602, "message":"unknown tool \"unknown_tool\""}}
```

---

## 3. 从 Blueprint 起步与增量新增工具命名空间

### 3.1 在 `.invar/blueprint.yaml` 中声明 `mcpserver`

在 `github.com/acme/cloudops` 的 `.invar/blueprint.yaml` 里新增 `mcpserver` 服务：

```yaml
spec:
  services:
    - name: mcpserver
      binaryName: acme-mcpserver
      archetype: mcpserver
      groups: [cluster]
      starterKind: Inspect
```

运行 `invar blueprint apply`，Invar 会生成：
- `cmd/acme-mcpserver/main.go`（注意它显式使用 `slog.New(slog.NewJSONHandler(os.Stderr, nil))`，确保日志绝不落入 `stdout`）；
- `configs/acme-mcpserver.yaml`（默认 `transport: stdio`、`httpAddr: 127.0.0.1:8081`）；
- `internal/mcpserver/tool/cluster/{doc.go,inspect.go,register_inspect.go,inspect_test.go}`；
- `.invar/architecture.yaml` 中自动同步 `mcpserver` 组件（`tools` 环覆盖 `internal/mcpserver/tool/**`，开启 `isolateSiblings: true` 与 `requireReachableFromComposedBy: true`）以及绑定 `mcpserver-mcp-tools`（`uses: mcp/tool-namespace`）。

### 3.2 用 `invar new mcp/tool-namespace` 扩展 `release` 命名空间

先查 T0 边界与 Pack 说明，再生成 `release_get_status` 工具：

```bash
invar arch map internal/mcpserver
invar pack explain mcp/tool-namespace
invar new mcp/tool-namespace \
  -p namespace=release \
  -p tool=GetStatus \
  -p mcpRoot=internal/mcpserver
```

脚手架返回明确的分工清单：

```text
Scaffolded PatternPack "mcp/tool-namespace"
  CREATED  internal/mcpserver/tool/release/doc.go
  CREATED  internal/mcpserver/tool/release/get_status.go
  CREATED  internal/mcpserver/tool/release/register_get_status.go
  CREATED  internal/mcpserver/tool/release/get_status_test.go

Fill Slots (Code evolves here):
  - [SLOT-MCP-TOOL-SCHEMA] internal/mcpserver/tool/release/register_get_status.go (GetStatusToolSpec)
  - [SLOT-MCP-TOOL-HANDLER] internal/mcpserver/tool/release/get_status.go (GetStatusArgs, HandleGetStatus)

Protected Plumbing (Architecture holds here):
  - internal/mcpserver/tool/release/doc.go

Wiring Checklist (Required before T3 completion):
  1. Register release.GetStatusToolSpec() into the MCP server tool registry (enforced by PACK-MCP-REACHABLE)
```

### 3.3 填充 LLM 级 Schema 与业务 Handler

在 `internal/mcpserver/tool/release/register_get_status.go`（`SLOT-MCP-TOOL-SCHEMA`）中补齐精确的描述、必填项与枚举约束：

```go
func GetStatusToolSpec() ToolDefinition {
	return ToolDefinition{
		Namespace:   "release",
		Name:        "get_status",
		Qualified:   "release_get_status",
		Description: "Inspect the latest deployment release status of an application in a target CloudOps cluster (read-only).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"app": map[string]any{
					"type":        "string",
					"description": "Application slug name (e.g. 'billing-api'), not numeric ID.",
				},
				"cluster": map[string]any{
					"type":        "string",
					"description": "Target cluster identifier.",
					"enum":        []string{"dev-cn-east", "staging-cn-east", "prod-cn-east"},
				},
				"include_events": map[string]any{
					"type":        "boolean",
					"description": "Whether to include the last 5 rollout events (defaults to false).",
				},
			},
			"required": []string{"app", "cluster"},
		},
		Execute: ExecuteGetStatus,
	}
}
```

在 `internal/mcpserver/tool/release/get_status.go`（`SLOT-MCP-TOOL-HANDLER`）中校验参数并返回 `snake_case` 结构化字典；任何校验或业务错误都会被 `ExecuteGetStatus` 包装成 `CallResult{IsError: true, Text: err.Error()}`，不触发协议层崩溃：

```go
type GetStatusArgs struct {
	App           string `json:"app"`
	Cluster       string `json:"cluster"`
	IncludeEvents bool   `json:"include_events,omitempty"`
}

func HandleGetStatus(ctx context.Context, rawArgs json.RawMessage) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var in GetStatusArgs
	if err := json.Unmarshal(rawArgs, &in); err != nil {
		return nil, fmt.Errorf("release_get_status: invalid JSON arguments: %w", err)
	}
	if strings.TrimSpace(in.App) == "" {
		return nil, errors.New("release_get_status: 'app' is required (pass application slug name)")
	}
	switch in.Cluster {
	case "dev-cn-east", "staging-cn-east", "prod-cn-east":
	default:
		return nil, fmt.Errorf("release_get_status: unsupported cluster %q (expected dev-cn-east, staging-cn-east, or prod-cn-east)", in.Cluster)
	}
	return map[string]any{
		"tool":           "release_get_status",
		"app":            in.App,
		"cluster":        in.Cluster,
		"phase":          "healthy",
		"revision":       "v2.14.3",
		"include_events": in.IncludeEvents,
	}, nil
}
```

---

## 4. `stdio` 帧纯净度与 `PACK-MCP-STDOUT-PURE` 机械拦截

在 `stdio` 模式下，客户端通过子进程的 `stdin` 发送单行 JSON-RPC，并逐行解析 `stdout` 的 JSON 响应。**哪怕在某个深层工具函数里留了一句临时调试用的 `fmt.Println("debug:", in)`，整条 JSON-RPC 流就会立刻报 Parse Error，客户端直接断开连接。**

Invar 把这条最易踩坑的约定变成了编辑期（T2）强门禁：
- `PACK-MCP-STDOUT-PURE`（定义在 `packs/mcp/tool-namespace/pack.yaml`，作用于 `internal/mcpserver/**/*.go`）与内置规范卡 `GO-MCP-001`（`conventions/go/cli-and-mcp.yaml`）均调用 Go 语义分析器 `go.stdio-hygiene`。
- 分析器在 `checkStdioHygiene` 中遍历每个非 `main()` 函数的类型化 AST，只要检测到 `fmt.Print` / `fmt.Println` / `fmt.Printf` 或直接引用 `os.Stdout`，在 T2 保存文件的毫秒级检查内就会立刻报错并阻断提交：

```text
[ERROR] PACK-MCP-STDOUT-PURE  internal/mcpserver/tool/release/get_status.go:42
  Direct fmt.Println() writes to os.Stdout inside HandleGetStatus(); use injected IOStreams or structured stderr logging
  Remediation: Use slog/stderr for diagnostic logs and return structured tool payloads via Handle.
```

正确的诊断日志写法是把 `slog` 显式绑定到 `os.Stderr`：

```go
logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
logger.InfoContext(ctx, "inspecting release status", "app", in.App, "cluster", in.Cluster)
```

同时 `PACK-MCP-NO-PANIC`（`go.no-panic`）禁止工具包调用 `panic`/`os.Exit`/`log.Fatal*`，`PACK-MCP-REACHABLE` 确保每个 `internal/mcpserver/tool/*` 命名空间包都已注册进 `cmd/acme-mcpserver/**`。

---

## 5. 三种传输方式选型、安全边界与诚实边界

### 5.1 `stdio` / `streamable-http` / `sse` 怎么选？

| 传输方式 | 端点 / 通道 | 适用场景 | 工程权衡与局限 |
| :--- | :--- | :--- | :--- |
| `stdio` | `stdin` / `stdout` NDJSON | 本地 IDE / Coding Agent（Claude Code、Cursor、Codex） | **本地首选**：零端口暴露、进程隔离、天然跟随父进程权限；单进程仅服务单客户端 |
| `streamable-http` | `POST /mcp`（通知回 202） | 内网共享只读服务、多客户端并发调用 | 无状态单请求-单响应，易于水平扩展；必须配认证与反向代理，避免内网横向越权 |
| `sse` | `GET /sse` + `POST /message?sessionId=...` | 需要服务端持续事件流的浏览器或长连接客户端 | 需维护内存会话表（`sseClients`），进程重启会断开全部连接；跨实例部署需要粘性会话 |

### 5.2 HTTP / SSE 传输的安全底线（`GO-MCP-003`）

一旦把 MCP 服务端监听到网络端口，就等于把平台能力交给了所有能访问该端口的调用方。必须守住四道防线：
1. **默认绑定回环地址**：如 `invar mcp` 默认 `--addr 127.0.0.1:8089`，切忌把无认证服务绑定到 `0.0.0.0`。
2. **常量时间 Bearer 鉴权**：参考 `internal/invar/mcpserver/server.go` 的 `authMiddleware`，使用 `crypto/subtle.ConstantTimeCompare` 校验 `Authorization: Bearer <token>`，避免时序侧信道泄露。
3. **请求体上限与读头超时**：HTTP 服务端设置 `ReadHeaderTimeout: 10 * time.Second`，读体使用 `io.LimitReader(r.Body, 8*1024*1024)` 防止慢速头攻击或巨型 JSON OOM。
4. **工具内显式 RBAC**：MCP 只解决"怎么调用"，绝不代表调用者自动获得管理员权限。写操作工具（如回滚、删除、扩缩容）必须在工具内部校验调用者身份与作用域，或仅对外暴露只读工具、写操作留给人机确认流程。

### 5.3 诚实边界：Starter 骨架 vs 生产多传输运行时

- `invar blueprint apply` 生成的 `cmd/acme-mcpserver/main.go` 是**最小可编译注册骨架**（验证工具注册、隔离与全部静态门禁），并不内置完整的 HTTP/SSE 路由。
- 当要把 `acme-mcpserver` 升级为可被 Claude Code / HTTP 客户端直接调用的完整进程时，可以直接参考 `internal/invar/mcpserver/server.go` 的纯标准库 `ServeStdio` + `HTTPHandler` 模式在 `internal/mcpserver/server/` 实现传输层（并在 `.invar/architecture.yaml` 注册 `server` 环），或者引入第三方 Go MCP SDK 并通过 `externalDependencies.confined` 将其围栏在 `server` 层，避免污染 `tool/*` 业务包。

---

## 6. 接入 AI IDE：自定义服务与 Invar 自身的 10 工具 MCP 服务

除了开发业务侧的 `acme-mcpserver`，**Invar 自身就是一个开箱即用的纯标准库 MCP 服务端**（命令 `invar mcp`），将整套 T0–T3 架构治理能力直接暴露给 AI Coding Agent：

```bash
# 1. 本地 stdio 模式（默认，供 Claude Code / Cursor / Codex 拉起）
invar mcp --transport stdio

# 2. 内网 Streamable HTTP / SSE 模式（支持 --auth-token 或环境变量 INVAR_MCP_TOKEN）
invar mcp --transport streamable-http --addr 127.0.0.1:8089 --auth-token dev-secret
```

`invar mcp` 通过确定性排序注册表暴露了 **13 个内置治理工具**（定义于 `internal/invar/mcpserver/server.go`）：

| 编号 | 工具名 | 治理阶段 | 核心用途 |
| :--- | :--- | :--- | :--- |
| 1 | `invar_arch_diff` | Review / T3 | 对比 `baseRef` 生成 `.invar/` 架构契约变更摘要与风险等级 |
| 2 | `invar_arch_map` | T0 | 查询目标目录所属组件/环边界、受限 SDK、绑定 Pack 与自动触发的规范卡 |
| 3 | `invar_blueprint_apply` | T0 / Bootstrap | 从 `.invar/blueprint.yaml` 初始化或扩展多服务并同步 `architecture.yaml` |
| 4 | `invar_check` | T2 / T3 | 运行 `edit` 单文件或 `fast` 全图静态架构与语义门禁 |
| 5 | `invar_code_entries` | T0 | 检索静态注册入口及精确符号 ID |
| 6 | `invar_code_map` | T0 / T2 | [按工作树双向追踪调用、引用与实现](code-map.md) |
| 7 | `invar_code_semantics` | T0 / T3 | 按入口读取业务语义待办、已核对说明和证据位置 |
| 8 | `invar_convention` | T0 | 读取规范卡总览（`overview`）、指定卡片或按需展开深度 Playbook |
| 9 | `invar_feature_map` | T0 / T3 | 列出 FeatureMap 并根据 Git Diff 计算受影响的业务特性与验证器 |
| 10 | `invar_new` | T0 / T1 | 确定性脚手架生成（支持 `variant` / `action`）并应用幂等 `wiringPatches` |
| 11 | `invar_pattern_explain` | T0 | 查验 PatternPack 的 `decisionContract`、槽位、受保护骨架与参考手册 |
| 12 | `invar_rules_explain` | T2 / T3 | 按规则 ID 查询根因、修复步骤与代码示例 |
| 13 | `invar_verify` | T3 | 执行静态门禁 + codegen 漂移检查 + 受影响构建/测试并封装 `evidenceDigest` |

### 6.1 一键无损配置 Claude Code / Cursor / Codex

在仓库根目录执行 `invar ide init`，即可无损合并 `.mcp.json`、注入 `AGENTS.md`/`CLAUDE.md` 锚点、写入 `.cursor/rules/invar.mdc` 以及实时 T1/T2/T3 Hooks：

```bash
invar ide init --ide all --hooks
```

随后把你自建的 `acme-mcpserver` 并排加入同一个 `.mcp.json`（注意：**客户端启动子进程时的工作目录不一定在仓库根目录，自定义二进制路径与配置文件路径一律使用绝对路径**）：

```json
{
  "mcpServers": {
    "invar": {
      "command": "invar",
      "args": ["mcp", "--transport", "stdio"]
    },
    "acme-cloudops": {
      "command": "/abs/path/to/cloudops/_output/acme-mcpserver",
      "args": ["--config", "/abs/path/to/cloudops/configs/acme-mcpserver.yaml"]
    }
  }
}
```

如果使用 Claude Code CLI 命令行注册自定义本地 MCP 服务，也可以直接运行：

```bash
claude mcp add --transport stdio acme-cloudops -- \
  /abs/path/to/cloudops/_output/acme-mcpserver \
  --config /abs/path/to/cloudops/configs/acme-mcpserver.yaml
```

---

## 7. 零客户端依赖的 `printf` 管道与 HTTP 调试

不需要打开任何 IDE，用标准 `printf` 管道就能直接验证 `stdio` 协议握手、通知静默与工具调用。下面以真实可运行的 `invar mcp --transport stdio` 为例（自建 `acme-mcpserver` 接入 `ServeStdio` 后完全同构）：

```bash
# 1. 验证 initialize -> notifications/initialized -> tools/list 完整握手
printf '%s\n' \
  '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","clientInfo":{"name":"probe","version":"1"},"capabilities":{}}}' \
  '{"jsonrpc":"2.0","method":"notifications/initialized"}' \
  '{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}' \
  | invar mcp --transport stdio

# 2. 验证 tools/call 调用 invar_rules_explain，并观察未知规则返回 isError: true
printf '%s\n' \
  '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"invar_rules_explain","arguments":{"ruleId":"INV-ARCH-ORPHAN"}}}' \
  '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"invar_rules_explain","arguments":{"ruleId":"NON_EXISTENT"}}}' \
  | invar mcp --transport stdio
```

预期现象：
- 第一组命令输出**恰好两行**纯 JSON（`id: 1` 与 `id: 2`，无 `id` 的通知不产生任何输出），`tools` 数组按字母序列出全部 13 个工具。
- 第二组命令中 `id: 1` 返回 `"isError": false` 与规则详情；`id: 2` 返回 `"isError": true` 与 `"unknown rule ID \"NON_EXISTENT\""`（而非 JSON-RPC 协议错误）。

验证 Streamable HTTP 与 Bearer 鉴权同样只需 `curl`：

```bash
# 健康检查无需鉴权
curl -sf http://127.0.0.1:8089/healthz

# 未携带 Token 应返回 401
curl -i -X POST http://127.0.0.1:8089/mcp \
  -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":1,"method":"ping"}'

# 携带 Bearer Token 正常返回 JSON-RPC result
curl -sf -X POST http://127.0.0.1:8089/mcp \
  -H 'Authorization: Bearer dev-secret' \
  -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'
```

---

## 本地验证与门禁闭环

```bash
# T1: 预写边界校验
invar guard --pre-write internal/mcpserver/tool/release/get_status.go

# T2: 编辑期即时校验（验证 PACK-MCP-STDOUT-PURE / GO-MCP-001 / PACK-MCP-NO-PANIC）
invar check --profile edit --file internal/mcpserver/tool/release/get_status.go

# T3: 全图静态架构与 Pack 门禁（验证 PACK-MCP-REACHABLE 与工具命名空间同级隔离）
invar check --profile fast --scope full

# 单测与竞态检查（覆盖 InputSchema 完整性、空参数 isError=true、正常返回）
go test -race -count=1 -v ./internal/mcpserver/...
go build ./cmd/acme-mcpserver

# T3 最终交付门禁
invar verify --profile task --scope full
```

---

## 常见失败路径

1. **工具里加了一句 `fmt.Printf` 排查问题，IDE 客户端报 JSON 解析失败并断开**
   - **现象**：Claude Code / Cursor 提示 `invalid character ... looking for beginning of value` 并关闭 MCP 连接，同时 T2 检查拦截。
   - **根因**：`stdio` 传输把 `stdout` 独占为 JSON-RPC 帧通道，任何非 JSON 文本都会破坏帧边界。
   - **规则 ID**：`PACK-MCP-STDOUT-PURE`、`GO-MCP-001`
   - **修复**：删除 `fmt.Print*` 与 `os.Stdout` 引用，日志统一走 `slog.New(slog.NewJSONHandler(os.Stderr, nil))`。

2. **新建了 `tool/release` 命名空间，但 `tools/list` 里查不到新工具**
   - **现象**：`go test ./internal/mcpserver/tool/release` 全绿，但服务启动后未注册该工具，T3 静态检查报错。
   - **根因**：`release.GetStatusToolSpec()` 尚未注册进 `cmd/acme-mcpserver` 可达的工具注册表。
   - **规则 ID**：`PACK-MCP-REACHABLE` / `INV-ARCH-ORPHAN`
   - **修复**：在 MCP 服务端注册入口显式引入并注册 `release.GetStatusToolSpec()`，重新运行 `invar check --profile fast`。

3. **把业务参数校验失败包装成 JSON-RPC `-32602` 错误，导致 Agent 反复重试或中止**
   - **现象**：输入合法 JSON 但缺少业务字段时返回协议层错误，模型无法稳定感知修正提示；或工具内直接 `panic` 把常驻进程打崩。
   - **根因**：混淆了协议错误与业务错误语义，或违反无 panic 约束。
   - **规则 ID**：`PACK-MCP-NO-PANIC`、`GO-MCP-002`
   - **修复**：在 `Handle*` 中返回语义清晰的 `error`，经 `Execute*` 包装为 `CallResult{IsError: true, Text: err.Error()}`。

4. **两个工具命名空间互相直接调用触发同级隔离报错**
   - **现象**：`tool/release` 直接导入 `tool/cluster` 里的结构体或查询函数。
   - **根因**：`mcpserver` 组件的 `tools` 环开启了 `isolateSiblings: true`，保持各命名空间正交可独立删改。
   - **规则 ID**：`INV-ARCH-HEX`
   - **修复**：将共享的后端客户端或领域查询服务抽离至独立的底层组件/包，由组合根注入到各工具命名空间。

5. **本地接入 IDE 时报连接立即关闭（`EOF`），但终端手工跑正常**
   - **现象**：`.mcp.json` 中写了 `./_output/acme-mcpserver` 或相对 `--config configs/acme-mcpserver.yaml`，IDE 拉起进程瞬间退出。
   - **根因**：IDE 启动 MCP 子进程的工作目录不保证是项目根目录，相对路径寻址失败导致进程退出。
   - **规则 ID**：无静态规则（运行时环境契约）
   - **修复**：在 `.mcp.json` 中将二进制与配置文件路径全部改为绝对路径，先用 `printf ... | <command>` 在任意目录下（如 `/tmp`）验证通过后再交给 IDE。

---

## 本章小结

- **面向 LLM 设计契约**：控制工具数量与命名空间边界，把单位、枚举与必填项写进 `InputSchema`，用 `isError: true` 给模型可自纠的业务错误反馈。
- **`stdout` 纯净是 `stdio` 传输的生命线**：`PACK-MCP-STDOUT-PURE`（`go.stdio-hygiene`）与 `GO-MCP-001` 在 T2 编辑期即机械封堵 `fmt.Print*` 和 `os.Stdout`，诊断日志严格走 `os.Stderr`。
- **按边界选传输与设防**：本地优先 `stdio`，内网共享选 `streamable-http` 并强制回环绑定或常量时间 Bearer 鉴权（`crypto/subtle`），写操作工具必须内置 RBAC 校验。
- **双 MCP 协同提效**：通过 `invar ide init --ide all --hooks` 将 Invar 自身的 10 工具治理服务端与业务自建 `acme-mcpserver` 一并接入 IDE，并用 `printf` 管道零依赖回归验证。

[下一章：08丨开发声明式聚合 API Server（kube-apiserver 风格）](08-declarative-apiserver.md)
