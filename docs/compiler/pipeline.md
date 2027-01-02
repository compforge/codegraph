# Compiler Pipeline · Pass 与执行顺序

[Pass](../../internal/extension/pipeline.go) 是当前快照分析的执行单元，Phase 把服务于同一语义目标的 Pass 组织在一起。
单文件提取和静态能力声明独立于这套调度。语言适配器直接转换 SDK 已经提供的事实。
[构建计划](../../internal/compiler/pipeline/compiler.go)仅在需要补充分析时加载语言 Pass。
`O0` 只运行共享的声明结构步骤，仍使用语言提供的组织方式。
[Pipeline](../../internal/compiler/pipeline/pipeline.go) 负责安排顺序。每一步直接读取 [IR](../ir/README.md) 中已经建立的事实，
把新结果交给下游。这里列出每步的输入与产物，具体推导规则见[语义分析](analysis.md)。

以 [`item.save()`](README.md#追踪一次方法调用) 为例，`imports` 要等 `link exports` 汇总导出表，
`calls` 要等接收者类型和成员目标可用。这个顺序描述编译器的工作。程序自身的执行路径由[控制流图](analysis.md#控制流与类型收窄)表达。

编排 Pass 和设计 Pass 内的查询时，先满足事实依赖，再[优先获取低成本的证据](README.md#分析能力如何演进)。
如果当前证据足以回答目标问题，就可以省去更昂贵的推导。

## 按阶段定位缺口

[Semantic IR](../ir/README.md#什么时候需要扩展-ir)描述程序事实。[Pipeline](../../internal/compiler/pipeline/pipeline.go)规定哪些生产者在消费者之前完成。
当相同材料下的单步查询有正确答案，完整构图却漏边时，要找出哪一步第一次读到了缺失、过早或过期的输入。

以[方法重载案例](../../tests/cases/testdata/typescript/calls/method-overloads/)为例，固定调用文档，分别查看两次阶段输出。

```sh
make test-cases CASE=typescript/calls/method-overloads DUMP_AFTER="binding and inference" DUMP_PATH=app/main.ts
make test-cases CASE=typescript/calls/method-overloads DUMP_AFTER="call resolution" DUMP_PATH=app/main.ts
```

1. 在第一份输出中对照 `bind` 与 `select`。两次 `add` 都应选中实现 `Store.add[3]`，后续成员分别是 `Single.inspect` 和 `Batch.flush`。方括号内是该文件的声明序号，源码行号见 `case.toml`。
2. 在第二份输出中核对调用候选。若成员正确而调用又多出两份签名，检查调用规则使用的候选来源。若规则单独运行已有正确结果，再核对其输入是否在当前阶段就绪。
3. 若调用候选正确而公共边缺失，沿 `discover uses`、`roles`、`finalize dependencies` 检查到 [Backend](../backend/README.md) 的选择和发布。阶段输出中的调用候选和最终的 `calls` 边有不同的生成时间。

### 各语言如何使用同一条 Pipeline

| 编译单元 | 适配器提供的输入 | 共享执行依赖 |
|---|---|---|
| [Go](../frontend/go.md) | 包视图、选择器、实例化、检查过的调用与方法对应 | 直接调用先于接口实参绑定和接口分派 |
| [Python](../frontend/python.md) | 作用域分类、语句控制流、条件和模块导出 | 导出前需要到达定义，成员推导前需要类型收窄 |
| [JavaScript](../frontend/javascript.md)、[TypeScript](../frontend/typescript.md)、[TSX](../frontend/tsx.md) | 导入配置、SDK 的成员位置、函数值操作数 | 导出链接先于导入绑定，处理可变成员后再传递实参并分派函数值 |

适配器在已有步骤内能交付所需事实时，沿用现有调度。只有输入必须跨单元同步、阶段需要独立校验或已有顺序无法满足依赖时，才考虑[增加一个 Pass](#增加一个-pass)。

## 分析目标与执行计划

[编译器](../../internal/compiler/pipeline/compiler.go)把一次构建的 `Options.Level`
转换为 [Analysis Plan](../../internal/ir/plan.go)。计划决定哪些 Phase 参与执行，也控制各 Pass 处理的事实范围。
语言适配器仍按同一份登记表提供规则。计划只影响本轮编译，提取缓存和单文件 Facts 可供不同目标复用。

`analysis.Level` 用大写字母 O 和数字表示分析深度。级别越高，要求推导的语义事实越多。
调用方通过 `Options{Level: analysis.O1}` 选择级别，省略该字段时默认使用 `O2`。各级保证及验证范围见[分析级别与可观察的错误](../verifier/levels.md)。

| 级别 | 分析范围 | 适用场景 |
|---|---|---|
| `O0` 声明结构 | 只运行 Declaration Analysis，建立声明、组织和结构。保留导入导出语法项，跳过使用解析和资源匹配 | 展示声明大纲和层级 |
| `O1` 符号依赖 | 在声明结构上优先推导跨 Document 依赖。保留必要的局部推导，部分文件内依赖只确定目标 | 查找跨文件调用者、分析文件与目录依赖 |
| `O2` 完整分析（默认） | 执行全部阶段，保留支持的依赖和源码使用位置，包括未绑定的位置 | 逐个使用点导航、文件内依赖分析 |

消费方按任务选择能提供所需事实的最低级别。比如[查找受改动影响的候选测试](../backend/query.md#从改动文件查找候选测试)时，
若只需要 Document 之间的依赖路径，可以从 `O1` 开始。三个级别都发布三层图，`O0` 跳过依赖解析，无法支持这类反查。
单条关系的证据强度由 `Confidence` 表达，计算上限由 `AnalysisLimits` 约束。

例如 `const c = createClient(); c.send()` 中，`c` 在本文件声明，`send` 可能定义在另一个文件。
如果按变量的声明文件直接裁掉整个表达式，调用目标也会丢失。`O1` 在五个位置分别选择工作。

1. **数据流**。到达定义保留模块出口、导入、歧义绑定、调用目标、具名回调和[局部值流](analysis.md#局部值流)需要的名字。路径条件分析保留可能作为接收者或通过别名、分支操作数参与推导的受保护变量。
   对保留的名字跟踪写入、删除、失效和循环回边，维持控制流的可达性。无法区分同名变量时保留各作用域的读写。
2. **绑定**。仅跳过已经证明指向当前 callable 自身局部变量或常量的普通读写。调用目标、成员、捕获及尚未确定归属的引用继续解析。
   表达式和函数值仍可读取单文件操作数事实，所以 `createClient` 的返回类型可以参与 `send` 的选择。
   对 JS / TS / TSX，SDK 确认算术或位运算直接消费了函数体内的局部值时，可以省去这些读取的操作数绑定。
   逻辑表达式可以传递操作数本身，闭包也可能在稍后的调用中读取外层值，这两类读取仍保留绑定。
3. **推导**。按[成员读取的推导需求](#成员读取的推导需求)选择独立求解的起点。被省去的读取仍可为其他表达式提供输入。
4. **细化**。同一使用位置只要有一个跨文件目标，就细化整个候选集。仅指向本文件的普通名称可停在 `uses`。显式读写、类型转换和闭包捕获仍保留。
5. **依赖与导航**。保留跨文件目标所在位置的导航记录和全部候选，包括同文件候选。继承、实现和资源使用也保留导航。
   其他操作可省略使用节点，已推导的局部依赖仍可连接声明。缺少使用节点不能推出源码没有该使用。

`Options.Resources.Analysis` 限制计划实际执行的工作量。预算耗尽时构建失败，编译器不会自动切换到较低精度。
[Admission](../admission.md) 在提取前选择材料，在分析后决定可见端点。需要对比两个计划时，保持材料、解析上下文和准入策略一致。
[语料评测](../verifier/corpus.md#跨文件依赖保留率)逐条核对跨文件依赖，独立参照另行检验目标是否正确。

### 按需查询语言证据

[扩展契约](../extension/README.md)让适配器注册语言规则和按需查询。
在 ECMAScript 的 `inference` 步骤中，Compiler 读取现有 IR，按组件向 Frontend 请求缺少的成员证据。
Frontend 选择 SDK 并把答案映射回同一工作图，`references` 随后消费这些事实。
查询只能使用本轮获准的材料。它不会重新启动单文件提取或递归启动 Pipeline。

### 成员读取的推导需求

对 `panel.current.save()`，要分别决定是否发布 `current` 的读取，以及是否需要它的类型来解析 `save`。
[成员读取计划](../../internal/compiler/analysis/inference/demand.go)在名称和导入绑定完成后，处理仍需按接收者查找的普通成员。
Python、JavaScript、TypeScript 和 TSX 在 `inference` 中使用这套规则。

- 先从[命名空间成员、结构类型和对象字面量](../../internal/ir/member_documents.go)汇总每个键可能指向的文档。
  这个索引只能排除不可能的跨文件读取。同名键出现在其他文件时，仍要检查接收者。没有接收者证据就不能连边。
- `O1` 遇到仅在本文件有目标或没有仓内端点的普通读取时，省去这次独立查找。调用目标、写入和类型使用继续求解。
  一处读取只要可能跨文件，就保留整个查找过程，包括同一位置的本地候选。
- TypeScript checker 能在分析整条表达式时使用中间成员。`current` 只在本文件声明时，`save` 仍能通过它找到仓内方法。
  字典的索引签名也能为某个没有独立声明的键提供值类型。
  若后续接收者或其他文件引用的导出值需要中间选择作为证据，
  [Compiler](../../internal/compiler/analysis/inference/queries.go) 会根据适配器声明的能力把相应位置补入同一次 SDK 查询。
  同一位置只补一次，追踪输入和实际查询均计费。`O1` 仍省去原本不需要的独立读取。

JS / TS / TSX 在引用绑定前将 [checker 给出的成员声明](../frontend/typescript.md#编译器提供的接收者类型)映射为同一份成员选择。
每个查询位置和成功映射的成员候选分别计入 `TypeSteps`。默认 checker 在定位到待查表达式后，
即使没有取得成员证明，实际执行的查询也占用预算。提供方只给出接收者类型时，再按类型查找一次成员。
Python 先求出所需的接收者类型，再批量选择成员。读取和调用继续按各自的规则校验目标。

[阶段测试](../../internal/compiler/pipeline/demand_test.go)检查独立读取、嵌套选择和混合候选。
[预算测试](../../internal/engine/analysis_level_test.go)对同一份输入验证提前停止与硬预算的区别。
接入新语言或新的成员解析规则时，先检查该规则可能产生的全部端点是否都受索引覆盖。
若规则可以把一个键映射到其他名称的声明，应保留查找直到具备相应的排除依据。

### 分析深度与证据

| 消费者要回答的问题 | 足够的事实 | 可以保留的未知 |
|---|---|---|
| 这个文件有哪些声明 | 声明、位置和归属 | 函数体中的调用目标 |
| 改动后哪些测试文件值得检查 | 文件间有向依赖及来源 | 与文件依赖无关的局部读写 |
| 哪些声明调用了某个方法 | 调用位置、目标声明及绑定证据 | 运行时实际选中的实现 |

**分析可以停在已有证据能支持的位置。** 例如 Python 文件 `app.py` 中有以下代码。

```python
from clocks import Clock

def poll(c):
    c.tick()
```

只要导入能够定位到 `clocks.py`，就已经知道两个文件有依赖。仅凭这个导入无法认定 `c` 是 `Clock` 的实例。
此时保留 `dynamic_call` 诊断。把参数写成 `c: Clock` 后，类型证据可以支持 `poll → Clock.tick` 的 `calls` 候选，
置信度为 `constrained`。[回归测试](../../tests/semantics/python_annotation_bindings_test.go)在 O1 和 O2 都检查这两种结果。
同一份输入上，要求更深的分析也不能替代缺失的运行时信息。

## 编译顺序

局部分析按声明和表达式记录证据。跨单元的导出链接、类型层次和绑定需要等待相关单元完成准备。
`Begin` 在所有语言完成依赖输入准备后结束局部状态的生命周期。
`Finish` 用函数摘要、实参和到达定义求解跨文档关系。每个阶段只保留后续步骤会读取的事实。
[状态与摘要](../ir/README.md#事实的生命周期)的边界同时适用于直接构建和检查点恢复。

[共享 Pipeline](../../internal/compiler/pipeline/pipeline.go) 负责声明结构、跨编译单元的同步以及直接依赖和导航记录的生成。
每个适配器通过 [extension.Pipeline](../../internal/extension/pipeline.go) 决定在哪些同步点之间运行哪些步骤，以及单元内的执行顺序。
同一个区间内，各单元按编译器名称排序，依次完成自己的步骤。跨单元读取只能依赖前一个同步点已经提交的事实。

例如，JS、TS 和 TSX 的模块目标与导出规则由同一单元准备。等所有单元完成 `Prepare` 后，
共享的 `link exports` 一次性链接导出表，`Link` 才能解析穿过 JS、TS 和 TSX 的重导出链。
[跨语言测试](../../internal/compiler/pipeline/passes_test.go)同时检查链接前的模块目标、链接后的声明和最终调用目标。

`O0` 只执行声明分析，随后进入 Selection 与 Emission。`O1` 和 `O2` 加载各单元的语言级 Pipeline。
未提供的区间为空。每个步骤仍独立检查取消与预算，失败时保留阶段、步骤和编译单元的名称。

| Phase | 执行顺序 | 交付的语义事实 |
|---|---|---|
| Declaration Analysis | declarations → prepare imports → organization | 声明身份、组织根、名称空间和成员索引 |
| Module Preparation | `Prepare` → link exports | 各单元的局部事实、模块目标和共享导出表 |
| Type Hierarchy | `Link` → hierarchy | 导入绑定、接收者归属和类型层次索引 |
| Binding and Inference | `Bind` → classify applications | 名称、成员选择、引用目标和调用分类 |
| Call Preparation | `PrepareCalls` → verify call inputs | 选择器、接口方法对应、接收者线索和到达定义 |
| Dependency Preparation | prepare discovery | 按文档交付[依赖发现的输入](#依赖发现的输入) |
| Call Resolution | 按单元声明的 `Calls` 操作序列执行 | 直接调用、实参绑定、分派目标和缺口 |
| Dependency Discovery | discover uses → resources | 使用位置、候选绑定与各自的依据 |
| Dependency Refinement | roles | 按绑定与词法嵌套补充隐式读取、类型用途和捕获 |
| Dependency Finalization | [finalize dependencies](analysis.md#依赖发现与细化) | 有证据的符号依赖及导航记录 |

在 O1 和 O2 下，[`Begin`](../../internal/compiler/pipeline/compiler.go) 执行到 Dependency Preparation 结束。
此时可写入[检查点](../ir/README.md#恢复依赖分析)。直接构建和跨进程恢复共用 `Finish`。
它按 [CallPlan](../../internal/ir/call_plan.go) 的单元顺序和文档分组运行[调用解析](#调用解析的证据)，再依次执行
[`DiscoverUses`](../../internal/compiler/analysis/dependency/discovery.go)、[`BindResources`](../../internal/compiler/analysis/dependency/resources.go)、
[`RefineUses`](../../internal/compiler/analysis/dependency/refinement.go) 与 [`Finalize`](../../internal/compiler/analysis/dependency/finalize.go)，
收集绑定冲突并校验语义图。这个阶段只读取检查点能保存的语义事实和重建的索引，语言 SDK 的工作在 `Begin` 返回前完成。

## 阶段验证与调试

直接编译与检查点恢复共用调用计划和操作数的校验。每个文件必须恰好属于一个单元，调用操作必须按合法顺序排列。
直接编译在 `call preparation` 结束前检查 checked 和 module 两类输入，恢复时在解码检查点时检查。
例如，缺失 checked application 会在进入调用解析前报错。缺少可证明的调用目标仍允许保留为未解析状态。

在 `binding and inference` 阶段，[成员证据转换](../../internal/frontend/ecmascript/member_lowering.go)分别记录属性声明和分派依据。
`PropertyReferences` 的每个分支都要指向源码声明或对象字面量的键。`Selections` 可以保留已知为空的结果来阻止按名称猜测。
只有验证了到达使用点的操作数并取得结果，才能标记 `ProjectedOperand`。例如，能跳转到方法声明仍不足以确定该方法被覆盖后的调用目标。

需要定位一条丢失的调用边时，可以给本次编译打开[调试选项](../../internal/engine/compiler_debug.go)。

```go
debugCtx := codegraph.WithCompilerDebug(ctx, codegraph.CompilerDebug{
    VerifyPhases: true,
    Trace:        os.Stderr,
    Dump:         os.Stdout,
    DumpAfter:    "call resolution",
    Path:         "app/use.go",
})
graph, report, err := codegraph.Analyze(debugCtx, snapshot, docs, opts)
```

- `VerifyPhases` 在各阶段检查已交付的事实，包括声明身份、绑定与成员选择、依赖发现输入、调用与实参、使用位置和最终导航索引。错误带上阶段名称。
- `Trace` 在 [Callers 发现依赖](../scheduler.md#按导出名追踪)时按导入记录目标名、源文件、导入路径和需求。搜索补齐回调依赖时，同一导入可以从 `NoDemand` 变为 `DependencyClosure`。
- `Trace` 为每个 Pass 输出一行，记录阶段、单元、耗时、执行结果和工作量增量。`calls` 统计调用位置，`targets` 统计这些位置的候选目标。`discover uses` 逐文档移交调用目标，调用工作表的计数相应减少。阶段验证与快照输出耗时单独排除在 Pass 计时之外。
- `Dump` 输出阶段结束时的文本快照。`DumpAfter` 精确匹配上表阶段名的小写形式，留空选择所有实际运行的阶段。`Path` 限定事实来源文件，跨文件目标仍保留。可先在 `binding and inference` 查找 `bind` 和 `select`，再在 `call resolution` 对照 `call` 的目标与依据，最后在 `dependency finalization` 核对 `use` 和 `edge`。

三项默认关闭，可独立使用。`Analyze`、`Compile`、`WriteSemanticCheckpoint` 和 `ResumeSemanticIR` 均读取传入的 context。
检查点不保存调试设置，恢复时只追踪后续阶段。输出同步写入，写入失败会中止编译。调用方管理 writer 的生命周期与并发访问。
输出包含文件路径和符号名，分享前请检查内容。可用[语言案例](../verifier/cases.md#运行)直接复现。

## 语言如何选择 Pass

[语言注册表](../../internal/frontend/registry.go) 通过 `CompileAs` 指定共用编译器的方言。
JavaScript、TypeScript 和 TSX 共用一个编译单元，在同一轮查询中使用完整的已接纳路径集合，文档和声明仍保留原语言。
每个语言 Pass 通过 `extension.PassFunc` 接收上下文、本轮语义图、编译单元的文档路径和剩余证据额度。

| 语言 | 参与的语言 Pass |
|---|---|
| [Go](../../internal/frontend/golang/passes.go) | imports、receivers、heritage、contracts、names、signatures、callables、inference、members、references、prepare Go calls，恢复后运行 calls、arguments、interface dispatch、callback dispatch |
| [Python](../../internal/frontend/python/adapter.go) | 提供结构化控制流，用 reaching definitions 逐文档生成 CFG 并求解，在 exports 按模块出口登记成员与导入，复用模块规则、guard operands、flow conditions、type narrowing 和 inference，以 receiver operands 保留接收者线索，调用解析只运行 calls |
| [JavaScript、TypeScript、TSX](../../internal/frontend/ecmascript/adapter.go) | 使用[共享模块规则](../../internal/compiler/analysis/module/passes.go)和显式导出规则。在 object operands 保留对象操作数，在 inference 共用一个 SDK Program。准备调用时补齐 reaching definitions 和 receiver operands，调用解析运行 calls、arguments、dispatch |

当成员接收者的实际来源取决于写入顺序时，ECMAScript 的 `inference` 可提前请求相关文件的[到达定义](analysis.md#到达定义)。
普通 checker 缩窄只依赖 SDK 项目。已求解的文件在同一张语义图内复用函数摘要和到达定义，[释放 CFG](../resource.md#控制流图的生命周期)，
`FlowSteps` 和证据预算只结算一次。[阶段测试](../../internal/frontend/ecmascript/adapter_test.go)核对两种执行顺序的结果和预算。

适配器用 `extension.Pipeline.Calls` 声明一组有序的 [CallOperation](../../internal/ir/call_plan.go)。
例如 Python 只需要 `ResolveModule`。ECMAScript 在 `ResolveMutableMembers` 后依次运行 `BindArguments` 和 `DispatchValues`。
Go 在 `ResolveChecked` 后复用 `BindArguments`，随后执行 `DispatchInterfaces` 和 `DispatchCallbacks`。
直接编译与检查点恢复都会校验操作的顺序和前置条件。已有操作可以[重新组合](../../internal/compiler/pipeline/compiler_test.go)，无需在 Pipeline 添加语言分支。

语言可以只参与 calls。供其他阶段消费的语义事实写回图。语言级 Pipeline 中的 Pass 可以持有本轮私有的 SDK 对象。
模块语言登记各自的 exports 实现。共用的 link exports 等待所有语言提交规则，随后一次性生成[导出表](analysis.md#模块导出表)。
Go 在 imports 绑定到 Package。receivers 根据已绑定的导入建立本轮 [Go 包视图](../frontend/go.md#go-成员选择)，后续步骤复用同一次检查的结果。O0 跳过这些语言步骤。

共用的 hierarchy 阶段索引显式类型关系。方法查找只沿 extends 继承，
[方法契约](../frontend/typescript.md#方法契约)可以同时读取 extends 和 implements。后续推导出的方法实现关系不会被当作新的源码类型子句。

### SDK 已经回答了什么

[单文件提取](../frontend/README.md#语法事实与语言规则)保留可复用的源码事实。进入本轮编译后，先区分三类工作。
SDK 已给出目标时，适配器把它映射到仓内声明。SDK 缺少部分证据时，只恢复缺失的部分。
跨文件的候选合并、证据归属和预算仍由共享 IR 与分析计划约束。

| 语言 | SDK 与适配器的分工 | 局部编译仍需的推导 |
|---|---|---|
| Go | [提取](../../internal/frontend/golang/extractor.go)后丢弃 AST。[包检查](../../internal/frontend/golang/checker.go)在本轮 FileSet 再解析一次，按路径复用语法树，隔离生产包和测试包视图 | [names](../../internal/frontend/golang/names.go) 优先映射 go/types 对象，缺对象时才查局部、包或导入候选。[signatures](../../internal/frontend/golang/signatures.go) 按槽保留已知类型，只对缺失或不完整的槽位使用语法形状 |
| Python | [Gopy 符号表](../../internal/frontend/python/compiler.go)确定名称所属作用域，适配器将 AST 节点身份换成作用域序号，保留遮蔽 | 同一作用域的多次赋值可能到达不同读取点。共享 CFG 与到达定义为[模块出口](../../internal/frontend/python/exports.go)和局部读取提供证据，路径条件再约束成员接收者 |
| JS / TS / TSX | [单文件解析](../../internal/frontend/ecmascript/adapter.go)与本轮 [Program](../../internal/frontend/ecmascript/tsprogram/provider.go) 分开。[成员查询](../../internal/frontend/ecmascript/receiver_evidence.go)直接映射已知成员，仅取得接收者类型时才调用 `inference.Select` | 只知道外部成员来源时仍须区分读取和调用。跨模块转导出、实参到形参的传递与回调分派各自需要证据，不能从成员类型直接推出 |

## 各 Pass 的输入与产物

各 Pass 的中间状态都属于本轮 Semantic Graph。[共享索引](../ir/README.md#共享索引)记录事实如何标识和查找。

[默认顺序](#编译顺序)由事实何时可用决定。先计算到达定义，Python 的导出规则才能按模块正常出口选择可见名称。
先绑定测试中的类值，再沿 CFG 传播路径条件。实例类型可以立即收窄，成员条件则等到接收者推导时使用。

| Pass | 读取 | 产生 |
|---|---|---|
| declarations | 新接纳文档的声明、声明组、组织根和导入导出语法 | 跨批复用的声明、组织节点和导入导出项，以及单文档确定的 `declares`、`encloses`、`in_namespace`、`contains`、`occurs_in` 和 `exports` |
| prepare imports | 已登记的导入项、转导出项及对应的导入语句 | 每条语句在本轮独享的模块解析记录，供该语句下的各个名称共用 |
| organization | 已登记的文档根、语言和模块上下文 | 本轮的跨文档组织关系和限定名 |
| reaching definitions | [StructuredFlow](analysis.md#结构化控制流) 中的执行体、读写、分支、异常处理和跳转 | 读取位置和模块出口的定义集合（含[稳定闭包捕获](analysis.md#闭包捕获)）、可能未赋值的路径、函数摘要和路径条件所需的 CFG |
| module targets | 导入说明符、解析上下文和本轮材料 | Python 和 JS/TS/TSX 的[语句级解析状态](../ir/README.md#导入完整性)、匹配文档及 gitlink 边界 |
| exports | 直接成员、导入导出项、已定位的模块、模块出口定义 | [本地导出的直接目标](../ir/README.md#导出完整性)，以及各语言登记的公开名称、声明与转导出规则 |
| link exports | 全部语言的导出规则 | 以文档和公开名称为键的导出表，区分导航、类型、值及类型查询 |
| imports | 组织根、模块目标、导出表或 Go 包路径 | 按源码项绑定的导入目标、别名和重导出关系 |
| receivers | 接收者声明及包成员 | Go 方法与所属类型的 contains 关系 |
| heritage | 显式类型子句、导入和可见声明 | extends 和显式 implements 关系 |
| hierarchy | 全部语言已绑定的显式类型关系 | 按类型索引的子句及继承查找入口 |
| contracts | Go 方法集和签名 | 方法对应关系 |
| names | 词法作用域、到达定义、包成员、已绑定的导入、条件操作数 | 普通引用、值名称绑定及其定义位置、待选择的成员位置 |
| signatures | Go 声明、SDK 签名与缺失槽位的语法线索 | 按声明登记[签名](analysis.md#按需读取签名) |
| object operands | 对象属性、展开次序、词法槽位、写入及清理路径 | 可用于接收者推导和分派的对象操作数 |
| callables | Go 值名称绑定、函数声明与别名 | 供结果推导和调用绑定共用的函数候选 |
| guard operands | 控制流中的类型测试、名称与导入 | Python 实例测试引用的类值 |
| flow conditions | CFG 边上的谓词、已绑定的类值和有序读写 | 每个读取位置的共同路径条件 |
| type narrowing | 路径条件中的肯定实例测试 | 特定读取位置可证明的接收者类型 |
| inference | Go 表达式，Python 的注解、构造、名称与到达定义，或 JS / TS / TSX 的[编译器查询](../frontend/typescript.md#编译器提供的接收者类型) | 表达式类型、成员选择、成员来源或 TS / TSX 方法契约 |
| members | Go 接收者类型、方法集及嵌入关系 | Go 引用和调用共享的成员选择 |
| references | 普通引用、成员选择、使用方式 | 成员引用目标、未解析原因与 Go 类型转换分类 |
| classify applications | 调用语法及 callee 的绑定 | 保留真正的调用及待解析调用，排除已证明的类型转换 |
| [prepare Go calls](../../internal/frontend/golang/calls.go) | SDK 的调用有效性、方法选择、实参及字段信息 | 选择器位置、接口槽位和方法对应、字段和接收者证据 |
| [receiver operands](../../internal/compiler/analysis/modulecall/calls.go) | 名称查找、遮蔽和注解 | 接收者线索及查找宽度 |
| [prepare discovery](../../internal/compiler/analysis/dependency/prepare.go) | 语言规则、绑定、词法遮蔽、分析计划、外部环境、成员选择及可见导入 | 文档的语言规则、调用与引用各自的来源和导入证据、引用参与标记 |
| [calls](../../internal/compiler/analysis/binding/calls.go) | 已分类的调用、Go 函数候选或模块语言的名称与[局部值流](analysis.md#局部值流)、成员选择和[初始化证据](analysis.md#属性中的函数值)、语言特有调用线索 | 直接调用目标、依据和缺口 |
| arguments | 直接目标、槽位和实参 | 各形参共享被调声明的[反向调用索引](../ir/README.md#反向调用索引)。同时检查有效接口槽位是否超过绑定前的证据额度 |
| [interface dispatch](../../internal/compiler/analysis/flow/interface_dispatch.go) | 契约调用、接口实参和接收者 | 按契约方法临时索引候选，保留契约目标，为兼容的接收者补充[可能的实现](analysis.md#接口实参分派) |
| [callback dispatch](../../internal/compiler/analysis/checkedcall/fields.go) | Go 的未解析调用、实参和直接字段初始化值 | 按稳定值来源[追踪回调](analysis.md#跨函数值流) |
| [dispatch](../../internal/compiler/analysis/modulecall/dispatch.go) | JS / TS / TSX 的实参、写入、回调与[返回值来源](analysis.md#返回值来源) | 按调用上下文确定可能的函数目标 |
| [discover uses](../../internal/compiler/analysis/dependency/discovery.go) | 原始语法项、调用与引用来源、候选、文档级规则和已确定的导入项 | Use、各候选的证据和已知角色、局部诊断 |
| [resources](../../internal/compiler/analysis/dependency/resources.go) | 由显式规则生成的资源引用与本轮 Document | 资源使用、目标和缺口 |
| roles | 使用、候选、已有角色与词法嵌套 | 隐式读取、类型用途和捕获 |
| finalize dependencies | 显式类型子句与已绑定关系、细化后的绑定、所有者和证据 | 继承及实现子句的使用位置、直接依赖及引用相同证据的导航记录 |

以 Go 的 `ID(Input())` 为例。语法提取保留内外两个表达式。当 `ID` 绑定到类型时，外层操作是
`TypeConversion`，只有 `Input()` 进入调用解析。最终外层生成 `uses_type` 和 `TypeUse`，内层生成
`calls` 和 `CallSite`。补料改变绑定时重建本轮语义图，先前发布的 Graph 保持不变。

对于 `Run(Client{})`，若 `Run` 的参数是接口 `Sink`，Go Frontend 在图上记录 `Client → Sink` 的槽位和方法集证据。
分派 Pass 确认直接调用的目标是唯一的包函数后，根据这条证据给 `s.Send()` 补充 `Client.Send`，同时保留 `Sink.Send`。
这种对应无法证明具体实例流到特定调用，新增实现候选的置信度为 `speculative`。
[阶段测试](../../internal/compiler/pipeline/passes_test.go) 在依赖关系生成前分别检查这些中间事实。

## 调用解析的证据

以[跨文档调用测试](../../tests/semantics/callable_binding_test.go)的 TypeScript 用例为例，应用从库中导入 `Work`，先调用 `Work()`，
再通过 `const saved = Work` 和 `saved()` 调用同一个函数。即使外层还有一个名为 `saved` 的函数，也能区分第二次调用的词法绑定、实际目标和传播条件。

| 问题 | 本例的答案 |
|---|---|
| 源码在读谁 | `CallSite.Callee` 保留 `saved` 的词法绑定，供名称导航使用。 |
| 调用了谁 | `CallSite.Targets` 指向库中的 `Work`，依据为 `callable_binding`。两次调用有各自的位置和依赖证据。 |
| 可以沿哪个目标传播实参或返回值 | [SingleCallee](../../internal/ir/direct_calls.go) 要求输入恰好一条证明，目标是声明，置信度不为 `speculative`。本例选中 `Work`。两条证明即使指向同一声明也不能通过。 |

[Frontend 提供的引用序号](../ir/README.md#共享分析进展)让名称绑定、成员分析和调用分类可以沿同一条关联读取被调用名称。
如果引用没有绑定记录，`Callee` 为空。查找失败的绑定仍能提供失败原因。已有的词法绑定是否生成导航关系还取决于分析级别和发布策略。
`SingleCallee` 只筛选目标，签名、槽位和调用有效性仍由各项分析检查。

[调用分类](../../internal/compiler/analysis/dependency/calls.go)按原始语法序号生成 `CallSite`，排除类型转换。
语言适配器为调用位置核实的外部来源随被调用名称的绑定传给 `CallSite`。该调用仍参与分派，仓内目标优先。
完成输入准备后，[ResolveCalls](../../internal/compiler/analysis/binding/calls.go) 依次访问仓内候选。调用规则按需从 IR 读取[直接调用证据](../../internal/ir/direct_calls.go)，
共享分析按以下顺序确定目标。

1. 若检查结果已经排除目标，记录 `DisallowedCallee` 并停止分派。对于模块语言的已知成员选择，优先使用适用于调用的方法。
   缺少适用方法时只从同一选择追踪字段值。已知空选择会阻止同名兜底。见[成员选择预算测试](../../internal/compiler/analysis/module/call_targets_test.go)。
2. 其余调用根据接收者、构造器和名称线索查找目标。若被调用的成员名已有声明绑定，即使尚未确定实现，
   [模块调用](../../internal/compiler/analysis/modulecall/call_targets.go)也会跳过仅凭同名猜测的方法。接收者和赋值仍可提供独立的调用证据。
   按目标、依据和置信度三者去重，保留首次出现的顺序。
   继承方法记录 `inherited_method`，推导的置信度取线索上限与目标证据中较弱的一档。下一次查找使用扣除已有不同证明后的余额。
3. 普通调用只在无匹配时追踪[函数值](analysis.md#函数值绑定)。模块语言中，`Blocked` 禁止回退到普通函数值查找，例如 `new Box()` 仍可使用构造器线索。
   Go 的局部变量可能同时接收方法值和普通函数，因此需要合并这两种来源。Go 已知接收者只排除该选择器的按名推测。
   直接调用 `q.Send()` 时，选择器就在调用点，记录 `receiver_type` 或 `inherited_method`。
   [保存方法值或方法表达式](../../tests/cases/testdata/go/calls/method-values/)后再调用，如 `send := q.Send; send()`，
   调用目标仍是方法声明，依据为 `callable_binding`。即使方法来自嵌入类型，调用点的 `send` 也只指代局部变量。
4. [BindCall](../../internal/ir/calls.go) 写入证明并扣除证据额度。若 ECMAScript 存在成员写入，
   [写入分析](../../internal/compiler/analysis/modulecall/member_calls.go)先用临时调用和实参索引检查接收者与结果是否仍有效，
   延后写入待核实的目标。后续实参绑定与工厂分析只读取已接受的证明。
5. 缺少目标时记录操作数的分类。回调和函数值分派可以继续补充目标。
   Go 仅有内建名称线索且类型信息缺失时不报未解析。依赖发现时再合并诊断。见[纯 IR 测试](../../internal/compiler/analysis/binding/calls_test.go)。

| 语言 | 直接调用和方法 | 泛型与间接调用 |
|---|---|---|
| [Go](../../internal/compiler/analysis/checkedcall/calls.go) | 包函数、方法集、方法值和已知可调用对象提供候选。checker 排除类型转换并识别内建调用 | 实例化签名约束实参。共享分析由接口实参推导可能实现。随后通过已保存的字段归属和初始化位置检查回调，共享求解器追踪函数值的转发 |
| [JS / TS / TSX](../../internal/frontend/ecmascript/adapter.go) | [模块规则](../../internal/compiler/analysis/modulecall/calls.go)优先采用已检查的成员选择，缺少选择时查找名称和可调用值。ECMAScript 的写入分析再检查目标是否失效 | 类型实参和上下文类型可帮助定位接收者。调用实参、工厂返回值及写入顺序决定回调候选 |
| [Python](../../internal/frontend/python/adapter.go) | 模块规则消费名称、控制流收窄和成员证据，已知为空的选择阻止同名兜底 | 注解及类型变量能提供名称线索。当前计划在 `calls` 结束，没有独立的实参转发和回调分派步骤 |

Go 与 ECMAScript 共用 [BindArguments](../../internal/compiler/analysis/flow/arguments.go)，只将 `SingleCallee` 确认的直接调用按被调声明分组。
回调和接口分派随后补充的候选不回填到这一轮输入。ECMAScript 的写入分析使用独立的临时索引，待核实的候选只参与试算。
两份索引都排除测试向生产形参传入的值。接口方法分派另保留测试视图中的观察，
在具体使用位置判断哪些实现可见。两种证据都依赖直接目标，在检查点之后计算。

Go 的 `callback dispatch` 和 ECMAScript 的 `dispatch` 都用 [CallbackSolver](../../internal/compiler/analysis/flow/callbacks.go)
从[单步来源](analysis.md#回调来源求解)推导候选。Go 先完成接口分派。ECMAScript 先索引直接调用和可能的写入，
按调用帧解释工厂返回值。其 [calls](../../internal/compiler/analysis/modulecall/member_calls.go) 也使用同一算法，
仅接受全部候选都有直接绑定的结果。[setter 分析](../../internal/frontend/ecmascript/setter_flow.go)用它识别潜在写入者。
各阶段的调用输入和缓存独立，写入失效分析仍遍历所有可能受影响的来源。

### 调用点完整性

[CallSite](../../internal/ir/call_completeness.go) 表示一次调用求解期间共享的证据。`TargetGap` 给 Pass 选择工作，
`Gaps` 将同一条规则用于 Level 评估。O1 和 O2 都需要检查调用目标，完成度以上游请求的级别为限。

| 调用点已有的事实 | 当前缺口 | 下一步 |
|---|---|---|
| 尚未查找目标 | `unchecked_target` | 直接调用解析 |
| 找不到静态目标，或操作数可能持有函数值 | `missing_target` | 按语言计划追踪实参、返回值和属性写入 |
| 只有内建名称线索 | `missing_evidence` | 缺少类型证据，保留不确定性 |
| 已确认外部调用、内建调用，或 checker 排除了分派 | 无 | 停止查找 |
| 已有仓内候选 | 无 | 保留所有证明，接口分派仍可补充实现 |

例如 [Go](../../tests/cases/testdata/go/calls/callback-target/) 和 [TypeScript](../../tests/cases/testdata/typescript/calls/callback-target/)
中，`invoke(save)` 为 `fn()` 提供了实际参数。写入 `save` 的调用证明后，`missing_target` 自动消失。
另一个回调 `cb()` 没有可用实参，分派结束时到达动态边界，保留 `dynamic_call` 诊断。此时已无可继续求解的缺口。
静态名称仍未绑定时保留 `missing_target`，输出 `unresolved_call`。成员选择提供的外部来源只是候选，仓内证明优先。

[依赖发现](../../internal/compiler/analysis/dependency/discovery.go)通过 [`AddCallUse`](../../internal/ir/call_completeness.go)
将调用目标交给 `Use.Bindings`。当 `CallSite.Callee` 与 `Graph.BindingFor` 返回的词法绑定相同时，
IR 把调用记录关联到该引用。关联使用文档内的 `Use` 序号，调用表释放后仍能从引用找到这次调用。

只有关联的调用已经指向同一个可调用声明时，才省略对该声明的重复读取。
例如 [`consume(fn())`](../../tests/cases/testdata/typescript/calls/callee-reference/) 中，`fn` 保存函数 `value`。
内层调用保留 `reads → fn` 和 `calls → value`，外层调用只需 `calls → consume`。
同理，调用已报告诊断时，只有被调用名称可以省略重复诊断。即使源码区间相同，[独立引用的失败原因](../../internal/compiler/pipeline/discovery_test.go)也要保留。

## 依赖发现的输入

例如 `import {load} from "vendor"` 后调用 `load()`。若清单证明目标在仓外，
[候选筛选](../../internal/ir/candidates.go)可以跳过仓内查找，名称也就可能没有 `ReferenceBinding`。
但调用和名称引用仍各有一个使用位置。[构建前的计数](../../internal/engine/compilation.go)用于限制查找工作量，
此后[导入绑定](../../internal/compiler/analysis/module/declaration_environment.go)还可能补入转导出的外部声明，成员选择和分派也可能提供新的目标。

全部编译单元完成调用准备后，[Pipeline](../../internal/compiler/pipeline/passes.go) 将 `extension.Pipeline.DiscoveryRules` 按值交给各文档。
[PrepareDiscovery](../../internal/compiler/analysis/dependency/prepare.go) 处理本轮所有文档，包括没有调用或没有登记 `Calls` 的文档。
每次 `Graph.Bind` 成功后，[ReferenceInput](../../internal/ir/discovery.go) 记录该引用最新的绑定序号。
`Result.Bindings` 扩容时序号仍然有效，同一引用有多次贡献时保留全部记录。`Graph.BindingFor` 按序号读取最后一条。
绑定阶段结束后，调用分类才将稳定的绑定指针写入 `CallSite.Callee`。
即使两处引用的源码区间相同，各自的序号仍能区分它们。见[阶段测试](../../internal/compiler/pipeline/discovery_test.go)。

引用先从词法绑定判断来源。有声明目标时来源为仓内，已确认的外部或内建来源也可直接读取。
只有来源未知时，才从[本轮解析上下文](../../internal/ir/resolution.go)的 `ExternalUses` 和 `Selections` 补充证据。
引用是否参与发现由局部归属、成员省略和计划共同决定。调用另行记录 `CallSite.Origin`，因为内建属性可读并不保证可调用。
到达定义就绪后，准备阶段先处理继承子句和引用，再处理调用。引用把唯一可见的导入项记在 `ReferenceInput.Direct` 上。
直接调用通过 [`CalleeImport`](../../internal/ir/discovery.go) 沿 `CalleeReference` 借用同一份证据，即使外部名称没有词法绑定记录也可以复用。
引用已参与分析时，空结果同样有效。例如局部声明遮蔽导入后，调用不能按源码位置重新找回原来的导入项。
只有缺少对应引用或引用被跳过时，具名导入调用才单独查找。依赖发现将结果交给各自的 [`Use.Direct`](../ir/README.md#使用位置完整性)。
即使最终声明还没有加入图中，调用方仍能沿直接绑定找到导入语句。
当使用位置的绑定原因为 `import_target_unknown` 时，依赖发现沿该引用读取[名称绑定失败原因](../ir/README.md#导入完整性)。
对成员调用，[`ReceiverQualifier`](../../internal/ir/discovery.go) 沿 `ReceiverReference` 读取接收者的直接导入。
只有值空间的命名空间导入能成为 `CallSite.Qualifier`。例如 `api.save()` 中的 `api` 若是导入的实例，`api` 本身保留导入导航，`save` 由成员解析确定。
只有缺少关联或该引用未参与发现时，[`CallQualifier`](../../internal/ir/module_items.go) 才在接收者位置独立查找。
[恢复检查点](../ir/README.md#恢复依赖分析)时沿相同的关联重建证据。调用发现完成后，调度器通过 [`Use.Qualifier`](../ir/README.md#共享分析进展) 追踪模块缺口。
[DiscoverUses](../../internal/compiler/analysis/dependency/discovery.go) 先处理调用，再通过 [`Graph.Invocation`](../../internal/ir/discovery.go)
读取关联调用的目标和 `FindingID`，判断哪些引用仍需独立的读取关系和诊断。
处理完该文档的引用后释放发现输入。之后从 `Use` 读取目标，从诊断记录读取绑定失败的原因。

[输出目标](../../internal/engine/compilation.go)决定原始引用绑定保留多久。直接发布图时，所有文档的 `discover uses`
成功后即可放开 `Result.Bindings`。编译或从检查点恢复 `SemanticIR` 时，词法导航仍要读取这张表。
启用阶段校验、Dump 或 Trace 时也保留它，供后续校验、输出和计数使用。见[输出路径测试](../../internal/engine/compilation_test.go)。

[Go 适配器](../../internal/frontend/golang/passes.go)在语言级 Pipeline 中声明两条规则。类型声明不能作运行时值，调用诊断保留接收者名。
当 go/types 已提供 `TypeName` 时，`names` 可以直接标记类型用途，调用目标另由转换分类处理。缺少 SDK 对象时，
`discover uses` 只为尚无显式角色的普通名称或复合字面量键逐目标检查类型，遵守 O1 对文件内普通名称的延后规则。
TS 的类同时提供类型和值，读取类值仍可产生 `reads`。
[阶段测试](../../internal/compiler/pipeline/discovery_test.go)检查词法表和外部名称解析器已经释放，再核对来源、角色、导入及诊断。
[跨进程检查点](../ir/README.md#恢复依赖分析)保存相同的发现输入，恢复后才生成调用、引用和资源的使用记录。

## 增加一个 Pass

从下一阶段缺少的事实出发。先给事实定义身份、输入依据和适用范围，再在最后一个前置条件满足后、
第一个消费者运行前插入 Pass。通用规则直接操作 `ir.Graph`。在语言适配器的 `extension.Pipeline` 中按执行顺序添加 [extension.Pass](../../internal/extension/pipeline.go)。
步骤名称用于诊断和阶段测试。比如 Python 可以在 `Bind` 内先计算路径条件，再进行接收者收窄。
只有需要新的跨单元同步点时才调整共享 Pipeline。多个步骤共用的事实和索引放在 `ir`。
存在循环依赖的分析先确定任务、合并规则和收敛条件，再使用[固定点求解](analysis.md#固定点求解)。记录候选时遵守证据预算，失败或取消会丢弃本轮结果。
验证时分别断言新事实、消费它的后续结果和最终公共图，避免仅检查最终边数。
