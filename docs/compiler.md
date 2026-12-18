# 从源码到 Symbol Graph

CodeGraph 把构图看作一次编译。**多语言以 Semantic Graph 为共享 IR，沿同一条默认的 Semantic Analysis Pipeline
逐步构建语义事实，各语言适配器预先声明参与哪些 Pass、提供哪些规则。**

## 从源码到图

以 `item.save()` 为例。解析器可以识别调用语法。要确定目标声明，还需要知道 `item` 来自哪次赋值、
这次赋值的表达式返回什么类型、该类型有哪些成员。每个答案都可以成为下一步的输入。
最终，调用者可以从图中查到这条依赖及其依据。

```text
同一快照的 Document（源码、清单、配置等）
    ↓ Frontend 提取单文件事实
Facts + 本轮解析上下文
    ↓ Semantic Analysis 按分析级别推导语义
Semantic Graph（共享 IR）
    ↓ Backend 生成图，依次执行 Lowering → Selection → Emission
公共 Node、Relation 和证据
    ↓ 构建 Symbol / Document / Directory 索引，原子发布
只读 Graph
```

| 产物 | 回答的问题 | 生命周期 |
|---|---|---|
| [Facts](../facts.go) | 这一份文件写了什么，名称出现在哪个作用域 | 脱离语法树，可在补料或切换分析目标时复用 |
| [Semantic Graph](../internal/ir/graph.go) | 在这批材料和解析上下文中，每个名称、表达式和调用能绑定到谁 | 一次编译私有，跨 Pass 共享，补料后重建 |
| [Graph](graph.md) | 消费者能查询哪些声明、源码位置、依赖及证据 | 一次成功发布的只读结果，后续构建不改变它 |

**Symbol Graph 是已发布 Graph 中的声明层。** 例如局部绑定可以参与类型推导，最终只需发布调用者到方法的依赖。
源码导航可以另外保留 `CallSite`。能定位到文件的导入还可直接支撑 Document 依赖。
[三层图](graph.md#直接关系如何形成)按发布的证据建立索引，查询无需读取编译器状态。

## 模型与职责

[Extractor](../extractor.go) 逐份处理 Document。[Builder](../builder.go) 持有同一快照接纳的材料。
[一次构建](../compilation.go)根据分析级别制定计划，把 Facts、清单和调用方的解析上下文组织为 `BuildScope`。
[语言规则](../internal/language/scope.go)在此时判断哪些使用可归为[外部依赖](build.md#仓内目标与外部依赖)，结果仅对本轮有效。

一次编译分为三个阶段。以 `box.current.save()` 为例，各阶段交付的结果可以直接作为下一步的输入。

| 阶段 | 责任 | 例子 |
|---|---|---|
| [Frontend](../internal/frontend) | 识别材料、解析源码，提取脱离语法树的单文件事实 | 保存 `box` 的词法作用域、成员访问和调用位置 |
| [Semantic Analysis](../internal/analysis) | 通过[名称绑定](../internal/analysis/binding)、[控制流与数据流](../internal/analysis/flow)、[类型系统](../internal/analysis/types)和[联合推导](../internal/analysis/inference)逐步补充事实 | 求出 `current` 的类型，确定 `save` 的候选声明、调用角色及依据 |
| [Backend](../internal/backend) | 根据语义事实生成图，按准入策略选择实体并生成公共值 | 把调用者到 `save` 的绑定转为 `calls`，保留位置与证据 |

三个阶段共用两项基础设施。

- [IR](../internal/ir) 定义单文件事实和本轮 [Semantic Graph](../internal/ir/graph.go) 的身份、索引与证据。不同使用位置可以引用同一声明，各自保留推导结果。
- [Pass](../internal/pass/pass.go) 定义执行单元与参与方式。[Pipeline](../internal/pass/pipeline/pipeline.go) 按 Analysis Level 和语言登记安排 Phase 与 Pass，调度语义分析和后端的 Graph Lowering。每个 Pass 在全部参与语言上完成后才推进下一步。

[语言适配器](../internal/language/registry.go) 为前端提供语法提取规则，按 Pass 登记语言特有的分析规则。
共享 Analysis 只依赖 IR 和其他共享分析。后端只消费已经得到的事实，名称解析和类型推导都在分析阶段完成。
[目录依赖测试](../internal/layers_test.go)检查这些边界。[根包](../compilation.go)负责协调各阶段、预算和发布。

Pipeline 的执行顺序描述分析器如何工作。程序自身的控制流由基本块和分支边表达。
这些分析可以在同一 Pass 内相互依赖。例如接收者类型决定成员选择，选中的方法又决定调用结果类型。
[固定点求解器](../internal/analysis/fixpoint)按事实变化重新调度读者，让不同 Pass 复用相同的求解机制。
类型系统贯穿签名、推导和成员解析，详见[泛型实例化](analysis.md#泛型实例化)。

gotreesitter 负责 grammar 识别、解析和语法树遍历。Canopy `pkg/facts` 提取声明、签名、调用和参数等语法事实。
语言适配器结合语法树补充作用域、读写与分支。公共查询由 [graphstore](../internal/graphstore) 对接 GoGraph。
语法树、求解器状态和查询引擎对象留在各自的实现内部。

## 追踪一次方法调用

```ts
// model.ts
export class Session { save() {} }
export class Factory {
  static async open(): Promise<Session> { return new Session() }
}

// app.ts
import { Factory } from './model'
class Session {}
export async function run() {
  const item = await Factory.open()
  item.save()
}
```

调用方和声明方都有一个 `Session`。要证明 `save` 指向哪个方法，必须保留每个名称出现的作用域和声明身份。

| 关键 Pass | 写入 Semantic Graph 的事实 | 下一步如何使用 |
|---|---|---|
| exports → link exports → imports | 导出表把公开名 `Factory` 关联到类声明，导入项绑定到该目标 | 在 `app.ts` 查找本地名时能取到跨文件声明 |
| names | `Factory` 在值位置指向 `model.ts` 导出的类，`item` 指向局部声明 | 推导静态接收者和局部变量的类型 |
| signatures | 在 `model.ts` 解析 `open` 的返回值，得到包裹 `model.Session` 的 Promise | 调用点按方法声明读取返回类型，即使本地有同名类 |
| inference | 选中 `Factory.open` 后，表达式分析从 `await` 得到 `item` 的类型，成员分析据此选中 `Session.save` | 同一成员位置的引用与调用共享选择结果 |
| references | 按位置和使用方式确定成员引用目标，保留未解析原因 | 识别调用位置的 callee，区分调用与类型转换 |
| calls | 记录 `open` 和 `save` 两处直接调用及证据 | 后续可以补充分派候选并按使用位置汇集证据 |
| discover uses → roles | 两个使用位置保留调用目标、角色及依据 | 为每个候选生成相应的关系 |
| lower dependencies | `item.save()` 产生 `run → Session.save`。初始化中的调用按声明归属记录 | 发布时可以保留局部声明，也可以把初始化依赖归给 `run` |

对上面的两份文件执行 `Build`，只看 `app.ts` 发出的调用，结果如下。

| 分析级别 | Admission | `calls` 的来源和目标 | 文件依赖 |
|---|---|---|---|
| `O0` | 默认或分析预设 | 无 | 无 |
| `O1` 或 `O2` | `nil` | `run.item → Factory.open`、`run → Session.save` | `app.ts → model.ts` |
| `O1` 或 `O2` | [`AnalysisAdmission()`](admission.md#局部绑定与依赖归属) | `run → Factory.open`、`run → Session.save` | `app.ts → model.ts` |

两次调用都能支撑同一条文件边。只检查文件边无法发现其中一次调用漏绑。

[阶段测试](../internal/pass/pipeline/passes_test.go) 检查以上事实出现的顺序，也覆盖 Go 的 `_, item := Load()`。
返回值按位置保存，忽略第一个结果仍然要从第二个槽位取类型。接收者的类型、选中的成员和调用的可能实现各有自己的证据。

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
如果按变量的声明文件直接裁掉整个表达式，调用目标也会丢失。`O1` 在四个位置分别选择工作。

1. **数据流**。到达定义保留模块出口、导入、歧义绑定和调用目标需要的名字。类型收窄保留可能作为接收者或通过别名、分支操作数参与推导的受保护变量。
   对保留的名字跟踪写入、删除、失效和循环回边，维持控制流的可达性。无法区分同名变量时保留各作用域的读写。
2. **绑定**。仅跳过已经证明指向当前 callable 自身局部变量或常量的普通读写。调用目标、成员、捕获及尚未确定归属的引用继续解析。
   表达式和函数值仍可读取单文件操作数事实，所以 `createClient` 的返回类型可以参与 `send` 的选择。
3. **细化**。同一使用位置只要有一个跨文件目标，就细化整个候选集。仅指向本文件的普通名称可停在 `uses`。显式读写、类型转换和闭包捕获仍保留。
4. **投影**。保留跨文件目标所在位置的导航记录和全部候选，包括同文件候选。继承、实现和资源使用也保留导航。
   其他操作可省略使用节点，已推导的局部依赖仍可连接声明。缺少使用节点不能推出源码没有该使用。

`Options.Analysis` 限制计划实际执行的工作量。预算耗尽时构建失败，编译器不会自动切换到较低精度。
[Admission](admission.md) 在提取前选择材料，在分析后决定可见端点。需要对比两个计划时，保持材料、解析上下文和准入策略一致。
[语料评测](corpus.md#跨文件依赖保留率)逐条核对跨文件依赖，独立参照另行检验目标是否正确。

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

**Phase 按语义目标分组，Pass 按事实依赖排序。** 一个 Phase 可以包含通用 Pass 和语言 Pass。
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
| Binding and Inference | names → signatures → callables → guard operands → type narrowing → inference | 名称绑定、签名、函数候选、声明类型、使用位置的类型证明、表达式类型和联合求解的成员选择 |
| Reference Resolution | members → references | 成员选择、引用目标和未解析原因 |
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
| [Python](../internal/language/adapters/python/adapter.go) | 在 control flow 解释分支与读写，复用 reaching definitions，在 exports 按模块出口登记成员与导入，复用模块规则、guard operands、type narrowing 和 inference |
| [TypeScript、TSX](../internal/language/adapters/ecmascript/adapter.go) | 与 JavaScript 共用模块和显式导出规则，在 control flow 解释分支与块级绑定，复用 reaching definitions、guard operands、type narrowing 和 inference，另参与 contracts 和 signatures |

语言可以只参与 calls。跨阶段需要的事实必须写回图，适配器只保留语言规则。
模块语言登记各自的 exports 实现。共用的 link exports 等待所有语言提交规则，随后一次性生成[导出表](analysis.md#模块导出表)。
Go 在 imports 绑定到 Package，后续类型及调用解析按包身份读取成员和来源文件。

共用的 hierarchy 阶段在 contracts 前索引显式类型关系。方法查找只沿 extends 继承，
contracts 可以同时读取 extends 和 implements。后续推导出的方法实现关系不会被当作新的源码类型子句。

## 各 Pass 的输入与产物

各 Pass 的中间状态都属于本轮 Semantic Graph。[共享索引](analysis.md#共享索引)记录事实如何标识和查找。

[默认顺序](#编译顺序)由事实何时可用决定。先计算到达定义，Python 的导出规则才能按模块正常出口选择可见名称。
类型收窄只需要先求出类型测试中的类值。完整的接收者推导在收窄之后启动，让链式表达式从第一次读取起就使用该位置的类型。

| Pass | 读取 | 产生 |
|---|---|---|
| declarations | Document 和声明事实 | 实体身份、声明组、声明来源及导入导出项 |
| organization | 语言和模块上下文 | Package、Module 等组织实体及根 |
| structure | 声明、组织根 | 名称空间、词法嵌套、直接成员索引 |
| control flow | 语句、条件表达式、词法作用域 | 基本块、分支与汇合、名称读写、类型测试操作数和可达的返回表达式 |
| reaching definitions | 基本块、控制流边和有序的读写 | 各读取位置和模块出口的定义集合、可能未赋值的路径 |
| module targets | 导入说明符、解析上下文和本轮材料 | Python 和 JS/TS/TSX 的候选文档及 gitlink 边界 |
| exports | 直接成员、导入导出项、已定位的模块、模块出口定义 | 每种语言登记的公开名称、局部声明与转导出规则 |
| link exports | 全部语言的导出规则 | 以文档和公开名称为键的导出表，区分导航、类型、值及类型查询 |
| imports | 组织根、模块目标、导出表或 Go 包路径 | 按源码项绑定的导入目标、别名和重导出关系 |
| receivers | 接收者声明及包成员 | Go 方法与所属类型的 contains 关系 |
| heritage | 显式类型子句、导入和可见声明 | extends 和显式 implements 关系 |
| hierarchy | 全部语言已绑定的显式类型关系 | 按类型索引的子句及继承查找入口 |
| contracts | 方法集、继承和签名 | 方法对应关系 |
| names | 词法作用域、到达定义、包成员、已绑定的导入、条件操作数 | 普通引用、值名称绑定及其定义位置、待选择的成员位置 |
| signatures | 声明、类型注解、类型别名与定义环境 | 按声明和位置索引的形参与结果类型 |
| callables | 值名称绑定、函数声明、到达定义与别名 | 按调用位置索引的函数候选及绑定依据 |
| guard operands | 控制流中的类型测试、名称和导入绑定 | 类型测试使用的类值 |
| type narrowing | 控制流、写入和类型测试的求值结果 | 只在特定使用位置成立的类型 |
| inference | 名称、函数候选、签名、实参位置、返回表达式、使用位置的类型和类型层次 | 按需推导的[声明类型](analysis.md#声明类型)、函数返回类型、[回调形参的期望类型](analysis.md#上下文类型)、表达式的直接输入与类型集合，参与联合求解的语言同时产生成员选择 |
| members | Go 接收者类型、方法集及嵌入关系 | Go 引用和调用共享的成员选择 |
| references | 普通引用、成员选择、使用方式 | 成员引用目标、未解析原因及 Go 类型转换分类 |
| classify applications | 调用语法及 callee 的绑定 | 保留真正的调用及待解析调用，排除已证明的类型转换 |
| calls | 调用位置、函数值绑定、成员选择、语言特有调用线索 | 直接调用目标、依据和缺口 |
| arguments | 直接目标、签名、实参 | Go 接口形参与具体实参类型的对应、参数序号和传入位置 |
| dispatch | 实参绑定、方法集和接口调用 | 保留接口目标，补充可能的实现及其来源 |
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

## 固定点求解

Pass 之间的先后关系由 Pipeline 确定。若两个分析彼此需要对方的结果，就让它们在同一个 Pass 内求解。
例如 `inference` 需要用接收者类型选择成员，又要用选中的成员计算下一层表达式的类型。
当接收者来自没有返回注解的函数时，调用点读取[函数摘要](analysis.md#函数摘要)对应的结果。
函数体中的返回表达式也可以依赖成员选择，三者共用同一轮求解和 `TypeSteps` 预算。

分析任务读取事实时登记依赖。新候选或更强证据到达时，求解器只调度依赖它的任务。
队列清空后，`references` 和 `calls` 才能读取稳定的结果。缺乏依据的环仍可没有目标。
任务划分、变化条件与预算见[固定点求解算法](analysis.md#固定点求解)。

### 数据流求解

`reaching definitions` 和 `type narrowing` 共用前向数据流求解器。前者保留任一路径可能到达的定义，
后者只保留所有可达路径都支持的类型。它们在不同 Pass 运行，各自收敛后交付结果。
具体的合并规则、回边和取消行为见[基本块上的数据流求解](analysis.md#数据流求解)。

## 依赖发现与细化

一个名称指向谁、它如何使用这个目标、证据有多强，可以分别回答。三个 Phase 通过同一份[使用与绑定模型](../internal/ir/use.go)传递结果。

1. [Dependency Discovery](../internal/analysis/dependency/discovery.go) 将引用、调用和资源的解析结果按源码位置组织为 `Use`。
   `UseSite` 记录语法来源、序号、所属声明和直接导入项。每份目标证据形成一个 `UseBinding`，保存目标、依据、置信度和可选的证据位置。
   空候选集表示尚未找到目标。已确定的调用角色和复合赋值的读写角色随绑定保留。
2. [Dependency Refinement](../internal/analysis/dependency/refinement.go) 在已有绑定上补充 `Role` 集合。例如 Go 适配器根据目标声明判定类型用途，
   通用规则补充隐式读取和词法捕获。不同候选独立细化。`x += y` 的 `x` 同时读写，内层函数还可能捕获它。
3. [Graph Lowering](../internal/backend/lowering/dependencies.go) 把每个已知角色投影为具体关系。已有目标、角色尚未细化时才发布 `uses`。
   无目标时只能保留适用的导航位置和诊断。`Occurrence` 是按角色组织的导航视图，复用依赖边的证据。
   源码中的继承和实现子句沿用类型层次已有的边，推导出来的方法契约不产生新的源码位置。

例如 `run` 读取同文件的全局变量 `limit`，又调用另一个文件里的 `send`。

```text
                           O1                  O2
run → limit                uses                reads
run → send                 calls               calls
```

两次构建都能[按依赖查询](query.md#按依赖查询)这两个目标。具体的角色一旦明确，就无需额外发布一条 `uses`。
关系种类参与公共 ID 的计算，跨级别对照时用源码位置和端点识别同一处使用。
`AnalysisLevel` 决定推导哪些事实，`Role` 区分使用方式，`Confidence` 则描述每份证据的强度。三者相互独立。

这一设计借鉴了 Clang 索引中可组合的 [SymbolRole](https://github.com/llvm/llvm-project/blob/44a61626ed05a85ef2aecd336a8144af2ace9335/clang/include/clang/Index/IndexSymbol.h#L105-L111)
和 LLVM [LazyCallGraph](https://github.com/llvm/llvm-project/blob/44a61626ed05a85ef2aecd336a8144af2ace9335/llvm/include/llvm/Analysis/LazyCallGraph.h#L117-L123)
中调用蕴含引用的关系。CodeGraph 把这个查询原则扩展到读写、类型、资源及契约依赖。

## 图生成与准入

Backend 的工作称为 **Graph Generation**。分析阶段确定语义，后端决定这些事实在公共图中如何表达。

1. [Lowering](../internal/backend/lowering) 将绑定及角色转换为直接依赖和导航记录。这个阶段仍写入本轮 IR，与分析共用关系和证据预算。`O0` 跳过这一步。
2. [Selection](../internal/backend/selection) 根据准入策略选择实体，确定需要保留的跨文件依赖端点，并记录初始化依赖应归属的调用者。
3. [Emission](../internal/backend/emission) 使用选中的实体和依赖归属生成公共 ID、节点、关系与证据。选择和生成公共值都保持语义索引不变。

[构建协调器](../compilation.go)取得公共值后[建立三层索引](../levels.go)，成功后由 Builder 一次发布。
[Graph Store](../internal/graphstore) 为只读查询提供存储与执行能力。后端无需了解查询引擎。

回到 [`item.save()`](#追踪一次方法调用)。可以沿 `run → Session.save` 查声明依赖，
沿 `app.ts → model.ts` 查文件依赖，也可以在发布了 `CallSite` 时查询源码位置。
这三种查询的共同依据是同一处调用的绑定结果。聚合保留原始关系 ID，便于[回查](query.md#回查聚合证据)。

[发布策略](admission.md#跨文件依赖保留)定义局部初始化依赖的来源和保留跨文件依赖所需的端点。
[三层图一致性检查](corpus.md#跨文件依赖保留率)分别验证分析深度和发布范围变化对依赖的影响。

## 增加一个 Pass

从下一阶段缺少的事实出发。先给事实定义身份、输入依据和适用范围，再在最后一个前置条件满足后、
第一个消费者运行前插入 Pass。通用规则直接操作 `ir.Graph`。语言专有规则若符合已有 Pass 的输入和产物，
只在适配器的 `Passes` 中登记。增加语言 Pass 时，在 [pass.ID](../internal/pass/pass.go) 定义名称，
在 `compilation.pipeline` 的对应 Phase 中指定位置，并更新[阶段测试](../internal/pass/pipeline/passes_test.go)。
只有独立的语义目标才需要新增 Phase。多个 Pass 共用的事实和索引放在 `ir`，推导规则放在 `analysis`，执行顺序由 `pass/pipeline` 维护。
存在循环依赖的分析先确定任务、合并规则和收敛条件，再使用[固定点求解](#固定点求解)。记录候选时遵守证据预算，失败或取消会丢弃本轮结果。
验证时分别断言新事实、消费它的后续结果和最终公共图，避免仅检查最终边数。

## 语言接入

[pass.Func](../internal/pass/pass.go) 定义语言 Pass 的输入，[Adapter](../internal/language/adapters/adapter.go) 组合提取、组织、阶段规则与能力说明。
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

### 复用编译器库

缺少某类事实时，先看已有依赖或用 Go 实现的编译器库能否直接提供。复用的单位可以小到一个 Pass。
库的实现语言和它分析的源码语言彼此独立。语言专有的前端由适配器调用，通用算法可以在共享分析阶段复用。

以 Python 的作用域分析为例，编译器符号表可以区分局部名称、全局名称和闭包自由变量。
适配器还需要把这些分类关联到源码中的声明与使用位置。后续 Pass 才能读取具体的写入、到达定义和导入来源。
同一名称在函数内属于局部变量，仍不足以确定某次读取能到达哪一次赋值。

选择实现时，先核对库接受的输入和返回的事实。能直接复用当前语法树时，优先共享同一轮解析。
库需要独立 AST 时，对照固定语料验证位置映射、缺失依赖时能保留的事实，以及解析时间和内存开销。
适配器将结果转换为脱离库对象的事实，保留证据和未知项。跨文档查询只使用调用方提供的快照。
同一类事实由一个实现负责，避免两个解析器对同一位置给出互相冲突的绑定。

## 验证边界

接入需要验证阶段依赖、源码身份、语言隔离、取消与预算，并为实际新增的语义建立契约。
测试适配器验证无需修改 Core 即可接入组织、绑定和关系解析；现有真实语言契约验证 grammar 兜底及语义规则。
结构调整应比较固定语料的完整图、诊断和独立评测结果，而不只比较节点数量。

## 设计依据

- MLIR 的 [DataFlowSolver](https://github.com/llvm/llvm-project/blob/44a61626ed05a85ef2aecd336a8144af2ace9335/mlir/include/mlir/Analysis/DataFlowFramework.h#L307-L318) 允许分析共享状态并按依赖调度。[SCCP](https://github.com/llvm/llvm-project/blob/44a61626ed05a85ef2aecd336a8144af2ace9335/mlir/lib/Transforms/SCCP.cpp#L120-L129) 将可执行路径分析和稀疏常量传播放在同一次求解中。CodeGraph 借鉴这一调度方式，用本轮 Semantic Graph 表达事实。

- Lattner 和 Adve 的 [LLVM: A Compilation Framework for Lifelong Program Analysis & Transformation](https://llvm.org/pubs/2004-01-30-CGO-LLVM.pdf) §2.1、§3.2 和图 4 说明了显式控制流及公共中间表示如何支撑不同前端复用分析。CodeGraph 保留名称绑定、源码位置和证据精度，语言规则将具体条件翻译成共享的控制流事实。
