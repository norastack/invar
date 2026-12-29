# 使用项目自己维护的 Invar 规范

[协议与最小样例](../contracts-and-schemas.md#direct-provider-packages-v1alpha1) · [评审与修复](review.md) · [初次验收](results.md) · [首轮旧入口](../foundations/README.md)

本次评审后的提供方要求 parameter-validation。使用 1.1.0 应用规范时将下例 version 设为 `aaa1d21013fb4d2e24874ed457eac8e41818d280`。下例保留第一次锁定的旧修订，方便复测升级。外部包的 pack test 只校验资产与模板语法，输出 STATIC。运行行为需由消费者的测试独立确认。

## 先选模式

没有 `.invar/dependencies.yaml` 的仓库仍按内置、个人、项目顺序覆盖。旧 go/cmd-app 的 auto 会检查 go.mod，包括 indirect。用 `-p goutils=generic` 明确选择标准库。要让通用调用始终独立，在目标 Go 模块的 .invar/dependencies.yaml 写入以下内容。

```yaml
apiVersion: invar.dev/v1alpha1
kind: Dependencies
spec:
  dependencies: []
```

新模式不合并个人目录。同名导出直接报冲突。不要复制上游 .invar。声明只使条目可用，按需要在本仓 architecture.yaml 的 archetypeBindings 中使用完整 ID。消费者决定验证命令。在多模块项目中按目标 go.mod 分开准备，用 `-C` 选模块。相对路径从目标模块解析。

## 本机试用 goutils

选用已经依赖 `github.com/LiangNing7/goutils v1.3.0` 的测试模块。发布的 v1.3.0 没有清单，因此这里使用独立的本地 Git 修订。将 source 换成本地 Git 来源。机器间传递时需使用在两端都可解析的相同地址。下面的绝对路径只用于开发示例。

```yaml
apiVersion: invar.dev/v1alpha1
kind: Dependencies
spec:
  dependencies:
    - name: goutils
      module: github.com/LiangNing7/goutils
      source: /path/to/goutils
      path: invar
      version: 7059e65d2fbb022cd9e45a013aaf9b7830b57946
      packs: [goutils/cmd-app]
      conventions: [goutils/app]
```

将候选工具绝对路径放在 T，消费者目录放在 APP。首次准备会写待评审锁。已有锁严格复用。日常读取不下载规范。

```sh
export GOWORK=off
"$T" -C "$APP" deps sync
"$T" -C "$APP" deps list
"$T" -C "$APP" pack explain goutils/cmd-app
"$T" -C "$APP" convention goutils/app -p app
"$T" -C "$APP" new goutils/cmd-app --variant daemon-two-phase -p binary=echo-service -p service=echo --dry-run -o json
"$T" -C "$APP" new goutils/cmd-app --variant oneshot-command -p binary=echo-once -p service=once --dry-run -o json
```

查看 origin、outputs、fillSlots、protectedPlumbing、registrations 和 planDigest。实际生成时去掉 --dry-run，传 `--expect-plan <预览中的摘要>` 可拒绝过期计划。MCP invar_new 对应 expectPlan。outputs 展示候选模板或注册补丁的摘要，跳过的文件见 skippedFiles。外部范式即使使用 --force 仍保留已有文件。需要迁移已有代码时在空白副本生成，对照差异逐项合并。

## 临时工作区和控制面

通过环境变量 INVAR_WORK 指定文件。相对文件名以目标模块为起点，替换目录以工作区文件为起点。父目录中的同名文件不会自动启用。

```yaml
apiVersion: invar.dev/v1alpha1
kind: Workspace
spec:
  replace:
    goutils: ./goutils/invar
```

```sh
INVAR_WORK=/path/to/invar.work "$T" -C "$APP" deps list
INVAR_WORK=/path/to/invar.work "$T" -C "$APP" new goutils/cmd-app -p binary=echo-service -p service=echo --dry-run -o json
"$T" -C "$APP" deps sync --locked
```

工作区只替换已声明的提供方。Go 工作区另行设置。未发布的 controlplane 采用显式 go.work use 和 INVAR_WORK 的 local 兼容模式。完整工作区、声明、填写区和失败输入见 [框架重放脚本](replay.py)。仅测试单个导出时使用 [选择反例](selection.py)。调用对照如下。

| 旧调用 | 新 ID | 关键输入 |
| --- | --- | --- |
| go/cmd-app 的框架适配 | goutils/cmd-app | binary、service、原两种 variant |
| k8s/apiserver-group 的 controlplane | controlplane/apiserver-group | 新组 bootstrap-group 或同组 add-kind，给出 domain |
| k8s/component-config 的 controlplane | controlplane/component-config | 指定已存在的组与 entry |
| k8s/controller 的 controlplane-observer | controlplane/controller | add-controller，配置和类型必须已存在 |
| k8s/e2e-spec 的 controlplane | controlplane/e2e-spec | 显式 contractPath，测试模块自行提供 Check |

保留原生 k8s/native-crd-group，指定实际 domain。现有集群直接接 Manager 时无需私有存储。一个 Blueprint 的 spec.steps 可以按上表顺序组合多次生成。每个步骤支持 pack、variant、action、params。只提供 steps 时保留项目已有的配置和治理文件。

```yaml
apiVersion: invar.dev/v1alpha1
kind: Blueprint
metadata: {modulePath: example.org/echo}
spec:
  steps:
    - pack: controlplane/apiserver-group
      action: bootstrap-group
      params: {group: sample, domain: norastack.io, kind: Sample, entry: plane}
    - pack: controlplane/component-config
      params: {group: sample, entry: plane}
    - pack: controlplane/controller
      params: {group: sample, kind: Sample, entry: plane}
    - pack: controlplane/e2e-spec
      params: {group: sample, kind: Sample, entry: plane, contractPath: example.com/controlplane/contract}
```

先运行 `blueprint apply --dry-run -o json`。步骤使用同一内存文件系统。每个文件和命名注册区只能有一个包负责。requiredFiles 指定先决文件，requiredContent 校验共享入口的文本身份。保留生成的组声明格式和每个标记对。落盘前统一检查，实际 I/O 中断时按报错列出的文件核查版本控制差异并恢复。

## 可信验收与回退

1. 在独立改动中先固定引擎提交，再迁移清单和绑定。升级 CI 后先检查原规则。旧解析器不认识新增字段。个人卡、工作区和候选锁都不能代替可信输入。
2. 基线准备使用 `GOWORK=off invar deps sync --locked --trusted-policy-ref origin/main`。随后同一工具执行 `verify --profile ci --trusted-policy-ref origin/main`。工作区本地替换应退出。可信模式不自动发现候选 Makefile 的验证目标。基线明确批准的测试仍会运行候选代码，需要隔离 CI。
3. 候选改动另行评审。先改一个声明，运行 `deps update NAME` 和 `arch diff origin/main`，检查实际选中的模块、文件摘要、来源与受影响的生成结果。锁定模式要求 go.mod 匹配。新增或删除来源需显式审查，移除时在隔离副本重新生成整份锁并审查全部差异。
4. 回退同时恢复引擎、go.mod/go.sum、声明、锁和组件绑定，单独撤销已确认的生成文件差异，保留业务代码。缓存缺失按原锁补齐。恢复原行为后再继续。控制面存储另做读回和备份恢复验证。

## 重放本轮样例

在 Invar 根目录执行。T、G、C 分别为候选工具、goutils 和 controlplane 仓库的绝对路径。需要 Git、GNU patch、Python 3 和 PyYAML、Go 1.27.1、临时回环端口和 PATH 中的 etcd。各批 OUT 使用新的私有目录。使用有资源保护的主机时每行单独进入同一独占守护器，避免嵌套加锁。脚本只在给定输出目录创建模块和工作区，重跑真实测试可用 run-plane 或 run-mixed。

```bash
OUT=$(mktemp -d)
bash docs/foundations/replay.sh A-ref "$OUT/ref-app" "$T" "$G" 1772f7476b080ce9ffbaae2d43e47580ba925149
bash docs/foundations/replay.sh B-ref "$OUT/ref-plane" "$T" "$C" 6e7e0dfd8354f70baeb27e127e332353e98ab01b
bash docs/foundations/replay.sh plain "$OUT/plain" "$T"
python3 docs/providers/replay.py local-app "$OUT/local-app" "$T" "$G" "$C"
python3 docs/providers/replay.py app "$OUT/app" "$T" "$G" "$C"
python3 docs/providers/replay.py plane "$OUT/plane" "$T" "$G" "$C"
python3 docs/providers/replay.py run-plane "$OUT/plane" "$T" "$G" "$C"
python3 -B docs/providers/selective.py "$T" "$OUT/app"
python3 -B docs/providers/review.py "$T" "$OUT/app"
python3 docs/providers/selection.py "$T" "$OUT/app" "$OUT/plane"
python3 docs/providers/compare.py "$T" "$OUT/app" "$OUT/plane"
bash docs/foundations/replay.sh N1-static "$OUT/plane" "$T"
bash docs/foundations/replay.sh N1-api "$OUT/plane" "$T"
bash docs/foundations/replay.sh N1-controller "$OUT/plane" "$T"
python3 docs/providers/replay.py mixed "$OUT/mixed" "$T" "$G" "$C"
python3 docs/providers/replay.py run-mixed "$OUT/mixed" "$T" "$G" "$C"
```

local-app、plane、mixed 使用评审修订。local-app 通过工作区验证导出目录，app 阶段创建私有 bare Git 来源并在空缓存重放后移走该来源。测试绑定声明、版本回退和业务填充的保护。plane 与 mixed 使用固定源码快照，未下载框架发布物。mixed 在同一个 TestSample 子进程使用生成的应用和 Run 入口，父进程只负责临时存储、信号和黑盒断言。


selective.py 用第二个临时 Git 来源测试断开该来源、请求不存在的目标修订、只更新 goutils 后保留另一条锁记录。第二个来源是本地协议样例。review.py 在消费副本提交 G1 作为可信基线，将工作树切到 G2 后比较两份报告，断言可信检查未修改候选锁。脚本的安全断言需要正常 Python 模式，请勿使用 -O。
