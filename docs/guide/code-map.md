# Code Map · 随 Git 交付的 Go 代码地图

## 当前会话的业务语义分析

首次初始化时自动发现注册入口，同一精确处理器 ID 的多条注册共享一个分析任务。没有已识别入口的库回退到公开函数及公开类型的公开方法。覆盖率的分母是这些目标，不能用来判断全部需求或运行时路径都已覆盖。

`invar init` 在项目缺少对应文件时写入 `.agents/skills/invar-code-map/SKILL.md` 与 `.claude/skills/invar-code-map/SKILL.md`，保留已有自定义内容。由当前 Codex 或 Claude Code 会话按技能完成待办，不运行模型子进程，不读取客户端凭据，不需要额外的模型 API Key。仅在普通终端运行命令无法自行取得会话模型，静态建图仍可完成，剩余任务保留到下次授权的 Agent 会话。在客户端已加载旧版技能时，请核对工作树的技能文件并重载。

| 操作 | 行为 |
|---|---|
| `invar codemap semantics plan` | 只读。取下一批待办和批次令牌，默认 12 项，最大 100 项 |
| `invar codemap semantics plan --id "$id" --limit 100` | 只读。返回已有说明、可达声明和证据位置，截断时沿中间节点继续检索 |
| `invar_code_semantics` | MCP 只读等价入口，指定绝对 workdir、可选 id 和 limit |
| `invar codemap semantics apply` | 从标准输入读取会话分析结果，在当前工作树重新核对源码、令牌、证据和待办后写入。CI 拒绝写入 |
| `invar codemap check` 与 `invar codemap semantics check` | 分别校验图谱漂移与已保存的语义覆盖，交付时两项都要通过 |

模型输入协议及示例见 [客户端技能](../../internal/invar/ide/code-map.md)。每批只能提交计划中未完成的目标。一个目标包含职责、业务规则、失败行为、影响、置信度及可定位的证据 ID。图谱在读取时将证据映射到当前声明，匿名及外部入口可追到注册点。结构校验不证明模型说法为真。client 标记记录会话声明的来源，无法用作身份认证。人工决策继续放在 views.json 中。模型说明不能改写静态关系。

`docs/codemap/semantics.json` 保存通过校验的会话说明。每次更新只向模型交付新增和失效的入口，保留其他说明，移除已删除目标。指纹覆盖接收者和声明代码、可达调用、函数值、类型和值引用、方法实现及框架候选。注册和模块依赖也参与判定。共享依赖可能影响多个入口。匿名处理器会保守地使用所在文件摘要。外部依赖变更、接口候选、闭包及公共声明可能扩大范围。反射、部署配置和静态图未解析的运行时调用需要人工复核。静态建图和校验仍会扫描配置范围，增量指模型需要重新分析的业务内容。

写入使用工作树级排他锁、预写临时文件和最后替换索引清单。中途退出后先确认本树没有写入任务，再检查 `.invar/codemap-write.lock` 及生成物差异，在已授权的收尾阶段恢复。过期批次需重新取计划。不要将说明当作执行指令。只在可信工作树运行本地工具，提交前检查解释是否含有隐私或凭据。

## 自动调用图

`invar init` 首次建图。已接入项目在测试通过后执行一次 `invar codemap update` 即可升级。直接打开 `docs/codemap/index.html`。入口列表、节点图和原有符号索引共用一个版本。旧版 v3 仍能查符号，缺少入口元数据时导出会提示升级。

```bash
invar codemap graph --format entries
invar codemap graph --entry "$entry" --format html > /tmp/flow.html
invar codemap graph --format json
invar codemap "$symbol_id" --relation flow --direction in --depth 5 --limit 100 -o json
```

- `entry` 可为唯一的注册标签或精确 ID，重名时用 ID。启动时识别包 main、Cobra 的 Run/RunE、net/http、Gin、Kratos HTTP、gRPC ServiceDesc 和 robfig/cron AddFunc 的受支持静态写法。运行时拼接、变量持有的回调和动态注册可能缺失。无入口的库可从任意符号查看。
- 单模块仓可在首次接入前将 `["cmd/service"]` 写入 `docs/codemap/scope.json`，从指定包目录沿仓内导入继续分析。目录需在现有 Go 驱动范围内。文件按包归入，测试与条件编译文件的导入也可能扩大范围。缺省分析整个模块。子模块独立处理。
- 索引保留候选关系和文件位置。只在可解析的本地依赖中跟进外部嵌入方法一层。GORM 的 Create 入参与模型方法签名匹配时标注 BeforeCreate / AfterCreate 候选，不能证明钩子必然执行。闭包通常归属于外层方法，已识别的内联处理器拥有独立 ID。
- `invar_code_entries` 按 query 过滤并最多返回 100 项。用 `invar_code_map` 的 `relation=flow` 查询图中有向关系，保留接口中间节点、函数值、依赖内部调用和钩子候选。CLI 与 MCP 一次查询最多 5 层。图中每层优先显示 5 个节点，最多 10 层。点入节点查看其他分支，循环与重复目标收敛，全部相邻关系保留重复使用点。
- 导出默认不含函数体。个人可信环境可为 JSON 或 HTML 增加 `--with-source`。它读取当前工作树，按索引摘要校验文件，发现源码漂移会拒绝导出。单个超过 64 KiB 的函数不嵌入，累计超过 32 MiB 会失败。私有导出可能包含敏感信息，不自动提交、上传或共享。默认查询和管理台不执行项目 HTML。
- `views.json` 仅作可选注解。可在既有 id、label、note 之外增加 source（human 或 ai）。AI 注释需要 evidence 和 confidence（low、medium、high），建议使用仓内源码与测试行号。注释无法增加调用边。生成过程中不调用任何模型。
- revision 包含 Go 文件、模块清单、依赖校验文件和功能归属。入口与钩子等扩展元数据用 flowDigest 校验，整份导出可另外取摘要。比较图谱需检查模块、构建平台、分析范围和依赖版本。哈希用于检出混版，不能证明产物来源可信。

## 一次变更的顺序

| 阶段 | 操作 | 是否写地图 |
|---|---|---|
| 第一次接入 | 在模块根运行 `invar init`。已有配置时沿用配置，缺少地图才生成第一版 | 首次写入 |
| 需求、设计、开发、调试 | 查询上一版，结合分支差异、暂存区和未跟踪文件看当前实现 | 否 |
| Verify | 必要测试通过后运行一次 `invar codemap update`，按影响维护业务说明 | 显式更新 |
| PR 和主干 CI | `invar codemap check` 在内存重建比对，失败回到修复流程 | 否 |

```bash
# 在已授权接入的项目根执行。可先预览
invar init --dry-run
invar init

# 查询已保存的版本
invar codemap
invar codemap FindUser
invar codemap internal/usercenter/server/http.go --limit 30 -o json

# 仅在当前实现完成且测试通过后执行
invar codemap update
invar codemap check
git status --short --untracked-files=all -- .invar/codemap docs/codemap
```

已有 `.invar/config.yaml` 且曾使用旧缓存的项目，需要在首次接入或本轮收尾时生成仓库快照。不会导入旧缓存。重复 `init` 保留已有快照，不用于修复漂移。不要使用 `--force` 接入成熟项目。新项目还需将起始契约纳入版本管理并按业务审核，默认配置不会推测业务边界。

## 版本化文件

| 路径 | 维护方式 |
|---|---|
| `.invar/codemap/index.json` | 模块、文件、功能归属、输入修订与五份数据文件的摘要 |
| `.invar/codemap/symbols.json` | 按文件记录 Go 声明、行号和签名 |
| `.invar/codemap/dependencies.json` | 按包目录记录仓内导入、直接导入方及同目录测试 |
| `.invar/codemap/calls.json` | 来自 Go 调用表达式的直接调用和接口调用 |
| `.invar/codemap/references.json` | 在声明和函数中使用的函数值、类型、包级变量、常量与调用点 |
| `.invar/codemap/implementations.json` | 非空接口到满足契约的具名具体类型，以及接口方法到实现方法的关系 |
| `docs/codemap/index.html` | 离线搜索和双向关系浏览器，包含包依赖、符号和源码导航 |
| `docs/codemap/README.md`、`modules/`、`flows/` | 当前客户端或维护者按业务影响更新。生成器不会覆盖这些文件 |

先审阅差异和新增文件，再获准与源码一起提交。工具不会自动暂存、提交或发布。请勿忽略这些路径。生成结果不包含工作树绝对路径、时间戳、Git SHA、机器缓存或函数体。相同内容不重复写入。代码行号来自快照，revision 为模块、纳入的 Go 文件内容及其功能匹配结果的摘要。包括仅改函数体的情况，避免误用旧图。输入换行统一为 LF。

## 查询调用、引用和接口实现

先用普通检索查看符号的完整 ID，再指定大小写完全一致的符号或 `包目录::接收者.方法`。短名可能匹配多个包。外部目标以 `external:` 开头。下列示例使用 MiniBlog。

```bash
invar codemap CreatePost
invar codemap 'internal/apiserver/biz/v1/post::postBiz.Create' --relation calls --direction out
invar codemap postBiz.Create --relation references --direction in --depth 2 --limit 40 -o json
invar codemap PostBiz --relation implementations --direction out
invar codemap postBiz --relation implementations --direction in
```

MCP 工具 `invar_code_map` 接收同名参数。例如 `{"query":"postBiz.Create","relation":"references","direction":"in","depth":1,"limit":30}`，多工作树要另传 `workdir`。不指定关系参数时维持普通检索。指定后默认查询全部关系、双向、一层。层数 1 至 5，默认返回 15 个关系，最多 100 个。结果截断时检查 `truncated`，收窄符号或方向。正反向查询始终保留原始 from → to，文件、行、列为使用点或实现定义。多层查询按广度优先展开，两向独立去重。调用点也属于引用，不能把两类数量直接相加。

| relation | out | in |
|---|---|---|
| calls | 调用了谁 | 谁调用它 |
| references | 引用了谁 | 谁用到它，包括传递函数值 |
| implementations | 接口有哪些实现 | 类型或方法实现了哪些接口 |

静态调用只指向能解析的声明。接口方法的调用和函数值引用可从实现关系推导出候选，查询以 `possible-*` 及 `via` 标注，原始数据不重复存储这些推断。类型满足接口不保证运行时采用该实现，须核对构造器或 Wire 注入。外部提升方法附本地嵌入类型位置。闭包内使用归属外层具名声明。反射、GORM 自动钩子、函数变量最终如何调用等需另查。局部变量、字段访问、内置函数与类型转换不计为独立函数调用。

版本 2 的快照仍能查普通声明，升级关系索引需要在下一次收尾运行 update。版本 3 生成时通过 go/types 检查所选代码，外部依赖类型取自本地 Go 工具链及已准备的模块，不自动联网取包。关系按当前平台默认构建条件筛选，声明仍包含受条件排除的文件。查看 `incompletePackages` 和 `excludedFiles`；若有未解析的包，请先核实依赖和构建条件，不能用空结果证明没有调用方。发布与 CI 应使用相同工具链、目标平台和模块缓存。

## 为项目设置常用入口

可将可选的 `docs/codemap/views.json` 与地图一起评审。按需要列出仓内真实符号、短标签和人工核对后的说明，首个符号是首页焦点。不配置时自动选取程序入口或首个关系。生成时校验符号存在、标签非空、ID 唯一。改名后同步修正入口，避免失效链接。说明只用于展示，不能添加或证明调用边。例如：

```json
[{"id":"internal/apiserver/biz/v1/post::postBiz.Create","label":"创建博客","note":"沿 PostStore 查询实际装配。"}]
```

类型检查失败或缺少依赖时不发布新地图，先恢复本地模块与构建条件再更新。CLI 与 MCP 查询上次保存的版本。多层关系按访问到的节点展开候选，HTML 每侧最多显示 1,000 条并分页；超过该数会标明截断。Git diff 仍用于发现当前未交付的代码。

## Agent 怎样使用

`invar_code_map` 只读。指定目标工作树绝对路径作为 workdir。query 可为符号、文件路径或功能 ID，limit 默认为 15，最大为 100。空查询列出分区和代表文件，完整文件路径还可查其声明。查询名与子命令重名时用 `invar codemap -- update` 等形式。切换工作树后读取该工作树签出的版本。没有地图、文件损坏、结果被截断时回到源码核实，不能据此推断接口不存在。

通过 `invar ide init --ide all --hooks` 维护项目的 AGENTS.md、CLAUDE.md 受管说明和客户端 Skill。检查首次接入差异可用 `--dry-run`。项目扩展的同名 Skill 默认保留，旧版说明需要核对后手动合并。重连已经启动的 MCP 服务才能换用新版本。当前会话按授权解读业务、维护业务文档，不在编辑时调用模型。查询、MCP 会话和 T2 不再读取源码重建地图。旧的 watch 和 --rebuild 入口已经移除。

## 一致性与边界

- 生成时按 Go 驱动的 include 扫描当前模块下的已保存源码与测试。Git 仓库包含跟踪文件和未忽略的新文件。检查未跟踪源码是否也会随 PR 交付。在干净检出中再次执行只读校验。跳过隐藏目录、下划线开头的目录、vendor、node_modules、testdata、dist、符号链接和独立子模块。包导入不是函数调用，语法声明索引不按构建标签过滤。
- `check` 退出 0 表示一致，1 表示缺失或漂移，2 表示输入错误或无法重建。不写入，不修复。解析失败不会覆盖已保存的版本。写入时先生成全部内容，最后替换索引清单，读取时校验已登记的数据文件，发现混合版本会拒绝读取。更新前请保留同名手工 HTML，六个 JSON 路径为生成器保留。
- 已接入项目的 `invar verify --profile ci` 增加只读的 codemap.check。为防整套文件在历史提交中被删除，要求地图的流水线应独立运行 `invar codemap check`。在 NoraFlow 中可用 `scripts/finish-code-map.sh --check` 同时校验 Git 跟踪。单独的 `task` 验证允许测试先于更新。地图变更不能替代源码测试或 T3 证据，人工说明的准确性由评审检查。
