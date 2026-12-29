# 分层验证

## 开发、提交与 PR

`edit`、`fast`、`task` 保留原入口。任务中的受影响测试使用当前 profile 剩余时间。子命令超时时 Unix 进程组一并清理。

`bash .invar/hooks/pre-commit` 只读 Git 暂存内容。使用 Python 3 和 Bash，YAML 校验需要可由 `python3 -I` 导入的 PyYAML，Go 格式检查需要 gofmt，路径归属使用 PATH 中的 invar。受治理仓库从 index 构造临时契约副本，按路径调用 pre-write。没有全量构建或测试。已有钩子需比对后串联，避免重复安装。5 秒为建议目标。

PR 执行器来自目标分支，在仓库根目录使用目标 SHA、共同祖先、PR head 和实际合并 SHA。先做可信静态检查。选测命令只输出 JSON，不能当作已执行证据。下面示例假定已准备干净的合并提交、目标分支检查器和旧检出目录。

```bash
set -o pipefail
{
  git diff --no-renames --name-only -z "$ANCESTOR" "$HEAD_SHA" --
  git diff --no-renames --name-only -z "$BASE" HEAD --
} | "$TRUSTED_INVAR" -C "$PWD" verify impact --before "$OLD" --before "$TARGET" --trusted-policy-ref "$BASE"
```

- 适用于试点的单 Go 模块和当前构建平台。合并新旧图、真实嵌入文件、测试夹具和可信 FeatureMap。只改测试时只选所属包与专项命令。测试专属嵌入资源和测试依赖边只传播到使用它的测试。兼具嵌入资源和 Go 源码身份的文件同时归属两端。专项映射可声明精确入口路径。仅有 CI 验证器的非 Go 输入缺少 PR 检查时拒绝通过。生产依赖边沿调用方传递。删除文件时保留仍存在的调用方。
- 普通说明文件只走静态检查。模块文件、共享协议、生成器、治理与 CI 策略扩大到模块。缺失图、基线、未知输入和空差异均失败。变更平台、新文件类型或多模块仓需在目标分支补归属和回归样例。
- 同一批按包合并参数相同的标准测试。packages 记录包的并集，unit 和 race 分别记录普通与竞态任务，同一个包可能需要两种模式。竞态、额外参数、专项检查分别保留。PR 单作业包含准备、检查、结果和上传，最多 300 秒。同一 PR 新版本取消旧版，合并前再核对最新版本及主分支。超时或缺证据禁止合并。

## 主分支与发布

每次 main push 各自构建，验证模块完整性、vet、二进制安全和架构。ci profile 负责全量竞态、慢测试、集成、生成和规范。检查必需工具避免 gRPC 与 Kratos 测试静默跳过。只有完全相同的构建模式和已覆盖的测试集合才可去重。每次运行独立保留 report.json、Invar 原始报告及通过的二进制。

主分支失败后由有写权限且非作者的评审者核对修复范围，针对最新 head 批准并填写 `Recovery: Fix run=123 focused` 或 `Recovery: Revert run=123 focused`。替换为真实失败运行编号，再跑 PR。只有新 main 的全量成功才能解除失败。取消或中断需复跑。按精确 SHA 保留早先全绿产物。

发布前从可信工作区以只读 gh 身份设置 GITHUB_REPOSITORY 并运行 `python3 -B .github/ci/policy.py "$SHA" /path/to/invar`。命令从指定 main 运行取报告并匹配 SHA、策略、必需项和产物摘要，成功只表示可交审批。

**启用与回退**　第一批保留旧 PR 检查，合入检查器、脚本、测试和新的 main 作业。目标分支已有全量验证报告后，再切换 PR 作业。普通合并与发布均核对可信 MAIN_CHECKS 和 evidence 报告，拒绝缺项或非零退出码。产物单独保存在 verified-运行号-尝试号。远端须另行保护工作流和治理文件、要求可信 PR 结果、最新主分支及审批。仓内代码不能替代远端必需规则。发现漏测或误放行，暂停合并和交付，保留反例和证据，按修复流程恢复已验证的策略和必需检查。无部署、灰度或自动回滚。
