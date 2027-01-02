# IR · 跨语言共享的语义表示

Frontend 在 `ir.Facts` 中记录源码事实，Compiler 在同一套表示中补全绑定、类型和依赖。它的图结构称为 Semantic Graph，
编译中的工作图为 `ir.Graph`，供后端读取的结果由 `ir.Result` 承载。例如跨文件转导出可以指向一份外部声明摘要。这个来源能帮助推导调用结果，
即使公共图中没有对应的外部声明节点。

[IR 包](../../internal/ir) 定义各阶段可以共享的事实、[结构化身份](../resource.md#结构化身份与图-id)和索引。[Pass](../compiler/pipeline.md) 约定何时能读取这些事实，
[Analysis](../compiler/analysis.md) 负责推导，[Scheduler](../scheduler.md#根据导入事实调度) 读取本轮仍缺少目标的静态导入，
[Backend](../backend/README.md) 决定哪些事实进入公共图。

[NodeKind 与 RelationKind](../backend/kinds.md#nodekind-与-relationkind) 体现了共享 IR 能够区分并交给消费者的语义。
判断一项中间事实需要保留多久，要看后续 Pass、Scheduler 和 Backend 还会用它回答什么问题。

## 共享分析进展

**IR 定义语义事实、事实之间的关系及其完整性规则。Semantic Graph 是这套语义模型在一次分析中的实例。**
IR 用 NodeKind 和 RelationKind 区分实体与关系，用属性记录证据。已定义完整性规则的 Kind 根据当前证据和分析级别
给出 [Gap 和 Level](#语义完整性)。同一事实可以先作为属性存在，等到目标确定后再形成有端点的边。

支持新的语言特性时，先问 **现有 IR 能否自然表达这个语言现象？** 从作用域、名称绑定、模块、类型、调用、
控制流和数据流等共性出发，找出影响符号依赖的语义差异。例如，两个同名导入中哪一个在使用位置生效，
可能取决于词法作用域，也可能取决于到达定义。语言规则决定如何选择，使用位置只需记录选中的导入项。
若现有表示会把两种需要不同处理的情况混为一谈，就用最小正反例说明差异，再调整共享表示或完整性规则。

决定是否新增 Kind 时，先看哪些组件要用这份事实回答什么问题。下表以[导入与转导出](#导入完整性)为例。

| 要回答的问题 | Semantic Graph 如何表达 |
|---|---|
| 哪个名字出现在源码的哪个位置，后续使用能否指向它？ | 需要独立身份的对象建节点。每个 Import 或 Export 项有自己的 `Ref`，即使模块尚未找到也能被引用。 |
| 它出现在哪里，依赖哪个模块，别名指向谁？ | 已有端点之间的关系建边。`occurs_in` 在声明阶段就能确定，`imports` 和 `aliases` 各自需要目标证据。 |
| 多个名字来自同一条语句，模块查到了吗？ | 共享属性记录同一次判断。各项引用同一份 `ModuleResolution`，按名称分别检查绑定缺口。 |
| 新文档会使哪次查找失效？ | 查找时探测过的候选路径由 [ModuleCache](../resource.md#跨批次复用模块匹配) 保管。缺失的候选路径无需占用 Document 节点。 |

检查表示是否完整时，可以逐步加入文档，观察已有节点的身份、边的证据和缺口如何变化。
例如模块尚未检查、缺少文档、已确认外部依赖这三种情况都可能没有 `imports` 边，只有第二种能推动文档调度。

以 [TypeScript 的 `store.save()`](../../tests/cases/testdata/typescript/calls/namespace-callees/) 为例。
Frontend 将调用关联到 `store` 的引用。Compiler 确认该引用指向命名空间导入后，将这个导入项记为调用的 `Use.Qualifier`。
这份证据能回答“从哪里找”，调用目标还要由成员解析证明。

| 本轮已知事实 | 完整性检查 | 下一步 |
|---|---|---|
| `store` 指向导入项，模块尚未加入 | 调用缺 `missing_target`，导入缺 `missing_module` | Scheduler 优先读取该导入的候选文档 |
| 模块已加入，找不到 `save` | 调用仍有目标缺口，模块缺口已消失 | 撤销该导入的调度加票 |
| 已绑定到导出的 `save` | 调用目标缺口消失 | Backend 可发布指向 `save` 的 `calls` 边 |

一处缺口还可以沿已知关系定位到另一处缺口。例如加载 `api.ts` 后，入口导入的模块缺口消失，
但 `api.save()` 的调用目标仍可能缺失。[转导出查询](../../internal/ir/callee_imports.go)沿命名空间和别名关系，
找到 `api.ts` 中仍缺模块的导出项。下一批调度使用该导出项的语句位置，入口的导入状态保持已解析。

[各组件围绕同一张图协作](../engine.md#围绕-semantic-graph-协作)。Frontend 提供源码事实和语言规则，
Compiler 运行 Pass，补全关系并按 IR 的规则评估进展。Scheduler 从成功发布的结果读取缺口，结合 Goal 选择后续文档。
局部变量、SDK 对象和 Pass 的工作表可以留在产生它们的组件内。

## 语言特有语义何时进入共享 IR

每当共享分析需要一项事实时，Frontend 就将已有的语言证据转换成该阶段能直接使用的表示（lowering）。
单文件提取时，只有脱离 SDK 的语法证据可以随 `Facts` 复用，例如 ECMAScript 的闭包捕获位置。
`ir.Extension` 中的私有数据由所属适配器解释。依赖本轮项目的 checker 和查询结果只在本次编译中使用。

以[闭包捕获](../compiler/analysis.md#闭包捕获)为例，Frontend 确定闭包创建时读取哪份存储，Compiler 在共享控制流图上查询后续写入。
两者共同决定能否复用创建点的值。对[成员调用](../frontend/typescript.md#成员选择与调用证据)，Frontend 可以先确定属性声明，
待值流和 checker 提供足够证据后再确定分派候选。声明已知、调用目标未知也是合法结果。

## 哪些语义可以共享

判断类型关系时，语言可以各自规定什么叫实现接口、成员可见或调用签名适用。
一旦有了带身份、位置和依据的关系，共享分析就可以沿关系传播。类型来自内建、库还是仓内声明，
与能否在某个位置确定类型是两个问题。一个仓内函数可以返回动态值，库的返回签名也可以指向仓内类型参数的实例。

| 问题 | 共享表示与算法 | 语言需要说明的规则 |
|---|---|---|
| 名称指向哪个声明 | 作用域、声明身份、绑定、导入与导出 | 声明提升、遮蔽、模块查找 |
| 表达式使用了什么 | `ValueExpr`、操作数、写入和源码位置 | 求值顺序、解构、隐式操作 |
| 哪次赋值可以到达这里 | `StructuredFlow`、CFG、到达定义与路径条件 | 短路、循环出口、异常与清理语义 |
| 对象有哪些成员 | `Type`、符号层次、实例化、成员选择 | 类型兼容、方法集、继承查找顺序 |
| 调用可能执行谁 | 调用位置、实参绑定、候选及其证据 | 重载选择、隐式接收者、分派规则 |

每种语言按需贡献这些事实。已有 SDK 能证明成员身份时，记录该证明即可。
需要快照内的其他材料时，使用[本轮扩展](../extension/README.md)。只有运行时才知道的目标遵循[静态分析边界](../static-analysis-limits.md)。

### 同一条循环回边

`send()` 在源码中写在重新赋值之前。它第一次执行使用 `first`，下一轮可能使用另一个函数。

```python
def run(items):
    send = first
    for item in items:
        send()
        send = next_item
```

```js
function run(items) {
  let send = first
  for (const item of items) {
    send()
    send = nextItem
  }
}
```

假设这些函数都有可见声明。两个前端都保留赋值、循环和读取顺序。
[共享控制流分析](../compiler/analysis.md#结构化控制流)把循环体末尾连回循环头。
[到达定义](../compiler/analysis.md#到达定义)在入口和回边汇合，得到两个候选。
程序实际执行几轮无需预测。若第二个赋值后直接 `return`，该路径不再回到读取点。
见 [Python 分支与回边测试](../../tests/semantics/python_reaching_test.go) 和 [TypeScript 控制流测试](../../tests/semantics/typescript_flow_test.go)。

这里可参考 Douglas Thain 的《Introduction to Compilers and Language Design》第 8 章对表达式和 CFG 的区分，
以及 Jeremy G. Siek 的《Essentials of Compilation》第 6 章对循环与数据流求解的讨论。
CodeGraph 还需要保留源码身份，才能把推导结果还原到具体使用位置。

## 什么时候需要扩展 IR

看两段期望结果不同的源码，在 SDK 提供的事实转换为 IR 后，能否继续区分它们。
比较时保持材料、分析级别和发布策略一致。若差异仍然存在，先检查读取它的[分析规则](../compiler/analysis.md)与[执行时机](../compiler/pipeline.md#按阶段定位缺口)。

以 [TypeScript 方法重载](../frontend/typescript.md) 为例，`Store.add` 有三个声明。图上需要同时回答三个问题。

| 问题 | 依据 | 如果只保留一部分 |
|---|---|---|
| 每份签名写在哪里，引用了哪些类型 | 每份 `Declaration` 的 `Ref`、范围、作用域和引用 | 只保留方法体会丢失签名上的源码依赖 |
| 两个调用是否执行同一方法 | SDK 证明的声明组与实现锚点，调用位置的 `Selection`、`CallSite` | 只按拼写找声明会把签名也当作实现 |
| 两次调用之后能访问哪些成员 | 各个使用位置的表达式与 checker 选中的签名结果 | 把所有结果都归到方法名下会混淆 `Single` 和 `Batch` |

这个例子已有足够的身份和位置，补充声明分组与候选选择即可。
如果另一种语言允许同名重载各有独立方法体，就要保留各自的目标身份。即使拼写相同，也不能套用共享实现的分组规则。

确需新增事实时，先写出两个能区分新旧表示的 case。明确事实属于单文件、当前快照、检查点还是可发布结果，
说明哪一步产生它、哪一步读取它、缺失时能否继续分析。跨检查点的事实要同步验证直接编译与恢复结果。
语言 SDK 的 AST 节点、对象指针和临时类型编号留在适配器内，跨阶段用文档位置、声明引用和逻辑符号标识。

## 语义完整性

[graph.Element](../../pkg/graph/element.go) 约定如何查询缺少的语义事实。Node 和 Edge 组合 `ElementState` 保存评估结果。
节点以 `Ref` 标识，边用端点、关系种类和源码位置标识。Level 变化不会改变身份。不同 Kind 各自定义检查规则，
已有事实用具体的 Go 字段表达。例如 Import 记录导入名，imports 边记录目标和解析依据。

请求的 `Level` 决定要执行哪些分析。元素的 `Level` 表示在已执行范围内，当前证据连续满足到了哪一级。
`EvaluateLevel` 以 `GapContext.Through` 为上限，每个 Gap 通过 `Required` 指出最早受阻的级别。
例如 O2 分析中有一条 O1 要求尚未满足，元素的完成度就是 O0。即使没有缺口，O1 分析也只能确认到 O1。
未评估或尚无规则的 Kind 保持 `Unknown`。当新证据推翻旧结论时，应当重新评估，完成度可以下降。

`Resolution` 记录目标来源和解析结果，`Gap` 表示当前级别仍缺的证据，`Level` 由缺口规则推导。
`Finding` 记录需要向调用方解释的分析结果，由 Backend 转成诊断。例如动态调用可以满足 O2 的全部检查，
同时保留 `dynamic_call`。静态导入缺少模块时，一条语句可以产生多条名字绑定诊断，
Scheduler 只按模块缺口计算一次优先级。诊断数量不能用于推断剩余的调度工作。

`Finding.Owner` 保存产生该记录的语义来源。使用位置沿用 `UseSite.Owner`，冲突的关系沿用来源端点。
同一源码范围可以包含多个使用位置，归属由产生记录的使用或关系确定。Backend 发布时按[依赖归属规则](../admission.md#局部绑定与依赖归属)
投影声明 ID，因此同一份 IR 在不同选择策略下可以有不同的公开归属。查询方式见[分析备注](../analysis.md#分析备注)。

[图遍历](../../pkg/graph/graph.go)只需要键和邻接关系。控制流和社区发现通过 `Endpoints` 读取边的方向。
分析期间，`g.Topology()` 提供以 `Ref` 为键的[共享拓扑](../resource.md#图视图与邻接索引)。
`Nodes()` 包括孤立节点，`Outgoing(ref)` 和 `Incoming(ref)` 返回原边序号。读取 `g.Edges[id]` 就能看到该位置最新的证据。
例如同一函数两次调用同一方法，两条边都要保留。为其中一次调用补充证据时，只有这条边的证据发生变化。

IR 内部的多跳查询可以向 `Topology` 借用一次定向遍历。每一步返回原边序号和对端的局部编号。
例如从派生类沿出边找基类时，类型层次用编号记录前驱，用原边序号判断这一步是否来自显式的 `extends` 子句。
反向传播声明模型时，同一条边的对端是派生类。拓扑负责编号和方向，类型层次负责判断继承和歧义。

### 导入完整性

```ts
import { foo, bar } from "./lib";
```

[声明阶段](../../internal/ir/module_items.go)只为新文档登记 Import 和 Export 节点。`occurs_in` 指向语法项所在的声明或文档，
`exports` 从公开这个名字的命名空间或声明指向 Export 节点。两种关系都能在目标缺失时确定，后续批次复用相同的源码位置、拼写和归属。

同一快照内，`ImportID{Path, Ordinal}` 标识一次模块导入。`Path` 是导入方的文档路径，`Ordinal` 是该文档原始 `Facts.Imports` 的下标。
按声明筛选导入时保留原序号。Python 的 `import audit, storage` 对应两个 ID，即使它们的源码范围相同。
源码范围用于定位诊断，调用方提供的模块映射仍使用 [`ImportKey`](../../internal/ir/resolution.go) 匹配。

上例中的 `foo` 和 `bar` 各有一个节点，共享同一个 `ImportID`。`prepare imports` 为本轮的 `./lib` 导入语句分配一份模块解析记录，
两个节点通过 `ImportSite` 共用它，各自按绑定序号读取名称绑定结果。带来源模块的转导出遵循同一规则，本地导出无需模块解析记录。
[模块匹配](../../internal/compiler/analysis/module/policy.go)按文档路径和导入序号把状态与目标一起写入 `ModuleResolution`。
此时转导出已能查到目标文档，`imports` 和 `aliases` 边要等绑定阶段根据证据生成。
Go 在绑定阶段直接解析到包根，按同一规则记录模块状态。语句位置用于模块查找，名称位置用于绑定诊断。

假设 `lib.ts` 只导出 `foo`。两个节点的模块状态都是已解析，但只有 `bar` 缺少名称绑定。
准备阶段，`Node.BoundImport()` 提供导航、类型、值或命名空间查询所需的目标。
每个使用位置只保存唯一可见的导入项 `Ref`。即使有十处 `bar()`，绑定失败原因也只需在模块解析记录中按名称序号登记一次。
准备阶段结束后，图释放临时目标集的引用。依赖发现仍能通过 `Node.ImportFailure()` 读取原因，恢复检查点后也一样。
被局部参数遮蔽的 `bar()` 没有指向这个导入项的引用，因此不会继承它的失败原因。
[完整性规则](../../internal/ir/completeness.go) 在语言 Pass 完成后、写入检查点前评估导入节点和 `imports` 边。

| 已有证据 | 缺口 | 完成度 |
|---|---|---|
| 只完成结构分析 | 模块尚未检查 | O0 |
| 本次查询主动跳过可见候选 | `deferred_module` | O0 |
| 静态模块缺少目标 | `missing_module` | O0 |
| 已找到模块，只导出 `foo` | `bar` 出现 `missing_binding` | `foo` 达到本轮级别，`bar` 保持 O0 |
| 已确认外部模块或动态路径 | 模块查找到达静态分析边界 | 本轮级别 |
| `imports` 边缺少端点或证据 | `missing_target` 或 `missing_evidence` | 至多 O0 |

O1 和 O2 对静态导入有相同的解析要求。加载保存的 IR 或恢复检查点时，按文档和导入序号恢复共享关系。
加载更多文档后，新的编译结果可以重新评估这些节点，已经发布的结果保持不变。

在 `Callers` 和 `Callees` 请求中，Compiler 按原始导入序号给出 [`ImportDemand`](../../internal/ir/demand.go)。Frontend 在当前范围内查找候选路径。
每个导入项的 `Demand` 表达对目标文档的覆盖要求。按覆盖范围从小到大分为四种。

| Kind | 含义 |
|---|---|
| `NoDemand` | 这条路径没有提出需求 |
| `NamedExports` | 只需要指定的公开名，使用目标模块中的拼写 |
| `AllExports` | 需要当前模块的全部导出。下一跳仍可根据具名导入缩小范围 |
| `DependencyClosure` | 需要静态依赖闭包。沿每一跳静态导入继续传递相同要求 |

正向追踪被调用者和反向查找调用者时，Compiler 在本次请求的 Semantic Graph 上按文档路径合并需求。路径可以先于文档接纳出现。
同级的具名需求取并集，其余情况保留范围更大的一方。合并满足交换律、结合律和幂等律。
需求随请求结束而释放，提取缓存中的 `Facts` 和发布的 `Result` 只保留各自的事实。

只有明确跳过且存在尚未参与求解的可见候选时，才会在 [ResolutionContext](../../internal/ir/resolution.go) 中留下证据。
反向引用扫描只为索引读取文档，扫描过的候选仍可被跳过。
求解时，已解析目标、外部边界和动态导入优先。其余有跳过证据的导入记为 `ModuleDeferred`，
保留结构级别和缺口，不参与 Scheduler 的缺失模块计分。需求扩大、候选进入求解或接纳失败时，重新判断该导入。

[调度查询](../../internal/ir/resolution.go)按 `ImportID` 查询 `missing_module`。例如上面的 `lib.ts` 未加入时，
两个名字对应一次模块缺口。补齐模块后，即使 `bar` 仍然无法绑定，Scheduler 也会撤销这次加票。
[直接调用查询](../scheduler.md#按声明查找直接调用)从 `Use.Direct` 或 `Use.Qualifier` 找到导入项，再从共享的模块记录取得语句位置。
`Direct` 表示使用位置直接绑定到的源码项，能产生 `binds_to`。`Qualifier` 只说明成员调用的限定符来自哪个命名空间。
[验证示例](../../tests/cases/testdata/typescript/imports/partial-binding/)保留了这种部分绑定下的调用关系。
`Result.Findings()` 在读取时生成导入诊断，并保留其他语义使用位置已有的 `FindingID`。

### 导出完整性

```ts
import { read } from "./lib"
export { read as load }
```

本地导出检查的是公开名称在当前作用域直接指向哪一项。上例中，`load` 指向导入项 `read`。
即使尚未加载 `lib.ts`，这一步也已经完整。只有导入语句报告 `missing_module`，Scheduler 只为它寻找文档。
补入模块后，图中可以沿下列关系导航。

```text
Module(api) ─exports→ Export(load) ─aliases→ Import(read) ─imports→ Module(lib)
```

带 `from` 的转导出直接使用[导入语句的解析记录](#导入完整性)。`ImportSite` 区分它与本地导出，
`Form` 区分具名、命名空间和通配符转导出。引号内的 `"*"` 仍是一个名称。

O0 记录源码项。按 O1 或 O2 检查本地导出时，尚未查找目标会得到 `unchecked_target`。
查找后，`export { absent }` 缺少同名绑定，得到 `missing_binding`。
`export default make()` 没有可以直接指向的声明，得到 `missing_target`。这两种缺口都不触发模块调度。

[语言 Pass](../../internal/frontend/ecmascript/exports.go) 将直接目标写入本轮的 Export 节点。
[导出求解](../compiler/analysis.md#模块导出表)和 [`aliases` 边生成](../../internal/compiler/analysis/module/source_items.go)
都读取 `Node.LocalExportTargets()`。准备阶段结束后，节点用 `LocalState` 保留查找结果，边保留目标。
[导出表](../../internal/ir/exports.go)按模块和公开名称索引求解结果，供导入方按类型或值查询最终声明。

### 使用位置完整性

[调用点](../../internal/ir/calls.go)通过 `CalleeReference` 和 `ReceiverReference` 分别读取被调用名称和接收者的[导入证据](../../internal/ir/discovery.go)。
例如[缺少目标模块的别名](../../tests/cases/testdata/typescript/imports/missing-module/)仍然能指向导入项，局部同名函数则指向自己的声明。
以[转导出示例](../../tests/cases/testdata/typescript/calls/reexport-callees/)为例，几个位置可以指向同一个最终声明，但经过的导入项不同。

| 源码位置 | 依赖准备阶段 | 依赖发现后 |
|---|---|---|
| `save()` | `CallSite.Direct` 借用被调用名称的 `ReferenceInput.Direct` | `Use.Direct` 指向该 Import，`calls` 指向 `persist` |
| `return save` | `ReferenceInput.Direct` 指向同一导入 | `Use.Direct` 保留导航目标，`reads` 指向 `persist` |
| `api.save()` | `CallSite.Qualifier` 借用 `api` 引用的命名空间导入 | `Use.Qualifier` 供调度追踪模块，成员名没有直接导入 |
| 局部函数遮蔽后的 `save()` | 调用点没有导入证据 | `calls` 指向局部函数 |

在 `return save` 中，`ReferenceInput.Direct` 回答源码使用了哪个导入项，`Graph.BindingFor` 返回该引用最新的词法绑定。
没有参与查找的引用可以没有绑定。查找过却没有目标的引用仍保留 `ReferenceBinding`，依赖发现可以读取失败原因。
在 `save()` 中，[Frontend](../../internal/frontend/syntax/module_bindings.go) 将 `save` 在当前文档引用表中的位置写入 `Call.CalleeReference`。
该字段从 1 开始计数，0 表示没有唯一的被调用名称。例如 `factory()()` 只有内层调用关联到 `factory` 的引用，外层调用消费内层返回的值。
在 [`store.save()`](../../tests/cases/testdata/typescript/calls/namespace-callees/) 中，`CalleeReference` 指向 `save`，`ReceiverReference` 指向 `store`。
只有接收者位置存在唯一的值名称引用时，才记录它的序号。局部对象遮蔽 `store` 时，名称仍有关联，调用没有命名空间限定符。
`store["save"]()` 等计算属性访问保留独立的成员解析路径。
Go 的同包声明可能遮蔽内建名称。补入这类引用时，[Go Frontend](../../internal/frontend/golang/scope.go) 在本轮副本中更新关联，保留缓存的单文件事实。
[Graph.CalleeBinding](../../internal/ir/calls.go) 沿引用序号读取最新绑定。分类后，`CallSite.Callee` 与名称引用共享这条绑定，调用分派另行确定实际执行的目标。
源码区间用于定位名称。[调用与引用的去重](../compiler/pipeline.md#调用点完整性)依据它们是否共享这条绑定。
`Graph.Invocation` 在依赖发现时提供这次调用的 `Use`，关联随文档的发现输入一起释放。

[Use](../../internal/ir/use_completeness.go) 表示一次源码使用。`AddUse` 在候选集确定后记录 `CrossDocument`，
供角色细化、导航选择和解析统计共用。每份绑定有自己的 `Roles`。目标已知、角色尚未确定时，可以先证明 `uses` 关系。

以 [Go 示例](../../tests/cases/testdata/go/references/name-roles/) 的 `return local + remote` 为例。
`local` 和函数在同一个文件，`remote` 声明在相邻文件。两者都已完成名称绑定。

| 普通名称 | 最早需要角色的级别 | 刚发现依赖时的完成度 | O1 细化后 | O2 细化后 |
|---|---|---|---|---|
| `local` | O2 | O1 | `uses` | `reads` |
| `remote` | O1 | O0 | `reads` | `reads` |

当请求覆盖所需级别时，只要有一个绑定缺少角色，就产生 `missing_role`。同一位置只要有一个目标跨文件，
所有候选都需要在 O1 细化。已确定的读、写和类型角色保留各自的证据。闭包捕获单独检查，即使 O1 可以推迟普通名称的读取细化。
[阶段测试](../../internal/compiler/pipeline/passes_test.go)核对细化前后的完成度。

没有仓内绑定时，静态目标未解析产生 `missing_target`，当前不支持的形式产生 `missing_evidence`。
已确认的外部、内建和动态边界无需补充仓内角色。这些完整性检查用于选择分析工作，不会额外生成用户诊断。

### 直接类型别名完整性

`type Item = Entry` 需要回答一个问题，右侧的 `Entry` 指向哪里？[别名节点](../../internal/ir/type_aliases.go)
用 `AliasBinding` 保存这一跳的结论。唯一的仓内目标通过边序号定位，目标和置信度直接从 `aliases` 边读取。
成员查找与完整性检查共用这份绑定，恢复检查点时保留原来的边序号。

| 对右侧名称的判断 | 缺口 | 节点完成度 |
|---|---|---|
| 唯一仓内类型 | 无 | 本轮级别 |
| 已确认内置或外部来源 | 无，止于仓库边界 | 本轮级别 |
| 没有可绑定的类型 | `missing_target` | O0 |
| [多个候选](../../tests/cases/testdata/typescript/types/ambiguous-alias/) | `ambiguous_target`，保留各条 `uses_type` | O0 |

规则只覆盖参与名称求解的直接别名。联合类型、带实参的类型和类型参数等没有这种绑定时保持 `Unknown`。
`aliases` 边与 `imports` 边同样检查端点和证据。`type A = B` 与 `type B = A` 的两跳都可以有证据，
但沿环找不到最终声明。[链式查找](../compiler/analysis.md#直接类型别名)单独处理终点和环。

## 声明签名

[`Node.Signature()`](../../internal/ir/signatures.go) 在准备阶段提供声明的形参和结果类型。
读取时用声明自己的 `Ref`。[重载](#声明与符号身份)的多份声明可以共享一个 Symbol，各自的签名仍属于各自的节点。
没有提供签名时返回 `nil`。已知的空签名和某个槽位的类型未知都能单独表达。

以 [`keep<T extends Row>(item: T): T`](../../tests/cases/testdata/typescript/calls/declaration-signatures/) 为例，
声明保留 `T`，两个调用点分别推导出 `Row` 和 `Draft`。实例化结果留在对应的表达式上。
[签名查询](../compiler/analysis.md#按需读取签名)按需提供证据，缺少签名本身不会产生调度缺口。

`FinishPreparation` 清除节点上的签名。Go 的结构类型可能携带适配器数据，签名不进入检查点。
下节的返回摘要记录函数体的可达出口，调用解析仍要读取它。

## 函数返回摘要

例如[工厂返回回调](../../tests/cases/testdata/typescript/calls/factory-returns/)时，调用者需要知道哪些返回表达式可达、是否存在无值出口。
Frontend 用 `FlowBody.ResultOwner` 标明函数体对应的声明。Compiler 按需求解文档，成功后将
[函数摘要](../../internal/ir/function_summary.go)写到声明节点的 `Summary`。接收者推导和调用解析通过同一个 `Ref` 读取。
没有独立声明的内联回调只在 `Preparation` 中按表达式位置保存，供 Frontend 推导使用。

| `Coverage()` | 可达出口提供的证据 |
|---|---|
| `UnknownReturns` | 没有摘要，例如尚未求解或存在无法建模的控制转移 |
| `NoValueReturns` | 已分析，未找到可用的返回表达式 |
| `PartialReturns` | 有可用的返回表达式，也有可能缺值的正常出口 |
| `CompleteReturns` | 存在返回表达式，所有正常出口都提供值 |

覆盖情况由摘要推导。即使每条路径都返回值，递归调用仍可能无法确定目标，异步函数仍有包装边界。
这些结论只在[调用解析](../compiler/analysis.md#函数摘要)结束前有效，不能直接决定声明的分析级别。

## 物理归属

接纳第一份 `src/lib/run.go` 时，图中登记 Document 和沿途的 Directory。再接纳 `src/lib/read.go` 时，
两份文档共享 `DirectoryRef("src/lib")`。根目录 `.` 没有父节点。目录与文档使用不同身份，
Gitlink 和符号链接保留自己的 Document 身份。每一级 [`located_in`](../../internal/ir/directory.go) 只指向直接父节点。

```text
Run → src/lib/run.go → src/lib → src → .
```

`AnalysisScope.DocumentsIn` 只列出该目录下已经接纳的直接子文档。
[Go 的导入绑定](../../internal/frontend/golang/imports.go)从这些文档中选择可导入的包，跳过测试文件和其他语言的文件。
目录本身不确定包名，也不决定可见性。

Document、Directory 和物理归属没有独立的 Gap 规则。例如 `run.go` 的导入尚未绑定时，
缺口留在导入位置。即使物理路径已知，Scheduler 仍可根据该缺口继续寻找目标。
`Incoming` 和 `Outgoing` 按需从文档路径和声明位置还原物理边。
`SourceEdges` 只遍历有编号的源码关系，物理边不占用源码边编号。发布时按实际可见的两端计入[关系和证据预算](../resource.md#关系存储)。

## 事实的生命周期

[`ir.Graph`](../../internal/ir/graph.go) 组合了三类数据。判断一条信息归谁持有，可以先问两个问题。
发布结果需要它吗？能从已有事实重新算出它吗？

| 持有者 | 例子 | 生命周期 |
|---|---|---|
| `Result` | 文档、节点、边、证据、符号组、绑定、使用点与缺口 | 求解完成后可独立校验、序列化和发布 |
| [`Index`](../../internal/ir/index.go) | 双向邻接索引、边序号、证据总数、命名空间根、成员和构造器查找表 | 随事实更新，可从同一份 `Result` 重建 |
| `Analysis` | 本轮作用域、到达定义、导出表、调用解析与预算 | 由使用它的分析阶段持有，随阶段或本轮求解结束释放 |

例如，`Contains` 边记录类型声明与成员的关系。写入这条边时，`Index` 按成员名登记目标，
供后续 Pass 查询。恢复检查点时，`buildIndex` 按原顺序扫描已有边，复用相同的登记逻辑，
保持边序号稳定。Backend 只需从 `Result` 获取发布视图。

反向扫描时，[源图的 DocumentScan](../resource.md#单文档事实的存储) 可以复用尚未接纳的单文件事实。
这些文件不会提前注册节点、模块或声明。求解副本和检查点都不携带扫描状态。

文档接纳后，`DocumentRef(path)` 标识图中的节点，`Result.Files[path]` 保存该节点关联的单文件 Facts。
同一路径只登记一次。节点记录语言、名称和源码范围，较大的 Facts 由文档表持有。
例如，发现依赖时可以读取 `main.ts` 的导入语句，此时图中还不需要有导入目标或声明节点。

文档相关的信息按复用范围存放。

- 单文件提取产生 `Facts.Manifest` 和 `Facts.ImportConfig`。同一份提取结果可以在多个批次中复用。
- 文档接纳时，[模块索引](../../internal/ir/providers.go)登记模块根、包名和输出目录。包名与输出目录通过 `DocumentRef` 找到配置文档，
  Frontend 再从该文档的 Facts 读取入口声明和路径匹配规则。
- `AnalysisScope.DocumentTags` 按文档路径保存当前标签策略的分类结果。后续求解沿用这些标签，同一份 Facts 在另一个 Batch 中可以有不同标签。
- [声明 Pass](../../internal/ir/nodes.go) 按文档处理待登记的声明。路径和内容在一次请求内固定，
  声明节点、单文件声明组和[仅由该文档决定的结构边](#声明与符号身份)随图保留。新文档的加入顺序与 Frontend 的路径排序互相独立。

例如先读 `app.ts`，再读它导入的 `lib.ts`。第二次求解沿用 `app.ts` 的声明和源码证据，只登记 `lib.ts` 的声明。
两次求解共享文件的 Module 身份和[导入导出项的源码事实](#导入完整性)，各自持有导入项的绑定和签名推导结果。补入 `lib.ts` 后，先前发布的导入缺口仍属于第一份结果。
见[分批求解测试](../../internal/engine/discovery_test.go)和[声明复用与回滚测试](../../internal/ir/declarations_test.go)。

[开始求解](../../internal/ir/graph.go)时，已保留的节点、关系和证据计入本轮预算，每项只计一次。
[中间求解](../resource.md#文档顺序与资源开销)隔离可变的节点表和关系表。

[普通 CFG](../resource.md#控制流图的生命周期) 在求完到达定义后释放。带守卫的基本块保留到路径条件求解完成，
表达式缓存在进入调用解析前释放。直接构建和检查点恢复共用这个边界，释放缓存不重置已经消耗的分析步数。

| 持有者 | 保存的内容 | 复用边界 |
|---|---|---|
| [`ir.Facts`](../../internal/ir/facts.go) | 单文件声明、作用域、表达式与源码范围 | 同一份材料可跨构建复用 |
| [`ir.ResolutionContext`](../../internal/ir/resolution.go) | 已接纳的模块配置索引、调用方提示和本轮仓外来源规则 | 跨批共享配置索引，按本轮可见文档求解绑定，调用解析前释放工作图中的上下文 |
| [`ir.Graph`](../../internal/ir/graph.go) | 已接纳的文档节点和 Facts，求解时补充声明与关系 | 跨批保留文档与目录，派生关系按本轮证据重新求解 |
| [`ir.Preparation`](../../internal/ir/graph.go) | 带守卫的 CFG、类型收窄和成员查询状态 | 依赖输入准备完成后连同表达式求值缓存释放 |
| [`ir.Node.Signature()`](#声明签名) | 声明的形参和结果槽位 | 完成依赖输入准备后释放 |
| [`ir.Node.Summary`](#函数返回摘要) | 可达返回表达式、异步和无值出口 | 随声明节点进入检查点，调用解析结束后释放 |
| [`ir.CallClassification`](../../internal/ir/calls.go) | 无名称绑定的类型转换位置 | 调用分类结束后释放 |
| [`ir.CallResolution`](../../internal/ir/call_resolution.go) | 名称、类型层次、反向调用索引，以及 [调用输入](../../internal/ir/call_plan.go) | 调用解析、阶段校验和调试输出结束后，与 `Graph.Selections` 一起释放 |
| [`ir.CallSite`](../../internal/ir/calls.go) | 词法绑定、直接导入或命名空间限定符、目标、来源和[调用点完整性](../compiler/pipeline.md#调用点完整性) | 依赖发现把目标交给 `Use.Bindings`，被调用名称的引用通过 `Graph.Invocation` 读取该调用 |
| [`ir.DiscoveryInputs`](../../internal/ir/discovery.go) | `Graph.Discovery` 中每份文档的语言规则，以及各引用位置的词法绑定、直接导入项、参与标记和补充来源 | 绑定时按文档创建，依赖准备时补齐，发现使用后逐文档释放 |
| [`ir.EmitIndex`](../../internal/ir/emit_index.go) | Selection 和 Emission 共用的精简语法、源码、实体、边和导航记录 | 直接构图时保留到 Emission 结束 |
| `ir.View` | `EmitIndex` 以及[位置查询](../backend/README.md#按源码位置查询)和序列化所需的声明组、绑定、使用记录和诊断 | 随 `SemanticIR` 保留，可按不同准入策略重复发布 |
| [公共 Graph](../backend/graph.md) | 已发布的节点、关系、证据和三层索引 | 每次成功构建独立发布，后续构建保留旧结果 |

同一份单文件事实可以同时参与不同快照。例如一个快照把 `lib.Run()` 识别为仓外调用，
另一个快照加入了 `lib/go.mod` 和实现，就能绑定到仓内声明。两次编译各自维护来源判断。
[Go 的预声明名称](../frontend/go.md#引用与类型线索)在单文件 Facts 中保留候选声明序号和使用位置。
同包声明或导入产生遮蔽时，只在本轮文件表中补入对应引用，缓存中的原始引用序号保持不变。

同一份文档的解析输入可以有多个读者。[工作图](../../internal/ir/document_facts.go)第一次裁剪输入时浅拷贝文件表，
仅替换当前副本中的字段。后续阶段沿用这张私有表，源图和其他求解副本仍可读取原始事实。

| 时机 | 当前读者保留的事实 | 释放边界 |
|---|---|---|
| 一次性构建接纳文档 | `Facts.ForAnalysis` 按分析计划选择输入 | 当前副本放开探索用的语句树，O0 还放开流分析输入和预声明名称候选。提取缓存仍可服务其他级别 |
| 单文档的到达定义求解完成 | 到达定义、函数摘要、返回位置和仍需计算路径条件的 CFG | [Collector](../collector.md#文档求解完成时) 逐文档放开本轮结构化控制流，包括接收者提前查询的文档 |
| 依赖准备 | 引用、调用与直接导入的关联 | 每份文档查完名称与限定符后放开词法表，全部文档处理完成后放开外部名称解析器 |
| 准备结束 | 源码、声明、调用和引用等有序证据，O1 和 O2 还保留解析调用所需的值流 | 工作图放开推导语法和其余准备输入。还没有私有文件表时直接投影 |
| 调用解析结束 | 依赖发现继续沿用原有调用和引用序号 | 直接求解和检查点恢复都由 `documentFlows` 释放私有文件表中的流分析输入。`Graph.FinishResolution` 同时释放到达定义和成员选择等工作数据 |

文件表中的切片、映射和指针可能仍指向其他读者共享的内容。释放时只解除当前持有者的引用。
例如，两个工作图从同一源图开始求解，先完成的工作图可以放开值流，另一份工作图仍可解析调用。
已经求出的导入关系和证据继续决定边的 Level，释放值流不会产生新的 Gap。见[文档所有权测试](../../internal/ir/document_facts_test.go)。

后续 Pass 读取已求解的调用目标和引用绑定，分析计数继续累计。`Analyze` 和 `Compile` 都从 `Result` 构造 `EmitIndex`。
`EmitIndex` 是后端按文档路径、实体引用和边序号读取已求解结果的只读视图。
它与持久化格式共用精简的声明和使用位置记录，后端无需回调求解器，也不会通过完整 `Facts` 留住语言扩展。
`Compile` 和 `ResumeSemanticIR` 返回的 `SemanticIR` 可以长期持有。它们与分析结果共享不可变的源码、
实体、边和证据，按原序号保留发布与导航所需的语法字段。建图时的关系去重索引随本轮编译结束释放。Batch 仍可独立缓存单文件事实用于补料。

以 [`item.save()`](../compiler/README.md#追踪一次方法调用) 为例，只有调用方时就能记录调用位置。
补入 `model.ts` 后，同一位置可以绑定到 `Session.save`。位置没有改变，目标和证据随本轮材料变化。

## 跨进程复用

需要在另一个进程中发布同一份分析结果时，用 [`Compile`](../../internal/engine/semantic_ir.go) 接收与 `Analyze` 相同的快照、文档和选项。
两者共享文档校验和提取流程。解析失败保留诊断，不占用已接纳的文件数和源码总字节预算。
空批次沿用初始空图的报告，分析级别为空。`Compile` 在分析、依赖投影和诊断收集完成后返回只读的 `*SemanticIR`。普通 `Analyze` 直接进入
[Selection 和 Emission](../backend/README.md)，无需编码。

```go
// 写入一个完整产物，w 为 io.Writer。
func analyze(ctx context.Context, w io.Writer, snapshot string, docs []codegraph.Document, opts codegraph.Options) error {
    analyzed, err := codegraph.Compile(ctx, snapshot, docs, opts)
    if err != nil {
        return err
    }
    return analyzed.Encode(ctx, w)
}

// 另一进程只需读取该产物，r 在产物末尾返回 EOF。
func publish(ctx context.Context, r io.Reader) (*codegraph.Graph, error) {
    analyzed, err := codegraph.DecodeSemanticIR(ctx, r)
    if err != nil {
        return nil, err
    }
    return analyzed.Publish(ctx, nil)
}
```

`Publish(ctx, nil)` 沿用保存的发布策略。要在同一份 IR 上再次选择实体，可传入 `AnalysisAdmission()` 或自定义
`*AdmissionPolicy`。只有 `NodeKinds`、`GlobalVariablesOnly` 和 `IncludeDependencyBridges` 生效。
例如 `&AdmissionPolicy{}` 选择全部种类，显式空的 `NodeKinds` 不选择任何种类。
材料范围、解析标签、分析级别与预算在编译时确定。改变这些条件需要重新编译。
每次发布重新构建三层索引，通过 `Graph.Report()` 读取编译诊断和本次发布的统计。
发布取消或超限后仍可复用原 IR。

[产物](../../internal/ir/artifact.go)保留实体、声明组、绑定、Use、缺口、导航记录、边及其逐条证据。
语法表和边保持原序，确保同一位置的多次使用各自关联正确的诊断和边。
解码时校验路径、范围、引用和表下标，重建行表和符号反向索引，供位置查询和发布共享。
文档和祖先目录的标签、语言回退值以及解析失败信息随产物保存。恢复无需源码目录、语言 SDK、标签回调或运行时缓存。
完整产物由 `DecodeSemanticIR` 读取，发布时生成公共图。

**完整产物和检查点都含已接纳文档的源字节，请按源码保护。** 两者使用带阶段和版本头的 Go gob 格式，仅用于可信来源和匹配版本的读写端。
未知版本、数据截断或校验失败会返回错误。编码失败时应丢弃已写出的部分内容。

## 恢复依赖分析

[`WriteSemanticCheckpoint`](../../internal/engine/semantic_checkpoint.go) 在[调用解析](../compiler/pipeline.md#调用解析的证据)前保存检查点。
例如 `Run(Work)` 的名称绑定已经指向声明，`Run` 中的 `f()` 仍没有调用目标。恢复后先解析 `Run`，
再沿形参位置连接实参 `Work`，最后为 `f()` 生成指向 `Work` 的调用证明，证据位置保留在注入点。

```go
// 第一个进程写入检查点。默认级别为 O2，也可以指定 O1。
func checkpoint(ctx context.Context, w io.Writer, snapshot string, docs []codegraph.Document) error {
    return codegraph.WriteSemanticCheckpoint(ctx, w, snapshot, docs, codegraph.Options{})
}

// 第二个进程从检查点恢复，写出完整的 Semantic IR，供第三个进程用上面的 publish 发布。
func resume(ctx context.Context, r io.Reader, w io.Writer) error {
    analyzed, err := codegraph.ResumeSemanticIR(ctx, r)
    if err != nil {
        return err
    }
    return analyzed.Encode(ctx, w)
}
```

`ResumeSemanticIR` 读取单份以 EOF 结束的检查点，按原分析级别和剩余预算执行[调用解析和依赖分析](../compiler/pipeline.md#编译顺序)。
恢复时按已有边的顺序重建索引并统计已用证据。显式继承子句的导航记录复用原边，新增边和证据各自占用预算。
同一批次的语言单元共享分析预算，按 Pass 的实际执行顺序计量。例如，TypeScript 的控制流准备先于 Go 的调用解析。
超限时，[预算错误](../analysis.md#构建预算)中的 `Used` 是首个被拒操作之前的用量，`Adding` 是该操作申请的增量。
取消、校验失败或超限时丢弃本轮结果，可以重新读取检查点。修改分析级别或预算需要重新生成检查点。
`O0` 仅构建声明结构，写入检查点会返回错误，可直接用 `Compile` 生成完整产物。

### 调用解析前的保存点

完整产物与检查点共用 [`graphRecord`](../../internal/ir/artifact.go)，保存源码、语法表、声明、绑定、资源引用、已有边与缺口。
类型层次建立时已为显式继承和实现子句生成 `Use` 和结构边。此时调用、引用和资源尚未生成 `Use`，
也没有最终的导航记录。不能根据 `Use` 是否为空判断阶段。

[`resolutionRecord`](../../internal/ir/call_checkpoint.go) 保存[编译单元和调用操作序列](../../internal/ir/call_plan.go)、
名称和函数值绑定，以及[经过类型检查的应用](../../internal/ir/checked_calls.go)和[模块语言](../../internal/ir/module_calls.go)的调用操作数。
保存的工作量区分绑定证明、边证据、类型步数和数据流步数。
文档标签随发布输入保存，恢复实参绑定前交回分析作用域，以区分测试代码与生产代码。

直接编译与恢复共用[类型层次分析](../../internal/ir/hierarchy.go)。从显式子句的 `Use` 读取所属声明和绑定目标，
按子句序号取回源码区间，定位原始边。多个证明可以指向同一条边，不同位置的子句按原边序分别保留。
类型层次按边序号标记哪些边来自显式子句，沿共享拓扑遍历时只读取已标记的边。
方法契约推导出的 `implements` 没有对应的子句，不能参与基类查找。恢复时根据绑定重新生成标记和邻接索引。

[逐文档记录](../../internal/ir/discovery_checkpoint.go)按路径顺序写入，每次只需为一份文档整理输入。

- 调用保留原序号、所属声明、名称和计算表达式区间、语法线索、仓外准入判定与来源。类型转换会使序号跳号，另存排除数量核对完整性。
  恢复时核对 `CalleeReference` 的范围、引用种类和名称区间，再沿该序号将 [CallSite.Callee](../../internal/ir/calls.go) 关联到 `Result.Bindings` 中的记录。
- 成员选择保留接收者身份、已知空选择、成员与属性、联合或交叉类型的分支。值流保留操作数、写入和到达定义。声明节点携带[函数返回摘要](#函数返回摘要)。
  按保存的来源和分析计划重新评估调用点的初始 Level。直接目标、实参索引、接口分派候选和回调缓存都由恢复后的分析产生。
- 引用按文档和原序号从同一张绑定表恢复 [ReferenceInput](../../internal/ir/discovery.go) 中的绑定序号。检查点只为词法绑定无法判断来源的位置保存补充证据，
  如内建成员或外部模块。已知绑定与补充来源冲突时，读取端拒绝该记录。参与标记、所属声明和修饰目标随引用保存，类型用途和调用诊断规则按文档保存。
- [直接导入](../../internal/ir/module_items.go)依赖词法作用域和到达定义。检查点随引用和继承子句保存 `Direct`。
  恢复时沿 `CalleeReference` 读取具名调用的直接导入，沿 `ReceiverReference` 检查接收者名称、角色和区间，再从它的直接导入恢复命名空间限定符。
  只有缺少相应关联或引用被跳过时，调用记录才可携带 `StandaloneImport` 或 `StandaloneQualifier`。
  恢复时核对导入项归属和使用形式，拒绝重复记录和跳过的引用携带的导入项。绑定失败原因从 Import 节点读取。
- 资源目标由恢复后的 `BindResources` 在同一批文档中查找。

读取端在进入共享 Pass 前核对文档、原始序号、来源、所属声明、目标和证据，拒绝阶段不符或表项损坏的输入。
直接构建在内存中交付这些事实。恢复时不读工作区，无需语言 SDK、适配器实例、词法表或类型推导缓存。
两条路径按相同顺序追加使用和诊断，保持 `FindingID` 与使用位置的对应关系。见[阶段测试](../../internal/engine/semantic_checkpoint_test.go)
和[跨进程对照](../../internal/engine/semantic_ir_test.go)。

## 声明与符号身份

例如 `item.ts` 中两段 `export interface Item` 分别声明 `title` 和 `id`。
`app.ts` 导入 `Item` 后，`run(v: Item)` 的类型注解使用了一个符号，导航时需要找到两段声明。

| 概念 | 本轮身份 | 负责的事实 |
|---|---|---|
| [Declaration](../../internal/ir/facts.go) | `DeclarationRef(文件路径, 声明序号)` | 一个源码声明及其名称、范围与词法归属，作为导航和证据端点 |
| [Symbol](../../internal/ir/symbols.go) | `SymbolID.Anchor` 取声明组的首个 Ref，独立声明以自身为锚点 | 一个逻辑目标和它的全部声明，供绑定判等、具名类型和成员查找使用 |
| [Use](../../internal/ir/use.go) | 文件路径、语法表与原始序号 | 一次使用及其所属声明、直接导入项、解析状态和逐条绑定证据 |

判断一条关系能否跨批复用，先看它依赖哪些输入，再看补入新文档能否改变结论。
每个声明从所属文档获得一条 `declares` 边，从直接词法父声明或文档获得一条 `encloses` 边。
有父声明时，父声明到成员的 `contains` 也由同一份源码确定。这些边随声明一起登记，校验或预算检查失败时整批增量都留待重试。

Frontend 用 [`Facts.Namespace`](../../internal/ir/namespace.go) 指明文档的组织根。源码声明可以直接充当根，
也可以由语言根据路径、包名等信息生成 Module 或 Package。声明 Pass 同时登记 `in_namespace` 和根到普通顶层声明的 `contains`。
多份 Go 源码可以共享一个 Package，各自保留 `declares` 和 `in_namespace` 的位置与证据。空的 Python 包初始化文件也会贡献根节点。
跨文档的父包关系、限定名和接收者归属取决于本轮已接纳的材料，见[命名空间组织](../backend/namespaces.md#构建与名称解析)。

[TypeScript 前端](../../internal/frontend/ecmascript/syntax.go)把 SDK Binder 确认属于同一符号的接口声明序号写入
`Facts.DeclarationGroups`。[Graph](../../internal/ir/symbols.go) 登记声明时建立反向索引。
不同作用域的同名接口仍然独立。查找 `v.title` 时先查所有声明的直接成员，再沿基类查找，
因此一段声明里的直接属性可以遮蔽另一段引入的继承属性。

TypeScript 函数和类方法的重载签名和唯一实现也共用一个符号。[前端](../../internal/frontend/ecmascript/syntax.go)把实现放在声明组首位，签名按源码顺序跟在后面。
每个签名仍保留自己的源码范围、参数作用域和类型依赖。[成员查找](../../internal/ir/hierarchy.go)和按方法名查找候选时只使用实现。
[普通函数](../../tests/cases/testdata/typescript/calls/function-overloads/)在词法作用域和模块导出中只绑定实现。合并接口的各段声明仍各自提供成员。

在每个查找空间内，绑定按逻辑目标判定歧义，导入项、导出项等独立实体沿用各自的 Ref。
到达同一 Ref 的多条路径取最强证据。不同声明分别保留置信度和预算开销，共用符号不会补强较弱的路径。
同一位置的多个 `exact` 目标只有指向不同实体时才构成 `conflicting_binding`。

在[跨文件示例](../../tests/semantics/symbol_identity_test.go)中，O1 和 O2 都记录一次已解析的跨文件类型使用。
`TypeUse` 的 `binds_to` 指向本地导入项，`run` 的两条 `uses_type` 分别指向原始接口声明。
通过相对路径直接导入时，若 checker 确认同一符号的所有声明都是该模块内的接口，
显式注解下唯一的直接数据属性可以获得 `exact` 读取证据。转导出、混合声明和继承属性不适用这条规则。

声明组至少含两个有效序号，每个序号只能出现一次。注册时拒绝越界、重复或交叠的声明组。
[Graph.Verify](../../internal/ir/verify.go) 在交出只读视图前核对符号锚点和反向索引、使用位置、绑定目标和关系端点，
并检查仓内解析状态是否与独立目标数一致。外部和内建使用没有仓内绑定。
校验只检查分析计划保留的事实，允许未解析使用和空角色集合。失败或取消时不发布本轮结果。

## 分支与路径条件

[StructuredFlow](../../internal/ir/structured_flow.go) 属于 `Facts`。第一项是模块，后续各项是独立执行的函数或类体。
每项按求值顺序保存读写、分支、循环、异常处理、跳转和失效操作。
`FlowTry` 保存保护体、有序的处理分支、正常完成分支和清理操作。`MatchSubgroups` 区分按子组处理与首次匹配。
`FlowHandler` 保存筛选动作、分支体及是否接收所有剩余异常。`FlowAssume` 在已选中的路径上引入谓词，不生成额外的真假分支。
[ControlFlow](../../internal/ir/flow.go) 属于本轮 `Graph`。共享的[建图算法](../compiler/analysis.md#结构化控制流)为这些操作分配基本块，
按执行路径连接边，并保存可达的返回值位置。后续分析只读取 CFG。

[Guard](../../internal/ir/flow.go) 记录词法绑定、类表达式位置和 [InstanceTest](../../internal/ir/conditions.go)。
`Positive` 表示该路径肯定或否定类测试。`Target` 在本轮绑定完成后指向已解析的类。
只有已绑定的测试参与[路径条件](../compiler/analysis.md#控制流与类型收窄)传播。

`FlowCondition` 保存到达一次读取的所有路径共同证明的测试。`Graph.Conditions` 按文件与读取位置保存这些事实。
Python 从肯定测试提取接收者实例。TS / TSX 直接由 SDK 提供使用点选中的声明。

## 共享索引

控制流和语义关系通过同一份[图视图契约](../resource.md#图视图与邻接索引)提供节点键、出边和入边。
例如 `FlowGraph` 在遍历时为分支补上来源块，`EmitIndex` 以 `EdgeView` 提供发生位置和证据。

[Pipeline](../../internal/compiler/pipeline/compiler.go) 完成全部阶段并通过 [IR 校验](#声明与符号身份)后，Engine 汇总统计和诊断，按产物选择[只读视图](../../internal/ir/view.go)。
视图复用已完成的索引，查询返回的指针和切片与索引隔离。不同消费者可以按需遍历，不必复制整张图。
按文件遍历 `Uses` 可以检查全部使用，通过 `Syntax` 读取原文位置。`UseSpans` 只扫描指定文件的范围，
命中后再用 `Use` 复制该条记录和分析时关联的诊断。扫描返回的编号仅在当前视图的该文件内有效，
与 `UseSite.Ordinal` 在原始语法表中的下标含义不同。
生成导航节点时只需遍历 `Occurrences`，用其中的边编号回查同一份证据。补料重新编译，上一轮视图保持有效。

语义图以 Node 统一表示 Directory、Document、源码声明及合成实体，分别在接纳文档、登记声明和语义推导时加入。
Ref 表达身份来源，与实体是否组织成员无关。Namespace 是同一 Node 的成员组织视图，
Package/Module、显式 Namespace 和 Class 通过相同视图按名称查找成员。源码贡献由 `declares` 边记录。跨文件接收者归属
在绑定后补入。继承查找在直接成员之上遍历已绑定的 extends。
词法作用域、名称遮蔽和导出规则由语言实现解释，不由 contains 自动推导。

`AnalysisScope` 包含本轮材料及解析上下文。`Scope` 是源码可见范围，`Binding` 是该范围的名称绑定。
`Analysis.Reaching` 按文档记录各读取位置与模块出口的定义，`Facts.Lexical` 始终只保留可复用的作用域信息。
[登记源码声明](../../internal/ir/nodes.go)时，IR 根据声明签名记录 `Node.Callable`，并结合词法作用域和声明归属，
为普通变量和常量确定 `Node.Local`。例如 namespace 直属块中的声明可属于该 namespace，嵌套块中的普通变量则属于局部。
`InitializerOwner` 只为局部变量或常量提供可调用的直接父声明。是否把初始化依赖归给它，由[发布策略](../admission.md#局部绑定与依赖归属)决定。

语言适配器逐项记录 `ImportBinding.Form` 和 `ExportItem.Form`。没有分项的导入语句使用 `Import.Form`。
[`ModuleItems`](../../internal/ir/module_items.go) 将形式与名称分别写入 `ModuleBinding`，目标按本轮材料解析。
`Result.ModuleResolution` 按语句读取模块状态和准备阶段的匹配目标，`Analysis.Exports` 保存每个模块的公开名称及目标。
模块语言通过 `Node.BoundImport()` 按导入项区分导航、类型和值目标。[Go 前端](../frontend/go.md#声明与组织)在需要解析包时从 `imports` 边查找导入目标。
`ir.Graph.Resolution.Hierarchy` 引用同一份结构关系，供类型使用、方法契约、引用、调用和分派查询。
[单文件作用域分析](../frontend/README.md#单文件作用域分析)产出的 `Facts.Lexical` 供引用、调用和接收者类型线索共享。
普通函数调用复用名称绑定结果。即使未提取到词法父级，也不能据此推断名称在顶层可见。
未知局部绑定仍需阻止同名回退，未证明的动态行为以局部缺口表达。

[资源规则](../resources.md)从单文件调用参数中提取本轮路径引用。资源 Pass 将引用绑定到已接纳的 Document，
再由 `dependency.Finalize` 将依赖及导航记录写入 `Result`。规则只作用于本轮构建，提取缓存和已发布的图保持不变。

`Graph.AddEvidence(key, proof)` 接收一条证据，返回边在当前图中的序号。批量提交的结构关系用 `EdgeProof` 携带这两个值。
`EdgeKey` 由来源、目标、关系种类和关系出现的源码位置组成。同一个调用点可以有多份证据，
例如调用处的类型信息与另一份文件里的实参绑定。`Edge` 保留去重后的全部证据，置信度取其中最强的一份。
另一行对同一目标的调用有独立的边。见[关系存储](../resource.md#关系存储)。

Document 的组织根发布为 `in_namespace`，根可为源码声明或合成实体。路径的组织语义留在语言适配器。
按名称查找成员和按类查找直接构造器的索引都从 `contains` 边构建。恢复检查点时，后续求解复用同一套索引构建逻辑。

### 反向调用索引

Semantic Graph 保存语义事实，索引用于加速查询。可从已有事实推导的关系尽量在使用时计算。
例如，`CallSite.Targets` 给出调用目标，`ValueFlow.ParameterSites` 保留形参入口与原始槽位，
`ValueFlow.Arguments` 保留调用位置的实参。回调分派只需要反向找到同一声明的调用者。

[ArgumentIndex](../../internal/ir/arguments.go) 按声明 `Ref` 汇集调用位置，每个可追踪的形参入口指向这份列表和自己的槽位。
一个函数有 P 个可追踪的形参、C 个符合条件的直接调用，索引保存 P 个入口和 C 个位置。
`Lookup(entry)` 借用调用列表，`At(i)` 组合出第 i 次调用的 `ArgumentBinding`，读到该实参时才查询原始表达式。
分派结束后随 `CallResolution` 释放。局部形参和实参没有新增公共节点。

## 表达式、值、类型与绑定

[ValueExpr](../../internal/ir/expressions.go) 只记录适配器提供的操作、输入位置、选择器位置、名称和限定名。
[Type](../../internal/ir/values.go) 独立表示类型，保存可空性、容器层次和成员过滤条件。
分析器替换或投影类型时，直接沿用外层类型的修饰信息。缺少表达式操作也可以有成员选择。

| 适配器 | 交给共享层的值信息 |
|---|---|
| Go | 名称、别名、函数与对象、成员读取、函数和方法的调用结果，供实参绑定与分派使用 |
| Python | 名称、别名、具名注解与构造操作，局部写入和到达定义提供读取来源 |
| TypeScript、TSX | checker 直接给出成员声明、接收者或来源。对象字面量保留键和属性的源码范围。只读字段中的函数体复用 `FunctionLiterals` 和 `WriteSources` |

例如 `id(item).save()` 和 `id(draft).save()` 可共享同一泛型函数声明。
[编译测试](../../internal/compiler/pipeline/arguments_test.go)在调用绑定前检查两个位置分别选中各自的 `save`。
Partial Compilation 补入依赖后重新查询，单文件事实可继续复用。

| 概念 | 身份与作用 |
|---|---|
| [ExpressionKey](../../internal/ir/values.go) | 标识一次求值的对象。`Role` 区分同一位置的声明类型、表达式类型、函数返回类型、接收者类型和期望类型。内联回调的 `FunctionResult` 以函数表达式的范围为键。TS 和 Python 使用文件与字节范围，Go 使用定义文件和本轮不可变的类型或表达式结构。 |
| [FunctionSummary](../compiler/analysis.md#返回值来源) | 按函数记录可达返回表达式、异步边界、显式注解与可能缺值的出口。 |
| [CallOperand 与 DirectCall](../../internal/ir/direct_calls.go) | `CallOperand` 借用原调用语法及词法绑定，保留调用位置与被调用表达式的不同区间。`DirectCall` 描述本次查找可以使用的证据来源及已选方法或字段值。[直接调用解析](../compiler/pipeline.md#调用解析的证据)逐个消费这些输入，检查点只保存构造这些输入所需的操作数。 |
| [ArgumentBinding](../compiler/analysis.md#跨函数值流) | 调用位置、被调声明和槽位共同标识一次实参绑定。[反向调用索引](#反向调用索引)按形参入口提供对应的调用位置和槽位。 |
| [CallbackSource](../../internal/ir/callbacks.go) | 单次读取的直接声明、后继读取、实参槽位或分支输入。调用规则按需提供一步，[求解器](../compiler/analysis.md#回调来源求解)按完整读取身份缓存 `CallbackCandidate`。候选包含目标、证据位置和依据。写到 `CallSite` 的证明独立持有位置，临时来源与缓存均不入档。 |
| [CheckedApplication](../../internal/ir/checked_calls.go) | 调用位置关联接口槽位和接收者。槽位引用共享方法集，记录具体类型实例、开放类型和形参来源。[接口分派](../compiler/analysis.md#接口实参分派)从当前直接目标和这些事实推导候选，写回 `CallSite` 的证据独立保存注入位置。 |
| [Value](../../internal/ir/values.go) | 某个表达式的静态求值结果。`Inputs` 指向求值规则直接读取的表达式，`Types` 保存候选类型。 |
| Type | 具名类型引用 `SymbolID`，结构类型保留定义位置。`IntrinsicType` 标识无需仓内声明的内建类型。类型判等保留内建身份、字面量、可空性、外层顺序、成员限制、应用位置和有序操作数。 |
| [部分类型信息](../compiler/analysis.md#部分类型信息) | `Unknown` 表示显式的顶类型。`Known()` 表示已有类型事实，`IsUnknown()` 只识别没有外层的顶类型。`Unknown` 携带 `ArrayLayer` 时可以迭代，取出的元素仍是 `Unknown`。 |
| [MemberRules](../compiler/analysis.md#成员可选性) | `Filters` 决定可以选择哪些成员，`Presence` 决定已声明成员是否必选。规则随使用点参与实例化和判等。 |
| [AssertedValue](../compiler/analysis.md#表达式类型) | `Input` 记录原始操作数，槽位 0 提供目标类型。只提供上下文的表达式沿用 `AliasValue`，期望类型单独记录。 |
| [ObjectLiteral](../compiler/analysis.md#对象字面量) | 按字面量位置记录直接写入的键及源码范围。Go 保存带键初始化值的位置和结构体类型。TypeScript 通过 checker 选择源属性。 |
| [TypeReference](../compiler/analysis.md#泛型实例化) | 实参有两种来源。`Application` 定位调用点或类型书写处，`Operands` 保存分析合成的有序类型。未决条件可以用已实例化的分支替换槽位 0，其他槽位仍从书写处读取。 |
| [TypeMapper](../compiler/analysis.md#泛型实例化) | 由内向外排列的替换环境。每一层把形参的声明位置关联到一组 `TypeReference` 实参。分配条件类型时，单槽位替换只覆盖被检查的形参。实例化结果保留所需环境，原声明可复用。 |
| [Tuple](../compiler/analysis.md#迭代与位置投影) | 书写的元组用 `Application` 定位各个 `TypeArgument`，常量元组按槽位读取原始值表达式，合成的元组用 `Operands` 保存有序类型。`TupleView` 保留[形参列表](../compiler/analysis.md#形参位置与剩余参数)的固定部分、尾部和起始位置，按需投影元素。`AwaitElements` 在替换所选槽位的类型参数后应用 `Awaited`。若库签名提供 `CollectedElement`，再将当前结果代入其第一个类型参数，输入元组保持不变。 |
| [TypeExpression](../compiler/analysis.md#类型求值) | 保留运算符和静态选择条件。`Application` 指向书写处，槽位 0 对应运算的输入，槽位 1 为 `Pick` 与 `Omit` 提供键集合，为 [`ConditionalType`](../compiler/analysis.md#条件类型求值)提供目标类型。`Bindings` 保存该使用点的替换环境。运算和选择条件一起参与类型判等。 |
| `TypeBranch` | 条件的真、假分支可以读取槽位 2、3，也可以直接选择当前输入或 `Never`。`Distributive` 控制分配，`CheckedParameter` 标识需要重绑定的形参。 |
| [`Never`](../compiler/analysis.md#类型归约) | 内建的空类型。`IsNever()` 只识别没有外层容器和可空标记的 `Never`。未决表达式和缺失的分析事实各自保留原有表示。 |
| [Binding](../../internal/ir/scope.go) | 词法作用域中的名称和声明位置。缺少声明目标的绑定仍可以遮蔽外层名称。 |
| [ValueFlow](../../internal/ir/expressions.go) | `WriteSources` 记录文件内写入到右值的映射。`Graph.ValueSources` 结合本轮到达定义，按读取位置取得[局部值流](../compiler/analysis.md#局部值流)来源。 |
| [DefinitionSet](../../internal/ir/reaching.go) | 按文件内的源码范围标识可能到达的写入，另行记录是否有路径未赋值。 |
| [NameBinding](../../internal/ir/bindings.go) | `Targets` 保存导航所需的候选声明，`ValueSite` 记录本次求值可以依赖的定义位置。类型专用导入不提供值。 |
| [CallableBinding](../../internal/ir/bindings.go) | 记录[函数值来源](../compiler/analysis.md#函数值绑定)的目标和依据。Go 在结果推导前将其按调用位置写入 `Graph.Resolution.Callables`。模块语言在调用分类后按需提供给共享解析器。 |
| [TypeQuery](../../internal/ir/expressions.go) | 在类型位置查询值声明。函数查询以 `SymbolID` 保留声明身份，[回调推导](../compiler/analysis.md#上下文类型)按位置读取其 `Signature`。 |
| [TypeParameter](../../internal/ir/values.go) | 声明位置与槽位共同标识类型形参。类型替换由 `TypeMapper` 表示。 |
| [TypeDefault](../compiler/analysis.md#泛型默认实参) | `TypeParameter.DefaultKey()` 用声明位置和槽位构造 `TypeDefault` 求值键。`Substitution.Defaults` 用 `DefaultRange` 限定可读取的默认实参区间。 |
| [Signature](../../internal/ir/signatures.go) | 按声明索引的[形参与结果类型](../compiler/analysis.md#按需读取签名)，保留未知槽位及原始顺序。 |
| [Selection](../../internal/ir/bindings.go) | 按文件与成员 token 范围索引，保留选中的声明和继承证据。对象字面量的 `Property` 标识键的源码位置，`Receiver` 保留其泛型环境。`MemberOrigin` 标记成员来源。`ExternalProperty` 表示外部属性有读取依据，`ExternalCallable` 表示有证据把调用归于仓外。属性存在本身不能证明调用目标。当适配器能确定接收者操作非法或没有合法成员时，设置 `Known=true` 并保留空的 `Members`，禁止按名猜测。`Known=false` 表示证据不足。 |
| [ReferenceBinding](../../internal/ir/bindings.go) | 本轮对某个引用位置的解释。按文档与引用序号记录操作、候选目标、依据及未解析原因。 |

## 使用位置与候选证据

同一份源码快照内，[`UseSite.ID(path)`](../../internal/ir/use.go) 由文档路径、语法表种类和原始序号生成 `SiteID`。
例如 `const f = save; f()` 中，读取 `f` 和调用 `save` 可以分别占用引用表和调用表的第 0 项。
`SiteKind` 区分引用、调用、继承子句和资源引用。绑定目标、角色、所属声明和源码范围都不参与位置身份。

`UseSite` 保存原始语法形式和词法上下文。`Use.Direct` 可以指向本地导入项，导航记录 `Occurrence` 按需保留它。
`Use.Bindings` 保存零个或多个候选，每个 `UseBinding` 将目标、角色集合和一份 `Evidence` 关联起来。
补入声明所在的文件后，同一个 `SiteID` 可以从没有候选变成有目标，证据位置也可以在另一份文件中。

显式 `extends`、`implements` 和 Go 接口嵌入各有独立的 `Use`，其中接口嵌入采用 `extends`。
`Ordinal` 是原始 `TypeRelations` 的下标。即使前面有外部基类或暂不支持的表达式，后续子句的序号也保持不变。
未解析的子句关联自己产生的 `unresolved_type_relation` 诊断。暂不支持的子句沿用前端诊断，分析阶段只记录状态。

每个 `Use` 记录两项独立事实。目标归属 `Origin` 为仓内、外部、内建或未知，
解析状态 `Status` 可表示已解析、多目标、动态、暂不支持或未解析。
语言规则提供导入、词法遮蔽和标准库成员证据。分派完成后，仓内绑定优先，
同一目标的多条证据只算一个候选。仅确定外部或内建边界也可以结束本次解析，
此时没有仓内端点可供建立直接依赖。单个候选仍可能只有 `constrained` 置信度。

`analysis.GraphReport.Analysis.Resolutions` 在发布筛选之前按归属和状态统计语义使用位置，
`CrossDocument` 统计至少有一个跨文件目标的位置。调用与名称读取可各有一个位置，
已被调用覆盖的声明读取不重复记录。该口径包含资源使用，导入和继承子句单独处理。
`OmittedMemberReads` 单独统计[成员读取计划](../compiler/pipeline.md#成员读取的推导需求)省去的独立读取。它们已经参与名称绑定，
计入 `RawUses` 和预算计数 `Uses`，省去的读取不计入 `Resolutions`，也不会产生未解析诊断。
与解析有关的诊断携带归属和状态，
不适用的材料级诊断可以省略两者。

例如 `x += y` 只出现一次 `x`，同一目标同时有读和写两个角色。若只有目标证据，角色集合可以为空。
若连目标也没有，仍然可以记录使用位置，供诊断和导航使用。
[`dependency.Finalize`](../compiler/analysis.md#依赖发现与细化) 按角色生成边，`Occurrence` 引用已登记的边，避免重复记录证据。

对修饰器，`UseSite.Decorated` 标识被修饰声明。`ir.DecoratorBinding` 记录使用位置的所属声明或 Document
到修饰器目标的绑定证据，只供内部使用。`Occurrence.Kind` 保留 `pkg.Decorates`，便于后端从应用位置分别生成
[修饰关系与目标绑定](../backend/relations.md#源码使用与目标绑定)。

`Graph.PropertyReferences` 单独保留经 SDK 验证的属性或方法声明，包括联合类型的多个属性来源。
[引用绑定](../../internal/compiler/analysis/module/references.go)只在该位置没有直接选择时用它解析属性读写，包括[被调用成员的读取](../frontend/typescript.md#被调用成员的声明)。
已有的空选择仍然有效。调用分派不能从这份记录推断运行时目标。

`ir.Selection` 表达一次成员选择的结果。[后端的 Selection](../backend/README.md#selection) 决定哪些实体在公共图中可见。
一个参与成员解析的局部声明可以保留在 IR 中，最终图只发布它所帮助确定的跨文件依赖。
