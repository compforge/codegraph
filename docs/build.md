# 构图与局部材料扩展

| 输入和目标 | 入口 |
|---|---|
| 已确定同一快照的全部或部分 Document | `Build` |
| 给定种子和候选，按依赖选择补充文件 | [`BuildLocal`](#按种子-document-构建局部图) |
| 自行提取、检查 Facts 或提供解析上下文 | [`Extractor` 与 `Builder.Build`](#独立提取与构图) |
| 分批提交材料并查看最新结果 | [`AddDocuments` 与 `Wait`](#异步构建与补料) |

所有入口共用同一套发布流程。每次成功发布都包含 [Symbol、Document 和 Directory 三层图](graph.md)。


## 准备材料

调用方负责获取同一快照的材料，将完整源码放入 Document.Content，并提供快照内的逻辑路径。
路径不必对应本地文件，但需要为语言识别和相对导入提供上下文。
源码、项目清单、无 grammar 材料和 gitlink 的处理见 [Document 契约](document.md)。

同一批次可包含多种语言及清单；提供 go.mod 可建立 Go 模块身份，局部图也可用 ModulePath 提示。
CodeGraph 不跨语言按同名绑定，不自动获取依赖。缺少材料时可以先消费局部事实，再决定是否补料。

`Extract` 提取单 Document 事实而不发布图状态，适合构图前探索 import 或其他线索。
这些 Facts 用于生产侧选择材料和提供 ResolutionContext，语句线索的语言覆盖见 [语言能力](languages.md)。
同内容的后续构建复用提取缓存。消费侧从已发布 Graph 的 Node + Relation 读取代码事实；
outline、声明文档展示和调用链等结果均从图生成。

## 清单与构图上下文

同一份快照可以包含一个或多个项目。调用方可根据 DocumentTag 和工程布局选择相关清单、
构建配置与源码。CodeGraph 在绑定前组织这些材料，按实际引用跨目录连接声明。
文件归属哪个 Component、哪些测试应当运行由消费方决定。

| 问题 | 通用机制 | 语言或格式规则 |
|---|---|---|
| 快照提供了什么 | 按路径接纳材料，保留来源和声明位置 | Go 用 module 路径标识模块，JS/TS 用包名查找入口，Python 的打包项目名可能与 import 名不同 |
| import 指向哪里 | 用文件、位置及绑定标识匹配导入，显式空候选也有效 | Go 使用最具体的模块路径，JS/TS 按入口和输出布局查找文件，Python 按包与模块规则查找 |
| 能确定到什么程度 | 只绑定已接纳的目标，保留证据和置信度，缺失与歧义可诊断 | 语言适配器判断何时可认定为外部引用、哪些候选可参与绑定 |

`project` 适配器按文件格式提取事实。`Manifest` 保留项目名称、版本等显式声明，
内部的 `ImportConfig` 保留解析导入所需的配置。例如，`package.json` 同时提供包名和入口，
`tsconfig.json` 只提供输出布局。语言适配器结合当前快照解释这些事实，确定导入目标。

声明依赖与提供身份是两种证据。某个依赖可以由同仓另一个模块提供。即使没有 import，
同一 Go package 也可能跨文件引用。配置只参与定位，具体 Symbol 仍由导出和使用点绑定。
更换快照或补充材料时重新建立解析上下文，单文件提取缓存不保存跨文件选择。

完整图直接提交相关 Document 即可。按需构图的调用方可先用 Extractor 提取配置和种子文件的 Facts，
再用 `NewImportResolver(paths, configs...)` 在同一快照的候选路径中查询 JS/TS 的配置映射。
`Resolve(document, imp)` 命中时返回 ImportResolution，可据此选择补料并填入 ResolutionContext.Imports。
未命中时继续使用语言默认规则。候选路径不会触发读取，也不会提前创建图节点。

## 按种子 Document 构建局部图

`Build` 已支持仅提交部分 Document。需要从一批候选材料中挑选补充文件时，用 `BuildLocal`。
例如调用方掌握同一快照的 doc1、doc2 和一些可能相关的文件，想保留两者之间的调用路径。

```go
g, report, err := codegraph.BuildLocal(ctx, snapshot, []codegraph.Document{doc1, doc2},
    codegraph.DocumentExpansion{
        Policy: codegraph.BetweenSeeds,
        Candidates: candidates,
        SourceKinds: []codegraph.RelationKind{codegraph.Calls},
        MaxHops: 2,
        MaxAdded: 8,
    }, codegraph.Options{})
if err != nil { return err }
fmt.Println(report.Added, report.Omitted, g.Report().Documents)
```

| Policy | 补入哪些 Document | 适用场景 |
|---|---|---|
| `SeedsOnly`（默认） | 无，忽略候选 | 已明确分析范围 |
| `BetweenSeeds` | 不同种子之间连续有向依赖路径上的中间文件，默认最多两跳 | 解释多处改动如何协作 |
| `DirectDependencies` | 种子直接依赖的文件 | 检查下游实现和契约 |
| `DirectDependents` | 直接依赖种子的文件 | 检查上游调用方 |

例如 `doc1.A → doc3.B → doc2.C` 使 doc3 入选。若两端只共同调用 doc3 中的函数，
`DirectDependencies` 会选择 doc3，`BetweenSeeds` 不会。路径在下一个种子处结束。
`SourceKinds` 默认接受 `IsDependency()` 涵盖的语义依赖，目录归属、同名和同目录都不构成路径。

**补充上限。** `MaxAdded` 限制最终补入的不同文件数，种子不占额度，共享文件只计一次。
零值沿用构图预算，不额外限制数量。要禁用补充，选择 `SeedsOnly`。负数无效。
额度有限时优先短路径，再比较路径中最弱一条边的置信度，最后按文件路径稳定排序。
只有剩余额度容得下整条路径所缺的文件时才补入，否则继续考察其他路径。
`report.Omitted` 列出因额度未入选的相关文件，排除无关候选。该上限不减少探索阶段的输入。

**范围与成本。** 调用方提供同一快照的种子和有界候选集。可以利用导入解析、包成员清单或反向索引
准备候选。CodeGraph 不读取磁盘，未提供的文件无法补入。未发现上游仅说明本轮材料中缺少证据。
探索阶段对种子和候选一起构图，所有准入候选都可能被解析，候选集不宜直接使用整个仓库。
无需探索时直接走 `Build`。如调用方已有覆盖这些文件的图，可以直接使用[Cypher 查询](query.md#查询三层图)。

**证据与预算。** `report.Exploration` 记录探索图的范围和诊断，`Added` 记录按策略选中的非种子路径。
缩小范围后复用提取缓存并重新绑定，最终关系以返回的 Graph 为准。两次构图分别遵守相同的准入和预算，
探索时跳数按原始关系计算，行数按符合条件的证据路径计算，字节数按路径的 JSON 大小计量。超出预算返回错误，不静默丢弃种子。最终材料和缺口见 `report.BuildReport`。

## 模型与职责

CodeGraph 从同一快照的 Document 提取事实，由语言规则建立组织与绑定，再发布带源码证据的图。
| 能力 | 职责 |
| --- | --- |
| gotreesitter | 识别 grammar，解析和遍历语法树，提供声明头范围、outline、导入项等语法信息。 |
| Canopy `pkg/facts` | 在 gotreesitter 语法树上提取声明、签名、调用、参数等单文件语法事实。 |
| CodeGraph | 把单文件事实与本轮材料、模块上下文结合，绑定目标、登记证据，再按准入策略选择并发布节点与关系。 |
| GoGraph | 存储供查询的属性图并执行 Cypher。CodeGraph 的 graphstore 转换图值，并落实只读查询和预算契约。 |

全局职责与发布不变量见 [开发约定](../AGENTS.md)，语言覆盖见 [语言能力](languages.md)。

公共分析层以 Entity 统一登记 Document、源码声明及合成实体，并使用同一条物化路径。
Ref 表达身份来源，与实体是否组织成员无关。Namespace 是同一 Entity 的成员组织视图，
Package/Module、显式 Namespace 和 Class 通过相同视图查成员与源码贡献；跨文件接收者归属
在绑定后补入。继承查找在直接成员之上遍历已绑定的 extends。
词法作用域、名称遮蔽和导出规则由语言实现解释，不由 contains 自动推导。

## 提取、缓存与快照发布

Document 提供逻辑路径及内容或 gitlink；材料身份、标签与清单契约见 [Document](document.md)。
Extractor 负责有界解析并产出脱离 AST 的 Facts，包括词法线索、语言证据、候选关系与局部诊断。
解析的复用单位是 Facts，关系绑定的单位是 Builder 当前接纳的材料集合；Facts 的公开检查视图
服务生产侧依赖探索，修改该视图不会改变内部构图材料。

Extractor 限制并发、单文件字节和解析时间；共享 Extractor 可统一多个快照的解析容量。
调用方持有有界 ExtractionCache，缓存身份包含路径、材料类型及内容，容量不足时照常提取。
显式传递 Facts 不依赖缓存命中；缓存契约见 [源码材料](document.md#源码材料)。

Builder 接纳 Facts 和快照专属 ResolutionContext；后者承载调用方已获得的模块根与导入路径证据，
其精度限制后续绑定。新增、删除或重命名依赖，以及模块上下文变化，都需要对本轮全部材料重新组织与绑定。
语言适配器解释显式材料中的清单；文件获取、工程边界与探索范围由调用方负责。

构建成功后才替换 Result；取消和执行失败保留上一次成功结果，生产侧可用 AddFailure 记录单文件解析缺口。
补料可以修订已有归属、候选目标及证据，已返回的 Graph 保持不变。Graph 只提供查询，
不持有生产会话或返回解析材料，Cypher 索引在首次查询时建立。
异步补料由 Builder 按需创建的私有 session 协调；Wait 只等待既有工作，取消等待不会取消构建。
包级 Build 与 Builder.Build 返回相同的不可变结果；调用示例见[异步构建与补料](#异步构建与补料)。

## 阶段与数据流

CodeGraph 把源码编译成可查询的静态依赖图。每次构建创建一个内部 **Semantic Graph**（`analysis.SemanticGraph`）。
声明与组织构成第一批节点。后续 Pass 读取已有节点、关系和推导证据，把新事实写回这张图。
例如，一个调用位置能同时指向接口方法和实现候选。两者的证据独立保留，投影时分别生成依赖。

`SemanticGraph` 是有类型的中间表示。`Index` 持有实体、结构关系和成员索引，`Bindings` 保存引用证明，
`Types` 保存按需收敛的类型，`Calls` 保存分类后的调用及候选，`Arguments` 保存实参和形参的类型对应，
`Operations` 描述调用、读写、捕获和类型使用。投影后，选择和装配只读 `Index`。
消费者通过公共 Graph 查询 Symbol、Document 和 Directory 三层关系。

以同一词法作用域内的两段 TypeScript `interface Item` 为例。两段声明共用一个 `SymbolID`，
各自保留声明位置。解析 `item.title` 时先在所有直接声明里查找 `title`，找不到才沿基类查找。
这样一段声明里的直接属性可以遮蔽另一段声明引入的继承属性。不同作用域里的同名接口保持独立。

### 编译顺序

单文件提取产生脱离 AST 的 Facts。跨文件的 [Pass 列表](../internal/pipeline/build.go) 明确规定执行顺序。
同一阶段的所有语言完成后，下一阶段才能读取其产物。表中的每行对应一个 Pass。

| Pass | 读取 | 产生 |
|---|---|---|
| declarations | Document 和声明事实 | 实体身份、声明组、声明来源 |
| organization | 语言和模块上下文 | Package、Module 等组织实体及根 |
| structure | 声明、组织根 | 名称空间、词法嵌套、直接成员索引 |
| module targets | 导入说明符、解析上下文和本轮材料 | Python 和 JS/TS/TSX 的候选文档及 gitlink 边界 |
| imports | 组织根、模块目标或 Go 包路径、导入和导出项 | 导入目标、别名和重导出关系 |
| receivers | 接收者声明及包成员 | Go 方法与所属类型的 contains 关系 |
| heritage | 显式类型子句、导入和可见声明 | extends 和显式 implements 关系 |
| hierarchy | 全部语言已绑定的显式类型关系 | 按类型索引的子句及继承查找入口 |
| type uses | 显式类型子句与已绑定关系 | 继承及实现子句的使用位置 |
| contracts | 方法集、继承和签名 | 方法对应关系 |
| references | 作用域、类型查询、成员索引 | 引用目标、操作类别、未解析原因 |
| classify applications | 调用语法及 callee 的绑定 | 保留真正的调用及待解析调用，排除已证明的类型转换 |
| calls | 调用位置、引用证明、接收者类型 | 直接调用目标、依据和缺口 |
| arguments | 直接目标、签名、实参 | Go 接口形参与具体实参类型的对应、参数序号和传入位置 |
| dispatch | 实参绑定、方法集和接口调用 | 保留接口目标，补充可能的实现及其来源 |
| operations | 绑定和分派结果 | 语义操作和局部诊断，同一 token 可读、写并被捕获 |
| resources | 显式启用的资源规则与 Document | 有目标或缺少目标的资源操作 |
| projection | 语义操作、所有者和证据 | 直接依赖及引用相同证据的导航记录 |

以 Go 的 `ID(Input())` 为例。语法提取保留内外两个表达式。当 `ID` 绑定到类型时，外层操作是
`TypeConversion`，只有 `Input()` 进入调用解析。最终外层生成 `uses_type` 和 `TypeUse`，内层生成
`calls` 和 `CallSite`。补料改变绑定时重建本轮语义图，先前发布的 Graph 保持不变。

对于 `Run(Client{})`，若 `Run` 的参数是接口 `Sink`，实参 Pass 记录 `Client → Sink` 的实参证据。
分派 Pass 根据这条证据给 `s.Send()` 补充 `Client.Send`，同时保留 `Sink.Send`。
这种对应无法证明具体实例流到特定调用，新增实现候选的置信度为 `speculative`。
[阶段测试](../internal/pipeline/passes_test.go) 在投影前分别检查这些中间事实。

### 语言如何选择 Pass

[语言注册表](../internal/language/registry.go) 在编译前装配各适配器的 `Passes`。
[Pipeline](../internal/pipeline/build.go) 规定全局顺序，语言按需登记其中的阶段。
每次调用只传入本轮语义图、该语言的文档路径和剩余证据额度。下表按登记情况分组，执行顺序以上表为准。

| 语言 | 参与的语言 Pass |
|---|---|
| [Go](../internal/language/adapters/golang/binder.go) | imports、receivers、heritage、contracts、references、calls、arguments、dispatch |
| [Python](../internal/language/adapters/python/adapter.go)、JavaScript | [共享模块规则](../internal/language/module/stages.go)提供 module targets、imports、heritage、references、calls |
| [TypeScript、TSX](../internal/language/adapters/ecmascript/adapter.go) | 共享模块规则，另在 contracts 推导方法覆写和实现 |

语言可以只参与 calls。跨阶段需要的事实必须写回图，适配器只保留语言规则。
例如，`app.js` 通过 `bridge.ts` 重导出使用 `impl.tsx` 的函数。三个语言单元先完成 module targets，
所以即使 imports 先处理 JavaScript，也能读取 TypeScript 已解析的模块目标。
Go 在 imports 绑定到 Package，后续类型及调用解析按包身份读取成员和来源文件。

共用的 hierarchy 阶段在 contracts 前索引显式类型关系。方法查找只沿 extends 继承，
contracts 可以同时读取 extends 和 implements。后续推导出的方法实现关系不会被当作新的源码类型子句。

### 增加一个 Pass

从下一阶段缺少的事实出发。先给事实定义身份、输入依据和适用范围，再在最后一个前置条件满足后、
第一个消费者运行前插入 Pass。通用规则直接操作 `SemanticGraph`。语言专有规则若符合已有阶段的输入和产物，
只在适配器的 `Passes` 中登记。需要新阶段时，在 [Phase](../internal/analysis/stages.go) 定义名称，
在 `compilation.passes` 中指定位置，并更新[阶段测试](../internal/pipeline/passes_test.go)。
存在循环依赖的类型推导使用下文的工作队列。记录候选时遵守证据预算，失败或取消会丢弃本轮结果。
验证时分别断言新事实、消费它的后续结果和最终公共图，避免仅检查最终边数。

### 引用绑定与类型传播

`Reference` 保留源码操作、接收者、所属声明和位置。词法表记录局部声明、遮蔽和作用域指令。
`ReferenceBinding` 以路径和文档内的引用序号关联源码，记录本轮找到的候选、证据规则及未解析原因。
补料后可以复用同一份源码事实，绑定与类型由新快照重新计算。

`TypeFlow.TypeOf` 从需要查询的表达式出发。规则读取输入时登记依赖。发现新候选或更强证据时，
工作队列重新计算依赖它的表达式，直到不再变化。没有独立类型依据的环收敛为空集。
只有收敛的结果才在本轮复用，失败或取消不能发布部分结果。`Analysis.TypeSteps` 限制求值及候选处理次数，
`BuildReport.Analysis.TypeSteps` 记录实际消耗。

TS / TSX 的 `ValueFlow` 提供表达式操作及显式类型来源，Python 参数注解按其书写位置解析。
Go 的成员、下标、range 和调用结果保留结构类型及定义文件，按 Go 规则解释。
这些规则共用类型候选集和工作队列。语言适配器决定何时允许传播，例如 TS 缺少联合类型收窄依据时停止。

### 一次调用如何流经各层

以 `function handle() { const local = run(); }` 为例，Facts 保留 handle、local、run 的使用位置与作用域；
绑定确定 run 的目标，语义层保留已有的 `handle ─encloses→ local ─calls→ run` 及证据。
`AnalysisAdmission()` 将普通局部变量初始化中的调用归属到所在函数，发布 `handle ─calls→ run`。
这条关系使用 `run()` 原位置的绑定结果。归属规则只适用于有明确外层 callable 的局部绑定，
不对任意 `encloses` 路径做传递推断。完整图保留原始声明归属和 CallSite。

选择理由与预算见[材料准入与发布范围](admission.md)。

## 统一发布三层图

`compilation.Run` 在完成绑定、实体选择和公共图装配后创建 Graph。发布前，`buildLevels`
登记各层节点和原生边、按文件聚合依赖，再根据完整的目录归属聚合目录依赖。每层出边按源节点索引，
证据引用原始 Relation ID。`BuildLocal` 仅在种子间补料时临时索引后续依赖，沿连续声明搜索。
存储量随发布的节点和关系线性增长，构建期间不枚举多跳路径。

三层索引就绪后 Builder 才替换 Result。已发布的旧图和索引保持只读，补料时新图按本轮绑定重新建立。
取消、预算失败和材料冲突保留上一次成功结果。`BuildReport.Publication.Duration` 包含建立三层索引的耗时。
Nodes 和 Relations 统计原始发布对象，索引不重复计数。查询的路径数和字节上限在读取时生效。
Cypher 使用的 GoGraph 索引仍在首次 Cypher 查询时建立。

## 共享索引

`BuildScope` 是本轮材料集合；`Scope` 是源码可见范围，`Binding` 是该范围的名称绑定。
`Index.Modules` 保存逐条导入的模块匹配结果，`Index.ImportTargets` 按来源返回已绑定的导入目标。
`SemanticGraph.Hierarchy` 引用同一份结构关系，供类型使用、方法契约、引用、调用和分派查询。
Python/ECMAScript 的 dialect 在单文件提取中登记脱离 AST 的 SymbolTable，后续引用、调用和
接收者类型线索共享其查找结果；语言实现负责声明位置、父级跳转、参数和块等规则。
普通函数调用复用标识符引用的绑定结果；未提取到词法父级不证明顶层可见。
未知局部绑定仍需阻止同名回退，未证明的动态行为以局部缺口表达。

显式资源语义先从通用调用参数事实产生本轮路径引用；资源 Pass 将其绑定到
已接纳的 Document，再由投影阶段写入 Index。规则不进入提取缓存，也不修改已发布的 Index。

所有阶段贡献进入 `Index.Add`：按 Source/Target/Kind/源码位置登记 occurrence，合并、去重、排序
Evidence，并派生 confidence。Organizer 的 document 根发布为 in_namespace，根可为源码声明
或合成实体；路径的组织语义留在语言适配器。Namespace 的成员与源码贡献由同一登记结果投影。
不同 Kind 或源码位置不能去重；来源不同的证据不能最后写入覆盖。语言阶段提供单条贡献时可用
内部 Edge 的 Basis/Confidence 简写，聚合后以 Evidence 为准。

## 语言接入

`internal/analysis/stages.go` 定义阶段接口，`internal/language` 统一注册实现与能力说明。
具体阶段实现集中在 `language/adapters/`；适配器复用的语法与绑定算法位于 `language/syntax/`、
`language/module/`，共享组件依赖分析契约，由各适配器提供语言策略。
新增语言选择需要实现的阶段，并把实际能力和限制放入同一个注册项；Core 的阶段编排不识别具体语言名。
grammar 识别、清单文件名和扩展名别名由 gotreesitter 注册表统一决定；CodeGraph 注册表只选择语义适配器。
仅注册 grammar 的语言继续使用通用 outline，报告关系解析覆盖缺口。

Go、Python、ECMAScript 各自拥有语义规则；共享算法由它们显式调用：

- Canopy 的 FactProgram 提供声明、结构化签名与调用参数。JS/TS 的构造调用来自 `FactConstructorCalls`，适配器结合词法作用域、导入项和接收者线索绑定目标。
- `grammars.HeaderRange` 提供声明头的字节范围。CodeGraph 将范围关联到声明，供 Node.Signature 与 SignatureLocation 使用。同一个语法节点可以对应多个声明，例如 Go 的 `var a, b int`。
- 通过 FactProgram 补充规则登记局部声明和 namespace 内的绑定。通用 outline 使用上游 Outliner，命名节点遍历复用上游 Walk。
- Python 和 JS/TS 共享模块绑定、转导出及候选汇总算法。导入项及别名位置来自 `grammars.ImportItems`，JS/TS 的本地具名导出项来自 `grammars.LocalExportItems`，继承表达式及范围来自 `FactHeritage`。适配器结合词法作用域、导入路径和导出规则绑定跨文件目标，动态基类保留诊断。
- 文档、marker 与声明的归属由语言适配器确定。Go 入口识别复用已有语法树，Go 类型传播所需的证据由 Extension 携带。

解析直接使用 LangEntry.ParseStrict，由上游处理 token source 和 cooperative cancellation；
CodeGraph 提供仅覆盖解析阶段的 context 预算，释放返回树，并按事实接纳要求拒绝不完整语法树。

注册项不保存跨快照可变状态。Extract 只能在调用期间借用语法树，返回的事实及语言扩展证据必须
脱离 parser 且只读；语言 Pass 的中间状态属于本轮构建。公共索引始终由当前源码快照重建。

语法层按 grammar 实例、语言规则和提取配置复用只读的 FactProgram 与 Outliner，避免逐文件重复编译。
编译结果随进程复用，不持有源码、AST 或提取结果；并发提取各自拥有结果缓冲。

## 独立提取与构图

需要探索依赖或比较快照时，显式传递 Facts，避免把解析与构图绑定在一起：

```go
extractor, err := codegraph.NewExtractor(codegraph.ExtractionOptions{})
if err != nil { return err }
facts, err := extractor.Extract(ctx, document)
if err != nil { return err }
builder, err := codegraph.NewBuilder("revision-1", codegraph.Options{})
if err != nil { return err }
if err := builder.Add(facts); err != nil { return err }
g, report, err := builder.Build(ctx)
if err != nil { return err }
_ = g
_ = report
```

`Extractor.Submit` 有界异步提取并复制输入，任务的每次 Wait 返回独立检查视图。
Facts 内部持有完整只读材料，公开字段用于检查；修改字段不改变构图输入，`View` 可重新取得视图。
`Builder.Add` 原子接纳一个 Facts 批次；同路径不同内容需要另建 Builder。
`Build` 返回只读 Graph，后续补充材料或修改 ResolutionContext 不改变既有结果。
失败构建保留 `Builder.Result`。单文件解析错误可用 `AddFailure` 保留材料身份与诊断，
取消和预算失败应直接返回。

`ResolutionContext.GoModules` 提供模块根映射；ModulePath 填充缺省根，显式 `.` 映射优先，
已提供的 go.mod 声明优先于同根提示并报告冲突，包组织与导入解析使用同一份模块上下文。`Imports` 提供具体导入位置的模块候选、
精度上限和依据。省略的导入沿用语言规则，显式空候选表示已知未解析。
上下文在接纳时复制，可用 `SetResolutionContext` 在下一次 Build 前替换。

跨快照共享 Extractor，并通过其 `ExtractionOptions.Cache` 配置有界缓存；
也可直接复用已持有的 Facts。两种方式都不复用绑定关系，不绕过构图预算。

## 异步构建与补料

一次性处理材料可使用 Build；需要逐批提供材料时，先 NewBuilder，再 AddDocuments。
以下片段放在已引入 context、fmt、codegraph 的调用方函数中，ctx 为该操作的上下文：

```go
builder, err := codegraph.NewBuilder("revision-1", codegraph.Options{})
if err != nil {
    return err
}
main := codegraph.Document{
    Path: "main.go", Content: []byte("package demo\nfunc Entry(){ Work() }"),
}
if err := builder.AddDocuments(ctx, main,
    codegraph.Document{Path: "work.go", Content: []byte("package demo\nfunc Work(){}")},
); err != nil {
    return err
}
task, err := builder.GetDocument(main.ID())
if err != nil {
    return err
}
facts, err := task.Wait()
if err != nil {
    return err
}
_ = facts // 可用于发现依赖，不表示跨文件关系已经发布。
report, err := builder.Wait(ctx)
if err != nil {
    return err
}
g := builder.Result() // 此后补料不会改变 g。
fmt.Println(g.Snapshot(), report.Diagnostics)
```

相关入口各自负责：

| 入口 | 用途 |
|---|---|
| AddDocuments | 接纳批次并启动后台构建 |
| AddDocument | 提交单份材料，直接取得构图材料任务 |
| GetDocument | 按已提交的 Document ID 获取构图材料任务 |
| FindAsync | 从已提交材料的单文件结果中提前查声明 |
| Wait | 等待调用前已提交工作完成，并取得构建报告 |

后台构建自行解析和发布，不依赖 Wait 触发。构建期间通过 Builder.Result 查询上一已发布批次；后续提交可能与等待中的
工作共享一次发布。GetDocument 对未提交 ID 返回 ErrDocumentNotFound。

补充依赖后可以再次提交并等待，关系会基于全部已加载材料重新解析。
before / after 应使用不同 Builder；同路径不同内容会产生 ErrSnapshotChanged。

重复分析相邻快照时，可创建 `NewExtractionCache(maxDocuments, maxSourceBytes)`，
将同一个缓存通过 `Options.ExtractionCache` 传给两个 Builder，复用未变文件的提取结果。
缓存只保留单文件事实，不复用已绑定关系；容量与生命周期见 [Document 契约](document.md)。

### 取消与容量

- 提交上下文取消会使对应构建失败；取消 Wait 仅结束本次等待，不取消后台构建。
- 单文件解析失败保留 Document 与诊断，其他文件的可用事实仍可发布。
- 预算失败、快照冲突及构建取消阻止整个失败批次发布；查询错误不返回部分行。
- Options 为材料、分析、发布及查询分别提供有限预算；MaxEvidence 与 MaxRelations 分别限制公开证据及关系发生数。
- 用 `errors.Is(err, ErrBuildBudget)` 判断构建预算失败。分析、实体选择、目录结构和源码使用节点发布阶段返回 `*BuildBudgetError`，可用 `errors.As` 读取 `Stage`、`Resource`（对应发布额度或 Analysis 中的资源）、`Used`、`Adding` 和 `Limit`，无需解析错误文本；其他阶段可能只提供错误类别。
- ExtractionOptions.Concurrency 限制共享 Extractor 的提取并发；Builder 的材料提交接口使用 Options.BuildConcurrency。

配置字段及默认值见 [Options](../builder.go)。材料接纳与内存所有权见 [Document 契约](document.md)。

## 理解构建结果

先检查 error，再结合 BuildReport.Diagnostics 判断局部事实的适用范围：

- 候选关系已有目标及证据，不重复生成歧义诊断；缺少目标时保留未解析诊断。
- 诊断标记受影响的 subject、源码范围和已知的关系类别，便于按本次任务筛选缺口。
- outline 计数描述提取候选，不代表源码全部声明；上游未提供遗漏范围时使用完整文档位置。
- 候选去重不等于事实遗漏；已有导入、声明和无关关系继续可用。

CodeGraph 不给整个局部图作业务可用性判定。是否补料、传播影响或扩大检查范围由消费者决定。
判断语言能力时同时阅读 [语言能力](languages.md) 与本次报告，不能只看诊断总数。


## v0.16 构建预算迁移

v0.16 将 MaxNodes / MaxRelations / MaxEvidence 限定为实际发布的节点、关系和证据数量。
AnalysisAdmission 在装配前选择实体，省略的 occurrence 不再消耗发布额度；语言绑定仍处理完整事实。
需要继续限制生产侧工作量的调用方应显式配置 Options.Analysis，不能把 MaxNodes 当作分析规模上限。

```go
opts := codegraph.Options{
    Admission: codegraph.AnalysisAdmission(),
    MaxNodes: 250000, MaxRelations: 1000000,
    Analysis: codegraph.AnalysisLimits{
        Entities: 250000, RawUses: 4000000, Uses: 1000000,
        Relations: 1000000, Evidence: 2000000,
        TypeSteps: 4000000, SelectionSteps: 10000000,
    },
}
```

示例中的 Analysis 数值也是零值配置的默认额度；负值无效。Entities 计内部实体，RawUses 计所有原始 use，Uses 仅计语义候选；包括调用、
引用及类型使用记录，Relations / Evidence 计内部关系及证据。语言阶段的候选展开复用剩余证据
额度；SelectionSteps 计选择与 bridge 传播的工作量。所有额度耗尽都阻止本轮发布，旧 Graph 保持不变。

BuildReport.Materials / Analysis / Selection / Publication 区分材料、分析规模、选择理由与公开对象。
Duration 是本次执行的实测耗时；比较两次构建的语义一致性时排除耗时，继续比较节点、关系、证据、
诊断及规模计数。查询额度独立于构图预算。

## 验证边界

接入需要验证阶段依赖、源码身份、语言隔离、取消与预算，并为实际新增的语义建立契约。
测试适配器验证无需修改 Core 即可接入组织、绑定和关系解析；现有真实语言契约验证 grammar 兜底及语义规则。
结构调整应比较固定语料的完整图、诊断和独立评测结果，而不只比较节点数量。

这些接口是内部实现边界，公共 API 仍为 Graph、Document、Facts、Node、Relation 和查询能力。
影响传播、排序、测试选择及执行策略属于消费者。
