# 三仓评审与修复 · 2026-12-29

评审范围为 Invar 从 `0c6e0c8` 到 `34d3f05`、goutils 从 `9f9ea2d` 到 `a821349`、controlplane 从 `6e7e0df` 到 `1324ae6` 的改动。复测环境为 WSL Debian、Go 1.27.1。三仓均为本地候选。

| 仓库 | 本轮修复提交 | 已验证内容 |
| --- | --- | --- |
| Invar | `283c6f02512a0c12a15afdbd8f3080bb11068ef2` | 目录、锁、工作区、生成预检、可信基线与跨入口一致性 |
| goutils | `aaa1d21013fb4d2e24874ed457eac8e41818d280` | 应用规范 1.1.0，原路径模块 v1.3.0，内容摘要 `6d8acd6cb34c9ee0700465c5f101fcf5453a395b9219e5c939b4b214774e3ec9` |
| controlplane | `a4babe01a0fa02296466aa87327587df64279c3d` | 四包 1.1.0，工作区代码 local，内容摘要 `641e6754fc2dfea0985194a9bf19828e7209229841eb48026e0f1fa0c56abc1b` |

## 主要发现

| 优先级 | 问题与后果 | 修复及回归 |
| --- | --- | --- |
| 高 | 外部包进入 pack test 后会被复制成项目包，合成工程可能运行提供方生成的测试。损坏模板还可能先进入锁 | 在加载时解析输出及注册模板，拒绝重复引用、无效语法和空的必需注册。外部包只报告 STATIC。内置与自主编写的包直接测试选定条目。[包测试](../../internal/invar/pack/providers_test.go) |
| 高 | Blueprint 自带的服务文件没有路径预检，临时样例中的 configs 符号链接导致生成内容写到模块外。相同包的不同步骤也能悄悄吞掉冲突 | 统一检查每个输出、路径前缀、符号链接和原文件摘要。按工作区根目录替换单个文件，避免截断外部硬链接。静态冲突均在写入前结束。多个文件仍不具备断电事务性。[文件保护](../../internal/invar/fsx/wiring_test.go) |
| 高 | MCP 缺少可信引用参数，CLI 的空引用可能回退到候选输入。旧锁在模块升级时误用新 go.mod，导致无法查看差异 | 检查与验证支持 trustedPolicyRef 并拒绝空值。架构差异用各自提交的模块文件，可信验证仍检查候选模块是否满足旧锁。验证器、功能映射和移除绑定的变更进入差异报告，不显示命令参数。[可信测试](../../internal/invar/cmd/packcmd/deps_test.go) |
| 中 | 子模块可能把同仓其他模块的变更计入本模块，也可能漏掉本地契约变更。工作区可引用未加入 use 的消费者 | 按模块限定 Git 状态和差异，按 NUL 分隔文件名。拒绝错误工作区、冲突路径及仅有 replace 的未选模块。[子模块测试](../../internal/invar/workspace/git_test.go) |
| 中 | goutils 的服务名可能与导入重名。第一阶段已取消时仍可能继续申请资源，启动失败时清理错误会丢失 | 使用固定导入别名，按变体报告真实填写区。资源申请之间检查取消，回滚保留原始原因与清理错误。生成测试覆盖 app、options 和取消场景 |
| 中 | controlplane 会把 edge-jobs 改为 edgejobs，HTTPRoute 改为 HttpRoute。重新选择测试契约时旧文件可能继续使用旧导入 | 保留明确的组名和 Kind，验证 DNS、标识符、保留名、先决文件与测试契约。拒绝重复注册、错误组及冲突的资源文件。[选择测试](selection.py) |

## 复测与限制

- 定向测试覆盖九个 Go 包。pack 包跳过会批量链接所有内置样例的 TestBuiltinPacksGeneratorGateIsomorphism。七个包的重点用例使用竞态检测器复测。OpenSpec 严格验证、go vet ./...、编辑检查、policy validate、convention lint、arch diff 及全仓 fast 和 task 静态检查均通过。
- 通过 [重放脚本](replay.py) 的 local-app 真实运行本次双入口。默认、文件、环境和命令行优先级、错误退出、回环健康接口、SIGTERM、端口重绑均通过。启动中取消后没有调用后续构造器。
- 复测 CLI、MCP、Blueprint 等价预览和冲突、双来源选择性升级、可信与候选分开检查。八类服务 Blueprint 首次写入 102 个文件，重放无新写入。两份 Sample 输出均与[上次真实运行](results.md)的八个文件逐字节相同。静态注册测试和同组新增 Kind 的重复生成通过。
- 本次一批定向测试检测到连续换页，守护器停止该批，后续分包复测通过。遵守共享独占锁、并发 1、GOMAXPROCS=2、GOMEMLIMIT=512MiB、内存软限额 768 MiB、硬限额 1 GiB、禁止进程组交换。未重跑整仓 verify task、完整 CI、外部集群或带临时 etcd 的真实控制面和混合运行。上次运行结果只作对照。
- 可复核输出见 [日志摘录](evidence/review-fixes.txt)。本机工具在 `_output/review/invar`，完整日志在同目录。升级前先部署支持 parameter-validation 的引擎，再审查清单、锁和已有文件。已运行的 API 需先比对原有组名、存储前缀及 Kind，不要直接覆盖。
