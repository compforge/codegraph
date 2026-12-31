# Engine · 分析请求与分批发布

CodeGraph 的目标是构建有源码依据的 **Symbol Graph**，并将符号依赖聚合到 [Document Graph 和 Directory Graph](backend/graph.md)。
当前主要采用编译器的方式理解源码。通过名称绑定、类型推导和调用解析，确定图中的符号及其关系。

调用方通过[根包](../analysis.go)提交同一快照的 Document 和 Component。
[Engine](../internal/engine) 管理请求、材料和发布时机。[Scheduler](../internal/scheduler) 决定下一步读取哪些文档。
[Pipeline](compiler/pipeline.md) 决定这次编译运行哪些 Pass 及其先后顺序。

```text
Document → Frontend → ir.Facts
                          ↓
              Engine 准备快照和编译单元
                          ↓
             Compiler 运行共享 Pipeline
                │                 ↕ 本轮 Extension
                │            Frontend 的语言规则和 SDK
                ↓
            ir.Result → ir.EmitIndex → Backend → Symbol → Document → Directory
```

## 围绕 Semantic Graph 协作

**Semantic Graph 是 Engine 下各组件共享分析进度和语义事实的地方。**
设计组件边界时，先明确谁写入事实、谁读取事实，以及新证据何时改变结论。内存占用用于检验表示方式和生命周期是否合理。

Frontend 提供语义事实和语言能力，Compiler 编排 Pass，
每个 Pass 从图中读取当前动作所需的事实，增删或更新节点、边及其属性。Scheduler 根据分析目标和已知证据选择后续文档，
Backend 从求解结果生成 Symbol Graph 及其衍生图。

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

每加入一份 Document，Frontend 提取声明、导入和使用位置。
Compiler 的 Pass 读取已知事实，找出仍缺少证据的绑定或调用，把能够证明的目标、依据和仍待解决的缺口写回
[Semantic Graph](ir/README.md)。

例如，`app.ts` 从 `./lib` 导入 `run` 并调用它。只读到 `app.ts` 时，调用位置已知，目标仍待确定。
Scheduler 从本轮 Semantic Graph 查询缺少目标的导入位置，提高 `lib.ts` 的优先级。补入 `lib.ts` 后，Compiler 可以沿导出和导入绑定确定调用目标。
Backend 读取本轮结果，发布有证据的调用边。Scheduler 保留候选队列，Compiler 保留求解工作表，
Frontend 可以临时建立[包索引](frontend/go.md#声明与组织)。这些私有结构随任务结束释放。恢复检查点时，Compiler 直接从已有的 `contains` 边重建构造器索引。

逐步补充文档是当前的调度方式。**跨批增量求解的目标是只重新检查受新证据影响的结论。**
新声明也可能让原本唯一的目标变得有歧义。每批复用单文件事实，在已接纳的文档集合上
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

## 按分析请求调度文档

**设计目标是以尽可能低的 CPU 和内存开销，取得满足本次请求所需的符号关系。**
Full Analysis 是要求覆盖范围内全部目标的一种请求。局部请求只要已有充分证据回答问题，就可以提前停止。

| 维度 | 决定什么 |
|---|---|
| Scope | 可以从仓库快照的哪些组件、目录和文档中取证 |
| Roots | 从哪些组件入口、文档或哪个声明开始分析 |
| Goal | 何时完成根文档、全范围、依赖、被调用者或调用者分析 |
| Level | 在 O0、O1 或 O2 下需要求解哪些语义事实 |
| Scheduling | 下一批读哪些文档，何时已有足够证据结束请求 |

[Analysis API](../pkg/analysis) 定义请求与覆盖报告，独立于 Compiler 的语义分析实现。
[Session.Analyze 和 Session.Stream](analysis.md#分批发布) 先将[请求范围](../internal/engine/request.go)与快照目录和组件归属相交。
`analysis.ComponentRoot` 在根列表中按顺序展开为[组件入口文档](analysis.md#组件入口)。`analysis.DocumentRoot` 指定一份文档，`analysis.SymbolRoot` 在文档内定位声明。
Engine 保留声明位置，校验所有起点并将文档路径交给 [Scheduler](../internal/scheduler/schedule.go)。同一份入口列表用于局部探索和全量调度，语言前端无需预先读取源码。
[Schedule](../internal/scheduler/schedule.go) 根据[分析目标](analysis.md#选择分析目标)选择下一个动作。
`analysis.All` 先处理显式文档根，再覆盖范围内的其余文档，按路径排序，无需建立依赖候选索引。
[Evaluator](../internal/engine/evaluator.go) 逐批读取文档，每次将新事实加入本次请求的工作集。
队列按上批新增文档数逐批扩大容量，并受剩余预算限制。全范围请求按[预计重复求解的文档数](resource.md#文档顺序与资源开销)选择增长倍率。
空范围也发布一次。只有已知候选全部发布且反向搜索结束，才能报告完成。
Engine 读取和提取材料，在累计工作集上运行 Compiler，最后交给 Backend 发布。调度器只消费路径、候选证据和编译反馈。

每批都在已有材料上重新绑定名称和解析调用。输入未变时，Compiler 可以按导入位置
[复用模块匹配](resource.md#跨批次复用模块匹配)，按导出名[复用导出绑定](resource.md#跨批次复用导出绑定)，按文档复用[到达定义](resource.md#跨批次复用到达定义)。
多个导入项还能按导出和置信度[共享导入目标](resource.md#跨批次复用导入绑定)。
例如先读取调用方、后读取被调用方时，第一次发布的图可保留缺失目标的诊断，下一次发布的图可以补上调用边并消除该诊断。
每批独立生成 Symbol、Document 和 Directory 三层图，调用方已取得的图保持不变。

### 根据导入事实调度

例如入口同时导入 `./a` 和 `./z`。快照有 `a.js`、`a.ts`、`z.ts`，其中 `a.js` 已作为显式根参与编译。
如果 Compiler 已绑定 `./a`，只对 `./z` 报告缺口，下一批应优先读取 `z.ts`。`a.ts` 仍留在候选中。
在没有绑定反馈的 O0 下，两个候选可以按路径打破平局。

启用[按静态导入补充文档](analysis.md#按静态导入补充文档)后，[Scheduler](../internal/scheduler) 为一次请求维护队列。
显式根始终按调用方给出的顺序先读。调度过程借鉴 Kubernetes 的
[Filter 和 Score](https://kubernetes.io/docs/concepts/scheduling-eviction/scheduling-framework/)，
把读取资格和优先级分开。

[Evaluator](../internal/engine/evaluator.go) 通过 `Schedule.Wave` 从[候选队列](../internal/scheduler/queue.go) 取得下一组路径，读取材料并提取事实。
[候选发现](../internal/engine/discovery.go)把 Frontend 提出的路径、导入位置、清单标记和组件归属转换为 `scheduler.Proposal`。
Semantic Graph 记录各阶段已确认的语义事实和仍然缺失的证据。Engine 根据消费者的任务交付所需的那部分状态。
例如 [模块解析](../internal/ir/resolution.go) 区分已解析的目标、外部依赖、动态路径和当前材料中缺少目标的静态导入。
命中 Gitlink 时已到达仓库边界。模块存在但某个导出名无法绑定，属于单独的名称绑定问题。

Compiler 更新导入项共享的[模块解析状态](ir/README.md#导入完整性)，并单独记录每个导入名的绑定结果。
一次导入只产生一份模块级判断。Scheduler 和 Backend 按各自的任务读取它。

- [Backend](../internal/backend/emission/diagnostics.go) 将模块缺口、名称绑定失败和动态边界转换成诊断和分析备注。
- [Scheduler](../internal/scheduler/score.go) 通过 [`Result.MissingModules()`](../internal/ir/resolution.go) 读取缺少静态模块目标的文档路径和字节偏移。一次导入可以对应多个候选文档，每个候选从该位置获得一票模块缺口权重。对 `Callees` 请求，若该位置也对应目标声明的[直接调用缺口](#按声明查找直接调用)，再加一票。

发布成功且起点校验通过后，[Evaluator](../internal/engine/evaluator.go) 才把查询交给 `Schedule.Commit`。
Scheduler 在提交时按导入位置索引待选文档，记录普通模块缺口的加票数。
`Callees` 还保留本轮关联目标缺口的导入位置，供同一批后续发现的候选计票。
例如[这个 Go 包](../tests/cases/testdata/go/calls/package-callees/)要读完 `go.mod` 才能列出 `store` 下的文档。
此时可以直接用上一轮的导入位置为候选加票，无需保留编译图或额外编译。
下一次成功提交时重新计票，已解决的缺口不再加票。编译、发布或起点校验失败时，上一批的调度进度保持不变。

| 阶段 | 依据与动作 |
|---|---|
| 发现候选 | [Frontend](../internal/frontend/dependencies.go) 从新增 IR 的静态导入和语言前置条件提出候选。通过[模块查找](../internal/ir/resolution.go)判断路径是否存在，实际绑定只看已接纳的材料 |
| Filter | 路径必须在快照和请求范围内，已选路径不再入队。同一路径的新证据可以改变它的优先级 |
| 等待清单 | 解析依赖尚未读取的清单时，先排入清单并登记等待它的导入方。清单处理完毕后重新检查，即使清单被拒绝也能结束等待。项目级映射变化还会触发对应语言的导入方重新查找 |
| Score | 优先处理清单。对源码候选按不同导入位置计分，本轮编译仍未绑定的位置额外加分。同分时优先同一组件，最后按路径排序 |
| 选择 | 在批次剩余额度内取出下一组路径。批次内新一轮读取使用刚提取的事实，发布后再结合最新的 Compiler 反馈重排未选路径 |

导入位置由导入方路径和源码起始偏移标识。重复检查同一位置不会累加分数。
Go 同一包的源码按目录一次展开，避免每个导入方都重新枚举整个包。
评分只影响顺序，低分不会让请求提前完成。调度器不推断绑定，也不持有编译图或语言 SDK 对象。

选定路径后即可释放它的评分依据，发布成功才从队列移除整批路径。失败时保留最近一次发布和所有尚未发布的已知路径。
具体取舍见[文档顺序与资源开销](resource.md#文档顺序与资源开销)。

### 按声明查找直接调用

[`analysis.Callees`](analysis.md#按声明查找直接调用) 将读取范围收窄到目标声明需要的材料。
例如 `factory().save()` 的接收者类型可能来自另一个文件里定义的工厂函数。
即使本地只出现一次方法调用，也需要保留工厂的导入及其重导出路径。

1. 在入口文件提取完成后，[Compiler](../internal/compiler/pipeline/callees.go) 通过声明名的位置确定目标。
   [模块分析](../internal/compiler/analysis/module/import_demand.go) 将嵌套声明和本地绑定联系起来。双向追踪可以保留调用方传入的回调。
   模块级表达式和顶层非函数声明也提供初始化与类型证据。
2. 对每个导入项按词法作用域查找实际绑定。只有所有绑定都有使用证据，且使用位置都在无关声明中，才跳过这条导入。
   保留副作用导入、通配导入、重导出和缺少使用证据的绑定。缺少词法表、提取有缺口或局部绑定有歧义时，沿用完整的静态导入探索。
   目前 Go 使用这一保守路径，包名需要结合被导入包的声明才能确认。
3. [`ir.ImportDemand`](../internal/ir/module_items.go) 按原始导入序号传给 Frontend，限定本轮提出的候选。
   原始 Facts、调用方的导入映射和后续绑定流程保持不变。Scheduler 仅对已入队的候选调整顺序。
4. 依赖文件仍沿全部静态导入展开。若导入链回到入口，另一个导出也可能被使用，Engine 复用入口事实再检查一次全部导入。
   同一 Session 的不同目标各自计算需求，缓存只保存完整的单文件事实。

每批编译后，[MissingCalleeImports](../internal/ir/callee_imports.go) 检查目标声明自身的 `calls` 使用位置。
当调用存在 `missing_target`，且关联的导入仍有 `missing_module` 时，Engine 将导入语句的位置交给 Scheduler。
`save()` 可以通过 `Use.Direct` 找到直接导入项。`store.save()` 可以通过 [`Use.Qualifier`](ir/README.md#共享分析进展) 找到限定符绑定的包或命名空间。
局部同名变量、普通导入对象的方法和计算得到的接收者都不能提供这份限定符证据。
同一条语句引入多个名称或被多次调用，都只增加一票。已解析的调用、动态调用、外部依赖和只有导出名缺失的导入不会获得这一票。
缺少这两种导入证据时，沿用普通导入评分。

入口模块已加载时，调用仍可能依赖下游的转导出。以[转导出案例](../tests/cases/testdata/typescript/calls/reexport-callees/)为例，
`api.ts` 从 `audit.ts` 导出 `log`，从 `store.ts` 导出 `persist as save`。

- 具名调用 `save()` 从导入项沿 `aliases` 到达 `api.ts` 的导出项 `save`。
- 命名空间调用 `api.save()` 先沿 `aliases` 找到模块，再按公开名 `save` 选择唯一的 `exports` 目标。
- 两条路径都把 `api.ts` 中转导出 `save` 的语句位置交给 Scheduler。若它还经由其他别名转发，查询沿已证明的关系继续查找，
  直到第一处 `missing_module`。即使 `audit.ts` 按路径排在前面，剩余一个文档名额时也能先读 `store.ts`。

局部转导出可以继续指向本文件的导入项。遇到环、多个不同目标、仅类型导出或仅有推测的关系时停止追踪。
无法证明成员名的通配导出沿用普通评分。加票只影响候选顺序，`calls` 边仍由 Compiler 解析目标后生成。

例如[导入别名案例](../tests/cases/testdata/typescript/calls/callee-imports/)中，查询 `create` 时，`storage.ts` 和 `init.ts` 都能补齐静态模块。
只有 `storage.ts` 还关联 `store()` 的目标缺口。若预算只够再读一个文档，[部分结果](../internal/engine/callees_test.go)便能包含调用边，
`init.ts` 仍在 `Pending` 中。显式根与清单的优先级保持不变。

### 反向查找调用者

[`analysis.Callers`](analysis.md#按声明查找调用者) 的入口声明无法列出自己的调用者。冷查询交替扫描和求解，尽早发布已确认的调用边。

1. [Engine](../internal/engine/callers.go) 按快照、组件、目录、文档范围和目标语言列出候选路径。发布声明文件后先读齐配置，再由[调度器](../internal/scheduler/queue.go)排列源码。
   组件按根路径排序，组件内按声明顺序优先扫描入口，其余源码按路径排序。只有已通过范围和语言过滤的文件可以参与排序。
   没有调用证据的入口不会因排序被加入图。扫描暂停时保留下一条路径的位置，求解期间仍可按正向依赖补充文档。
2. [Frontend](../internal/frontend/references.go) 记录名称出现在哪些文件、哪些文件导入了某个模块。
   每次查询从目标声明出发，沿反向导入追踪调用候选。新导入一旦接通先前扫描过的模块，就沿已有边继续追踪，直到没有新模块可达。
   Go 按目录关联同包文件和各个导入方。JavaScript、TypeScript 和 Python 复用正向导入解析。
3. [Scheduler](../internal/scheduler/schedule.go) 在首次发布后发现第一个新增候选时让出扫描，之后按批次容量积累候选，扫完时处理剩余队列。
   显式根和清单优先。反向依赖为[排序](../internal/scheduler/score.go)提供额外依据。同名或导入关系只能选出候选，调用证据来自 Compiler 确认并发布的 `Calls` 入边。

会话只保留最近一个完整索引，键为该快照中可见的兼容路径集合。路径增减会改变模块遮蔽，不能直接截取较大范围的解析结果。
命中索引时可从新目标直接遍历已有记录。扫描中断时，报告用 `Unindexed` 列出未覆盖的路径，保留最近发布的图，丢弃未完成的索引。
索引只持有名称和路径，单文件事实按[后续求解需要](resource.md#文档顺序与资源开销)保留。

## 分析深度与资源

调用方用 `Options.Level` 选择分析目标，用 `Options.Resources` 设置提取并发、分析工作量和发布容量。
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

[单文件提取](frontend/README.md)可以由 Batch 提前或并发执行。Engine 接手这些事实，调用
`frontend.Prepare` 配置本轮上下文和[扩展](extension/README.md)，再将 `extension.Input` 交给
`pipeline.Config.Begin`。`pipeline.Finish` 只需要工作图和预算。普通构建直接借用结果，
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
