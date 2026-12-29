# 材料准入与发布范围

同一个局部变量可以参与接收者类型推导，又在发布时把初始化中的调用归给所在函数。
`Options.Admission` 分两次生效。提取前选材料，语义分析后选发布实体。`nil` 接纳全部提交材料并发布所选计划产生的全部图对象。

| 想改变什么 | 使用哪个选项 | 对结果的影响 |
|---|---|---|
| 排除文件或只保留文件身份 | [`ExcludedTags`、`ParseTags`](#材料准入) | 改变本轮可用的绑定依据 |
| 减少局部语义推导 | [`Options.Level`](compiler/pipeline.md#分析目标与执行计划) | `O1` 优先求出跨文件目标，保留必要的局部推导 |
| 精简节点并保留依赖 | [`NodeKinds`、局部归属和 bridge 规则](#发布实体选择) | 从计划已有的依赖中选择来源和可见端点 |
| 设置工作量上限 | [构建预算](manual.md#构建预算) | 超限时本轮构建失败 |

`AnalysisAdmission()` 同时配置材料过滤和实体选择，可以与任何分析级别组合。
仅需降低跨文件分析成本时，先单独试 `O1`。

## 主流程

1. Builder 按材料和祖先目录的标签决定排除、保留 Document 或提取源码 Facts。
2. 对接纳的材料按本轮执行计划推导语义事实。局部变量、字段和导入项都可以参与绑定。
3. 通过 `ir.View` 读取分析结果，选择核心实体、结构上下文，并按策略补入依赖路径上的 bridge。
4. 按发布时的依赖归属装配公开节点、两端入选的关系及所需的源码使用位置。校验端点和发布预算后，Builder 原子发布只读 Graph。

补料后，Builder 可复用单文件 Facts，并对当前材料重新绑定。同一材料集合及配置的最终结果与提交顺序无关。
新增材料可以修订已有目标和证据。构建失败或取消时，调用方仍可读取上一份成功发布的 Graph。
阶段职责与调用示例见[构图流程](manual.md)。

## 材料准入

Builder 创建时复制准入配置。
`ParseTags` 控制符号提取：命中任一标签才解析，nil 不限制，空集合跳过所有普通材料的语法提取。
已识别的 go.mod、package.json、pyproject.toml 仍提取清单元数据，tsconfig.json 也保留构图所需的输出配置。
未解析的普通材料保留 Document 与目录结构，不产生符号或 unsupported_language 诊断。

Document、Directory 的物料分类统一使用 Tags；图中仍分别是 Document、Directory NodeKind，
in_directory、declares 等 RelationKind 保持原义，不另设物料 Kind。
`ExcludedTags` 匹配文件的格式及路径标签和每一级祖先目录的路径标签；命中后既不解析，也不进入发布图。
例如规则 `^vendor$` 只给目录打标签，但其子树仍被准入规则排除。节点自身的 Tags 保存格式分类和直接路径匹配，
不把祖先标签复制到子节点。`excluded_material` 诊断记录排除路径与原因，表示主动选择的范围边界。
普通测试源码可参与分析；测试素材目录由预设排除，消费者可调整标签策略。

`AnalysisAdmission()` 提供源码分析预设：解析 source，排除 dependency、generated、build_output、
cache、minified、tooling 和 test_fixture 材料。开发元数据包括 .git、.idea、.vscode、
.codebase、.devloop、.codex、.claude、.agents、.cursor，以及任意目录下的 AGENTS.md、CLAUDE.md、GEMINI.md。
.gitignore、.dockerignore、.env / .env.* 等常见配置带 config 标签，保留为 Document 上下文，不做符号解析。
普通隐藏目录不因此全部排除。
Markdown/RST 使用 documentation 标签；HTML/CSS、JSON/TOML 等使用 resource 标签；代码格式使用 source。
这些格式标签与路径标签累加；没有任何标签的 Document 以 unknown 兜底，Directory 不追加该标签。
消费者可将 unknown 用于统计或显式排除；它不表示解析失败。Language 与 Gitlink 仍各自保存语法格式和子模块引用。

Builder.Extract、AddDocument 与 AddDocuments 在解析前应用同一材料规则，命中排除时不会查询或污染原始
提取缓存。调用方可通过同一 TagMatcher 的 ExcludedBy 在文档预算之前排除材料。
独立 Extractor 不绑定某个 Builder 的策略；使用它的调用方负责在提取前选材。
外部 Facts 通过 Add 接纳时仍会在构图前应用材料规则，不能绕过准入或改变其它 Builder 的缓存内容。

.gitignore 的解释属于快照拥有者：调用方依据对应版本的规则选材，CodeGraph 不读取工作区、Git 配置
或磁盘目录。材料与符号的语义准入不扩大调用方的 Component、Testset 或 Workset 范围。

## 发布实体选择

`NodeKinds` 选择初始节点，为 nil 表示所有类别，空集合表示不发布节点；bridge 规则可以补入其它候选类别。分析预设保留：

- 类型定义：Struct、Interface、Class、Type、TypeAlias、Enum、Record、Trait、Union。
- 函数：Function、Method、Constructor。
- 数据声明：模块、包或 namespace 作用域的 Variable、Constant。
- 结构上下文：Document、Directory、Module、Package、Namespace。

`GlobalVariablesOnly` 根据 [IR 登记的局部性](ir/README.md#共享索引)将普通局部变量和常量排除在初始选择之外，
包括匿名函数内部、块级和类型内部的声明。上游签名明确识别的函数值声明仍可保留其原有 Variable 类别。
Import、Export、occurrence 在预设图中不发布，仍按当前计划参与解析与绑定。
局部 Variable / Constant 及 Field / Property 默认不作为核心节点。
启用 `IncludeDependencyBridges` 且允许 Function 时，函数值属性保留 `Property` 身份，独立承载函数体依赖。
例如 `{ run: () => work() }` 中的 `run` 仍可作为调用者，即使保存该对象的局部变量被裁掉。

### 局部绑定与依赖归属

判断局部绑定是否值得单独建模，关键在于**它的影响能否跨越声明边界**。
如果外部只能通过所在函数观察到变化，影响分析可以从函数开始。若另一个函数直接捕获该绑定，
绑定本身就构成了跨声明依赖。两种情况都需要局部绑定参与语义分析。

`AnalysisAdmission()` 同时开启
`GlobalVariablesOnly` 和 `IncludeDependencyBridges`，在选择 bridge 前确定依赖归属。

- 仅用于函数内部计算的基本类型局部变量和临时值留在词法绑定与值流分析中。保留它们的作用域和遮蔽信息，避免误绑定同名全局声明。
- IR 通过 `InitializerOwner` 提供普通局部变量或常量的直接父级函数、方法、构造器或函数值声明。该父级入选时，选择策略可以将初始化表达式中的依赖归给它。此规则也覆盖对象类型的局部变量，无需先证明其类型是基本类型。
- 被闭包捕获的存储有独立身份。上游签名识别的箭头函数变量也形成声明边界，可以捕获外层绑定。未开启上述组合时沿用原始声明归属。

例如 `function handle() { const i: number = count(); }` 的完整图包含 `handle ─encloses→ i ─calls→ count`。
分析预设发布 `handle ─calls→ count`，反查 `count` 就能找到直接调用者。`const item: Item = load()`
同样保留所在函数对 `Item` 的类型依赖及对 `load` 的调用。只改变已绑定依赖的来源，保留其目标、
种类、发生位置、置信度及证据。关系 ID 随来源变化。无目标的调用不会因为局部变量被省略而获得目标。

### 跨文件依赖保留

同一批材料和同一分析级别下，`AnalysisAdmission()` 精简节点时要保留已绑定的跨文件依赖。
先按上面的规则确定来源，再为两个已发布 Document 之间的直接依赖选入缺少的端点。
目标、关系种类、源码位置、置信度和 Evidence 保持不变。只有来源随局部初始化归属调整时，关系 ID 才随之改变。

例如 `const value = row.value` 中，若闭包捕获了局部变量 `value`，而 `row.value` 定义在另一份文件，
分析图保留 `value ─reads→ Entry.value` 的两个端点。嵌套对象类型中引用外部类型的属性也保留其
`uses_type` 边。这样即使没有其他引用或直接导入，文件和目录依赖仍有已发布的原始关系可供聚合。

这条规则随 `IncludeDependencyBridges` 启用。仅补入局部变量、常量、字段和属性等候选，
要求两端均已入选或可补入。补入的端点不作为新的核心声明扩展路径。自定义策略排除的核心类别、
材料过滤掉的文件和未绑定的目标不在保留范围内。

### Dependency bridge 规则

Bridge 表示实体在当前节点选择策略中的连接角色，不是新的 NodeKind。核心节点是直接选中的
类型、函数和全局数据声明；bridge 是因此被补充保留的实体；Document 等结构上下文单独保留。
`IncludeDependencyBridges` 沿用此含义。节点仍保留原来的 Variable、Field 等类别，关系仍保留独立端点。

除跨文件直接依赖外，分析图还保留核心声明之间的依赖路径。路径的端点包括选中的类型、函数和全局数据声明。
结构上下文通常不作为端点。已入选且被 `uses_resource` 指向的 Document 也可作为资源依赖端点。路径候选须满足以下条件。

1. 是未入选的局部 Variable / Constant 或 Field / Property；import binding 和源码使用位置不作为候选。
2. 在允许的方向上，从一个核心节点可达，并能到达另一个不同的核心节点；搜索遇到核心节点即停止。
3. 语义步骤使用 calls、reads、writes、uses_type、captures、uses_resource、extends、implements、overrides。encloses / contains
   只允许从核心声明进入其实现节点，不能单独触发补入，也不反向遍历或借目录连接无关代码。

两类直接依赖即使只有一个核心端点，也计入 bridge。核心声明通过 `captures` 捕获的绑定，
以及通过 `reads` 或 `writes` 访问的 Field / Property 都可以独立影响该声明。
判断时使用局部初始化依赖调整后的来源。

例如 `function render(item: Item) { const text = item.label; return text }` 中，
即使 `label` 的类型是 `string`，修改该属性也可能影响 `render`。
分析图保留 `render ─reads→ Item.label`，同一类型下未使用的其他属性不会随之入选。
这里表达静态代码依赖，不声称存在完整 def-use 数据流或运行时因果链。

实现按正向和反向可达性选取依赖通道，每个候选只需传播至多两个不同核心端点标签，时间和辅助空间
受内部 Index 的实体、关系数量线性约束。循环不会导致无限遍历；连在通道上的循环也可能保留。这不是求最小
连接子图或枚举所有简单路径，不保证 bridge 数量最少。

关系没有独立的发布白名单。选完节点后，保留两端均入图的所有原始关系，保留原 ID、RelationKind、
源码位置、confidence 和 Evidence。用于寻找 bridges 的关系集合不限制最终发布的关系种类。
因此不提高推断精度、不拼接边，且不会产生悬空关系；消费者仍决定影响传播及渲染规则。

## 使用与预算

```go
policy := codegraph.AnalysisAdmission()
graph, report, err := codegraph.Build(ctx, snapshot, documents, codegraph.Options{
    Admission: policy,
})
```

消费者可修改返回的预设，例如保留生成代码时从 ExcludedTags 移除 GeneratedTag。
同一份完整 Facts 可以供不同 Builder 发布不同节点集合；已发布 Graph 不随补料或策略对象修改而改变。

比较两种发布策略时，先核对 `BuildReport.Materials` 和 `Analysis`，确认可用材料与推导结果相同。
再用 `Selection` 解释核心实体、上下文和 bridge 的数量，用 `Publication` 核对发布成本。
例如省略 `CallSite` 可以降低发布成本，分析调用目标的工作仍计入[构建预算](manual.md#构建预算)。
[跨文件依赖保留率](verifier/corpus.md#跨文件依赖保留率)按原始证据检查这些选择对三层结果的影响。

## 验证边界

回归覆盖跨文件 import 绑定后投影、核心节点间的多步路径、字段 bridges、循环、仅包含关系、
无终点分支、同一核心的自返路径和原始关系证据不变。三个材料的全部六种提交排列与一次性构建
比较最终图，补料场景验证未解析目标变为可绑定目标，以及旧 Graph 不被修改。
