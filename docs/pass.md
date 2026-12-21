# Pass 与 Semantic Analysis Pipeline

[Pass](../internal/pass/pass.go) 是当前快照分析的执行单元，Phase 把服务于同一语义目标的 Pass 组织在一起。
单文件提取和能力查询独立于这套调度。语言适配器直接转换 SDK 已经提供的事实。
[构建计划](../internal/pass/pipeline/compiler.go)仅在需要补充分析时加载语言 Pass。
`O0` 只运行共享的声明结构步骤，仍使用语言提供的组织方式。
[Pipeline](../internal/pass/pipeline/pipeline.go) 负责安排顺序。每一步直接读取 [IR](ir.md) 中已经建立的事实，
把新结果交给下游。这里列出每步的输入与产物，具体推导规则见[语义分析](analysis.md)。

以 [`item.save()`](compiler.md#追踪一次方法调用) 为例，`imports` 要等 `link exports` 汇总导出表，
`calls` 要等接收者类型和成员目标可用。这个顺序描述编译器的工作。程序自身的执行路径由[控制流图](analysis.md#控制流与类型收窄)表达。

编排 Pass 和设计 Pass 内的查询时，先满足事实依赖，再[优先获取低成本的证据](compiler.md#分析能力如何演进)。
如果当前证据足以回答目标问题，就可以省去更昂贵的推导。

## 分析目标与执行计划

[编译器](../internal/pass/pipeline/compiler.go)把一次构建的 `Options.Level`
转换为 [Analysis Plan](../internal/ir/plan.go)。计划决定哪些 Phase 参与执行，也控制各 Pass 处理的事实范围。
语言适配器仍按同一份登记表提供规则。计划只影响本轮编译，提取缓存和单文件 Facts 可供不同目标复用。

`AnalysisLevel` 用大写字母 O 和数字表示分析深度。级别越高，要求推导的语义事实越多。
调用方通过 `Options{Level: codegraph.O1}` 选择级别，省略该字段时默认使用 `O2`。

| 级别 | 分析范围 | 适用场景 |
|---|---|---|
| `O0` 声明结构 | 只运行 Declaration Analysis，建立声明、组织和结构。保留导入导出语法项，跳过使用解析和资源匹配 | 展示声明大纲和层级 |
| `O1` 符号依赖 | 在声明结构上优先推导跨 Document 依赖。保留必要的局部推导，部分文件内依赖只确定目标 | 查找跨文件调用者、分析文件与目录依赖 |
| `O2` 完整分析（默认） | 执行全部阶段，保留支持的依赖和源码使用位置，包括未绑定的位置 | 逐个使用点导航、文件内依赖分析 |

消费方按任务选择能提供所需事实的最低级别。比如[查找受改动影响的候选测试](query.md#从改动文件查找候选测试)时，
若只需要 Document 之间的依赖路径，可以从 `O1` 开始。三个级别都发布三层图，`O0` 跳过依赖解析，无法支持这类反查。
单条关系的证据强度由 `Confidence` 表达，计算上限由 `AnalysisLimits` 约束。

例如 `const c = createClient(); c.send()` 中，`c` 在本文件声明，`send` 可能定义在另一个文件。
如果按变量的声明文件直接裁掉整个表达式，调用目标也会丢失。`O1` 在五个位置分别选择工作。

1. **数据流**。到达定义保留模块出口、导入、歧义绑定、调用目标、具名回调和[局部值流](analysis.md#局部值流)需要的名字。路径条件分析保留可能作为接收者或通过别名、分支操作数参与推导的受保护变量。
   对保留的名字跟踪写入、删除、失效和循环回边，维持控制流的可达性。无法区分同名变量时保留各作用域的读写。
2. **绑定**。仅跳过已经证明指向当前 callable 自身局部变量或常量的普通读写。调用目标、成员、捕获及尚未确定归属的引用继续解析。
   表达式和函数值仍可读取单文件操作数事实，所以 `createClient` 的返回类型可以参与 `send` 的选择。
3. **推导**。按[成员读取的推导需求](#成员读取的推导需求)选择独立求解的起点。被省去的读取仍可为其他表达式提供输入。
4. **细化**。同一使用位置只要有一个跨文件目标，就细化整个候选集。仅指向本文件的普通名称可停在 `uses`。显式读写、类型转换和闭包捕获仍保留。
5. **Lowering**。保留跨文件目标所在位置的导航记录和全部候选，包括同文件候选。继承、实现和资源使用也保留导航。
   其他操作可省略使用节点，已推导的局部依赖仍可连接声明。缺少使用节点不能推出源码没有该使用。

`Options.Analysis` 限制计划实际执行的工作量。预算耗尽时构建失败，编译器不会自动切换到较低精度。
[Admission](admission.md) 在提取前选择材料，在分析后决定可见端点。需要对比两个计划时，保持材料、解析上下文和准入策略一致。
[语料评测](corpus.md#跨文件依赖保留率)逐条核对跨文件依赖，独立参照另行检验目标是否正确。

### 成员读取的推导需求

对 `panel.current.save()`，要分别决定是否发布 `current` 的读取，以及是否需要它的类型来解析 `save`。
[成员读取计划](../internal/analysis/inference/demand.go)在名称和导入绑定完成后，处理仍需按接收者查找的普通成员。
目前 TypeScript 和 TSX 在 `inference` 中使用这套规则。

- 先从[命名空间成员、结构类型和对象字面量](../internal/ir/member_documents.go)汇总每个键可能指向的文档。
  这个索引只能排除不可能的跨文件读取。同名键出现在其他文件时，仍要检查接收者。没有接收者证据就不能连边。
- `O1` 遇到仅在本文件有目标或没有仓内端点的普通读取时，省去这次独立查找。调用目标、写入和类型使用继续求解。
  一处读取只要可能跨文件，就保留整个查找过程，包括同一位置的本地候选。
- 其他任务仍可沿表达式依赖请求这个成员。`current` 只在本文件声明时，`save` 仍能通过它找到仓内方法。
  字典的索引签名也能为某个没有独立声明的键提供值类型。

[阶段测试](../internal/pass/pipeline/demand_test.go)检查独立读取、嵌套选择和混合候选。
[预算测试](../analysis_level_test.go)对同一份输入验证提前停止与硬预算的区别。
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
置信度为 `constrained`。[回归测试](../tests/semantics/python_annotation_bindings_test.go)在 O1 和 O2 都检查这两种结果。
同一份输入上，要求更深的分析也不能替代缺失的运行时信息。

## 编译顺序

一个 Phase 可以包含通用 Pass 和语言 Pass。
通用 Pass 直接消费整张图，语言 Pass 让每个参与的适配器处理自己的文件并共享同一张图。
例如先让所有参与语言登记导出规则，再统一链接导出表，最后按语言解释导入项。

[Pipeline Builder](../internal/pass/pipeline/pipeline.go) 根据 Analysis Plan 与当前材料中的语言组合生成执行序列。
这里借鉴 LLVM [PassBuilder](https://github.com/llvm/llvm-project/blob/44a61626ed05a85ef2aecd336a8144af2ace9335/llvm/lib/Passes/PassBuilderPipelines.cpp#L1660-L1667)
按级别构造默认流程的做法。CodeGraph 用级别控制语义分析的深度。
`O0` 完成声明分析后直接进入 Selection 与 Emission。语言 Pass 只调度已登记的适配器，没有参与者的语言 Pass 和空 Phase 会被省略。
例如只有 Go 材料时会跳过 Flow Analysis，只有 Python 材料时会跳过 Go 的 type roles。
下表按执行顺序列出默认 Pipeline 的各个 Phase。

| Phase | Pass 执行顺序 | 交付的语义事实 |
|---|---|---|
| Declaration Analysis | declarations → organization → structure | 声明身份、组织根、名称空间和成员索引 |
| Flow Analysis | control flow → reaching definitions | 控制流边、各读取位置和模块出口可能到达的定义 |
| Module Resolution | module targets → exports → link exports → imports | 模块目标、导出表和导入项绑定 |
| Type Hierarchy | receivers → heritage → hierarchy → contracts | 接收者归属、继承层次和方法对应关系 |
| Binding and Inference | names → signatures → callables → member flow → guard operands → flow conditions → type narrowing → inference | 名称绑定、签名、函数候选、成员写入、声明类型、路径条件、使用位置的类型证明、表达式类型和联合求解的成员选择 |
| Reference Resolution | member evidence → members → references | 成员选择、引用目标和未解析原因 |
| Call Resolution | classify applications → calls → arguments → dispatch | 直接调用、实参绑定和可能的分派目标 |
| Dependency Discovery | discover uses → resources | 使用位置、候选绑定与各自的依据 |
| Dependency Refinement | type roles → roles | 按绑定细化的类型、读写和捕获角色 |
| Graph Lowering | type uses → lower dependencies | 有证据的符号依赖及导航记录 |

## 语言如何选择 Pass

[语言注册表](../internal/language/registry.go) 在编译前装配各适配器的 `Passes`。
[编译器](../internal/pass/pipeline/pipeline.go) 规定全局顺序，语言按需登记其中的 Pass。
每个语言 Pass 接收上下文、本轮语义图、该语言的文档路径和剩余证据额度。下表按登记情况分组，执行顺序见[默认 Pipeline](#编译顺序)。

| 语言 | 参与的语言 Pass |
|---|---|
| [Go](../internal/language/adapters/golang/passes.go) | imports、receivers、heritage、contracts、names、signatures、callables、inference、members、references、calls、arguments、dispatch、type roles |
| [JavaScript](../internal/language/adapters/ecmascript/adapter.go) | [共享模块规则](../internal/language/module/passes.go)提供 module targets、imports、heritage、names、callables、references、calls，另在 exports 登记显式导出 |
| [Python](../internal/language/adapters/python/adapter.go) | 提供结构化控制流，复用 control flow 和 reaching definitions，在 exports 按模块出口登记成员与导入，复用模块规则、guard operands、flow conditions、type narrowing 和 inference |
| [TypeScript、TSX](../internal/language/adapters/ecmascript/adapter.go) | 与 JavaScript 共用模块和显式导出规则，提供结构化控制流与块级绑定，复用 control flow、reaching definitions、guard operands、flow conditions、type narrowing 和 inference，另参与 contracts、signatures、member flow、arguments、dispatch 和 member evidence |

语言可以只参与 calls。跨阶段需要的事实必须写回图，适配器只保留语言规则。
模块语言登记各自的 exports 实现。共用的 link exports 等待所有语言提交规则，随后一次性生成[导出表](analysis.md#模块导出表)。
Go 在 imports 绑定到 Package，后续类型及调用解析按包身份读取成员和来源文件。

共用的 hierarchy 阶段在 contracts 前索引显式类型关系。方法查找只沿 extends 继承，
contracts 可以同时读取 extends 和 implements。后续推导出的方法实现关系不会被当作新的源码类型子句。

## 各 Pass 的输入与产物

各 Pass 的中间状态都属于本轮 Semantic Graph。[共享索引](ir.md#共享索引)记录事实如何标识和查找。

[默认顺序](#编译顺序)由事实何时可用决定。先计算到达定义，Python 的导出规则才能按模块正常出口选择可见名称。
先绑定测试中的类值，再沿 CFG 传播路径条件。实例类型可以立即收窄，成员条件则等到接收者推导时使用。

| Pass | 读取 | 产生 |
|---|---|---|
| declarations | Document 和声明事实 | 实体身份、声明组、声明来源及导入导出项 |
| organization | 语言和模块上下文 | Package、Module 等组织实体及根 |
| structure | 声明、组织根 | 名称空间、词法嵌套、直接成员索引 |
| control flow | [StructuredFlow](analysis.md#结构化控制流) 中的执行体、读写、分支、异常处理和跳转 | 基本块、分支与汇合、名称读写、类型测试操作数和可达的返回表达式 |
| reaching definitions | 基本块、控制流边和有序的读写 | 各读取位置和模块出口的定义集合（含[稳定闭包捕获](analysis.md#闭包捕获)）、可能未赋值的路径、可达基本块和唯一的闭包创建位置 |
| module targets | 导入说明符、解析上下文和本轮材料 | Python 和 JS/TS/TSX 的候选文档及 gitlink 边界 |
| exports | 直接成员、导入导出项、已定位的模块、模块出口定义 | 每种语言登记的公开名称、局部声明与转导出规则 |
| link exports | 全部语言的导出规则 | 以文档和公开名称为键的导出表，区分导航、类型、值及类型查询 |
| imports | 组织根、模块目标、导出表或 Go 包路径 | 按源码项绑定的导入目标、别名和重导出关系 |
| receivers | 接收者声明及包成员 | Go 方法与所属类型的 contains 关系 |
| heritage | 显式类型子句、导入和可见声明 | extends 和显式 implements 关系 |
| hierarchy | 全部语言已绑定的显式类型关系 | 按类型索引的子句及继承查找入口 |
| contracts | 方法集、继承和签名 | 方法对应关系 |
| names | 词法作用域、到达定义、包成员、已绑定的导入、条件操作数 | 普通引用、值名称绑定及其定义位置、待选择的成员位置 |
| signatures | 声明、类型注解、类型别名与定义环境 | 按声明登记签名。TypeScript 和 TSX 在 `O1` [按需读取签名](analysis.md#按需读取签名)，在 `O2` 预先推导形参、结果和[泛型实参约束](analysis.md#泛型实参推导) |
| callables | 值名称绑定、函数声明、[局部值流](analysis.md#局部值流)与别名 | 按调用位置或回调实参位置保留函数声明候选和[待选择的成员表达式](analysis.md#方法值与调用签名) |
| member flow | 到达定义、函数候选、形参写入和实参位置 | [成员值流](analysis.md#成员值流)的接收者分组、调用点写入和可达前驱索引 |
| guard operands | 控制流中的类型测试、名称、导入与调用绑定 | 类值、枚举字面量、类型谓词测试的变量与断言类型 |
| flow conditions | CFG 边上的谓词、已绑定的类值和有序读写 | 每个读取位置的共同路径条件 |
| type narrowing | 路径条件中的肯定实例测试与类型谓词 | 特定读取位置可证明的接收者类型 |
| inference | 名称、[局部值流](analysis.md#局部值流)、函数值来源、签名、实参位置、返回表达式、路径条件、使用位置的类型和类型层次 | 按需推导的[声明类型](analysis.md#声明类型)、函数与[回调返回类型](analysis.md#回调返回类型)、[类型参数上界](analysis.md#泛型上界与成员查找)、[泛型实参](analysis.md#泛型实参推导)及其[默认类型](analysis.md#泛型默认实参)、[回调形参的期望类型](analysis.md#上下文类型)、[接收者类型](analysis.md#接收者绑定)、表达式的直接输入与类型集合，参与联合求解的语言同时产生成员选择 |
| member evidence | 类型推导后仍无接收者类型的 TS 和 TSX 成员、[编译器证据](compiler.md#编译器提供的接收者类型) | 接收者类型、成员选择或独立的成员来源 |
| members | Go 接收者类型、方法集及嵌入关系 | Go 引用和调用共享的成员选择 |
| references | 普通引用、成员选择、使用方式 | 成员引用目标、未解析原因及 Go 类型转换分类 |
| classify applications | 调用语法及 callee 的绑定 | 保留真正的调用及待解析调用，排除已证明的类型转换 |
| calls | 调用位置、函数值绑定、成员选择及其[到达写入](analysis.md#属性中的函数值)、语言特有调用线索 | 直接调用目标、依据和缺口 |
| arguments | 直接目标、签名、实参 | Go 接口的具体实参类型，TS 和 TSX 的[形参输入](analysis.md#跨函数值流)与[返回值来源](analysis.md#返回值来源) |
| dispatch | 实参绑定、接口调用或未解析调用 | 保留 Go 接口目标，补充可能的实现，或沿 TS 和 TSX 的实参及返回值追踪回调候选 |
| discover uses | 绑定和分派结果 | Use、各候选的证据和已知角色、局部诊断 |
| resources | 显式启用的资源规则与 Document | 资源使用、目标和缺口 |
| type roles | Go 名称绑定及其目标声明 | 由目标类型确定的类型用途 |
| roles | 使用、候选、已有角色与词法嵌套 | 隐式读取、类型用途和捕获 |
| type uses | 显式类型子句与已绑定关系 | 继承及实现子句的使用位置 |
| lower dependencies | 细化后的绑定、所有者和证据 | 直接依赖及引用相同证据的导航记录 |

以 Go 的 `ID(Input())` 为例。语法提取保留内外两个表达式。当 `ID` 绑定到类型时，外层操作是
`TypeConversion`，只有 `Input()` 进入调用解析。最终外层生成 `uses_type` 和 `TypeUse`，内层生成
`calls` 和 `CallSite`。补料改变绑定时重建本轮语义图，先前发布的 Graph 保持不变。

对于 `Run(Client{})`，若 `Run` 的参数是接口 `Sink`，实参 Pass 记录 `Client → Sink` 的实参证据。
分派 Pass 根据这条证据给 `s.Send()` 补充 `Client.Send`，同时保留 `Sink.Send`。
这种对应无法证明具体实例流到特定调用，新增实现候选的置信度为 `speculative`。
[阶段测试](../internal/pass/pipeline/passes_test.go) 在依赖关系生成前分别检查这些中间事实。

## 增加一个 Pass

从下一阶段缺少的事实出发。先给事实定义身份、输入依据和适用范围，再在最后一个前置条件满足后、
第一个消费者运行前插入 Pass。通用规则直接操作 `ir.Graph`。语言专有规则若符合已有 Pass 的输入和产物，
只在适配器的 `Passes` 中登记。增加语言 Pass 时，在 [pass.ID](../internal/pass/pass.go) 定义名称，
在 `compilation.pipeline` 的对应 Phase 中指定位置，并更新[阶段测试](../internal/pass/pipeline/passes_test.go)。
只有独立的语义目标才需要新增 Phase。多个 Pass 共用的事实和索引放在 `ir`，推导规则放在 `analysis`，执行顺序由 `pass/pipeline` 维护。
存在循环依赖的分析先确定任务、合并规则和收敛条件，再使用[固定点求解](analysis.md#固定点求解)。记录候选时遵守证据预算，失败或取消会丢弃本轮结果。
验证时分别断言新事实、消费它的后续结果和最终公共图，避免仅检查最终边数。
