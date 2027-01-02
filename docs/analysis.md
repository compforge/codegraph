# 分析模型、请求与结果

查找 `save` 的调用者时，调用方知道声明的位置，却未必知道哪些文件会调用它。
CodeGraph 从指定的快照中选择文档，随证据增加逐批发布只读图。每次发布都能从
[目录、文档和符号](backend/graph.md)三个层次查询同一批依赖。

- 已经选好文档时，用 `codegraph.Analyze` 编译这批材料，查看图和 `GraphReport`。
- 希望按目标发现文档时，用 [`Session.Analyze`](#同一快照上的多次请求) 提交请求，或用 [`Session.Stream`](#分批发布) 观察每批结果。
  返回的 `Report` 在 `GraphReport` 基础上给出请求进度和[目标覆盖范围](#目标覆盖范围)。

## 选择分析目标

调用方用 `Snapshot` 登记同一版本的文档路径和组件。每次请求用 `Scope` 限定可读范围，用 `Roots` 指定起点。
**`Goal` 决定何时完成探索，[`Level`](#选择分析级别) 决定在选中的材料上推导哪些事实。**

例如在同一个组件内，从 `main.go` 跟随静态依赖可能漏掉独立工具、测试和其他入口。需要覆盖这些文件时可保留同一个起点，将目标改为 `analysis.All`。

| Goal | Roots | 完成条件 |
|---|---|---|
| `analysis.RootsOnly`（默认） | 至少一个文档根或组件根 | 已处理所有根展开的文档 |
| `analysis.All` | 可省略，可指定优先文档根或组件根 | 已处理范围内的全部文档 |
| `analysis.Dependencies` | 至少一个文档根或组件根 | 范围内没有待处理的静态依赖 |
| `analysis.Callees` | 一个符号，可追加文档根或组件根 | 已处理目标声明所需的静态依赖 |
| `analysis.Callers` | 一个符号，可追加文档根或组件根 | 已完成范围内的反向搜索并处理候选 |

`analysis.Request{Goal: analysis.All}` 覆盖会话允许的整个仓库快照。限定一个或多个组件只需设置 `Scope.Components`。
有优先文档时先按指定顺序处理，剩余文档按快照相对路径排序。中断时 `Pending` 包含还没发布的文档。

### 选择分析级别

查询调用关系需要名称绑定。即使 `All` 读完范围内的所有文档，O0 也只提供结构。
O2 可以在一份文档里分析局部读写，范围外的文件仍不会参与绑定。

`analysis.Request.Validate()` 可以在不读取快照的情况下检查级别和目标组合。
Session 会用 `Options.Level` 补齐请求中省略的级别，两处均省略时采用 `analysis.O2`。继承 `analysis.O0` 的调用查询会在读取源码前失败，
显式指定 `analysis.O1` 或 `analysis.O2` 只影响当前请求。发布后可通过 `report.Analysis.Level` 查看实际级别。

按消费方所需的事实选择分析级别。三个级别都会发布三层图，各层可查询的事实取决于本轮分析。

| 消费目标 | 建议起点 | 需要的事实 |
|---|---|---|
| 展示文件大纲 | `O0` | 声明、归属和嵌套 |
| [从改动文件查找候选测试](backend/query.md#从改动文件查找候选测试) | `O1` | Document 之间的有向 `depends_on`，包括导入和跨文件符号依赖 |
| 导航到文件内的读写和调用位置 | `O2` | 完整的局部关系和源码使用节点 |

例如优先分析跨文件依赖时，可使用下列配置。

```go
graph, report, err := codegraph.Analyze(ctx, snapshot, documents, codegraph.Options{
    Level: analysis.O1,
})
```

`O1` 会省略一部分局部读写和导航节点，仍会推导跨文件调用所依赖的局部接收者和函数值。
[Admission](admission.md) 还可以排除部分输入或只发布部分声明。端点被过滤时，对应的跨文件关系也可能随之消失。

三个级别共享提取过程。比较计划时可向不同 Batch 提交同一份 Facts，再核对 `Uses`、`FlowSteps`、`TypeSteps` 和目标关系的证据。
详见[分析目标与执行计划](compiler/pipeline.md#分析目标与执行计划)。

## Demand 与 Gap

**Demand 描述当前目标需要的证据，Gap 描述当前分析级别下仍缺少的证据。**
例如，Compiler 可以在求解前根据目标声明用到的导入名提出需求，Frontend 据此查找候选文档。
求解后，如果某条静态导入仍缺少模块目标，[调度器](scheduler.md#根据导入事实调度)可以优先选择能补齐它的候选文档。

以[查找 `save` 的调用者](../tests/cases/testdata/typescript/calls/returned-callback/)为例，下面摘录了两条调用路径上的函数，省略了导入语句。

```ts
// direct.ts
export function direct() { save(); audit(); }

// provider.ts
export function get() { return save; }
// app.ts
export function run() { invoke(get()); }
// helper.ts
export function invoke(fn: () => void) { fn(); }
```

- `direct.ts` 直接调用导入的 `save`，确认这条边无需解析 `audit()`。
- `get` 把 `save` 作为返回值交给 `run`。只追踪导出名会漏掉 `fn()`，因此要沿 `app.ts` 的导入补入定义 `invoke` 的 `helper.ts`。

冷查询会扫描 `audit.ts` 和 `helper.ts`，其中只有 `helper.ts` 需要参与求解。
即使 `app.ts` 已经参与过求解，后来才发现的回调路径也能扩大它的需求，让 Engine 用已有事实重新检查导入。
Compiler 按文档[合并需求](ir/README.md#导入完整性)，保留各路径需要的导出名或更大的依赖范围。
下次换一个声明查询时，即使复用了[反向索引](scheduler.md#反向查找调用者)，也要重新计算需求。

缺口能否通过补充文档解决，取决于缺少的证据。缺少模块时可以继续查找源码。
模块已找到却缺少导出名时，要检查名称绑定。主动延后的 `./audit` 也会留有记录，但不会按缺失模块提高调度优先级。

### 如何解读查询结果

| 问题 | 查看什么 | 上例的结果 |
|---|---|---|
| 请求完成了吗 | 最终 `Report.Status` | 反向搜索和候选处理结束，状态为 `Complete` |
| 哪些地方还缺证据 | [`Coverage()`](#目标覆盖范围) 汇总进度与缺口，[`Gaps()`](#分析备注) 列出诊断与分析备注 | 仅 `./audit` 延后，`DeferredImports` 为 1，`Missed` 为 0 |
| 一条边的依据有多强 | [`Relation.Confidence` 和 `Evidence`](backend/relations.md#relation-与-evidence) | `fn() → save` 的依据是 `callable_result`，置信度为 `speculative` |

[IR 的 Gap](ir/README.md#语义完整性) 记录元素在某个分析级别缺少的证据。报告还会解释已经确定的分析边界。
例如动态调用可以满足当前级别的静态检查，同时留下分析备注。仅凭 `Complete` 和 `Missed == 0` 无法判断是否漏边。
要检查按需选择是否遗漏调用，可对照相同范围、相同级别的 [`All` 结果](verifier/corpus.md#按需调度评测)。

## Analysis API

各入口共用[局部编译](compiler/README.md#局部编译)流程。根据手头的材料选择入口。

| 输入和目标 | 入口或请求目标 |
|---|---|
| 已知快照路径，按请求读取一份或多份材料 | [`Session.Analyze`](#同一快照上的多次请求) |
| 给定声明名的位置，查询它直接调用的符号 | [`analysis.Callees`](#按声明查找直接调用) |
| 给定声明名的位置，在限定范围内查找直接调用者 | [`analysis.Callers`](#按声明查找调用者) |
| 已确定同一快照的全部或部分 Document | `Analyze` |
| 给定种子和候选，按依赖选择补充文件 | [`AnalyzeLocal`](#按种子-document-构建局部图) |
| 自行提取、检查 Facts 或提供解析上下文 | [`Extractor` 与 `Batch.Analyze`](#独立提取与构图) |
| 分批提交材料并查看最新结果 | [`AddDocuments` 与 `Wait`](#异步构建与补料) |

[`github.com/compforge/codegraph/pkg/analysis`](../pkg/analysis) 集中定义分析请求、级别与报告。
调用方可以先构造请求，再决定是否观察每一批图。[可运行示例](../pkg/analysis/example_test.go) 用同一份请求演示两种用法。

| 所属包 | 类型和入口 | 责任 |
|---|---|---|
| `analysis` | `Snapshot`、`Scope` | 登记固定版本、可用文档和组件，限定本轮可见范围 |
| `analysis` | `Request`、`Root`、[`Goal`](../pkg/analysis/goal.go) | 选择起点、完成条件和首批大小 |
| `analysis` | [`Level`](../pkg/analysis/level.go) | 统一表示会话默认级别、请求级别与编译器实际执行的级别 |
| `analysis` | [`GraphReport`](../pkg/analysis/report.go) | 记录单次发布的材料、诊断、分析备注和各阶段用量 |
| `analysis` | `Report`、`Status`、[`Coverage`](#目标覆盖范围) | 在 `GraphReport` 上补充请求目标、进度和目标声明 ID，按目标汇总缺口 |
| `analysis` | `LocalReport` | 在 `GraphReport` 上补充局部探索报告、入选与遗漏路径 |
| `codegraph` | `DocumentSource`、`Options`、`NewSession` | 提供材料，设定执行策略和缓存生命周期 |
| `codegraph` | `Session.Analyze`、`Session.Stream`、`Graph` | 执行请求、发布和查询只读图 |

## 同一快照上的多次请求

调用方用 `analysis.Snapshot` 登记版本、路径和组件，实现 `DocumentSource.ReadDocument(ctx, path)` 提供对应版本的内容。
[Session](../internal/engine/session.go) 创建时只索引路径并准备解析上下文。组件清单的路径可用于判断归属，读取清单内容仍需将它列入本轮材料。

```go
snapshot := analysis.Snapshot{
    ID: "revision-1",
    Documents: []string{"app/main.go", "lib/store.go", "tools/gen.go"},
    Components: []codegraph.Component{{Root: "app"}, {Root: "lib"}, {Root: "tools"}},
}
session, err := codegraph.NewSession(snapshot, source, codegraph.Options{})
if err != nil { return err }
defer session.Release()

scope := analysis.Scope{Components: []string{"app", "lib"}}
local, _, err := session.Analyze(ctx, analysis.Request{
    Scope: scope, Roots: []analysis.Root{analysis.DocumentRoot("app/main.go")}, Level: analysis.O0,
})
if err != nil { return err }
full, _, err := session.Analyze(ctx, analysis.Request{
    Scope: scope, Goal: analysis.All, Level: analysis.O2,
})
if err != nil { return err }
```

第一次只读 `app/main.go`。第二次可复用该文件的提取结果，再读取 `lib/store.go`，两次都不会读 `tools/gen.go`。
`local` 与 `full` 是独立的只读图。单文件请求保留缺少目标的调用位置时，不能据此断言其他文件里没有调用者。

- `Options.Scope` 给出会话固定的路径上限。`analysis.Scope` 在此基础上限定本次请求可读的文档，空范围允许整个仓库快照。每组内取并集，非空组之间取交集。显式根、依赖探索和调用者扫描遵守同一范围。
- `Components` 按最深归属匹配组件根。`Directories` 按物理目录递归匹配，`.` 表示仓库根目录。`Documents` 精确匹配文档。例如 `app/sub` 自成组件时，目录 `app` 包含 `app/sub/main.go`，组件 `app` 不包含它。
- `Roots` 给出起点，文档按首次出现的顺序去重。[Goal](#选择分析目标) 决定读到什么程度。未知组件、目录、文件或范围外的根在首次读取前报错。
- `Level` 控制本轮分析深度，省略时继承会话配置。每批都使用相同的分析级别。
- 会话串行处理请求，共享快照上下文、提取缓存和最近一个完整的反向索引。每轮在选中的材料上重新绑定。
- 默认缓存受文件数与源码字节上限约束。`All` 可以命中已有条目，新提取的 Facts 只在本轮各批之间复用。这个规则也适用于限定组件的 `All`。其他目标继续在默认预算内缓存入选文档。
- 若要在多次全量分析间复用提取结果，用 `NewExtractionCache` 创建缓存并传入 `Options.ExtractionCache`。`All` 也会按该缓存的预算写入。未命中的文档需要重读、校验内容身份并重新提取。
- 同一版本的内容必须稳定。源码变化时创建新的 Session。调用 `Release` 释放会话持有的引用，已经返回的图和调用方提供的缓存仍然可用。

## 组件入口

一个组件可以有多份入口文档。例如，服务和后台任务共用一个库，另有独立工具。调用方可以在 `Snapshot.Components` 中声明已知入口，按需从这些入口探索依赖。

```go
snapshot := analysis.Snapshot{
    ID: "revision",
    Documents: []string{"app/server.ts", "app/worker.ts", "app/tool.ts", "lib/shared.ts"},
    Components: []codegraph.Component{
        {Root: "app", Entrypoints: []string{"app/server.ts", "app/worker.ts"}},
        {Root: "lib"},
    },
}
session, err := codegraph.NewSession(snapshot, source, codegraph.Options{})
if err != nil { return err }
defer session.Release()
graph, report, err := session.Analyze(ctx, analysis.Request{
    Scope: analysis.Scope{Components: []string{"app", "lib"}},
    Roots: []analysis.Root{analysis.ComponentRoot("app")},
    Goal:  analysis.Dependencies,
})
```

[示例](../pkg/analysis/example_test.go) 中两个入口都导入 `lib/shared.ts`。本次请求读三份文档，共享库仅读一次。
改用 `analysis.RootsOnly` 只读两个入口。改用 `analysis.All` 会先读入口，随后覆盖范围内的其余文档，包括 `app/tool.ts`。

- `Scope.Components` 限定可读取的组件。`ComponentRoot("app")` 只指定从哪里出发，允许沿依赖进入范围内其他组件。`ComponentRoot(".")` 选择根组件声明的入口。
- `Entrypoints` 按顺序列出仓库相对路径，文档必须归属该组件。多个组件根可以与文档根混用，按声明顺序展开，重复路径只保留第一次。入口列表在创建 Session 时复制，每项计入 `MaxEvidence` 输入预算。
- 仅登记组件不会触发读取。选择未知组件、未声明入口的组件，或入口缺失、超出范围时，在读取任何文档前返回错误。只需要某个入口时可直接使用 `DocumentRoot`。
- 入口路径由调用方提供。CodeGraph 不扫描工作区猜测入口。语言前端在读到源码后独立识别 [`Node.Entrypoint`](frontend/go.md)，例如 Go 的 `main` 和 `init`。选择入口文档不改变该标记。

## 按静态导入补充文档

只知道入口文件时，在 `analysis.Request` 上设置 `Goal: analysis.Dependencies`。例如 `run.ts` 从 `api.ts` 导入 `load`，
`api.ts` 又从 `lib/index.ts` 重新导出它。只要这三个路径都在快照和搜索范围内，就可以从入口找到后两份文档。

```go
graph, report, err := session.Analyze(ctx, analysis.Request{
    Roots: []analysis.Root{analysis.DocumentRoot("run.ts")},
    Goal: analysis.Dependencies,
    Level: analysis.O1,
})
```

按默认批次，首次发布覆盖 `run.ts`，此时 `Session.Stream` 回调收到的报告中 `Pending` 只有 `api.ts`。
第二批先读 `api.ts`，再读刚发现的 `lib/index.ts`，一起发布三份文档的结果。遇到循环导入时，每个路径在同一请求内只调度一次。
显式根之后，[调度器](scheduler.md#根据导入事实调度)优先读取清单，再考虑候选能覆盖的导入位置、尚未绑定的导入和组件归属。
每次发布时的 `Pending` 反映当时的优先级。新证据可以改变后续顺序，低分候选仍会参与分析。
默认目标只读取显式根。需要连同未被引用的文档一起分析时，选择 `analysis.All`。

| 语言 | 补入的材料 |
|---|---|
| Go | 同目录的 Go 源码和最近的 `go.mod`，再按模块映射查找仓内导入包。测试文件作为根时才补入同目录测试文件 |
| Python | 当前目录的包初始化文件、最近的 `pyproject.toml` 和模块解析规则给出的源码或存根候选 |
| JS、TS、TSX | 最近的 `package.json`、`tsconfig.json`，以及相对导入、重导出和已知项目配置指向的源码 |

所有候选都受 `Options.Scope` 和 `analysis.Scope` 约束，包括清单。清单位于导入方祖先目录之外时，
可将它也列为根，例如另一个包的 `package.json`。对 JS、TS 和 Python，调用方为某次导入提供的
`Options.Imports` 优先，空目标也有效。运行时才能确定的模块名不会触发读取。

`analysis.Complete` 表示已处理范围内按上述规则发现的全部路径。缺少目标、范围外的文件和反向调用方仍可能影响查询答案。
中断时 `Pending` 只包含已发现且尚未发布的路径，尚未读取的文档还可能引出更多依赖。见[分批发布](#分批发布)。

## 按声明查找直接调用

[`analysis.SymbolRoot`](../pkg/analysis/request.go) 接受快照相对路径和声明名内从零开始的 UTF-8 字节偏移。
例如在 [TypeScript 案例](../tests/cases/testdata/typescript/calls/callee-imports/main.ts) 中，
`create` 和 `notify` 分别调用不同模块的函数。查询 `create` 时，首批读取 `main.ts` 后，调度器优先读取提供 `store()` 目标的 `storage.ts`，
然后读取副作用导入 `init.ts`。`network.ts` 只供 `notify` 使用，本次查询可以跳过。

```go
graph, report, err := session.Analyze(ctx, analysis.Request{
    Roots: []analysis.Root{analysis.SymbolRoot("main.ts", offset)},
    Goal:  analysis.Callees,
    Level: analysis.O1,
})
if err != nil { return err }
calls := graph.RelationsFrom(report.SubjectID, codegraph.Calls)
```

- 使用 O1 或 O2。第一个根必须是 `SymbolRoot`，可以在它之后用 `DocumentRoot` 或 `ComponentRoot` 补充上下文。请求仍受快照、组件、路径和预算约束。
  对 `Callees`，追加的文档和组件入口按[静态依赖闭包](scheduler.md#按声明查找直接调用)展开，查询目标仍是首个符号。
- 查找调用者或被调用者时，若目标文档解析失败，请求返回错误，首批未发布时仍可从报告中读取该文档的诊断。
- 偏移必须落在唯一可调用声明的名称内。位置无效或发布策略移除了目标时返回错误。
  每次成功发布的 `SubjectID` 都指向该次图上的目标。预算中断时可用最近一次发布的图和 ID 查看部分结果。
- `analysis.Complete` 表示目标所需的静态探索已结束。结果仍是已读材料的图，其他声明可能有未加载依赖的诊断。
  查询同一文件的另一个声明时换用该声明的 `SymbolRoot`，Session 可复用提取结果。
  [导入选择规则](scheduler.md#按声明查找直接调用)沿具名导入和转导出传播目标所需的名称。其他路径补充新的名称时复用已读文件，缺少绑定依据时保留候选。

## 按声明查找调用者

`analysis.Callers` 和 `analysis.Callees` 使用相同的声明位置、级别和根路径约束。查调用者时，搜索范围应同时包含声明和可能调用它的组件。

```go
graph, report, err := session.Analyze(ctx, analysis.Request{
    Scope: analysis.Scope{Components: []string{"app", "lib"}},
    Roots: []analysis.Root{analysis.SymbolRoot("lib/store.go", offset)},
    Goal:  analysis.Callers,
    Level: analysis.O1,
})
if err != nil { return err }
callers := graph.RelationsTo(report.SubjectID, codegraph.Calls)
```

- 冷查询默认先发布声明文件，读齐范围内的相关清单，再检查兼容语言的源码。JavaScript 和 TypeScript 共享范围。
  调度器结合导入映射、可见的[组件入口](#组件入口)和文本命中安排扫描顺序。提早命中后调用方可以取消后续扫描，完整查询仍需覆盖所有候选。
  [反向索引](scheduler.md#反向查找调用者)筛选出需要求解的候选，Compiler 在候选和依赖中确认调用。
  例如[重导出案例](../tests/cases/testdata/typescript/calls/caller-imports/)读取五个文件，四个进入求解。
  同名的局部调用指向它自己的声明，未使用的文件只参与扫描。
  对于可按导出名追踪的函数，查询只补入回答直接调用问题所需的候选和依赖。需要查看完整静态导入闭包时用 `Dependencies`。
- 候选文档解析失败时，保留该文档和解析诊断，继续扫描其他候选。复用反向索引时仍会检查这些文档。
  结果只反映可解析代码中的调用，不能据此断言出错的文档中没有调用。
- 扫描期间即可发布调用边。例如查询 `a.ts` 中的声明，第二批已确认 `b.ts` 的调用，即使随后读取 `z.ts` 失败，
  仍能从返回的图查到这条入边。此时状态为 `Partial`，`Unindexed` 包含 `z.ts`。
- 索引覆盖的路径集合完全相同时，下一次查询可以换目标并复用索引。常规提取缓存容量不足时，入选文件可能需要重读。
  本次请求扫描和求解的材料按路径去重，共用 `MaxDocuments` 和 `MaxSourceBytes`。
- `Unindexed` 列出尚未完成反向索引的路径，`Pending` 列出已调度但尚未发布的路径。二者可能重叠。
  如扫描被取消、读取失败或超出预算，保留最近发布的图和错误。只有最终状态为 `analysis.Complete` 时，
  才能将空入边解读为指定范围和分析级别内未发现静态调用者。动态分派和缺失的外部源码仍受[静态分析边界](static-analysis-limits.md)限制。

## 目标覆盖范围

用 [`report.Coverage()`](../pkg/analysis/coverage.go) 查看一次请求的进度和分析边界。
`Session.Stream` 的每批报告与最终报告都带有 `Goal`。反向扫描结束时可能没有新图发布，判断完成情况以方法返回的报告为准。

| 维度 | 字段 | 如何解读 |
|---|---|---|
| 执行 | `Goal`、`Status`、`Level` | `Complete` 表示已达到[目标的完成条件](#选择分析目标)。`Level` 取自本次发布，未执行编译时为空。O0 只分析结构 |
| 文档探索 | `Documents`、`Pending`、`Unindexed` | 分别统计已发布、已知待发布、仍待反向索引的路径。后两组可以重叠，后续还可能发现新依赖 |
| 输入与解析 | `Diagnostics`、`Missed` | 前者统计整份报告的诊断，保留解析失败等输入问题。后者统计目标范围内尚未解决的语义记录 |
| 静态分析边界 | `Dynamic`、`External`、`DeferredImports` | 前两项统计目标范围内已解释为动态或外部的分析备注。最后一项统计整份报告里主动跳过的导入位置，每次导入只计一次，绑定和使用位置不重复计数 |

`Missed`、`Dynamic` 和 `External` 沿用[分析备注](#分析备注)的分类，按目标选择统计范围。

- `RootsOnly`、`All`、`Dependencies` 统计本次发布的全部语义记录。
- `Callees` 只统计 `OwnerID` 等于目标声明 ID 的 `calls` 记录，嵌套函数有自己的归属。
- `Callers` 统计本次发布中所有 `calls` 记录。没有解析出目标的调用仍可能指向被查询的声明。

例如[声明归属案例](../tests/cases/testdata/typescript/calls/finding-owners/)里，`ready` 的函数体为空。
查询它调用了谁时，`Missed` 为 0。反向查询时，同一文档有 3 处调用的目标未知，`Missed` 为 3。
两次查询都能完成。这 3 处调用是否指向 `ready` 仍未知。覆盖摘要只统计已有证据，无法据此计算召回率。

## 分批发布

同一 Session 串行执行请求。等待期间取消上下文或超过截止时间，当前请求返回空图指针、`analysis.Failed` 和对应的上下文错误。
正在执行的请求继续运行。已开始执行的请求被取消时，只返回本次请求最近一次成功发布的图，首次发布前返回 `nil`。

`Session.Analyze` 返回最终结果，`Session.Stream` 还会把每一批新图交给回调。两者按相同顺序读取材料。
默认首批读一份文档，也可以用 `InitialBatchSize` 指定首批大小（零值采用默认策略，负值无效），例如把需要一起解释的文件放在显式根列表开头。

后续批次通常按上一批新增文档数的两倍增长，并受剩余文档额度限制。`analysis.All` 在范围内的文档都能放进额度时，
会根据[累计求解量](resource.md#文档顺序与资源开销)选择两倍或四倍增长。`Callers` 按上一批容量的两倍增长，以免候选稀疏时反复缩小扫描窗口。
`RootsOnly` 和 `All` 可以合并小尾批。剩余路径都在额度内，且下一批之后只剩该批容量的四分之一或更少时，会将余下文档并入下一批。

例如 8 份文档按 1、2、5 分批。若最后一份读取失败，返回前 3 份的图，`Pending` 保留最后 5 份。
22 份文档按 1、4、17 分批。最后一批失败时，返回覆盖前 5 份文档的图。
下例先交付入口文件的图，再补入声明文件重新解析调用。

```go
req := analysis.Request{
    Roots: []analysis.Root{
        analysis.DocumentRoot("app/main.go"),
        analysis.DocumentRoot("lib/store.go"),
    },
}
graph, report, err := session.Stream(ctx, req, func(g *codegraph.Graph, r analysis.Report) {
    fmt.Println(r.Status, r.Documents, r.Pending)
})
if err != nil && graph == nil { return err }
fmt.Println(graph.Snapshot(), report.Status, report.Pending)
return err
```

`Stream` 在每批成功后同步调用一次传入的回调，回调返回后才读取下一批。回调可以保留只读图和独立的报告副本，
也可以取消请求上下文来停止后续批次。回调中不要重入同一 Session 的 `Analyze`、`Stream` 或 `Release`，它们需要等待本次请求退出。

| 返回的 `analysis.Report.Status` | Graph | error |
|---|---|---|
| `analysis.Complete` | 达到目标完成条件时的累计结果，空范围也有一张空图 | nil |
| `analysis.Partial` | 本次最近一批成功发布的累计结果 | 中断原因 |
| `analysis.Failed` | nil，本次尚未成功发布 | 首批或请求校验错误 |

回调中的 `analysis.Partial` 表示仍有工作。反向扫描未发现新候选时无需再发布图，以最终返回的状态为准。最终返回时可用 `errors.Is` 区分取消、预算耗尽和读取错误。
`Pending` 包含已调度且尚未发布的全部路径，包括失败批次内已经读取的路径。请求校验失败时尚无有效的路径列表。
报告内嵌的 `analysis.GraphReport` 与本次图对应。已处理但被准入规则排除或产生解析诊断的文件计入 `Materials`，
不会反复加入 `Pending`。覆盖完整不保证每个使用位置都能解析到目标。

`MaxDocuments` 和 `MaxSourceBytes` 限制本次请求累计读取的材料。分析和发布上限分别检查每一张累计图，
不能通过拆小批次绕过。调用方已经持有全部材料且只需一次发布时可直接用包级 `Analyze`。

## 准备材料

调用方负责获取同一快照的材料，将完整源码放入 Document.Content，并提供快照内的逻辑路径。
路径不必对应本地文件，但需要为语言识别和相对导入提供上下文。
源码、项目清单、无 grammar 材料和 gitlink 的处理见 [Document 契约](document.md)。

将相关清单和配置作为普通 `Document` 一起提交。下面的 `mainGo` 和 `workGo` 是同一快照中的完整文件内容。
即使源码直接从 Git 读取，也可以保留模块根和包目录的相对位置。

```go
documents := []codegraph.Document{
    {Path: "go.mod", Content: []byte("module example.org/app\n")},
    {Path: "main.go", Content: mainGo},
    {Path: "lib/work.go", Content: workGo},
}
```

若 `main.go` 同时导入 `example.org/app/lib` 和 `fmt`，`go.mod` 为前者提供模块身份。
`lib.Work()` 可以绑定到 `lib/work.go` 中的声明。分析 `fmt.Println(lib.Work())` 时，无需提供 `fmt` 的源码。

`Extract` 提取单 Document 事实而不发布图状态，适合构图前探索 import 或其他线索。
这些 Facts 用于生产侧选择材料和提供组件和导入证据，语句线索的语言覆盖见 [语言能力](frontend/README.md)。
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
`Resolve(document, imp)` 命中时返回 ImportResolution，可据此选择补料并填入 Options.Imports。
未命中时继续使用语言默认规则。候选路径不会触发读取，也不会提前创建图节点。

## 仓内目标与外部依赖

构图目标是仓内声明之间的依赖。**清单帮助确定仓内范围，调用方无需提供第三方库或标准库源码。**
CodeGraph 不下载依赖。若候选集已经包含依赖源码，由调用方在提交前排除，或使用
[`AnalysisAdmission()`](admission.md#材料准入) 排除带 `dependency` 标签的材料。默认 `Admission: nil` 接纳所有提交材料。

[准备本轮上下文](../internal/frontend/scope.go)时，语言规则结合导入位置、清单和可见材料判断归属。
同仓的另一个模块可能正是所需依赖。仅凭 import 名称或清单中的依赖声明无法确定目标在仓外。

| 语言 | 判断依据 | 仍需尝试仓内绑定的情况 |
|---|---|---|
| [Go](../internal/frontend/golang/external.go) | 导入方的模块已知时，检查本轮全部 `go.mod` 和模块提示 | 其他已提供模块、相对导入、属于仓内模块但尚缺文件的路径 |
| [JS / TS / TSX](../internal/frontend/ecmascript/module_resolver.go) | 所在目录或祖先的 `package.json`、仓内包名和入口映射。TS / TSX 也可用[声明环境](frontend/typescript.md#声明环境)中的精确模块名。`node:` 可直接识别 | 相对路径、仓内 workspace 包、显式映射及尚不能排除的路径别名 |
| [Python](../internal/frontend/python/external.go) | 项目清单与[导入方可见的搜索根](frontend/python.md#模块与导入) | 相对导入、可见的模块或类型桩、含 Python 文档的同名目录、显式映射和 gitlink 边界 |

只跳过能归为外部的使用。`fmt.Println(lib.Work())` 仍要解析实参里的 `lib.Work()`。
同名局部变量遮蔽导入时，按实际绑定处理。缺少上下文时保留不确定性。补入模块或配置后重新判断，
先前没有仓内目标的调用也能获得绑定。见[外部导入与补料测试](../tests/semantics/external_imports_test.go)。

完整图可保留外部 `Import` 和 `CallSite` 的源码位置，既不创建外部声明，也不将已识别的外部目标计为未解析缺口。
外部调用、引用与类型关系计入 `RawUses`，被排除的语义候选不消耗 `Uses`。
导航记录是否发布由[分析计划](compiler/pipeline.md#分析目标与执行计划)和[发布策略](admission.md#发布实体选择)共同决定。

## 按种子 Document 构建局部图

`Analyze` 已支持仅提交部分 Document。需要从一批候选材料中挑选补充文件时，用 `AnalyzeLocal`。
例如调用方掌握同一快照的 doc1、doc2 和一些可能相关的文件，想保留两者之间的调用路径。

```go
g, report, err := codegraph.AnalyzeLocal(ctx, snapshot, []codegraph.Document{doc1, doc2},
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
直接补料的 `SourceKinds` 默认接受语义依赖和已定位到文件的导入，可用 `[]codegraph.RelationKind{codegraph.Imports}`
只选直接导入。使用 `[]codegraph.RelationKind{codegraph.Uses}` 时，已细化的依赖也会参与补料，单独的导入不参与。
`BetweenSeeds` 要求中间声明连续，导入和别名不能拼成声明路径。
`Aliases` 用于导航，不作为补料条件。

**补充上限。** `MaxAdded` 限制最终补入的不同文件数，种子不占额度，共享文件只计一次。
零值沿用构图预算，不额外限制数量。要禁用补充，选择 `SeedsOnly`。负数无效。
额度有限时优先短路径，再比较路径中最弱一条边的置信度，最后按文件路径稳定排序。
只有剩余额度容得下整条路径所缺的文件时才补入，否则继续考察其他路径。
`report.Omitted` 列出因额度未入选的相关文件，排除无关候选。该上限不减少探索阶段的输入。

**范围与成本。** 调用方提供同一快照的种子和有界候选集。可以利用导入解析、包成员清单或反向索引
准备候选。CodeGraph 不读取磁盘，未提供的文件无法补入。未发现上游仅说明本轮材料中缺少证据。
探索阶段对种子和候选一起构图，所有准入候选都可能被解析，候选集不宜直接使用整个仓库。
无需探索时直接走 `Analyze`。如调用方已有覆盖这些文件的图，可以直接使用[Cypher 查询](backend/query.md#查询三层图)。

**证据与预算。** `report.Exploration` 记录探索图的范围和诊断，`Added` 记录按策略选中的非种子路径。
缩小范围后复用提取缓存并重新绑定，最终关系以返回的 Graph 为准。两次构图分别遵守相同的准入和预算，
探索时跳数按原始关系计算，行数按符合条件的证据路径计算，字节数按路径的 JSON 大小计量。超出预算返回错误，不静默丢弃种子。最终材料和缺口见 `report.GraphReport`。

## 提取、缓存与快照发布

Document 提供逻辑路径及内容或 gitlink；材料身份、标签与清单契约见 [Document](document.md)。
Extractor 负责有界解析并产出脱离 AST 的 Facts，包括词法线索、语言证据、候选关系与局部诊断。
解析的复用单位是 Facts，关系绑定的单位是 Batch 当前接纳的材料集合；Facts 的公开检查视图
服务生产侧依赖探索，修改该视图不会改变内部构图材料。

Extractor 限制并发、单文件字节和解析时间；共享 Extractor 可统一多个快照的解析容量。
调用方持有有界 ExtractionCache，缓存身份包含路径、材料类型及内容，容量不足时照常提取。
显式传递 Facts 不依赖缓存命中；缓存契约见 [源码材料](document.md#源码材料)。

Batch 接纳 Facts 和快照专属的组件和导入证据；后者承载调用方已获得的模块根与导入路径证据，
其精度限制后续绑定。新增、删除或重命名依赖，以及模块上下文变化，都需要对本轮全部材料重新组织与绑定。
语言适配器解释显式材料中的清单；文件获取、工程边界与探索范围由调用方负责。

构建成功后才替换 Result；取消和执行失败保留上一次成功结果，生产侧可用 AddFailure 记录单文件解析缺口。
补料可以修订已有归属、候选目标及证据，已返回的 Graph 保持不变。Graph 只提供查询，
不持有生产会话或返回解析材料，Cypher 索引在首次查询时建立。
Batch 按需创建任务队列。Wait 只等待既有工作，取消等待不会取消构建。
包级 Analyze 与 Batch.Analyze 返回相同的不可变结果；调用示例见[异步构建与补料](#异步构建与补料)。

## 统一发布三层图

[Engine](../internal/engine/compilation.go) 完成实体选择和公共图装配后创建 Graph。发布前，`buildLevels`
登记各层节点、按文件聚合依赖，再根据目录归属聚合目录依赖。两种派生依赖按端点对索引，
证据引用原始 Relation ID。原始边直接按关系类型与端点判层。`AnalyzeLocal` 仅在种子间补料时临时索引后续依赖，沿连续声明搜索。
存储量随发布的节点和关系线性增长，构建期间不枚举多跳路径。

三层索引就绪后 Batch 才替换 Result。已发布的旧图和索引保持只读，补料时新图按本轮绑定重新建立。
取消、预算失败和材料冲突保留上一次成功结果。`analysis.GraphReport.Publication.Duration` 包含建立三层索引的耗时。
Nodes 和 Relations 统计原始发布对象，索引不重复计数。查询的路径数和字节上限在读取时生效。
首次 Cypher 查询为发布图建立双向邻接索引，GoGraph 通过只读接口访问发布数据。

## 独立提取与构图

需要探索依赖或比较快照时，显式传递 Facts，避免把解析与构图绑定在一起：

```go
extractor, err := codegraph.NewExtractor(codegraph.ExtractionOptions{})
if err != nil { return err }
facts, err := extractor.Extract(ctx, document)
if err != nil { return err }
batch, err := codegraph.NewBatch("revision-1", codegraph.Options{})
if err != nil { return err }
if err := batch.Add(facts); err != nil { return err }
g, report, err := batch.Analyze(ctx)
if err != nil { return err }
_ = g
_ = report
```

`Extractor.Submit` 有界异步提取并复制输入，任务的每次 Wait 返回独立检查视图。
Facts 内部持有完整只读材料，公开字段用于检查；修改字段不改变构图输入，`View` 可重新取得视图。
`Batch.Add` 原子接纳一个 Facts 批次；同路径不同内容需要另建 Batch。
`Analyze` 返回只读 Graph，后续补充材料或替换组件和导入证据 不改变既有结果。
失败构建保留 `Batch.Result`。单文件解析错误可用 `AddFailure` 保留材料身份与诊断，
取消和预算失败应直接返回。

调用方通过 `Options.Components` 提供快照内的组件。`Root` 是仓库相对目录，仓库根写作 `.`。
同根重复输入会报错。文档选择最深的匹配根，未归属的文档仍参与分析。
`Manifests` 列出组件根下的仓库相对路径，供 JS / TS 与 Python 判断包边界。
`Entrypoints` 仅由 Session 的[组件入口](#组件入口)请求展开，显式提交给 Batch 的材料集合由调用方决定。
路径只提供存在性证据。要解析清单内容，仍须把对应 Document 交给 Batch。
CodeGraph 不扫描工作区、安装依赖或创建 Component 图节点。

```go
opts.Components = []codegraph.Component{
    {Root: "service", GoModule: "example.org/service"},
    {Root: "web", Manifests: []string{"web/package.json"}},
}
```

`Component.GoModule` 提供模块根映射；ModulePath 填充缺省根，显式 `.` 映射优先，
已提供的 go.mod 声明优先于同根提示并报告冲突，包组织与导入解析使用同一份模块上下文。`Imports` 提供具体导入位置的模块候选、
精度上限和依据。省略的导入沿用语言规则，显式空候选表示已知未解析。
上下文在接纳时复制，可用 `Batch.SetInputs(components, imports)` 在下一次 Analyze 前替换。

跨快照共享 Extractor，并通过其 `ExtractionOptions.Cache` 配置有界缓存；
也可直接复用已持有的 Facts。两种方式都不复用绑定关系，不绕过构图预算。

## 异步构建与补料

一次性处理材料可使用 Analyze；需要逐批提供材料时，先 NewBatch，再 AddDocuments。
以下片段放在已引入 context、fmt、codegraph 的调用方函数中，ctx 为该操作的上下文：

```go
batch, err := codegraph.NewBatch("revision-1", codegraph.Options{})
if err != nil {
    return err
}
main := codegraph.Document{
    Path: "main.go", Content: []byte("package demo\nfunc Entry(){ Work() }"),
}
if err := batch.AddDocuments(ctx, main,
    codegraph.Document{Path: "work.go", Content: []byte("package demo\nfunc Work(){}")},
); err != nil {
    return err
}
task, err := batch.GetDocument(main.ID())
if err != nil {
    return err
}
facts, err := task.Wait()
if err != nil {
    return err
}
_ = facts // 可用于发现依赖，不表示跨文件关系已经发布。
report, err := batch.Wait(ctx)
if err != nil {
    return err
}
g := batch.Result() // 此后补料不会改变 g。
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

后台构建自行解析和发布，不依赖 Wait 触发。构建期间通过 Batch.Result 查询上一已发布批次；后续提交可能与等待中的
工作共享一次发布。GetDocument 对未提交 ID 返回 ErrDocumentNotFound。

提取任务只保存编译所需的原始 IR。单纯调用 Analyze 或 AddDocuments 时，无需为每份文档构造公开的 Facts。
调用者等待 AddDocument 或 GetDocument 返回的任务时才生成独立的 Facts，重复等待复用同一份提取结果。
修改一次返回的声明或源码位置不会影响后续读取和后台发布。

补充依赖后可以再次提交并等待，关系会基于全部已加载材料重新解析。
before / after 应使用不同 Batch；同路径不同内容会产生 ErrSnapshotChanged。

重复分析相邻快照时，可创建 `NewExtractionCache(maxDocuments, maxSourceBytes)`，
将同一个缓存通过 `Options.ExtractionCache` 传给两个 Batch，复用未变文件的提取结果。
缓存只保留单文件事实，不复用已绑定关系；容量与生命周期见 [Document 契约](document.md)。

### 取消与容量

- 提交上下文取消会使对应构建失败；取消 Wait 仅结束本次等待，不取消后台构建。
- 单文件解析失败保留 Document 与诊断，其他文件的可用事实仍可发布。
- 预算失败、快照冲突及构建取消阻止整个失败批次发布；查询错误不返回部分行。
- Options 为材料、分析、发布及查询分别提供有限预算；MaxEvidence 与 MaxRelations 分别限制公开证据及关系发生数。
- 用 `errors.Is(err, ErrBuildBudget)` 判断构建预算失败。分析、实体选择、目录结构和源码使用节点发布阶段返回 `*BuildBudgetError`，可用 `errors.As` 读取 `Stage`、`Resource`（对应发布额度或 Analysis 中的资源）、`Used`、`Adding` 和 `Limit`，无需解析错误文本；其他阶段可能只提供错误类别。
- ExtractionOptions.Concurrency 限制共享 Extractor 的提取并发；Batch 的材料提交接口使用 Options.Resources.Concurrency。

配置字段及默认值见 [Options](../internal/engine/batch.go)。材料接纳与内存所有权见 [Document 契约](document.md)。

## 理解构建结果

先检查 `error`。构建成功后，结合 `analysis.GraphReport.Diagnostics` 判断局部事实的适用范围。

- 多个候选各自保留证据。缺少仓内目标时检查导入上下文、能力和诊断。已识别的外部使用可有源码位置而没有未解析诊断。
- 诊断标记受影响的 subject、源码范围和已知的关系类别，便于按本次任务筛选缺口。
- outline 计数描述提取候选，不代表源码全部声明；上游未提供遗漏范围时使用完整文档位置。
- 候选去重不等于事实遗漏；已有导入、声明和无关关系继续可用。

CodeGraph 不给整个局部图作业务可用性判定。是否补料、传播影响或扩大检查范围由消费者决定。
判断语言能力时同时阅读 [语言能力](frontend/README.md) 与本次报告，不能只看诊断总数。

### 分析备注

`analysis.GraphReport.Diagnostics` 列出需要检查的输入、语法、支持范围和资源问题。构建预算耗尽等致命错误仍通过 `error` 返回。
`analysis.GraphReport.Remarks` 解释语义分析的结果，保留失败位置的 Code、Reason、ImportFailure 和源码范围。

| 读取方式 | 含义 |
|---|---|
| `report.Remarks.Passed` | 在发布裁剪前得到 `resolved` 的语义使用数。外部和内建使用可以解析到边界。与 `Analysis.Resolutions` 一样排除继承结构子句，同一使用只计一次 |
| `report.Remarks.Missed` | 没有完成的引用、调用、类型关系、导入项或资源匹配。未能证明的接收者仍属此项 |
| `report.Remarks.Analysis` | 已能解释的动态访问、外部边界或当前目标主动跳过的导入 |
| `report.Gaps()` | 按源码顺序合并 Diagnostics、Missed 和 Analysis，适合核对所有缺口 |
| `report.GapsFor(id)` | 在同样的三组记录中，只返回直接归属该声明的缺口，顺序与 `Gaps()` 一致 |

查找直接调用时，用 `report.GapsFor(report.SubjectID)` 检查目标声明。要统计未解析的调用，
再选择 `Code == "unresolved_call"` 的记录。嵌套函数和相邻声明有各自的缺口，
见[声明归属示例](../tests/cases/testdata/typescript/calls/finding-owners/)。
`Diagnostic.OwnerID`（JSON 字段 `ownerID`）属于本次发布的图。文档级诊断和没有公开归属的记录保留在
`Gaps()` 中，空 ID 查询返回空结果。

目标声明没有直接缺口时，仍需检查请求状态和输入诊断。查找调用者时，未解析的调用可能位于其他声明中，
不能按被调用者 ID 判断反向查询的覆盖程度。

`Callers` 和 `Callees` 可能只需要同一文档中的部分导入。若当前范围内有候选文件，导入需求明确跳过它，且它尚未参与求解，
[该导入](ir/README.md#导入完整性)、导入项绑定和能直接追溯到它的未解析使用会进入 `Remarks.Analysis`。
`Diagnostic.DeferredImport` 记录对应的导入路径，JSON 字段为 `deferredImport`。原始诊断代码、原因和位置保持不变。
例如[这个查询](../tests/cases/testdata/typescript/calls/import-coverage/)跳过 `./store`，而 `./absent` 没有候选文件，
仍报告缺失。被遮蔽的名称和无法证明来源的字段访问不会继承这个标记。
[反向查询](../tests/cases/testdata/typescript/calls/caller-demand/)查找 `save` 的调用者时，
`audit.ts` 参与引用扫描，仍可留在语义求解范围之外。此时 `./audit` 的导入、绑定和调用都保留为分析备注。

普通构图只保留 Passed 计数。通过 `Compile` 得到 Semantic IR 后，可用 `for use := range compiled.Passed("app.ts")`
按文档读取已解析使用的名称、位置和来源。计数单位是语义使用或缺口记录，不能相加推算总关系数。
`Missed` 不能直接证明漏边，`Passed` 也不能证明目标正确。请用[独立参照](verifier/levels.md)检查。

### 诊断分类

`report.DiagnosticCounts()` 只统计 Diagnostics。用 `d.Category()` 查看任意缺口记录的证据来源，包括两组备注。
每条诊断只计一次。同一个导入可能影响多个引用，计数保留每个位置，不能直接换算成缺失的依赖数。

| 分类 | 当前构建掌握的证据 |
|---|---|
| `internal` | 已定位到仓内的绑定问题，例如已加载的模块找不到具名导出，或 Go 方法缺少包内接收者声明 |
| `external` | 记录明确指向内建或外部目标。正常解析到这些边界的使用计入 `Analysis.Resolutions` 和 `Remarks.Passed` |
| `environment` | 当前没有可用的静态导入目标、资源或材料，或模块上下文冲突。仍需检查路径、配置和准入范围 |
| `dynamic` | 动态导入、已证实的动态成员访问，以及没有更具体绑定失败原因的动态调用 |
| `unsupported` | 提取或分析能力受限，例如仅能提供声明大纲 |
| `unknown` | 证据不足，例如接收者类型未知、无法判断归属的成员或名称 |

例如 `import {run} from "./lib"` 在缺少模块时记录 `ImportFailure=module_not_loaded`。
补入模块后，若仍找不到导出，记录 `export_not_bound`。只有直接绑定到同一个导入项的失败引用和调用
才能沿用这份证据。同名局部变量不继承导入失败。两种情况都不推定最终目标存在。
导入路径无法静态提取时，`dynamic_specifier` 将它与缺少模块的情况分开。
仓内模块也能[转导出](compiler/analysis.md#模块导出表)外部名称。唯一来源命中[声明摘要](frontend/typescript.md#声明环境)时，
导入项可直接使用外部契约。只知道外部边界时，`external_reexport` 归入 `external`，
模块候选不唯一或转导出链无法判明来源时保留 `unknown`。

成员绑定优先保留已解析的目标。未绑定时，若接收者在使用点仍具有明确的动态类型证据，
读写记录 `dynamic_reference`，调用记录 `dynamic_call`，两者均为 `Status=dynamic`、
`Reason=dynamic_receiver`。例如 TypeScript 的显式 `any` 注解、断言和声明返回 `any` 的调用
（如 `JSON.parse`）。检查器可以沿同文件的 `const` 别名追踪来源。类型守卫恢复具体类型后
按正常规则绑定。隐式 `any`、错误恢复类型和 `unknown` 本身不足以证明动态访问。
场景和回归用例见[静态分析的边界](static-analysis-limits.md)。

当调用覆盖了被调表达式的诊断时，`Reason` 保留被调表达式的绑定失败原因。
例如 `x.start()` 可以同时具有 `Code=dynamic_call` 和 `Reason=receiver_type_unknown`，
此时归入 `unknown`。分类不改变绑定、关系置信度或发布策略。

## 构建预算

MaxNodes / MaxRelations / MaxEvidence 分别限制实际发布的节点、关系和证据数量。
`AnalysisAdmission()` 在装配前选择实体，省略的 occurrence 不再消耗发布额度。
`Options.Resources.Analysis` 独立限制本轮计划的工作量，超过上限时构建失败，保留上一次发布的结果。
同一 Batch 再次构建时，沿用上一次成功构建的 IR 关系数、发布节点数和普通关系数估算初始容量。
物理归属单独[存储](resource.md#关系存储)，不计入普通关系表的初始容量。
每轮重新绑定全部材料，各项预算按当轮实际工作量和发布数量独立计算。
即使使用 `O0`，提取到的原始使用记录仍占用 `RawUses` 额度。此时 `Uses`、`TypeSteps` 和 `FlowSteps` 均为零。

```go
opts := codegraph.Options{
    Admission: codegraph.AnalysisAdmission(),
    Resources: codegraph.ResourcePolicy{
        MaxNodes: 250000, MaxRelations: 1000000,
        Analysis: codegraph.AnalysisLimits{
            Entities: 250000, RawUses: 4000000, Uses: 1000000,
            Relations: 1000000, Evidence: 2000000,
            TypeSteps: 4000000, FlowSteps: 4000000, SelectionSteps: 10000000,
        },
    },
}
```

示例中的 `Analysis` 数值也是零值配置的默认额度，负值无效。

| 预算 | 计量口径 |
|---|---|
| `RawUses` | 已接纳材料的调用、引用、类型关系及资源引用，包含外部使用 |
| `Uses` | [实际参与语义解析的候选](../internal/ir/candidates.go)与资源引用。未绑定的候选也计费，已排除的外部使用不计费 |
| `Entities`、`Relations`、`Evidence` | 本轮语义图的实体、关系和证据。语言 Pass 展开候选时使用剩余证据额度 |
| `TypeSteps` | 名称操作数求解、[接收者查询](frontend/typescript.md#编译器提供的接收者类型)、类型推导任务与候选处理的工作量 |
| `FlowSteps` | [控制流与数据流](compiler/analysis.md#控制流与绑定)的建图、状态传播和函数值追踪工作量 |
| `SelectionSteps` | 选择实体和传播 bridge 的工作量 |

`analysis.GraphReport` 按预算统计工作量。`Materials` 统计材料，`Analysis` 统计语义分析写入 IR 的实体、关系和证据，包括 `dependency.Finalize` 登记的依赖及其证据。
`Selection` 记录选择理由与步数，`Publication` 统计公共值生成和索引建立的成本。
`O0` 跳过依赖分析，声明仍经过[实体选择和图生成](backend/README.md#图生成与准入)。
Duration 是本次执行的实测耗时；比较两次构建的语义一致性时排除耗时，继续比较节点、关系、证据、
诊断及规模计数。查询额度独立于构图预算。
