# 06丨构建 kubectl 风格的工程化命令行工具（CLITool）

写一个能跑的 Go 命令行脚本很简单，但构建一个像 `kubectl` 一样经得起团队长期维护与 CI 脚本集成的 CLI 工具，需要解决六件截然不同的工程问题：**薄入口、分组命令树、依赖注入、确定性输出契约、可编程退出码、以及无痛扩展的外部插件机制**。任何一个环节凑合——比如在子命令里随手写 `fmt.Println` 和 `os.Exit(1)`——都会让命令彻底丧失单元测试能力，也让自动化流水线无法可靠解析输出。

本章基于统一演练仓库 `github.com/acme/cloudops`，构建平台运维工具 **`acmectl`**。我们会结合 Invar 自身的 CLI 架构设计（不拉入沉重的 `k8s.io/kubectl` 依赖树），走完从 `invar blueprint apply`、`invar new cli/kubectl-command` 到实现真实 HTTP 查询命令、`bytes.Buffer` 无网络单测与 Day-2 门禁的全链路。

---

## 1. 生产级 CLI 的六层工程骨架

一个成熟的 `kubectl` 风格 CLI 由六块职责清晰的组件拼装而成，Invar 自身的 `cmd/invar` + `internal/invar/cmd/` 正是这一架构的活体参考实现：

1. **极薄入口（`cmd/<bin>/main.go`）**：只负责构造核心引擎/上下文、注入标准 `IOStreams{In: os.Stdin, Out: os.Stdout, ErrOut: os.Stderr}`、调用 `cmd.Execute(...)` 并把返回的整数交给 `os.Exit(code)`。业务逻辑绝不进入 `main.go`。
2. **分组命令注册表（`cmd/util/registry.go` + `cmd/all/all.go`）**：每个子命令在 `init()` 中调用 `cmdutil.Register(groupID, NewCommand)`，聚合包 `cmd/all/all.go` 通过空白导入触发注册。根命令按分组渲染 `--help`，新增子命令无需修改中心路由代码。
3. **`Complete -> Validate -> Run` 三段式生命周期**：
   - `Complete(args)`：解析位置参数、补全环境变量与默认值，不触发不可逆外部副作用。
   - `Validate()`：纯校验函数，拒绝非法组合（如不支持的 `--output`、缺失 `--server`），极易做表驱动测试。
   - `Run(ctx)`：真正发起 I/O 并将结果写入 `IOStreams.Out`。
4. **注入式 `IOStreams` 与双模式输出**：所有正常输出写入 `o.Streams.Out`，诊断与错误写入 `o.Streams.ErrOut`。默认 `-o table`（基于 `text/tabwriter` 对齐）面向终端阅读，显式 `-o json` 面向 `jq` 和 CI 脚本解析。
5. **Fail-Closed 确定性退出码**：子命令永远不调用 `os.Exit`，而是返回带退出码的 `ExitError`（参考 `pkg/report/report.go` 的 `0/1/2/3` 协议），由根 `Execute` 统一打印并退出，确保 `defer` 正常执行：
   - `0`（`ExitPass`）：执行成功。
   - `1`（`ExitViolation`）：业务/校验断言失败（如资源检查不通过）。
   - `2`（`ExitIncomplete`）：参数错误、配置缺失、网络不可达或未知内部故障。
   - `3`（`ExitTimeout`）：操作超时（`context.DeadlineExceeded`）。
6. **轻量 `$PATH` 插件委派（`<bin>-<subcmd>`）**：当用户输入内置命令树中不存在的子命令（如 `acmectl audit`）时，根执行器自动在 `$PATH` 中查找可执行文件 `acmectl-audit`，透传参数与 `IOStreams` 并原样返回其退出码。

```mermaid
flowchart TD
    MAIN["cmd/acmectl/main.go (仅 15 行薄入口)"] -->|"Execute(args, StandardIOStreams())"| EXEC["internal/cli/cmd.Execute"]
    ALL["cmd/all/all.go (空白导入触发 init)"] -.->|"cmdutil.Register(GroupID, ctor)"| REG["Grouped Command Registry"]
    REG --> ROOT["Root Cobra Command (SilenceUsage + SilenceErrors)"]
    EXEC --> FIND{"root.Find(args) 命中内置命令?"}

    FIND -->|"命中"| SUB["子命令 Options 生命周期"]
    SUB --> C["1. Complete(args) — 补全默认值与配置"]
    C --> V["2. Validate() — 纯参数校验"]
    V --> R["3. Run(ctx) — 通过 Factory 调用后端"]
    R --> OUT["写入 IOStreams.Out (-o table / -o json)"]
    R -->|"返回 typed ExitError / error"| CODE["统一映射退出码 (0 / 1 / 2 / 3) 写入 IOStreams.ErrOut"]

    FIND -->|"未命中 (且非 help / flag)"| PLUG["tryExternalPlugin: exec.LookPath('acmectl-' + args[0])"]
    PLUG -->|"在 $PATH 找到"| RUNP["透传 IOStreams 执行外部插件并原样返回 ExitCode"]
    PLUG -->|"未找到"| ERR2["返回 ExitIncomplete (2)"]
```

### 为什么 Invar 拒绝引入 `k8s.io/kubectl` 依赖？

很多早期脚手架直接依赖 `k8s.io/kubectl/pkg/cmd` 和 `k8s.io/cli-runtime` 来获得 `IOStreams`、分组帮助和插件分发。但在非 Kubernetes 集群直连场景下，这一依赖会带来沉重代价：拉入数十个 `k8s.io/*` 传递模块、动辄增加 20MB+ 二进制体积，并把版本升级绑定在 Kubernetes 小版本周期上。

对照 `internal/invar/cmd/cmd.go` 与 `internal/invar/cmd/util/registry.go` 可以看到，**只用 `github.com/spf13/cobra` + Go 标准库**，不到 150 行代码就能完整实现：
- `cobra.Group` 原生分组帮助；
- 3 字段极简 `IOStreams{In, Out, ErrOut}`；
- `exec.LookPath("<bin>-" + args[0])` 外部插件发现与退出码透传；
- `errors.As(err, &exitErr)` 统一确定性退出码映射。

> **架构取舍**：只有当你的 CLI 本身就是操作 Kubernetes 资源的专用客户端（必须复用 `kubeconfig`、`RESTClientGetter`、`resource.Builder`）时才引入 `k8s.io/cli-runtime`；对于普通平台 CLI（如 `acmectl` 或 `invar`），标准库 + Cobra 是更轻量、零版本泥潭的工程解。

---

## 2. 选型判断：`cli/kubectl-command` 还是 `go/cmd-app`？

Invar 内置了两个与命令行相关的 PatternPack，动手前先明确分工：

```mermaid
flowchart LR
    Q["需要开发一个命令行可执行文件"] --> D1{"是否面向多子命令交互式工具 (类似 kubectl / git / invar)?"}
    D1 -->|"是 (多子命令 + IOStreams + table/json)"| P1["blueprint archetype: clitool + invar new cli/kubectl-command"]
    D1 -->|"否 (单一入口进程)"| D2{"是常驻守护进程还是单次诊断/迁移工具?"}
    D2 -->|"单次执行即退出 (probe / migrate / dump)"| P2["invar new go/cmd-app --variant oneshot-command"]
    D2 -->|"常驻服务 (拥有锁 / 监听端口 / 子进程)"| P3["invar new go/cmd-app --variant daemon-two-phase"]
```

- **`cli/kubectl-command`**（配合 `archetype: clitool`）：面向 `acmectl` 这类多子命令 CLI，核心护栏是 `PACK-CLI-IOSTREAMS`、`PACK-CLI-NO-EXIT` 和 `PACK-CLI-REACHABLE`。
- **`go/cmd-app --variant oneshot-command`**：面向独立的单次运维命令（如 `acme-migrate`），提供 `cmd/<bin>/app/options` 的无资源初始化阶段（`PACK-CMD-OPTIONS-PURE`、`PACK-CMD-OPTIONS-ASSERT`）和 `internal/<svc>/server.go` 的两阶段 LIFO 回滚清理骨架（`resolveInputs -> newServer -> Run -> Close`），在执行完一次任务后自动执行 LIFO `Close()` 退出。

---

## 3. 从 Blueprint 起步并扩展 `get-cluster` 子命令

### 3.1 在 `.invar/blueprint.yaml` 中声明 `clitool`

在 `github.com/acme/cloudops` 的 `.invar/blueprint.yaml` 中添加 `acmectl`：

```yaml
spec:
  services:
    - name: cli
      binaryName: acmectl
      archetype: clitool
      starterKind: Status
```

执行 `invar blueprint apply`：
- 与服务端 archetype 不同，Invar 识别到 `archetype: clitool` 后**不会**为其生成多余的 `manifests/deploy/acmectl.yaml` 或 `docker-compose` 服务项，但会将其纳入 `Makefile` 的 `BINS` 构建目标。
- 直接调用 `cli/kubectl-command --action=bootstrap-cli` 一步生成完整六层根骨架：`cmd/acmectl/main.go`、`internal/cli/cmd/cmd.go`、`internal/cli/cmd/all/all.go`（含 `// +invar:wiring:begin cli-imports` 锚点）、`internal/cli/cmd/util/{iostreams,exiterror,factory,registry}.go` 以及起步子命令 `internal/cli/cmd/status/{doc.go,status.go,status_test.go}`。
- 在 `.invar/architecture.yaml` 中自动注册 `INV-CLI-COBRA-CONFINED` 隔离规则、`cli` 组件（`core` 共享基础环、`commands` 子命令环开启 `isolateSiblings: true` 与 `requireReachableFromComposedBy: true`、`wiring` 聚合环）以及绑定 `cli-cli-commands`（`uses: cli/kubectl-command`）。

### 3.2 用 `invar new cli/kubectl-command` 追加标准与流式子命令

先通过 T0 检查目标路径、Pack 契约与按需 Playbook，再分别生成标准命令 `get-cluster`（`--variant=standard`）与 SSE 流式命令 `watch-events`（`--variant=streaming`）：

```bash
invar arch map internal/cli/cmd
invar pack explain cli/kubectl-command
invar convention go/cli-and-mcp --playbook cli-streaming-and-tui

# 追加标准请求-响应子命令（复用 util.IOStreams/Factory/Register，自动幂等补丁 all/all.go）
invar new cli/kubectl-command --action=add-command --variant=standard -p name=get-cluster -p cliRoot=internal/cli/cmd

# 追加 SSE / --wait / watch 长流式子命令（预置 Stage 1 活动门控、Last-Event-ID 续订、心跳看门狗与 TTY 清理槽位）
invar new cli/kubectl-command --action=add-command --variant=streaming -p name=watch-events -p cliRoot=internal/cli/cmd -p group=operations
```

输出清晰标出了 `Created`、`Patched`、`Fill Slots`、`Protected Plumbing` 与 `Wiring Checklist`：

```text
Scaffolded PatternPack "cli/kubectl-command" (variant=standard, action=add-command)
  CREATED  internal/cli/cmd/get-cluster/doc.go
  CREATED  internal/cli/cmd/get-cluster/get_cluster.go
  CREATED  internal/cli/cmd/get-cluster/get_cluster_test.go
  PATCHED  internal/cli/cmd/all/all.go

Fill Slots (Code evolves here):
  - [SLOT-CLI-OPTIONS-RUN] internal/cli/cmd/get-cluster/get_cluster.go (GetClusterOptions.Complete, GetClusterOptions.Validate, GetClusterOptions.Run)
      Implement Complete -> Validate -> Run writing exclusively to o.Streams.Out/ErrOut without calling fmt.Print* or os.Exit

Protected Plumbing (Architecture holds here):
  - cmd/acmectl/main.go
  - internal/cli/cmd/cmd.go
  - internal/cli/cmd/util/iostreams.go
  - internal/cli/cmd/util/exiterror.go
  - internal/cli/cmd/util/registry.go
  - internal/cli/cmd/get-cluster/doc.go

Wiring Checklist (Required before T3 completion):
  1. Confirm internal/cli/cmd/all/all.go blank-imports _ "github.com/acme/cloudops/internal/cli/cmd/get-cluster" via cli-imports anchor
  2. Run `go test -race -count=1 ./internal/cli/cmd/get-cluster/...` and `invar check --profile fast`
```

与第 5 章 `event/mq-consumer` 对齐，`cli/kubectl-command` 通过 `wiringPatches` 将新子命令幂等写入 `internal/cli/cmd/all/all.go` 的 `cli-imports` 锚点，同时保留 `PACK-CLI-REACHABLE` 在 T3 门禁做可达性兜底。

---

## 4. 实战演进：实现真实的 `get-cluster` 子命令与可测试封装

### 4.1 在 `SLOT-CLI-OPTIONS-RUN` 填入完整业务逻辑

生成的 `internal/cli/cmd/get-cluster/get_cluster.go` 已经搭好了 `IOStreams` 与三段式骨架。现在将其改造成真实的平台查询命令：支持从 `--server` 或 `ACME_SERVER` 环境变量拉取集群列表、超时控制、受限错误体读取，以及 `-o table|json` 双格式输出：

```go
package getcluster

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
	"time"
)

// IOStreams 封装标准输入、输出与错误流，彻底隔离 os.Stdout/os.Stderr。
type IOStreams struct {
	In     io.Reader
	Out    io.Writer
	ErrOut io.Writer
}

type ClusterSummary struct {
	Name   string `json:"name"`
	Region string `json:"region"`
	Phase  string `json:"phase"`
	Nodes  int    `json:"nodes"`
}

// GetClusterOptions 承载标志位与可注入依赖。
// SLOT(SLOT-CLI-OPTIONS-RUN): 仅向 o.Streams.Out/ErrOut 输出，禁止 fmt.Print* / os.Exit。
type GetClusterOptions struct {
	Streams    IOStreams
	Server     string
	Token      string
	Output     string
	Timeout    time.Duration
	HTTPClient *http.Client
}

func NewGetClusterOptions(streams IOStreams) *GetClusterOptions {
	return &GetClusterOptions{
		Streams: streams,
		Output:  "table",
		Timeout: 10 * time.Second,
	}
}

// Complete 仅做默认值补全与客户端初始化，不触发网络请求。
func (o *GetClusterOptions) Complete(_ []string) error {
	if o.Output == "" {
		o.Output = "table"
	}
	if strings.TrimSpace(o.Server) == "" {
		o.Server = strings.TrimSpace(os.Getenv("ACME_SERVER"))
	}
	if strings.TrimSpace(o.Token) == "" {
		o.Token = strings.TrimSpace(os.Getenv("ACME_TOKEN"))
	}
	o.Server = strings.TrimRight(o.Server, "/")
	if o.Timeout <= 0 {
		o.Timeout = 10 * time.Second
	}
	if o.HTTPClient == nil {
		o.HTTPClient = &http.Client{Timeout: o.Timeout}
	}
	return nil
}

// Validate 纯函数参数校验，零外部副作用。
func (o *GetClusterOptions) Validate() error {
	switch o.Output {
	case "table", "json":
	default:
		return fmt.Errorf("unsupported --output %q (expected table or json)", o.Output)
	}
	if o.Server == "" {
		return errors.New("missing --server (or set ACME_SERVER)")
	}
	u, err := url.Parse(o.Server)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("invalid --server URL %q", o.Server)
	}
	return nil
}

// Run 发起带超时的 HTTP 查询并向 o.Streams.Out 输出。
func (o *GetClusterOptions) Run(ctx context.Context) error {
	reqCtx, cancel := context.WithTimeout(ctx, o.Timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, o.Server+"/v1/clusters", nil)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if o.Token != "" {
		req.Header.Set("Authorization", "Bearer "+o.Token)
	}

	resp, err := o.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("query clusters: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		// 有界读取错误体（4KB 上限），防止上游返回巨型 HTML 错误页打爆终端内存
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return fmt.Errorf("query clusters failed (%s): %s", resp.Status, strings.TrimSpace(string(snippet)))
	}

	var clusters []ClusterSummary
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&clusters); err != nil {
		return fmt.Errorf("decode clusters response: %w", err)
	}

	if o.Output == "json" {
		enc := json.NewEncoder(o.Streams.Out)
		enc.SetIndent("", "  ")
		return enc.Encode(clusters)
	}

	tw := tabwriter.NewWriter(o.Streams.Out, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "NAME\tREGION\tPHASE\tNODES")
	for _, c := range clusters {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%d\n", c.Name, c.Region, c.Phase, c.Nodes)
	}
	return tw.Flush()
}
```

### 4.2 根命令挂载、退出码映射与 `$PATH` 插件分发

在 `cmd/acmectl/main.go`（或独立的 `internal/cli/root` 包，需在 `.invar/architecture.yaml` 认领）中，把 `status` 和 `get-cluster` 挂到根命令，并加入与 `internal/invar/cmd/cmd.go` 同款的轻量插件委派逻辑：

```go
// cmd/acmectl/main.go 核心执行路径（精简示意）
func tryExternalPlugin(args []string, in io.Reader, out, errOut io.Writer) (int, bool) {
	pluginName := "acmectl-" + args[0]
	bin, err := exec.LookPath(pluginName)
	if err != nil {
		return 0, false
	}
	c := exec.Command(bin, args[1:]...)
	c.Stdin, c.Stdout, c.Stderr = in, out, errOut
	if runErr := c.Run(); runErr != nil {
		var ee *exec.ExitError
		if errors.As(runErr, &ee) {
			return ee.ExitCode(), true
		}
		_, _ = fmt.Fprintf(errOut, "plugin %s error: %v\n", pluginName, runErr)
		return 2, true
	}
	return 0, true
}
```

当 `errors.Is(err, context.DeadlineExceeded)` 时，根执行器统一映射退出码 `3`；业务检查失败映射 `1`；参数或传输故障映射 `2`。Shell 脚本与 CI 管道只需判断 `$?` 即可区分"超时可重试"与"参数写错"。

### 4.3 基于 `bytes.Buffer` + `httptest` 的零外部依赖单测

正因为 `GetClusterOptions` 彻底剥离了 `os.Stdout` 与 `os.Exit`，在 `internal/cli/cmd/get-cluster/get_cluster_test.go` 中可以用纯内存缓冲区精准断言每一种输出格式和错误分支：

```go
package getcluster_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	getcluster "github.com/acme/cloudops/internal/cli/cmd/get-cluster"
)

func TestGetClusterTableJSONAndBoundedError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/clusters" && r.Header.Get("Authorization") == "Bearer test-tok" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]getcluster.ClusterSummary{
				{Name: "prod-cn-east", Region: "cn-east-1", Phase: "Ready", Nodes: 12},
			})
			return
		}
		http.Error(w, "unauthorized token", http.StatusUnauthorized)
	}))
	defer srv.Close()

	// 1. Table 输出断言
	var out, errOut bytes.Buffer
	opts := getcluster.NewGetClusterOptions(getcluster.IOStreams{Out: &out, ErrOut: &errOut})
	opts.Server = srv.URL
	opts.Token = "test-tok"
	if err := opts.Complete(nil); err != nil {
		t.Fatalf("Complete failed: %v", err)
	}
	if err := opts.Validate(); err != nil {
		t.Fatalf("Validate failed: %v", err)
	}
	if err := opts.Run(context.Background()); err != nil {
		t.Fatalf("Run table failed: %v", err)
	}
	if !strings.Contains(out.String(), "prod-cn-east") || !strings.Contains(out.String(), "NAME") {
		t.Fatalf("unexpected table output:\n%s", out.String())
	}

	// 2. JSON 输出断言
	out.Reset()
	opts.Output = "json"
	if err := opts.Run(context.Background()); err != nil {
		t.Fatalf("Run json failed: %v", err)
	}
	var decoded []getcluster.ClusterSummary
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil || len(decoded) != 1 || decoded[0].Nodes != 12 {
		t.Fatalf("unexpected json output: %s (err=%v)", out.String(), err)
	}

	// 3. 认证失败错误路径断言
	opts.Token = "wrong"
	if err := opts.Run(context.Background()); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("expected 401 error, got %v", err)
	}
}
```

---

## 5. Day-2 机械门禁与诚实边界

### 5.1 `cli/kubectl-command` 强制执行的静态不变量

在编辑 `internal/cli/cmd/**/*.go` 时，Invar 会在 T2/T3 自动运行以下 AST 级与依赖图级检查（见 `packs/cli/kubectl-command/pack.yaml` 与 `conventions/go/cli-and-mcp.yaml`）：

| 规则 ID | 分析器 / 来源 | 生效阶段 | 拦截内容与原理 |
| :--- | :--- | :--- | :--- |
| `PACK-CLI-IOSTREAMS` | `go.stdio-hygiene`（`forbidOsStderr: true`，精准排除测试、`cmd.go` 与 `util/iostreams.go`） | T2 / T3 | 通过类型化 AST 检查，禁止子命令调用 `fmt.Print`/`Println`/`Printf` 或直接引用 `os.Stdout`/`os.Stderr`；强制统一走 `util.IOStreams` |
| `PACK-CLI-NO-EXIT` | `go.no-panic`（`allowInInitRegistration: true`） | T2 / T3 | 禁止子命令调用 `panic`、`os.Exit`、`log.Fatal*` 或 `klog.Fatal*/Exit*`；仅放行 `init()` 注册与 `main()` |
| `PACK-CLI-REACHABLE` | `arch.reachability` | T3 | 检查 `internal/cli/cmd/*` 下的每个子命令包是否都从 `cmd/acmectl/**` 可达，杜绝漏注册 |
| `INV-ARCH-HEX` | `isolateSiblings: true` | T2 / T3 | 禁止 `get-cluster` 与 `status` 等同级子命令互相直接导入，公共工具需抽离至共享基础包 |
| `GO-CLI-002` / `003` / `004` | `go/cli-and-mcp` + Playbook `cli-streaming-and-tui` | T0 / Review | 规范凭据分层封存（`os-keychain`/`0o600`/`env-only`）与 `traceparent`、SSE 两阶段 `--wait`/断线续订/TTY 清理、以及 Bubble Tea `confined` 隔离与 `<=64` 列窄屏 |
| `GO-SEC-001` | `go.slog-kv` | T2 / T3 | 若引入 `slog` 打调试日志，强制 `snake_case` 键名且禁止明文打印 `token` / `bearer_token` / `password` |

### 5.2 诚实边界：本地验证 vs 生产级 CLI 交付

- **零外部依赖已验证**：三段式 `Complete -> Validate -> Run`、`bytes.Buffer` 输出捕获、`httptest.NewServer` 协议断言、`go build ./cmd/acmectl` 二进制冒烟以及全部 T1/T2/T3 静态门禁。
- **生产发布前需按需补齐**：
  - **认证与配置分层**：在 `Factory` 层统一加载 `~/.acme/config.yaml`、支持 OIDC/OAuth2 Token 刷新与自定义 TLS CA 证书，而不是把认证参数散落在每个子命令里。
  - **版本注入与 Shell 补全**：在 `Makefile` 构建阶段通过 `-ldflags` 注入 `GitVersion`/`GitCommit`/`BuildDate`，并暴露 Cobra 内置的 `completion bash|zsh|fish`。
  - **插件版本协商**：外部插件（`acmectl-<subcmd>`）独立发版容易出现参数漂移，建议由主程序通过环境变量（如 `ACMECTL_VERSION`）把主版本号透传给子进程，由插件自行校验兼容性。

---

## 本地验证与门禁闭环

```bash
# T1: 创建新子命令文件前的路径认领检查
invar guard --pre-write internal/cli/cmd/get-cluster/get_cluster.go

# T2: 编辑期即时校验（若误写 fmt.Println 或 os.Exit 会立即报 PACK-CLI-IOSTREAMS / PACK-CLI-NO-EXIT）
invar check --profile edit --file internal/cli/cmd/get-cluster/get_cluster.go

# T3: 全量架构图检查（验证 PACK-CLI-REACHABLE 与同级隔离）
invar check --profile fast --scope full

# 单测与二进制冒烟验证
go test -race -count=1 -v ./internal/cli/...
go build -o _output/acmectl ./cmd/acmectl
./_output/acmectl --help

# T3 最终交付门禁
invar verify --profile task --scope full
```

---

## 常见失败路径

1. **在子命令里写了一句 `fmt.Println` 调试，T2 检查失败**
   - **现象**：保存 `get_cluster.go` 后 `invar check --profile edit` 立即红灯，提示 `Direct fmt.Println() writes to os.Stdout`。
   - **根因**：直接写标准输出会污染 `-o json` 管道输出，且无法被 `bytes.Buffer` 单元测试捕获。
   - **规则 ID**：`PACK-CLI-IOSTREAMS`
   - **修复**：改为写入 `o.Streams.Out`（业务数据）或 `o.Streams.ErrOut`（进度与诊断提示），切勿添加 `//nolint`（会触发 `INV-NO-ESCAPE-HATCH`）。

2. **子命令遇到参数错误直接调用 `os.Exit(1)`**
   - **现象**：在 `Validate()` 里写了 `os.Exit(1)`，单元测试整个进程意外退出且静态检查报错。
   - **根因**：非 `main()` 函数终止进程会跳过所有 `defer` 清理并破坏统一退出码协议。
   - **规则 ID**：`PACK-CLI-NO-EXIT`
   - **修复**：返回 `error` 或包装为 `&ExitError{Code: 2, Msg: ...}`，交由 `cmd/acmectl/main.go` 顶层统一退出。

3. **新建了 `get-cluster` 目录但执行 `acmectl --help` 看不到命令**
   - **现象**：`go test ./internal/cli/cmd/get-cluster` 全绿，但编译出的 `acmectl` 里找不到该命令，同时 `invar check --profile fast` 失败。
   - **根因**：子命令包尚未被 `cmd/acmectl/main.go`（或 `cmd/all/all.go` 空白导入链）引用。
   - **规则 ID**：`PACK-CLI-REACHABLE` / `INV-ARCH-ORPHAN`
   - **修复**：在根命令构造器或 `cmd/all/all.go` 中挂载 `getcluster` 子命令，重新运行 `invar check --profile fast`。

4. **`get-cluster` 为了复用格式化函数直接导入了 `status` 子命令包**
   - **现象**：新增 `import "github.com/acme/cloudops/internal/cli/cmd/status"` 后被架构图检查拦截。
   - **根因**：`internal/cli/cmd/**` 的 `commands` 环设置了 `isolateSiblings: true`，阻止子命令之间产生横向耦合。
   - **规则 ID**：`INV-ARCH-HEX`
   - **修复**：将公共表格渲染或客户端构造逻辑提取到共享工具包（并在 `.invar/architecture.yaml` 注册归属），不要跨子命令导入。

5. **外部插件 `acmectl-audit` 放到目录后执行提示找不到命令**
   - **现象**：运行 `acmectl audit` 返回退出码 `2`，而非执行插件。
   - **根因**：插件文件名未遵循 `<bin>-<subcmd>` 命名、未加入 `$PATH`、缺少可执行权限（`chmod +x`），或与同名内置子命令冲突（内置命令始终优先于外部插件）。
   - **规则 ID**：无静态规则（运行时插件查找契约）
   - **修复**：确认 `which acmectl-audit` 可解析且具备 `+x` 权限，避免插件名与内置子命令重名。

---

## 本章小结

- **骨架决定下限**：薄 `main.go`、分组注册表、`Complete -> Validate -> Run`、`IOStreams` 与确定性退出码 `0/1/2/3`，共同把脚本升级为可测试、可编排的工程化 CLI。
- **轻量等价替代**：借助 Cobra + 标准库即可实现 `kubectl` 风格的分组帮助与 `$PATH` 插件委派，避免为普通平台工具背上 `k8s.io/kubectl` 的庞大依赖树。
- **按场景选对 Pack**：多子命令交互工具选 `cli/kubectl-command`；单次执行、需管理资源生命周期回滚的独立工具选 `go/cmd-app --variant oneshot-command`。
- **机械门禁锁死卫生底线**：`PACK-CLI-IOSTREAMS`、`PACK-CLI-NO-EXIT` 和 `PACK-CLI-REACHABLE` 自动杜绝 stdout 污染、子命令 `os.Exit` 与孤儿命令。

[下一章：07丨构建面向 AI Agent 的 MCP 工具服务（MCPServer）](07-mcp-server.md)
