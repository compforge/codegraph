# Scheduler · 文档选择

**Scheduler 的长期价值，是让 CodeGraph 越来越懂得如何用尽可能少的 Document 满足一个 Analysis Goal。**

调用方指定分析目标、起点和范围，无需预先列出回答问题所需的文档。Scheduler 根据目标和当前语义证据，
选择下一份或多份文档。Frontend 和 Compiler 提供语言相关的依赖与绑定证据。

[Engine](engine.md#按批次执行分析) 决定何时运行 Compiler、何时发布结果。每次调用
[`Schedule.Next(limit)`](../internal/scheduler/schedule.go) 时，`limit` 表示这次最多再选多少份文档。
同一批内可以连续选择多次。已选路径在 `Commit` 前仍计入 `Pending`，后续选择不会重复返回这些路径。

衡量调度策略时，先看满足同一目标需要读取多少份文档，再看预算有限时，读到第几份文档能取得有用的关系。
[按需调度评测](verifier/corpus.md#按需调度评测)在 Doctor 和 Pi 上记录首条调用边、不同预算下的覆盖率和重复查询成本。

## 按分析请求调度文档

[Analysis API](analysis.md#选择分析目标) 用 Scope 限定取证范围，用 Roots 指定从哪里开始，用 Goal 定义覆盖要求。
Level 决定 Compiler 需要推导哪些事实，也决定哪些反馈能用于后续选择。

| Goal | 选择策略 | 完成条件 |
|---|---|---|
| `RootsOnly` | 只选展开后的根文档 | 根文档全部发布 |
| `All` | 显式根优先，其余文档按路径排列 | 覆盖范围内全部文档 |
| `Dependencies` | [沿静态导入展开](#根据导入事实调度)，补充必要的清单和同包文档 | 所有可达候选均已处理 |
| `Callees` | [从目标声明出发](#按声明查找直接调用)，优先选能补齐调用目标的文档 | 目标声明所需的静态依赖探索完成 |
| `Callers` | [反向查找可能的调用者](#反向查找调用者)，补充验证调用所需的依赖 | 反向搜索结束，所有已发现的候选均已处理 |

例如 `Callees` 可以先读提供调用目标的模块，让调用方尽早看到调用边。找到一条边并不能证明探索完成。
`Callers` 也要检查范围内其他文档是否存在调用证据。对这类请求，评估时应分开统计扫描过的文档和实际参与求解的文档。
`All` 的覆盖范围固定，优化重点是[减少重复求解](resource.md#文档顺序与资源开销)。

[Scheduler](../internal/scheduler/schedule.go) 为每次请求维护独立的候选队列。
固定范围的请求可直接排列路径，按需探索的请求则随新事实补充候选。
预算不足时保留未完成的路径，由 Engine 在[覆盖报告](analysis.md#分批发布)中说明进展。

## 根据导入事实调度

例如入口同时导入 `./a` 和 `./z`。快照有 `a.js`、`a.ts`、`z.ts`，其中 `a.js` 已作为显式根参与编译。
如果 Compiler 已绑定 `./a`，只对 `./z` 报告缺口，下一批应优先读取 `z.ts`。`a.ts` 仍留在候选中。
在没有绑定反馈的 O0 下，两个候选可以按路径打破平局。

显式根始终按调用方给出的顺序先读。调度过程借鉴 Kubernetes 的
[Filter 和 Score](https://kubernetes.io/docs/concepts/scheduling-eviction/scheduling-framework/)，
把读取资格和优先级分开。

[Evaluator](../internal/engine/evaluator.go) 通过 `Schedule.Next(limit)` 从[候选队列](../internal/scheduler/queue.go) 取得下一组路径，读取材料并提取事实。
[候选发现](../internal/engine/discovery.go)把 Frontend 提出的路径、导入身份、清单标记和组件归属转换为 `scheduler.Proposal`。
Semantic Graph 记录各阶段已确认的语义事实和仍然缺失的证据。Engine 根据消费者的任务交付所需的那部分状态。
例如 [模块解析](../internal/ir/resolution.go) 区分已解析的目标、外部依赖、动态路径和当前材料中缺少目标的静态导入。
命中 Gitlink 时已到达仓库边界。模块存在但某个导出名无法绑定，属于单独的名称绑定问题。

Compiler 更新导入项共享的[模块解析状态](ir/README.md#导入完整性)，并单独记录每个导入名的绑定结果。
一次导入只产生一份模块级判断。Scheduler 和 Backend 按各自的任务读取它。

- [Backend](../internal/backend/emission/diagnostics.go) 将模块缺口、名称绑定失败和动态边界转换成诊断和分析备注。
- [Scheduler](../internal/scheduler/score.go) 通过 [`Result.MissingModules()`](../internal/ir/resolution.go) 读取缺少目标的静态导入。一次导入可以对应多个候选文档，每个候选从这次导入获得一票模块缺口权重。对 `Callees` 请求，若这次导入也对应目标声明的[直接调用缺口](#按声明查找直接调用)，再加一票。

[Evaluator](../internal/engine/evaluator.go) 在求解后通过 `Schedule.Observe` 提供 Semantic Graph 上的两项只读查询。
Scheduler 按 [`ir.ImportID`](ir/README.md#导入完整性) 索引尚未选中的候选，记录普通模块缺口的加票数。
`Callees` 还保留本轮关联目标缺口的 `ImportID`，供同一批后续发现的候选计票。
例如[这个 Go 包](../tests/cases/testdata/go/calls/package-callees/)要读完 `go.mod` 才能列出 `store` 下的文档。
此时可以用上一轮的 `ImportID` 为 `store/save.go` 和 `store/types.go` 分别加票，无需保留编译图或额外编译。
读到 `store/save.go` 并解析出调用目标后，下一轮求解撤销该导入的加票。仍缺少的 `init` 包会排到 `store/types.go` 前面。
观察只更新排序依据，`Schedule.Commit` 在发布和起点校验成功后才确认覆盖范围。

| 阶段 | 依据与动作 |
|---|---|
| 发现候选 | [Frontend](../internal/frontend/dependencies.go) 从新增 IR 的静态导入和语言前置条件提出候选。通过[模块查找](../internal/ir/resolution.go)判断路径是否存在，实际绑定只看已接纳的材料 |
| Filter | 路径必须在快照和请求范围内，已选路径不再入队。同一路径的新证据可以改变它的优先级 |
| 等待清单 | 解析依赖尚未读取的清单时，先排入清单并登记等待它的导入方。清单处理完毕后重新检查，即使清单被拒绝也能结束等待。项目级映射变化还会触发对应语言的导入方重新查找 |
| Score | 优先处理清单。对源码候选按不同的 `ImportID` 计分，本轮仍缺少模块目标的导入额外加分。同分时优先同一组件，`Callers` 再比较[调用名称和导入距离](#反向查找调用者)，最后按路径排序 |
| 选择 | 在批次剩余额度内取出下一组路径。每轮选择结合刚提取的事实和最近一次求解的缺口，只重排尚未选中的路径 |

Frontend 和 Compiler 都使用导入方路径和原始导入序号。重复检查同一次导入不会累加分数。
例如 [Python 的 `import audit, storage`](../tests/cases/testdata/python/calls/module-imports/) 中，两个模块共享语句起点，导入序号分别为 0 和 1。
若入口只调用 `storage.save()`，只有 `storage.py` 获得直接调用的加票。剩一个名额时，Scheduler 先选它。
Go 同一包的源码按目录一次展开，避免每个导入方都重新枚举整个包。
评分只影响顺序，低分不会让请求提前完成。调度器不推断绑定，也不持有编译图或语言 SDK 对象。

选定路径后即可释放它的评分依据，发布成功才从队列移除整批路径。失败时保留最近一次发布和所有尚未发布的已知路径。
具体取舍见[文档顺序与资源开销](resource.md#文档顺序与资源开销)。

## 按声明查找直接调用

[`analysis.Callees`](analysis.md#按声明查找直接调用) 将读取范围收窄到目标声明需要的材料。
例如 `factory().save()` 的接收者类型可能来自另一个文件里定义的工厂函数。
即使本地只出现一次方法调用，也需要保留工厂的导入及其重导出路径。

1. 在入口文件提取完成后，[Compiler](../internal/compiler/pipeline/callees.go) 通过声明名的位置确定目标。
   [模块分析](../internal/compiler/analysis/module/import_demand.go) 用一次查询内的并查集归并声明。嵌套声明与词法父声明合并，
   有唯一局部绑定的引用将使用者和目标合并。这样从被调用者出发也能保留调用方传入的回调。
   顶层非可调用声明和模块级表达式引用的局部声明直接并入目标所在集合，保留初始化与类型证据。
   导入筛选只关心集合归属，无需保存局部引用的双向邻接表。
2. 对每个导入项按词法作用域查找实际绑定。即使多个名称共用一条导入语句，也可以分别判断它们是否被目标声明使用。
   副作用导入、通配导入和缺少使用证据的绑定仍保留。入口缺少词法表、提取有缺口或局部绑定有歧义时，沿用完整的静态导入探索。
3. Compiler 按原始导入序号给出[覆盖需求](ir/README.md#导入完整性)。Frontend 解析路径，Compiler 在 Semantic Graph 上合并到达同一文档的需求，Scheduler 对候选排序。
4. 已接纳文档的需求增加时，Engine 复用已有事实重新检查导入。循环回到入口时至少需要全部导出。
   每个文档的公开名与覆盖档位有限，重复到达且需求不变时停止展开。

`SymbolRoot` 之外的文档根和组件入口从 `DependencyClosure` 开始。以[共享模块案例](../tests/cases/testdata/typescript/calls/dependency-closure/)为例，
单查 `run` 只要求 `lib.ts` 的 `save`，可以跳过 `other` 使用的 `audit.ts`。追加 `entry.ts` 后，即使它也只导入 `save`，
`lib.ts` 仍要沿所有静态导入补齐依赖，因此会读到 `audit.ts`。

一个包的声明可以分布在多份文档中。单个 `SymbolRoot` 的 `Callees` 查询可以由语言适配器提供
[`PackageImports`](../internal/extension/pipeline.go) 规则。Compiler 通过 Semantic Graph 的目录和命名空间找到
已经接纳的同包文档，按原始导入序号记录本次请求的需求。新文档接通之前的引用链时，Compiler 重新检查
新增依赖的导入方。Scheduler 仍按原有规则选择候选，已读文档无需重新解析。

例如[Go 包示例](../tests/cases/testdata/go/calls/package-demand/)中，`Run` 调用 `factory().Save()`。
先读到 `client.go` 时，尚无证据要求展开 `store`。读到 `factory.go` 后，`factory` 通过 `open` 返回
`store.Client`，此时补读 `store/client.go`。同名的包级函数 `Save` 依赖 `audit`，查询它时才需要
`audit/check.go`。两个查询都保留同包文件。其他声明的依赖可能未加载，详见[调用查询的覆盖范围](analysis.md#按声明查找直接调用)。

[多级别名案例](../tests/cases/testdata/typescript/calls/callee-demand/)的 `submit` 和 `inspect` 共用 `import { write, read }`。
从 `submit` 出发，`write` 在 `api.ts` 中转发为对 `bridge.ts` 的 `persist` 需求，再到达 `store.ts` 的 `save`。
`read` 对应的 `query.ts` 不必进入候选。到达有唯一局部可调用声明的模块后，复用入口的连通性分析，
保留 `save` 的 `commit` 依赖，跳过只供 `reset` 使用的 `cleanup`。查询 `inspect` 时按另一组名称重新探索。

这次正向遍历发生在文档加入 Semantic Graph 之后、完整绑定之前。它读取文档事实中的导入项、导出项和词法表，
不为尚未读取的声明创建占位节点。命名空间导入不能限定成员时保留整个目标模块。导出名缺失、有多个来源、
涉及通配转发或无法确认值空间时保留候选。这样即使缺少唯一转发证据，后续求解仍能结合更多材料判断调用关系。

每次求解后，[CallQuery.MissingImports](../internal/ir/callee_imports.go) 检查目标声明自身的 `calls` 使用位置。
当调用存在 `missing_target`，且关联的导入仍有 `missing_module` 时，Engine 将对应的 `ImportID` 交给 Scheduler。
`save()` 可以通过 `Use.Direct` 找到直接导入项。`store.save()` 可以通过 [`Use.Qualifier`](ir/README.md#共享分析进展) 找到限定符绑定的包或命名空间。
局部同名变量、普通导入对象的方法和计算得到的接收者都不能提供这份限定符证据。
[同一次导入引入多个名称](../tests/cases/testdata/typescript/calls/callee-imports/)或被多次调用，都只增加一票。已解析的调用、动态调用、外部依赖和只有导出名缺失的导入不会获得这一票。
缺少这两种导入证据时，沿用普通导入评分。

入口模块已加载时，调用仍可能依赖下游的转导出。以[转导出案例](../tests/cases/testdata/typescript/calls/reexport-callees/)为例，
`api.ts` 从 `audit.ts` 导出 `log`，从 `store.ts` 导出 `persist as save`。

- 具名导入只需要 `save`，直接跳过无关的 `audit.ts`。求解阶段沿 `aliases` 判断调用目标。
- 命名空间导入保留两个候选。求解 `api.save()` 时先沿 `aliases` 找到模块，再按公开名 `save` 选择唯一的 `exports` 目标。
- 若仍有调用缺口，查询把 `api.ts` 中转导出 `save` 的 `ImportID` 交给 Scheduler。若它还经由其他别名转发，查询沿已证明的关系继续查找，
  直到第一处 `missing_module`。据此，`store.ts` 就能排在 `audit.ts` 前面。

当剩余文档预算不足以覆盖候选时，`CompetingImports` 判断不同导入是否在竞争名额。
同一个包展开出多个文件，或显式根、清单和已知调用目标已占满名额时，无需更多证据。
[Engine 决定是否在批内求解](engine.md#按批次执行分析)，Scheduler 只负责根据已有证据选择文档。

局部转导出可以继续指向本文件的导入项。遇到环、多个不同目标、仅类型导出或仅有推测的关系时停止追踪。
无法证明成员名的通配导出沿用普通评分。加票只影响候选顺序，`calls` 边仍由 Compiler 解析目标后生成。

例如[导入别名案例](../tests/cases/testdata/typescript/calls/callee-imports/)中，查询 `create` 时，`storage.ts` 和 `init.ts` 都能补齐静态模块。
只有 `storage.ts` 还关联 `store()` 的目标缺口。若预算只够再读一个文档，[部分结果](../internal/engine/callees_test.go)便能包含调用边，
`init.ts` 仍在 `Pending` 中。显式根与清单的优先级保持不变。

## 反向查找调用者

[`analysis.Callers`](analysis.md#按声明查找调用者) 的入口声明无法列出自己的调用者。冷查询交替扫描和求解，尽早发布已确认的调用边。

1. [Engine](../internal/engine/callers.go) 按快照、组件、目录、文档范围和目标语言确定可扫描集合。发布声明文件后先读齐配置。
   [CallerScan](../internal/scheduler/caller_scan.go) 从 Semantic Graph 取得声明路径和名称，结合上游提供的导入映射排列源码。
   只有导入方和目标都在可扫描源码集合内的映射才参与排序。
   先扫描从声明所在目录显式导入该名称的文件，按导入前的原名匹配。接着扫描直接导入声明文件的其他文件，
   再尝试同目录下被导入的模块，它们可能转导出该声明。每组按路径排序。
   其余源码沿用[组件入口优先](../internal/scheduler/queue.go)的顺序，组件按根路径排序，入口按声明顺序排列，剩余文件按与声明目录共享的上级目录从近到远排队。
   例如查询 `src/lib/save.ts` 时，`src/app/run.ts` 与 `src/lib/helper.ts` 同属 `src/`，按路径排序，先于 `tools/run.ts`。
   这样可以尽早看到相邻目录的调用者。每轮扫描时，[文本搜索](../internal/scheduler/search.go)可以将一小批剩余文件中首个命中声明名的文件提前交给 Frontend。
2. [Frontend](../internal/frontend/references.go) 按文档编号记录反向导入和名称出现位置，并区分调用名与普通引用。
   每次查询从 Semantic Graph 取得声明的名称和路径。沿反向导入做广度优先遍历，每跨一个模块加一跳。
   Go 按目录关联同包文件，同包移动不增加距离。JavaScript、TypeScript 和 Python 复用正向导入解析。
   扫描中新发现的导入可能接通一条更短的路径。只有首次可达或距离缩短的模块与导出名组合才向导入方继续传播，因此循环导入也能停止。
   每当反向遍历到达一个模块，Scheduler 就把映射中仍未扫描的导入方加入优先队列。每个模块只展开一次，循环和多条路径不会让同一文件重复入队。
3. [Engine](../internal/engine/callers.go) 首次发布后通常扫描到第一个新增候选就暂停。
   如果该文件没有调用，且批次和文档预算还有空位，可以再扫描一个优先候选，让转导出模块和调用方有机会一起发布。后续批次按可用名额继续建立反向索引。
   显式根、清单、反向可达的文件、同名调用和调用路径上缺失的模块占用这些名额。普通依赖可以填补空位，队列里有大量普通依赖时仍会查找调用者。
   如果还没有可编译的候选，继续扫描到有候选或范围耗尽。
4. 每批求解后，Semantic Graph 中仍缺少目标的同名调用可以通过[别名和转导出](../internal/ir/callee_imports.go)指向缺失的模块。
   Scheduler 为对应导入加票。剩余读取预算只够一批且已有此类候选时，优先求解，避免预读耗尽最后的名额。
   每次暂停或完成扫描时，显式根和清单优先，其次是反向可达或出现同名调用的文件，再考虑普通依赖。反向可达贡献一票，重复路径只更新最短距离。
   [评分](../internal/scheduler/score.go)和组件归属相同时，先选出现同名调用的文档，再选导入距离较短的文档，未知距离排在已知距离之后，最后按路径排序。

查找调用者时，下一批的容量按本批容量翻倍，受剩余文档额度限制。即使只找到少数候选，后续扫描也能覆盖更大范围，减少反复求解累计文档的次数。
文档预算按扫描和编译涉及的不同路径计数。剩余预算无法容纳整批时，先发布能完成的部分。
预算用尽后，显式根仍然优先，其余已读候选可以继续编译。仍有文档待读时，返回最近一次发布的图、`Partial` 和预算错误。

文本搜索使用 [gripgrep/match](https://github.com/yackey-labs/gripgrep/tree/v0.17.0/match) 直接匹配 `DocumentSource` 提供的字节。
按区分大小写的固定字符串和词边界查找，符号名中的正则元字符按原义处理。优先队列和组件入口先于文本搜索。
命中可能来自注释或同名声明，未命中也可能存在别名调用，只有 Frontend 建立的引用和导入证据才能推动反向搜索。
命中后立即停止当前窗口的预读。首批还有空位且没有更高优先级的导入方时，继续索引已预读的文件，
让通过命中文件间接调用目标的导入方也有机会进入首批。已读但尚未建立语义索引的文件仍列在 `Unindexed` 中。预读上限见[资源管理](resource.md#文档顺序与资源开销)。

在[转导出案例](../tests/cases/testdata/typescript/calls/late-reexport/)中，查询 `lib.ts` 的 `save` 时，先读到 `agent.ts` 和 `app.ts`，
随后在 `bridge.ts` 中命中 `save`。Frontend 先解析 `bridge.ts`，再处理之前没有命中的文件。
`app.ts` 中的 `write()` 经过 `persist` 转导出仍指向 `save`。`app.ts` 又把它导出为 `send`，于是此前扫描的 `agent.ts` 也进入求解。

在[跨模块别名测试](../internal/engine/callers_test.go)中，`lib/public.ts` 将同目录的 `save` 转导出为 `write`，`z/run.ts` 以 `put` 调用它。
上游只提供了从 `z/run.ts` 到 `lib/public.ts` 的映射。扫描入口后，反向遍历接通了从声明到入口的路径，
于是优先读取调用方。三个文件足以发布这条调用边。

导入提示只影响扫描顺序。缺少提示时继续扫描，失效的提示本身不能把文件加入编译队列。即使没有同名调用，反向可达的文档也会参与完整分析。只有 Compiler 能确认 `Calls` 关系。

会话只保留最近一个完整索引，键为该快照中可见的兼容路径集合。清单和源码分别按路径排序构成键，查询目标与实际扫描顺序不参与比较。路径增减会改变模块遮蔽，不能直接截取较大范围的解析结果。
命中索引时可从新目标直接遍历已有记录。扫描中断时，报告用 `Unindexed` 列出未覆盖的路径，保留最近发布的图，丢弃未完成的索引。
索引复用文档路径、导入关系和名称出现记录。最短距离只属于当前声明查询。单文件事实按[后续求解需要](resource.md#文档顺序与资源开销)保留。

### 按导出名追踪

对于具有明确导出名的顶层函数，[Compiler](../internal/compiler/pipeline/callers.go) 从声明和导出项提取
[`CallerDemand`](../internal/ir/caller_imports.go)。声明名用来查找同名调用，公开名用来判断哪些静态导入可能携带这份声明。

[正反例](../tests/cases/testdata/typescript/calls/caller-demand/)中，`lib.ts` 同时导出 `save` 与 `load`。
查询 `save` 时，`export *` 继续传递 `save`，`export { save as persist }` 把名字改为 `persist`。
`writer.ts` 把它导入为 `write` 并直接调用，Compiler 负责确认 `write()` 的目标。
只消费 `load` 的文件、只调用 `writer.submit` 的文件和独立的 `audit` 依赖仍参与冷扫描，均可留在编译范围之外。

- Frontend 的反向索引保留导入原名、转发名和使用方式。每次查询分别计算各模块每个公开名的最短距离。
  同一导出的更短路径可以重开搜索，另一个别名也可以独立传播。[晚到的转导出](../tests/cases/testdata/typescript/calls/late-reexport/)能接通已经扫描的调用者。
- 正向探索用 `ImportDemand` 筛选需要立即补入的静态导入，保留清单、无绑定的导入和无法排除的形式。
  反向扫描仍检查所有导入，不依赖正向筛选结果。命中名称只产生候选，确认调用始终需要绑定证据。
- 无法确定公开名时沿用模块搜索。按导出名追踪时，Frontend 对可能传递函数值的导入报告使用它的文档路径。
  即使同一文档已有更短的反向路径，晚到的别名仍可提供新的函数值使用证据。Compiler 将该文档的需求扩大到
  [`DependencyClosure`](ir/README.md#导入完整性)，沿静态导入补齐可能执行回调的依赖。其他分支继续按公开名筛选。
  对于已接纳的文档，Engine 只在需求增加时重新检查导入。Session 缓存保留反向索引，每次查询独立计算需求。

例如[导入的回调](../tests/cases/testdata/typescript/calls/caller-callback/)中，`run.ts` 把 `save` 作为实参传给 `invoke`，
必须补入定义 `invoke` 的 `helper.ts` 才能确认 `fn()` 的目标。另一份 `direct.ts` 直接调用 `save()`，
它导入的 `audit.ts` 只参与冷扫描。两条调用边都进入结果，`./audit` 保留为延后处理的导入。

[返回回调](../tests/cases/testdata/typescript/calls/returned-callback/)中，`get` 返回导入的 `save`。
经过 `return save` 后，反向路径已无法用 `save` 这个导出名筛选。此时 `app.ts` 直接调用的是 `get`，
它的返回值仍可能传给其他依赖。Frontend 因此也为 `app.ts` 报告函数值使用，让 `invoke(get())` 能补入
`helper.ts`。独立路径上的 `save()` 仍能按导出名结束追踪。
