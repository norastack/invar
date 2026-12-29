# 外部规范联合验收 · 2026-12-29

范围为 WSL Debian、linux/amd64、Go 1.27.1 的本地受控消费者。以下是本轮直接测试，旧的 [foundation 记录](../foundations/results.md) 保留作对照。复测命令见 [README](README.md#重放本轮样例)。未发布任何版本，也没有改动产品。

本文记录评审前的输入与测试结果。重现这些特定版本请使用 Invar `34d3f05` 中的脚本。当前脚本的本地应用、控制面与混合样例已更新，另见[评审复测](review.md)。

## 固定输入

| 输入 | 修订与校验 |
| --- | --- |
| 自治理与旧生成工具 | v0.1.0 对照 `11d6bd2677c16a53a07ba94bb3a3515ff7b3f53e`。本机检查工具报告 `4ebd314`。旧生成工具 s3-local.1 报告 `03757f6`，SHA-256 为 `fd6a8d0e02c96c6ea919374cc75764feff2aa879aa24612469888d7566a48380` |
| 本轮引擎 | 从 `0c6e0c8e8569836037232737c4cb551e542a8713` 建分支。协议示例 `6230c27f42312aade4c0ed91c5771f6d00504d0b`。候选源码 `e0eb332bc9e3484a16db9671be4330ba4d5a8dcc`，本机二进制 `_output/refactor/invar` 的 SHA-256 为 `874df4683663c45e44de064a111f371671ef10351dcae995bc58862cf715c56f`。重建时构建时间会变化 |
| 应用代码 | `github.com/LiangNing7/goutils v1.3.0`，`h1:Ypa2B4cNXK66UtK9TwipXwvmeVMgEAraCUwRKe5dLCM=`。手工 G3 `1772f7476b080ce9ffbaae2d43e47580ba925149`。生成补丁与检查脚本 `9de8c5af6e405762c488af321eadf58c519a3e14` |
| 应用规范 G1 | `7059e65d2fbb022cd9e45a013aaf9b7830b57946`，内容 `c0e995a05d441e7c3294f48caefd7fdee2eb801ba13e9fb19d7e4aedd70e6892` |
| 应用规范 G2 | `9740017116faecf112cf129bf8e658785ef4108d`，内容 `05004b1dfc16eaea7056509827fb5e676bc67edfa023a45fc290d674947acdf5`。单独本地加载的文档整理版 `06e52731f0d1a4f4b9af1df111214ad031fbf6b5`，内容 `1d57e0d856e976e057cc4effddf8333bca15ab2f1fe2d861c0d3ceaad86be65d` |
| 框架与样例 C | 手工参考 `6e7e0dfd8354f70baeb27e127e332353e98ab01b`。代码及规范 `be8d524bff14f7855631864e9bf78ad374d757c0`，内容 `e381e43505f17551ea402222ab55a20b4f2741a8020efbad5de47241bf51ffcc`。未发布，临时 go.work use 框架、examples 和 consumer，INVAR_WORK 指向各自解出的规范目录 |
| 消费者 | [生成与回放脚本](replay.py) SHA-256 `95a60d414c7ad937b7509ebfd3d612453e5c94aaee91282a68f1b1c5af1b87f3`。样例名不参与来源选择。V4 使用 [mixed.go.txt](mixed.go.txt)，独立运行与联合运行均使用 etcd 3.6.11、客户端 v3.7.1 |

## V1–V10

| 编号 | 结果和实测范围 | 证据、边界与恢复 |
| --- | --- | --- |
| V1 | 通过。旧目录仍可读取 17 个范式。普通项目两种入口构建和测试通过。新模式在无模块要求、间接 v1.3.0 和未选用 v1.2.0 时生成标准库代码。故意放入无效个人包也未加载。原生 CRD 缺 domain 会终止 | [选择检查](selection.py) 与 [旧选择用例](../../internal/invar/pack/foundation_test.go)。移除新声明时须同时恢复对应绑定和锁 |
| V2 | 通过。手工、G1、G2、回退与单独本地工作区的双入口均通过。/healthz 为 200，SIGTERM 返回 0，可重绑。CLI、环境、文件与默认值的优先级正确。非法值、端口冲突和单次失败返回 1。拒绝指定未验证版本和冲突路径 | [黑盒输出](evidence/app.txt)。v1.3.0 遇到文件缺失或语法错误可能继续运行。未验证组织路径发行 |
| V3 | 通过本地范围。手工与生成 Sample 都完成 HTTPS 发现、读写、422、409 后重试、状态收敛、同版重启和删除。B3 单独构建、检查依赖，缺失和错误 kubeconfig 均被拒绝 | [参考](evidence/reference.txt) · [生成](evidence/plane.txt)。独立 Manager 无私有 API 或 storage 依赖，未连接真实外部集群 |
| V4 | 通过。G2 与 C 在同一模块和同一 TestSample 子进程工作。生成的 NewApp.RunContext 调用生成的 Plane Run，API 就绪后启动 Manager。父进程发 SIGINT，回调传播上下文，刷新日志，子进程退出并重绑。临时目录无遗留 | [联合运行](evidence/mixed.txt) · [实际链接模块](evidence/mixed-modules.txt)。Kubernetes api、apimachinery、apiserver、client-go、component-base v0.37.0，controller-runtime v0.25.1。应用独立时为 v0.33.1 组合。未发现重复初始化，不需要改框架 API |
| V5 | 通过。真实 CLI、stdio MCP、Blueprint 逐字段比较来源、摘要、填写区、保护范围、标记和诊断。并行处理两份同名不同模板，修改模板后下次读取可见 | [入口输出](evidence/entrypoints.txt) · [三入口脚本](compare.py) · [并发测试](../../internal/invar/mcpserver/provider_test.go)。保留旧 services 布局及其特有运行模板 |
| V6 | 通过。保留导入删除 Group 或 Controller 实参，静态断言和真实启动分别失败。恢复后同一测试契约通过。第二个 Kind 只注册一次。晚期缺标记、重复标记、双入口、错误组都未留下局部文件 | [反例与恢复](evidence/registration.txt)。实际 I/O 故障会列出已写路径，未验证断电恢复 |
| V7 | 通过。拒绝同名、路径越界、链接、未知能力、模块错误、外部命令和未声明替换。可信基线可在候选声明、锁、配置同时损坏时独立读取，不执行候选 Makefile 新增的目标 | [清单测试](../../internal/invar/compiler/provider_test.go) · [信任和并行准备测试](../../internal/invar/cmd/packcmd/deps_test.go)。[双视角报告](evidence/review.txt) 显示不同锁摘要。可信命令仍可能运行候选代码，隔离执行不可省略 |
| V8 | 通过。私有 bare Git 来源、空规范缓存、无个人内容，按锁准备后移走来源。预览、生成、检查、实际运行均通过。模板、卡片、引用文档与指南逐一篡改均被发现。缺缓存指出修订对应的摘要及准备命令 | [重放脚本](replay.py) 和缓存单测。Go 依赖已预热，自动同版来源另用临时文件代理验证。未验证公网下载和跨机器凭据 |
| V9 | 通过。显式工作区将 G1 切换到 G2，测试输出摘要改变，锁不变。退出后预览字节相同。可信读取和按锁准备拒绝工作区 | [应用测试](evidence/app.txt) 和可信测试。未发布框架只用本地模式，不生成虚构发布锁 |
| V10 | 通过。[双来源锁](selective.py) 第二个来源断开后，错误修订保留旧锁，成功更新保持第二条记录相同。只更新 goutils 规范，实际差异限于 pack.yaml 与生成测试模板，新增 errors.Is 断言。恢复 G1 声明、原锁和受影响测试文件，配置、绑定、业务文件及模块未变化，A1/A2 重跑通过 | [升级和回退](replay.py)。未作 Go 库降级、跨版本存储读回、备份恢复或真实发布演练 |

## 迁移审查

- P0 对照。新旧工具在空个人目录下均为 17 个范式和 10 张卡，使用本机已有个人内容时可见 17 张卡。旧 pack 和 card 各自解析，MCP 可能在编译失败时退回目录，Blueprint 自行渲染，Engine 单独合并。现由请求级目录和计划统一处理。只共享随二进制嵌入的资产，工作区目录和可信快照每次重新校验。
- P5 建议。先在普通服务的隔离副本试用，暂不切换产品。Nora 的 CI 固定 `c7046676c7fa87265c349018078f83db35b2a7fa`，解析器不识别 goModules、protectedPaths 等新增字段。先升级并固定工具，再只读核对三张同名卡。concurrency-and-safety 有额外排除项，error-and-context 的示例有差异，controller-and-operator 的触发路径与规则有差异。应逐项审查并给产品补充卡独立命名。
- P6 清单。旧 go/cmd-app 的 auto/generic 和路径预览、四个 k8s 框架变体、内置应用指南、旧 Blueprint services、docs/foundations 基线脚本及相应测试仍在使用。Nora 的绑定仍含 k8s/apiserver-group、k8s/controller 和 cli/kubectl-command。确认调用者迁移、行为对等、锁可用和回退演练后再决策删除。
- 可用边界。工作区按指定模块解析，不自动推断跨模块的单一锁。正式准备通过 Go 工具核对选择，本地预览只检查目标 go.mod 和 go.work 的声明、替换与 use。复杂传递依赖以真实构建记录为准。新模式默认忽略个人来源，不提供同 ID 覆盖例外。没有验证外部 HTTPS Git 站点、生产授权或跨版本数据恢复。

## 引擎验证与日志

- **通过**。OpenSpec 严格校验、32 个变更 Go 文件的 edit 检查、arch diff、policy validate、17 张合并后的规范卡检查、fast 全仓检查（45 个单元，零错误和警告）、go vet ./...。两批目标竞态测试通过，覆盖清单与缓存、双工作区、目标文件保护、版本选择、注册、CLI 锁与可信基线、Engine 及 Kratos。用隔离 PATH 让已有的 Lean 版本测试使用自己的 lake 替身，避免本机 lean 抢先响应。
- **整仓门禁未通过**。[门禁输出摘录](evidence/gates.txt) 保留首轮 CI 失败与重试中止。测试机全程使用共享独占锁、GOMAXPROCS=2、GOMEMLIMIT=512MiB、分包及用例并发 1，进程组实测 MemoryHigh 768 MiB、MemoryMax 1 GiB、MemorySwapMax 0。总套件和单独 verifier 包曾触发内存压力保护（退出 76）。task 与后续 CI 两次连续换页时中止（退出 75）。首次 CI 的构建及七项 feature 验证通过，整仓竞态步骤中 Kratos 的 go mod tidy 因 GOPROXY=off 无法查找 github.com/kr/text。改成只读文件代理后同一用例普通和竞态复测通过。隔离重试尝试缩短竞态进程退出等待至 100 ms，仍触发换页保护。未把分项结果合并为整轮通过。
- **恢复点**。在无共享内存竞争的独立机器，从 e0eb332 及 origin/main 的 e308659 重建工具，确保 Go 模块代理含包查询索引，依次执行 `go test -p=1 -parallel=1 -count=1 ./...`、`invar verify --profile task --base origin/main` 和 `invar verify --profile ci --trusted-policy-ref origin/main`。本地 CI 副本使用自己的 _output/invar，未覆盖全局 CLI、MCP 或首轮工具。应用临时消费者的 offline-verify.json 为该独立消费者的结果。
- **日志**。本机 Invar 仓内 `_output/refactor/` 保留 build、edit、race、target-final、kratos、task、ci、ci-r2、ci-r3、selective、review、clients、selection 和 final-* 日志。sandbox 文件记录本机临时输出根目录。复测时使用全新的 OUT，参考和生成结果的端口、UID、PID 和含绝对来源的锁摘要会不同。仓内 evidence 目录保留关键事件及实际链接的模块列表。
