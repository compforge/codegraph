# Engine · 分析请求与分批发布

CodeGraph 的目标是构建有源码依据的 **Symbol Graph**，并将符号依赖聚合到 [Document Graph 和 Directory Graph](backend/graph.md)。
当前主要采用编译器的方式理解源码。通过名称绑定、类型推导和调用解析，确定图中的符号及其关系。

[Engine](../internal/engine) 围绕一个 Analysis Goal 组织增量分析。下面的伪代码用 `graph` 表示各组件共享的语义事实和分析进展。

```python
graph = SemanticGraph()
scheduler = Scheduler(goal, scope, roots)

while documents := scheduler.next(graph):
    frontend.prepare(graph, documents)
    compiler.run(graph)
    scheduler.observe(graph)

collector.collect(graph)
result = backend.run(graph)
```

目标决定了需要哪些证据。例如查找调用者时，找到一条调用边后还要继续检查范围内的其他候选。
反过来，图中仍有只能在运行时判定的调用，也可以完成静态分析。
伪代码只画出最终发布前的回收和投影。实际执行中，Engine 在批次边界[分批发布](#按批次执行分析)，供调用方观察进度，并在中断时返回最近一次成功的结果。
一次批内求解可以只补充调度证据。后续分析从 Semantic Graph 读取这些证据，无需查询已发布的 Symbol Graph。

## 围绕 Semantic Graph 协作

**Semantic Graph 是 Engine 下各组件共享分析进度和语义事实的地方。**
设计组件边界时，先明确谁写入事实、谁读取事实，以及新证据何时改变结论。内存占用用于检验表示方式和生命周期是否合理。

[IR](ir/README.md#共享分析进展) 定义有哪些节点、边和属性，以及哪些证据缺口会影响它们的完成度。
Frontend、Compiler 和 Scheduler 围绕同一张 Semantic Graph 读取、贡献和检查分析进展。

| 组件 | 围绕图做什么 |
|---|---|
| Frontend | 提取新文档的源码事实，提供语言特有的 Pass 和 Resolver |
| Compiler | 统一编排 Pass，按证据增删或更新节点、边及其属性，依据 IR 规则检查缺口 |
| Scheduler | 读取与 Goal 有关的缺口，结合候选文档选择下一批路径 |
| [Collector](collector.md) | 在文档求解完成和图发布前，按剩余读者回收数据 |
| Engine | 接纳文档，决定何时求解和发布，管理各批次的资源与生命周期 |
| Backend | 将求解结果投影为 Symbol Graph 及其衍生图 |

```mermaid
flowchart TB
    API[Analysis API] -->|目标、范围与级别| Engine
    Engine -->|调度请求| Scheduler
    Scheduler -->|选择| Next[/下一批文档路径/]
    Next -->|按快照读取| Engine
    Engine -->|文档| Frontend
    Engine -->|运行 Pipeline| Compiler
    Frontend -->|写入源码事实| SG[Semantic Graph]
    Compiler <-->|读取事实并补全关系| SG
    SG -->|静态导入缺口| Scheduler
    Compiler -->|单文档到达定义完成| Collector
    Engine -->|发布前| Collector
    Collector <-->|检查与回收| SG
    SG --> Backend --> Symbol[Symbol Graph]
```

**缺口驱动的文档调度**从一批已知文档出发。Engine 组织读取、编译和发布，Backend 从 Symbol Graph 进一步聚合文档和目录依赖。
当前由静态导入缺口调整候选顺序。是否继续读取由请求目标、候选范围和预算共同决定。
例如 Scheduler 根据缺口安排补料，候选队列留在 Scheduler 内部。文档经过 Frontend 提取和 Compiler 求解后，
新的事实才能改变[元素的语义完整性](ir/README.md#语义完整性)。

例如，调用分类把词法绑定关联到调用位置，分派为该位置补充目标和证据，依赖发现再把它们交给使用记录。
后续 Pass 直接读取使用记录，原来的[调用工作表](ir/README.md#事实的生命周期)就可以释放。

**一项事实是否进入 [Semantic Graph](ir/README.md)，取决于内部分析需求和外部消费需求。**
满足其中一项就有保留的理由。先确定谁需要这项事实，再决定用节点、边还是属性表达。

| 需求 | 判断 | 表示方式与例子 |
|---|---|---|
| 内部分析 | 其他组件或后续 Pass 是否需要这项事实继续判断？ | 仅供求解的节点或关系使用内部 kind。例如 `call_target_use` 标记被调用者，供后续调用解析使用 |
| 外部消费 | 调用方是否需要通过 Backend 查询、导航或聚合这项事实？ | 独立实体和关系用公开的 [NodeKind 或 RelationKind](backend/kinds.md#nodekind-与-relationkind) 表达。例如 `calls` 边支持查找调用者 |

同一项事实可以同时服务于分析和发布。例如类与构造器之间的 `contains` 边既能用于查找构造器，也能对外说明归属。
组件私有的临时数据随任务结束释放。例如 TypeScript 的[写入索引](frontend/typescript.md#联合类型的条件收窄)只服务于当前 checker 的查询。

需要独立身份的对象用节点表示，需要沿端点查找的关系用边表示。例如，Go 和 TypeScript 的 `type A = B`
都声明了可以单独导航的 `TypeAlias` 节点。函数 `f` 用 `A` 标注参数时，可以沿 [`f ─uses_type→ A ─aliases→ B`](compiler/analysis.md#直接类型别名)
找到原始声明，也保留了函数签名里实际写下的名字。TypeScript 的 `type Choice = B | C` 同样有独立节点，
但两条 `uses_type` 边只说明类型表达式引用了哪些声明，不能据此认定 `Choice` 与其中任一类型等价。

从 Engine 看，**加入 Document 的语义效果可以归纳为对节点、边及其属性的增删改查（CRUD）**。
例如，加入声明文件后，Compiler 可以新增类型节点和 `aliases` 边。解析 `o.Save()` 时，
它沿 `aliases` 和 `contains` 查询方法声明，再为调用边记录来源位置、置信度和推导依据。
后续证据可以改变这些属性，也可以让一条不再成立的边退出本轮结果。
例如两个模块通过 `export *` 导出同名类型，[第二份声明加入后](../internal/engine/type_aliases_test.go)，
原本唯一的 `aliases` 边撤回，`uses_type` 保留两个候选。

这里描述的是两次分析结果之间可观察的变化。单轮求解仍可追加事实，跨批可以重新计算受影响的结果，
已经发布的图保持只读。
[图遍历接口](../pkg/graph/graph.go)只约定身份与邻接关系。属性由具体的 IR 类型声明，较大的可选数据按需引用。
这样，只有需要该事实的节点或边才承担存储成本。

图的规模取决于哪些事实需要独立寻址和遍历。函数内的临时变量通常只参与局部求解。
例如 `const f = importedRun; f()` 中，数据流分析把调用关联到跨文件声明，局部变量 `f` 无需单独建图节点。
同样，分析中使用的候选集、工作队列和临时索引也无需逐项转成节点或边。

Frontend 从文档提取声明、导入和使用位置。文档通过接纳检查后，Engine 调用
[`Graph.AddDocument`](../internal/ir/graph.go)，在 [Semantic Graph](ir/README.md) 中登记 Document、关联的 Facts 和祖先 Directory。
此时依赖发现就可以读取导入位置和[项目配置](frontend/README.md#manifest-格式)。
Compiler 的 `declarations` Pass 只为新文档登记[声明和单文件结构关系](ir/README.md#声明与符号身份)。
例如类和类体内的方法一起进入图，后续批次可以直接查询该类的成员和构造器。
文档的组织根和顶层成员同样跨批保留。即使没有普通声明，`go.mod` 也可以贡献 Module，空的 `__init__.py` 也可以贡献 Package。
导入导出项及其源码归属也随声明登记。目标可能随补料变化，`prepare imports` Pass 为本轮求解准备独立的语句级解析记录。

例如接纳 `src/lib/run.go` 后，图中就有 `src/lib`、`src` 和根目录 `.`。
Scheduler 可以在候选清单里看到同目录的 `other.go`，Frontend 只能从图中查询已经接纳的文档。
[物理归属](ir/README.md#物理归属)说明文档在哪里。目录存在本身无法说明同目录的文件是否已读齐，
也不会触发补料。是否继续读取取决于分析目标和当前的语义缺口。

例如，`app.ts` 从 `./lib` 导入 `run` 并调用它。只读到 `app.ts` 时，调用位置已知，目标仍待确定。
Scheduler 从本轮 Semantic Graph 查询缺少目标的 `ImportID`，提高 `lib.ts` 的优先级。补入 `lib.ts` 后，Compiler 可以沿导出和导入绑定确定调用目标。
Backend 读取本轮结果，发布有证据的调用边。Scheduler 保留候选队列，Compiler 保留求解工作表，
Frontend 可以临时建立[包索引](frontend/go.md#声明与组织)。这些私有结构随任务结束释放。恢复检查点时，Compiler 直接从已有的 `contains` 边重建构造器索引。

逐步补充文档是当前的调度方式。**跨批增量求解的目标是只重新检查受新证据影响的结论。**
新声明也可能让原本唯一的目标变得有歧义。每批复用单文件事实和声明，在已接纳的文档集合上
验证模块匹配、导出绑定和到达定义的输入，重新绑定名称，成功后再发布新结果。

## 会话与单次分析

[Session](../internal/engine/session.go) 在一次快照上复用路径索引、组件解析上下文和有界提取缓存。
[分析请求](analysis.md#同一快照上的多次请求)确定这一轮允许读取的材料和分析深度。
每轮单独创建 Batch，沿用相同的提取、编译和发布流程。上一轮绑定和已发布图都不参与下一轮求解。
Session 串行处理请求。等待期间可以取消自己的请求，Release 等待正在进行的分析结束并放开引用。调用方仍可使用已经取得的图。

[Batch](../internal/engine/batch.go) 持有同一快照已接纳的材料。显式提交给 `Analyze` 的文档组成一批，提取完即可求解。
Session 由调度器逐批扩充工作集。两种入口和可继续补料的 Batch 都通过 [Batch.evaluate](../internal/engine/compilation.go)
在当前材料上编译并生成一份候选图。成功后，Batch 可以替换 Result，Session 可以提交调度进度并通知调用方。
取消或失败时，调用方仍能使用上一次已发布的图。空输入直接返回初始图。

## 按批次执行分析

[Session.Analyze 和 Session.Stream](analysis.md#分批发布) 先将[请求范围](../internal/engine/request.go)与快照目录和组件归属相交。
`analysis.ComponentRoot` 按声明顺序展开为[组件入口文档](analysis.md#组件入口)。`analysis.DocumentRoot` 指定一份文档，`analysis.SymbolRoot` 在文档内定位声明。
Engine 校验起点并把路径交给 [Scheduler](scheduler.md#按分析请求调度文档)。入口文档提取后，Compiler 用声明名的字节位置定位唯一的可调用声明。
`Callers` 和 `Callees` 共用这份声明的 `ir.Ref`。前者从声明节点读取名称来搜索候选，后者按声明追踪导入和调用缺口。
Backend 发布时将该引用映射为本次图的 `SubjectID`。若筛选策略排除了目标声明，本批发布失败。

[Evaluator](../internal/engine/evaluator.go) 按[批次计划](../internal/engine/batch_plan.go)决定本批还能读取多少份文档，
[Scheduler](scheduler.md) 通过 `Next(limit)` 返回这次选择的路径。一次编译可以包含多轮选择。

例如 `main.ts` 导入 `api.ts`，后者又从 `store.ts` 转导出。
首批读取 `main.ts`。若第二批还能读两份文档，Engine 可以先取得 `api.ts`，从它的导入发现 `store.ts`，
再调用一次 `Next(1)` 取得它。第二批只新增两份文档，`frontend.Prepare` 和 Compiler 能看到全部三份。

如果 `api.ts` 还从 `audit.ts` 转导出另一个符号，具名导入可以在探索时直接跳过这条无关路径。
若 `run()` 通过命名空间调用 `api.save()`，两个候选仍然竞争最后一个名额。Engine 可以在读完 `api.ts` 后先求解当前工作集。
Scheduler 从 Semantic Graph 读到调用目标经由 `api.ts` 指向 `store.ts` 的[导入缺口](scheduler.md#按声明查找直接调用)，
下一次 `Next(1)` 就能优先选中 `store.ts`。这次求解跳过 Backend，调用方仍只看到覆盖一份和三份文档的两次发布。
只有 `Callees` 请求在批内还有读取名额、不同导入的候选争用剩余文档预算时，Engine 才考虑这次额外求解。

每批的[编译过程](../internal/engine/compilation.go)由共享 [Pipeline](compiler/pipeline.md) 编排各个 Pass。
在当前工作集内，Compiler 仍可[调用 Frontend 的语言能力](#为什么-frontend-在编译期间仍要参与分析)。
若需要另一份文档，Engine 通过后续选择补充材料，下一轮编译再检验先前的结论。

批次容量随上批新增文档数增长，受剩余预算限制。全范围请求按[预计重复求解的文档数](resource.md#文档顺序与资源开销)选择增长倍率。
每次求解后，`Schedule.Observe` 可以读取当前缺口。准备发布时，[Collector](collector.md) 先回收本轮求解结果中不再使用的数据。
只有发布和起点校验都成功后，Engine 才通过 `Schedule.Commit` 确认本批路径。
空范围也发布一次。`Callers` 在反向搜索结束前可能继续发现候选，单次选择为空不足以报告完成。

每批都在已有材料上重新绑定名称和解析调用。输入未变时，Compiler 可以按导入位置
[复用模块匹配](resource.md#跨批次复用模块匹配)，按导出名[复用导出绑定](resource.md#跨批次复用导出绑定)，按文档复用[到达定义](resource.md#跨批次复用到达定义)。
多个导入项还能按导出和置信度[共享导入目标](resource.md#跨批次复用导入绑定)。
例如先读取调用方、后读取被调用方时，第一次发布的图可保留缺失目标的诊断，下一次发布的图可以补上调用边并消除该诊断。
每批独立生成 Symbol、Document 和 Directory 三层图，调用方已取得的图保持不变。

## 分析深度与资源

`Request.Goal` 定义[探索的完成条件](analysis.md#选择分析目标)。`Options.Level` 设定默认分析深度，单次请求可用 `Request.Level` 覆盖。
`Options.Resources` 设置提取并发、分析工作量和发布容量。[提取队列](../internal/engine/batch_queue.go)复用 pond 实现有界并发。
ResourcePolicy.Resolve() 返回填入有限默认值后的独立副本，便于调用方将实际用量与上限一起展示。
并发只控制文档提取，默认取 GOMAXPROCS 和 4 的较小值。材料上限和查询限制分别作用于输入和查询阶段。
预算不足时返回包含阶段、资源名、用量和上限的 BuildBudgetError，Engine 不会调低 Level 或截断后发布。
各项计量口径见[构建预算](analysis.md#构建预算)。如何安排中间数据的生成、释放和重算，见[构图的资源管理](resource.md)。

## 为什么 Frontend 在编译期间仍要参与分析

早期，CodeGraph 用 gotreesitter 解析源码，用 Canopy 提取声明、签名和调用等事实，再由共享 Pipeline 分析。
后来，Frontend 接入各语言的 SDK，将符号表、类型检查器等提供的事实也写入共享 IR。

现在，[Frontend](frontend/README.md) 通过 [IR](ir/README.md) 交付已知事实，通过 [Extension](extension/README.md) 参与本轮分析。
以 [`item.save()`](compiler/README.md#追踪一次方法调用) 为例，单文件提取时就知道接收者和成员名的位置。
要确定 `save` 指向哪份声明，还要先绑定跨文件导入，再确定 `item` 的来源。
Compiler 可以在这些输入就绪后，按需调用 Frontend 提供的成员查询，由 SDK 核对声明。
在这个例子中，确认调用目标后，Symbol Graph 中就有了从 `run` 到 `Session.save` 的 `calls` 边。
这条边也是 `app.ts` 依赖 `model.ts` 的依据之一。

各语言可以有自己的类型判断规则，类型关系的表示、传播和求解尽量共享。
语言适配器可以选择参与哪些 Pass，安排阶段内的局部顺序。例如 Python 在分析模块导出前就需要到达定义，
而 TypeScript 可以在成员推导时按需提前计算，剩余部分留到调用准备阶段。
[Compiler](compiler/pipeline.md#各语言如何使用同一条-pipeline) 负责组装完整流程，统一控制分析级别、跨单元同步和阶段校验。
语言相关的证据在检查点前写入 IR，恢复分析和发布图时无需再次启动语言 SDK。

## 在哪里停止

| 入口 | 本次完成的工作 | 下次还能做什么 |
|---|---|---|
| `Extract` | 取得单份文档的事实 | 复用提取结果，结合其他材料重新分析 |
| `WriteSemanticCheckpoint` | 完成语言扩展、调用操作数与依赖输入的准备 | `ResumeSemanticIR` 只运行检查点后的通用分析 |
| `Compile` | 完成语义分析并保留只读视图 | `SemanticIR.Publish` 可按不同发布策略生成图 |
| `Analyze` | 直接从本轮视图生成图和索引 | Batch 可补充材料，启动新一轮分析 |

[单文件提取](frontend/README.md)可以由 Batch 提前或并发执行。
`frontend.Prepare` 在已有 Document 节点的图上配置本轮上下文，将这张图和[语言扩展](extension/README.md)
通过 `extension.Input` 交给 `pipeline.Config.Begin`。`pipeline.Finish` 只需要工作图和预算。普通构建直接借用结果，
需要跨进程或反复发布时才保留[独立视图](ir/README.md#跨进程复用)。

## 输出和失败

增量发布时，每批只交付已完成求解的图，并记录已覆盖的范围。后续批次因取消或预算耗尽而中断时，
保留同一请求最近一次成功发布的图，报告未覆盖范围和中断原因。补料可能修正已有关系，先前发布的图保持只读。
请求是否覆盖完整与某个调用能否静态解析是两个问题。覆盖完整的图仍可包含[分析备注](analysis.md#分析备注)。

当前只提供[图后端](backend/README.md)。图后端先选择实体，再生成关系与证据。
文件和目录依赖由同一份语义结果聚合。选用 O1 或 O2 会改变分析工作量，发布策略只改变可见结果。
若缺少必要材料，补入文档后要重新核对依赖这些材料的绑定。只调整显示范围时可以复用已编译的 IR。

取消、超出预算或扩展返回错误时终止本轮，Batch 保留前一次成功发布的图。
单个位置证据不足时按[报告契约](analysis.md#分析备注)记录局部缺口，其他位置继续分析。
[生命周期测试](../internal/engine/semantic_checkpoint_test.go)检查 O0、恢复和重复发布不会调用成员查询。
