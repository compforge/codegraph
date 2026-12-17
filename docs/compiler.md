# 从源码到 Symbol Graph

**CodeGraph 将源码编译为可查询的图。Semantic Graph 是逐步发现、细化和传播语义事实的共享 IR。
Pipeline 定义分析过程，AnalysisLevel 定义分析深度，语言适配器提供语义规则，消费者决定需要哪些事实。**

## 从源码到图

以原生编译工具链为例，编译器前端要识别声明、绑定名称、理解类型和控制流，后端据此生成目标代码，链接器把目标文件组合成可执行文件。
CodeGraph 与编译器前端有许多共同问题。产物的用途决定要把哪些问题解到什么程度。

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

多语言共享一条默认的 Semantic Analysis Pipeline。语言适配器声明参与哪些 Pass、各自提供什么规则。
每次编译创建一张 [Semantic Graph](../internal/semantic/graph.go)。各 Pass 直接读取已有事实，把新事实和推导依据写回同一张图。
最终[投影](../internal/semantic/projection.go)产生符号依赖和导航记录，调用方按准入策略得到可查询的 Symbol Graph。

```text
Document
    ↓  gotreesitter                              词法与语法分析
Syntax Tree
    ↓  Canopy pkg/facts + Language Adapter       单文件提取与作用域分析
Facts                              Analysis Level
    │                                     ↓
    ↓  Semantic Analysis Pipeline ← Analysis Plan
    │    Phase → Phase → … → Projection
    │      └─ Pass → Pass → …
    │          ↕      ↕
    │         Semantic Graph
    ↓  Selection → Assembly
Symbol Graph → Document Graph → Directory Graph
```

以 `f()` 为例，gotreesitter 识别调用表达式，Canopy 的[语法事实提取](../internal/language/syntax/module.go)提供被调名称、位置和实参等信息。
语言适配器结合语法树补充作用域、读写和分支等事实。提取结束后只保留脱离语法树的 Facts。
同一个 `f()` 在不同路径上可能调用不同的函数，目标由本轮编译结合到达定义、导入绑定和函数值确定。

[编译器](../internal/compiler/pipeline.go)按事实依赖安排 Pass。每个 Pass 在所有参与语言上完成后，下一步才能消费其产物。
[语言适配器](#语言如何选择-pass)按 Pass 登记规则，可以采用共享实现或专用实现。
算法可以跨 Phase 复用。到达定义和类型收窄共享[前向数据流分析](#数据流求解)，
它们与表达式类型推导、模块转导出共用[固定点求解](#固定点求解)的调度机制。

| 要回答的问题 | 从哪里读 |
|---|---|
| 哪一步需要哪些事实 | [执行顺序](../internal/compiler/pipeline.go) 与 [阶段测试](../internal/compiler/passes_test.go) |
| 事实如何标识、查询和复用 | [语义图](../internal/semantic) 与 [共享索引](#共享索引) |
| 某种语言如何参与编译 | [语言注册表](../internal/language/registry.go) 与 [适配器契约](../internal/language/adapters/adapter.go) |
| 哪些事实成为公共节点与关系 | [Kind 与 lowering](kinds.md) 和 [准入](admission.md) |
| 如何提供材料和控制构建 | [构建与局部材料扩展](build.md) |

## 分析目标与执行计划

Phase 按语义目标分组，Pass 按事实依赖排序。[编译器](../internal/compiler/compiler.go)把一次构建的 `Options.Level`
转换为 [Analysis Plan](../internal/semantic/plan.go)。计划先决定执行哪些 Phase，再决定各 Pass 需要处理哪些事实。
语言适配器仍按同一份登记表提供规则。计划只影响本轮编译，提取缓存和单文件 Facts 可供不同目标复用。

`AnalysisLevel` 用大写字母 O 和数字表示分析深度。级别越高，要求推导的语义事实越多。
调用方通过 `Options{Level: codegraph.O1}` 选择级别，省略该字段时默认使用 `O2`。

| 级别 | 分析范围 | 适用场景 |
|---|---|---|
| `O0` 声明结构 | 只运行 Declaration Analysis，建立声明、组织和结构。保留导入导出语法项，跳过使用解析和资源匹配 | 展示声明大纲和层级 |
| `O1` 符号依赖 | 在声明结构上优先推导跨 Document 依赖。保留必要的局部推导，部分文件内依赖只确定目标 | 查找跨文件调用者、分析文件与目录依赖 |
| `O2` 完整分析（默认） | 执行全部阶段，保留支持的依赖和源码使用位置，包括未绑定的位置 | 逐个使用点导航、文件内依赖分析 |

消费方按任务选择能提供所需事实的最低级别。比如[查找受改动影响的候选测试](usage.md#从改动文件查找候选测试)时，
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

## 依赖发现与细化

一个名称指向谁、它如何使用这个目标、证据有多强，可以分别回答。三个 Phase 通过同一份[使用与绑定模型](../internal/semantic/use.go)传递结果。

1. [Dependency Discovery](../internal/semantic/discovery.go) 将引用、调用和资源的解析结果按源码位置组织为 `Use`。
   `UseSite` 记录语法来源、序号、所属声明和直接导入项。每份目标证据形成一个 `UseBinding`，保存目标、依据、置信度和可选的证据位置。
   空候选集表示尚未找到目标。已确定的调用角色和复合赋值的读写角色随绑定保留。
2. [Dependency Refinement](../internal/semantic/refinement.go) 在已有绑定上补充 `Role` 集合。例如 Go 适配器根据目标声明判定类型用途，
   通用规则补充隐式读取和词法捕获。不同候选独立细化。`x += y` 的 `x` 同时读写，内层函数还可能捕获它。
3. [Projection](../internal/semantic/projection.go) 把每个已知角色投影为具体关系。已有目标、角色尚未细化时才发布 `uses`。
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

| 阶段 | 写入 Semantic Graph 的事实 | 下一步如何使用 |
|---|---|---|
| names | `Factory` 在值位置指向 `model.ts` 导出的类，`item` 指向局部声明 | 推导静态接收者和局部变量的类型 |
| signatures | 在 `model.ts` 解析 `open` 的返回值，得到包裹 `model.Session` 的 Promise | 调用点按方法声明读取返回类型，即使本地有同名类 |
| inference | 选中 `Factory.open` 后，表达式分析从 `await` 得到 `item` 的类型，成员分析据此选中 `Session.save` | 同一成员位置的引用与调用共享选择结果 |
| references | 按位置和使用方式确定成员引用目标，保留未解析原因 | 识别调用位置的 callee，区分调用与类型转换 |
| calls | 记录 `open` 和 `save` 两处直接调用及证据 | 后续可以补充分派候选并按使用位置汇集证据 |
| projection | 直接依赖 `run → Factory.open` 和 `run → Session.save` 与导航位置共用证据 | 按准入策略装配公共图 |

[阶段测试](../internal/compiler/passes_test.go) 检查以上事实出现的顺序，也覆盖 Go 的 `_, item := Load()`。
返回值按位置保存，忽略第一个结果仍然要从第二个槽位取类型。接收者的类型、选中的成员和调用的可能实现各有自己的证据。

## 单文件作用域分析

在 Python 表达式 `[run() for run in run()]` 中，最右侧调用读取外层的 `run`，左侧调用读取循环变量。
同一段语法内的名称可以有不同的求值环境，绑定也可能由后面的语句决定。
Python 和 JS/TS 共用[单文件前端](../internal/language/syntax/module.go)的两个 Pass。

| Pass | 输入 | 产物 |
|---|---|---|
| `CollectScopes` | 语法树、声明、签名、导入项 | [ScopeFacts](../internal/semantic/scope.go) 记录作用域范围、语法嵌套、绑定位置和语言指令 |
| `AnalyzeScopes` | 当前文件的完整 ScopeFacts | [SymbolTable](../internal/semantic/scope.go) 按名称和所属作用域索引绑定，确定查找父级和重定向 |

收集阶段记录绑定出现的位置，完整的符号表由分析阶段生成。[Python](../internal/language/adapters/python/scopes.go) 处理类体可见性、
推导式和 `global`、`nonlocal`，[ECMAScript](../internal/language/adapters/ecmascript/scopes.go) 确定
`var` 的归属。作用域分析只读取收集到的事实，无需再次遍历语法树。

作用域分析确定名称归属，例如函数体内的 `x` 是局部名称还是模块名称。[到达定义](#到达定义)再判断哪些写入可能影响每次读取。
引用、调用和继承提取都要使用这张表，因此它随 `Facts.Lexical` 缓存。补料时可直接复用单文件结果。
跨文件的 `names` 结合本轮导入目标解析名称，`callables` 再判断该绑定可能持有哪些函数。
例如局部箭头函数可以遮蔽同名模块函数并成为调用目标。未能确定值的局部绑定仍阻止同名回退，
调用诊断为 `dynamic_call`。见[作用域回归测试](../tests/semantics/scope_analysis_test.go)。

`BindingSpace` 在词法作用域和模块导出表中区分类型和值。查找沿父级逐层进行，只有能提供所需含义的
绑定才会遮蔽外层名称。同一层的 `interface load` 和 `const load = fetch` 分别提供类型和值。
`arg: load` 读取接口，`load()` 和 `typeof load` 读取变量。后两者的导入限制不同，
类型查询可以查看仅通过类型导入可见的值，运行时调用需要可执行的值路径。

## 表达式、值、类型与绑定

| 概念 | 身份与作用 |
|---|---|
| [ExpressionKey](../internal/semantic/values.go) | 标识一次求值的对象。TS 和 Python 使用文件与字节范围，Go 使用定义文件和本轮不可变的类型或表达式结构。 |
| [Value](../internal/semantic/values.go) | 某个表达式的静态求值结果。`Inputs` 指向求值规则直接读取的表达式，`Types` 保存候选类型。 |
| Type | 具名类型引用 `SymbolID`，结构类型保留定义位置。外层容器顺序、成员限制和泛型应用位置参与类型判等。 |
| [Binding](../internal/semantic/scope.go) | 词法作用域中的名称和声明位置。缺少声明目标的绑定仍可以遮蔽外层名称。 |
| [DefinitionSet](../internal/semantic/reaching.go) | 按文件内的源码范围标识可能到达的写入，另行记录是否有路径未赋值。 |
| [NameBinding](../internal/semantic/bindings.go) | 值操作数对应的局部定义位置或候选声明。仅在类型位置有效的导入不能提供类值。 |
| [CallableBinding](../internal/semantic/bindings.go) | 按被调用名称的位置索引函数声明候选与依据。调用结果和回调形参可在生成调用边前读取它。 |
| [Signature](../internal/semantic/signatures.go) | 按声明 Ref 索引的形参和结果类型。保留声明环境、参数顺序和未知槽位。 |
| [Selection](../internal/semantic/bindings.go) | 按文件与成员 token 范围索引，保留选中的声明和继承证据。已知接收者上没有合法成员时，禁止按同名方法猜测。 |
| [ReferenceBinding](../internal/semantic/bindings.go) | 本轮对某个引用位置的解释。按文档与引用序号记录操作、候选目标、依据及未解析原因。 |

提取阶段的 [ValueFlow](../internal/semantic/expressions.go) 只描述单文件内的表达式操作与注解。
求值规则沿词法绑定、导入和类型层次推导候选。值之间的依赖只表达类型计算读过哪些输入，
不能证明运行时对象流向，也不会自动生成公共依赖边。

[Inference](../internal/semantic/inference.go) 按需求解声明签名所需的类型别名、候选接收者和调用注解可达的表达式。
当输入增加候选或证据变强时，工作队列重新计算读取该事实的表达式或成员选择，直到收敛。
无独立依据的环得到空候选集。`Lookup` 区分已求值但无证据和从未求值。
每次求解在收敛后才写入结果，预算失败或取消会终止本轮编译。
`Analysis.TypeSteps` 为表达式和成员分析的每次任务执行及每个产出候选计费，`Analysis.FlowSteps` 单独限制 CFG 上的传播工作。`BuildReport.Analysis` 分别记录实际消耗。

[Go](../internal/language/adapters/golang/expressions.go) 对调用结果、成员、下标和 range 等需要传播的接收者求值。
[模块语言](../internal/language/module/expressions.go) 读取 TS / TSX 的表达式操作、Python 参数注解和运行时类型测试的类操作数。
没有值线索的文档跳过求值。每种语言决定哪些证据允许传播，例如未能收窄的联合类型可以保留未知。

### 到达定义

`control flow` 将语句转换为[控制流图](../internal/semantic/flow.go)（CFG）。语言适配器按实际求值顺序登记读取、写入和删除。
Python 用独立入口隔离函数和类体。TS / TSX 在同一函数中还需要区分块级绑定，因此 `FlowVariable` 同时记录名称和所属作用域。
两种前端都用 `Split` 将条件和类型证据附到分支上，再用 `Join` 连接仍会执行后续语句的路径。
[Reaching Definitions](../internal/semantic/reaching.go) 在 CFG 上向前传播每个名称可能来自的写入位置。写入产生一个新定义并替换旧定义，
删除使名称失去当前值。汇合处取可达前驱的并集，`return` 和 `raise` 结束的路径不参与后续汇合。

```python
def choose(flag):
    from first import run as f
    if flag:
        from second import run as f
        f()                     # second.run
    f()                         # first.run 或 second.run
```

`Index.Reaching[path].Uses` 按读取位置记录定义集合，`Exit` 按名称记录模块正常结束时的定义集合。
上例第一次调用只读到第二个导入项，第二次调用可以读到两个。若去掉第一次导入，`flag` 为假时 `f` 尚未赋值。
汇合结果用 `MayBeUnbound` 保留这一信息，名称解析不会据此认定 `second.run` 是确定目标。

`reaching definitions` 只需要文件内的位置和路径，因此可以先于 `exports` 运行。
`exports` 用模块出口选择可转发的名称，`names` 将每次读取关联到已链接的导入项或局部声明。
对于 `saved = f`，`callables` 读取赋值当时的 `f`，后面对 `f` 的重新赋值不会改变 `saved` 已经取得的函数。
见[阶段测试](../internal/compiler/reaching_test.go)和[调用与导出用例](../tests/semantics/python_reaching_test.go)。

### 控制流与类型收窄

```python
from events import Message

def encode(x):
    if not isinstance(x, Message):
        return None
    return x.to_json()
```

[Python 适配器](../internal/language/adapters/python/flow.go) 将语句和条件表达式转换为[基本块与控制流边](../internal/semantic/flow.go)。
上例中，条件为真时函数返回，假边携带 `TypeGuard`，说明沿这条路径的 `x` 是被测类的实例。
`names` 解析 `Message` 的声明，`guard operands` 求出它的类对象类型。此时仍不需要给参数 `x` 指定一个全局类型。

[类型收窄](../internal/semantic/narrowing.go)沿可达路径传播证据。写入使旧证据失效，汇合处仅保留每条到达路径都支持的相同类型。
结果按文档和使用位置写入 `Graph.Narrowed`。`inference` 在该位置选择 `Message.to_json`，`references` 和 `calls` 共用这次选择。
[阶段测试](../internal/compiler/narrowing_test.go)验证类对象、实例和方法声明的身份，公有图只发布可用的引用与依赖。

[TS / TSX 适配器](../internal/language/adapters/ecmascript/flow.go)把 `instanceof` 转成同一种 `TypeGuard`。
例如 `if (!(x instanceof Message)) throw error` 的继续路径上，`x` 可以使用 `Message` 的实例成员。
右侧必须能绑定到运行时类值。纯类型导入无法提供这份证据。
[阶段测试](../internal/compiler/reaching_test.go)检查同名内层变量不继承外层参数的收窄，离开内层块后仍能读取外层参数的定义和类型。

### 固定点求解

符号之间的依赖可以成环。循环体的一次赋值会改变下一轮循环头的输入，两个文件也可能相互转导出。
一个 Pass 可以组织多个相互依赖的 Analysis。每当事实变化时，只重新处理读取过它的任务。所有相关任务都已读取最新输入时，分析达到固定点。
此时仍可能存在没有证据的目标。

[Worklist](../internal/analysis/fixpoint/worklist.go) 负责按首次入队顺序调度、合并重复通知、检查取消和传递错误。
每次求解使用独立的队列。相同基本块、表达式或导出事实复用同一个任务，任务直接携带本轮状态。
控制流和导出链接有已知的传播方向。求值过程中才发现的依赖由 [Solver](../internal/analysis/fixpoint/solver.go) 跟踪。

**Pass 决定何时开始求解，Analysis 定义如何推导事实，Solver 决定下一步执行哪个任务。**
`inference` 将表达式类型和成员选择作为两种事实共同求解。每个任务对应一种分析在一个位置的计算。
读取一个还没有答案的事实，也会登记依赖并调度它的生产者。只有生产者报告变化，求解器才唤醒它的读者。
已经收敛的事实可以直接复用。`references` 和 `calls` 在求解结束后各执行一次。

以 `if (x instanceof Holder) x.job.Run()` 为例，`Holder.job` 的声明类型为 `Job`。

```text
guard operands → type narrowing
                       ↓
inference         type(x) = Holder
                       ↓
                  select(x.job) = Holder.job
                       ↓
                  type(x.job) = Job
                       ↓
                  select(x.job.Run) = Job.Run
                       ↓
references → calls → projection
```

箭头表示事实如何传给读者。表达式分析需要成员声明，成员分析也需要表达式类型。
`O1` 和 `O2` 从本轮选中的成员使用和调用注解出发，按需发现这些依赖。`O0` 跳过求解。
模块语言的成员规则要求接收者类型唯一，同一类型的证据可以增强。已知接收者上查不到成员也是确定的结果，可以阻止同名猜测。
[联合推导测试](../internal/semantic/inference_test.go)覆盖带环的证据增强、无关任务不重跑，以及预算不足或取消时两类事实一起丢弃。

| 分析 | 任务及初始来源 | 再次调度的条件 | 预算 |
|---|---|---|---|
| [前向数据流](../internal/semantic/dataflow.go) | 从各执行入口出发的基本块 | 后继块首次可达，或合并后入口状态改变 | FlowSteps |
| [联合推导](../internal/semantic/inference.go) | 表达式或成员位置 | 新类型、成员选择或增强的证据唤醒已登记的读者 | TypeSteps |
| [导出链接](../internal/semantic/exports.go) | 从导出项和声明开始，沿转导出规则传播 | 首次发现某个目标或证据增强 | Evidence 按规则和不同的事实计数 |

一个任务等待执行时可以收到多次通知。它执行时直接读取最新状态，所以只需排队一次。
执行前先移除待处理标记，这样即使一个基本块的后继是它自己，回边带来的变化也能触发下一轮。
导出表的候选顺序取决于事实的首次发现顺序，证据增强只更新原位置。

一种表达式可以依赖多个输入。例如 `left ?? right` 的两侧都提供同一种接收者类型时，
类型推导才能把它交给成员解析。求值规则在同一轮登记两个输入，任一输入变化都能重新唤醒它。
语言适配器识别空值分支和词法接收者，成员解析与调用解析继续消费求解后的类型。
[分层评测](corpus.md#依赖覆盖)分别衡量能否找到依赖、识别调用和提供完整证据。

每种分析都需要说明变化如何收敛。例如转导出的目标来自有限的声明，每份证据只能向更高的置信度移动。
调度器在队列清空时再检查一次取消。分析成功后才能将结果交给后续 Pass，失败时丢弃本次求解的临时状态。
[调度测试](../internal/analysis/fixpoint/worklist_test.go)覆盖队列顺序、循环回边和失败中止。

### 数据流求解

[共享求解器](../internal/semantic/dataflow.go)沿 CFG 向前传播。每个执行入口从空环境开始，其余基本块初始不可达。
不可达的前驱不参与合并。已经到达但没有类型证据的路径会使汇合处失去该证据。

| Pass | 基本块内的变化 | 到达同一位置的多条路径如何合并 |
|---|---|---|
| Reaching Definitions | 写入替换旧定义，删除置为未绑定 | 取定义位置的并集，保留任何一条路径上的未绑定可能 |
| Type Narrowing | 条件边可证明类型，写入使旧证明失效 | 只保留所有路径支持的相同类型，取较弱的证据精度 |

```python
f = a
while ready:
    f()
    f = b
```

首次进入循环时 `f()` 读取 `a`。回边把 `f = b` 送回循环头，下一次分析得到 `{a, b}`。
即使循环体末尾仍然只有 `f = b`，本次读取的结果也必须更新。
每当基本块首次可达或入口状态改变，求解器将它加入工作队列。可达定义来自有限个源码位置，
类型证据在合并时只能减弱或消失。队列清空时达到固定点，此时各 Pass 按稳定的块入口状态重放有序读写，
只为最终结果记录证据。取消或耗尽预算时整轮编译失败。

循环的执行顺序由前端翻译为边。Python 的 `for` 只在取到元素时写入目标，正常耗尽进入 `else`，`break` 绕过它。
TS / TSX 的 `for` 在 `continue` 后仍执行更新表达式，`do … while` 先执行循环体再检查条件。
两者都把 `break` 和 `continue` 连接到所属循环，嵌套函数体拥有独立入口。
`try` 等尚未展开内部控制流的语句可能隐藏循环跳转。此时保留跳出、继续迭代和顺序执行三种可能，避免误用正常出口上的类型证明。
[固定点测试](../internal/semantic/reaching_test.go)、[Python 用例](../tests/semantics/python_reaching_test.go)
和 [TS / TSX 用例](../tests/semantics/typescript_flow_test.go)分别检查中间证据与最终调用目标。

### 函数值绑定

```ts
// model.ts
export class Item { save() {} }
export function fetchItem(): Item { return new Item() }

// app.ts
import { fetchItem } from './model'
export function run() {
  const load = fetchItem
  load().save()
}
```

`load()` 中的标识符指向局部变量，调用目标是另一个文件的函数。两条事实各自保留源码位置和依据。

1. `names` 把 `load` 绑定到局部声明，把初始化表达式中的 `fetchItem` 绑定到导入的函数。
2. `callables` 沿这两个绑定找到函数声明。函数的 `Signature` 已在定义环境中解析。
3. `inference` 用函数声明查返回类型，得到 `Item`，再据此选择 `Item.save`。
4. `calls` 分别消费函数值绑定和成员选择。投影后，`run` 读取 `load`，调用 `fetchItem` 和 `Item.save`。

[模块语言](../internal/language/module/callables.go)按位置追踪不可变别名。对于可能重新赋值的函数变量，先从调用位置找到到达定义，
再按 `ValueFlow.Copies` 回到各次赋值的右侧，合并并去重有证据的目标。遇到循环别名或无法证明的来源就停止。
[Go](../internal/language/adapters/golang/callables.go)保留多次赋值提供的候选。
需要接收者的调用仍由成员选择解析。表达式可以使用函数的签名，即使所在闭包没有可发布的调用归属。
[阶段测试](../internal/compiler/passes_test.go)在生成调用边前检查函数候选与结果类型。

### 成员选择与调用

名称绑定先处理不依赖接收者类型的引用，按文档把需要接收者的引用序号保存在 `MemberUses`。
在 Go 中，`pkg.F` 可能引用导入包的函数，`Box.Copy` 也可能是跨文件类型的方法表达式。
先检查已绑定的包身份，再决定走名称绑定或成员选择。Go 的 [签名提取](../internal/language/adapters/golang/extract_signatures.go)
保留上游给出的顺序，[签名解析](../internal/language/adapters/golang/signatures.go)在本轮材料中确定类型身份。

TypeScript 的 [类型注解](../internal/language/module/annotations.go) 在定义位置解释。
链式表达式可能需要先查找中间成员才能求出下一步的接收者类型，这部分查找留在求值的固定点内。
Go 在 `inference` 推导接收者类型，再由独立的 `members` 确定成员。Python、TS 和 TSX 在 `inference` 中联合求解这两类事实。读取属性、写入属性、调用方法各自过滤合法目标。
当语言只有构造器、参数注解或动态调用线索时，调用阶段仍由语言规则解释这些线索。

### 设计依据

- MLIR 的 [DataFlowSolver](https://github.com/llvm/llvm-project/blob/44a61626ed05a85ef2aecd336a8144af2ace9335/mlir/include/mlir/Analysis/DataFlowFramework.h#L307-L318) 允许分析共享状态并按依赖调度。[SCCP](https://github.com/llvm/llvm-project/blob/44a61626ed05a85ef2aecd336a8144af2ace9335/mlir/lib/Transforms/SCCP.cpp#L120-L129) 将可执行路径分析和稀疏常量传播放在同一次求解中。CodeGraph 借鉴这一调度方式，用本轮 Semantic Graph 表达事实。

- Lattner 和 Adve 的 [LLVM: A Compilation Framework for Lifelong Program Analysis & Transformation](https://llvm.org/pubs/2004-01-30-CGO-LLVM.pdf) §2.1、§3.2 和图 4 说明了显式控制流及公共中间表示如何支撑不同前端复用分析。CodeGraph 保留名称绑定、源码位置和证据精度，语言规则将具体条件翻译成共享的控制流事实。
- CPython 的 [symtable.c](https://github.com/python/cpython/blob/main/Python/symtable.c) 先收集名称事实，再分析各个代码块。
  [TypeScript Transformer Handbook](https://github.com/itsdouges/typescript-transformer-handbook#check-if-two-identifiers-refer-to-the-same-symbol)
  用同名标识符说明 Symbol 身份。CodeGraph 的单文件符号表保留绑定身份，跨文件解析沿绑定寻找目标。
- CPython 的 [codegen_from_import](https://github.com/python/cpython/blob/3fc4d1f9b38e6a5fbb9daa5296d04e3247783af4/Python/codegen.c#L3040-L3056)
  按顺序写入导入项。[scan_block_for_locals](https://github.com/python/cpython/blob/3fc4d1f9b38e6a5fbb9daa5296d04e3247783af4/Python/flowgraph.c#L3212-L3262)
  沿控制流传播局部变量可能未初始化的状态。CodeGraph 还需要知道具体的写入来源，以便将使用位置关联到对应的导入项。
- *TypeScript Compiler Notes* 的 [Binder](https://github.com/microsoft/TypeScript-Compiler-Notes/blob/main/codebase/src/compiler/binder.md)
  解释了作用域容器、同名声明可以提供的含义以及单文件绑定的边界。CodeGraph 在单文件阶段区分类型和值，
  跨文件的可见性由本轮模块导出表确定。[Instanceof Narrowing](https://github.com/microsoft/TypeScript-Compiler-Notes/blob/main/codebase/src/compiler/checker-widening-narrowing.md#instanceof-narrowing)
  说明了运行时类检查如何影响分支内的类型。CodeGraph 目前只在证明匹配的路径上记录实例类型。
- *The Architecture of Open Source Applications* 的 [GHC](https://aosabook.org/en/v2/ghc.html) 章节以模块转导出说明名称和实体的区别。
  CodeGraph 保留标识符的词法绑定，用声明身份查询签名，另存函数值绑定。
  [LLVM](https://aosabook.org/en/v1/llvm.html) 章节说明 Pass 对分析结果的依赖。这里由分析目标选择工作范围，全局顺序和语言登记表确定执行顺序与参与者，阶段测试验证事实何时可用。
- Douglas Thain 的 *Introduction to Compilers and Language Design* 第二版 §7.5–7.6 在名称解析后沿符号链接检查表达式。
  CodeGraph 把链接保存在本轮语义图中，求值时可直接读取，单文件 Facts 可跨轮复用。
- *Essentials of Compilation* 图 8.5 先收集函数类型，再检查函数体。§8.4 和 §9.3 分别说明函数引用和名称遮蔽。
  CodeGraph 使用声明身份和定义位置区分同名实体，保留原始源码名称。[数据流求解](#数据流求解)参考 §6.2 图 6.5 的工作队列算法。
- [Go 编译器指南](https://go.dev/src/cmd/compile/README) 将类型检查和后续 IR 构建分开。
  [types2.Info](https://go.dev/src/cmd/compile/internal/types2/api.go) 分别记录名称使用、成员选择和表达式类型。
  CodeGraph 在同一轮图中分别索引这些事实，允许材料不完整时保留未知项。
- *Java Language Specification, Java SE 25* §6.5 根据上下文解释名称，§15.12.2.6 和 §15.12.4.4 区分调用类型与运行时方法定位。
  CodeGraph 将静态声明和分派候选分开记录。该区分适用于多种语言，具体重载与分派规则由适配器决定。

## 编译顺序

[Pipeline Builder](../internal/compiler/pipeline.go) 根据 Analysis Plan 与当前材料中的语言组合生成执行序列。
这里借鉴 LLVM [PassBuilder](https://github.com/llvm/llvm-project/blob/44a61626ed05a85ef2aecd336a8144af2ace9335/llvm/lib/Passes/PassBuilderPipelines.cpp#L1660-L1667)
按级别构造默认流程的做法。CodeGraph 用级别控制语义分析的深度。
`O0` 在声明阶段结束。语言 Pass 只调度已登记的适配器，没有参与者的语言 Pass 和空 Phase 会被省略。
例如只有 Go 材料时会跳过 Flow Analysis，只有 Python 材料时会跳过 Go 的 type roles。
下表按执行顺序列出默认 Pipeline 的各个 Phase。

| Phase | Pass 执行顺序 | 交付的语义事实 |
|---|---|---|
| Declaration Analysis | declarations → organization → structure | 声明身份、组织根、名称空间和成员索引 |
| Flow Analysis | control flow → reaching definitions | 控制流边、各读取位置和模块出口可能到达的定义 |
| Module Resolution | module targets → exports → link exports → imports | 模块目标、导出表和导入项绑定 |
| Type System Construction | receivers → heritage → hierarchy → contracts | 接收者归属、继承层次和方法对应关系 |
| Binding and Inference | names → signatures → callables → guard operands → type narrowing → inference | 名称绑定、签名、函数候选、使用位置的类型证明、表达式类型和联合求解的成员选择 |
| Reference Resolution | members → references | 成员选择、引用目标和未解析原因 |
| Call Resolution | classify applications → calls → arguments → dispatch | 直接调用、实参绑定和可能的分派目标 |
| Dependency Discovery | discover uses → resources | 使用位置、候选绑定与各自的依据 |
| Dependency Refinement | type roles → roles | 按绑定细化的类型、读写和捕获角色 |
| Projection | type uses → projection | 有证据的符号依赖及导航记录 |

下面每一行是一个 Pass。先计算到达定义，Python 的导出规则才能按模块正常出口选择可见名称。
类型收窄只需要先求出类型测试中的类值。完整的接收者推导在收窄之后启动，让链式表达式从第一次读取起就使用该位置的类型。

| Pass | 读取 | 产生 |
|---|---|---|
| declarations | Document 和声明事实 | 实体身份、声明组、声明来源及导入导出项 |
| organization | 语言和模块上下文 | Package、Module 等组织实体及根 |
| structure | 声明、组织根 | 名称空间、词法嵌套、直接成员索引 |
| control flow | 语句、条件表达式、词法作用域 | 基本块、分支与汇合、名称读写和类型测试操作数 |
| reaching definitions | 基本块、控制流边和有序的读写 | 各读取位置和模块出口的定义集合、可能未赋值的路径 |
| module targets | 导入说明符、解析上下文和本轮材料 | Python 和 JS/TS/TSX 的候选文档及 gitlink 边界 |
| exports | 直接成员、导入导出项、已定位的模块、模块出口定义 | 每种语言登记的公开名称、局部声明与转导出规则 |
| link exports | 全部语言的导出规则 | 以文档和公开名称为键的导出表，区分导航、类型、值及类型查询 |
| imports | 组织根、模块目标、导出表或 Go 包路径 | 按源码项绑定的导入目标、别名和重导出关系 |
| receivers | 接收者声明及包成员 | Go 方法与所属类型的 contains 关系 |
| heritage | 显式类型子句、导入和可见声明 | extends 和显式 implements 关系 |
| hierarchy | 全部语言已绑定的显式类型关系 | 按类型索引的子句及继承查找入口 |
| contracts | 方法集、继承和签名 | 方法对应关系 |
| names | 词法作用域、到达定义、包成员、已绑定的导入、条件操作数 | 普通引用、值名称绑定、待选择的成员位置 |
| signatures | 声明、类型注解、类型别名与定义环境 | 按声明和位置索引的形参与结果类型 |
| callables | 值名称绑定、函数声明、到达定义与别名 | 按调用位置索引的函数候选及绑定依据 |
| guard operands | 控制流中的类型测试、名称和导入绑定 | 类型测试使用的类值 |
| type narrowing | 控制流、写入和类型测试的求值结果 | 只在特定使用位置成立的类型 |
| inference | 名称、函数候选、签名、使用位置的类型和类型层次 | 表达式的直接输入与类型集合，参与联合求解的语言同时产生成员选择 |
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
| projection | 细化后的绑定、所有者和证据 | 直接依赖及引用相同证据的导航记录 |

以 Go 的 `ID(Input())` 为例。语法提取保留内外两个表达式。当 `ID` 绑定到类型时，外层操作是
`TypeConversion`，只有 `Input()` 进入调用解析。最终外层生成 `uses_type` 和 `TypeUse`，内层生成
`calls` 和 `CallSite`。补料改变绑定时重建本轮语义图，先前发布的 Graph 保持不变。

对于 `Run(Client{})`，若 `Run` 的参数是接口 `Sink`，实参 Pass 记录 `Client → Sink` 的实参证据。
分派 Pass 根据这条证据给 `s.Send()` 补充 `Client.Send`，同时保留 `Sink.Send`。
这种对应无法证明具体实例流到特定调用，新增实现候选的置信度为 `speculative`。
[阶段测试](../internal/compiler/passes_test.go) 在投影前分别检查这些中间事实。

## 语言如何选择 Pass

[语言注册表](../internal/language/registry.go) 在编译前装配各适配器的 `Passes`。
[编译器](../internal/compiler/pipeline.go) 规定全局顺序，语言按需登记其中的 Pass。
每个语言 Pass 接收上下文、本轮语义图、该语言的文档路径和剩余证据额度。下表按登记情况分组，执行顺序以上表为准。

| 语言 | 参与的语言 Pass |
|---|---|
| [Go](../internal/language/adapters/golang/passes.go) | imports、receivers、heritage、contracts、names、signatures、callables、inference、members、references、calls、arguments、dispatch、type roles |
| [JavaScript](../internal/language/adapters/ecmascript/adapter.go) | [共享模块规则](../internal/language/module/passes.go)提供 module targets、imports、heritage、names、callables、references、calls，另在 exports 登记显式导出 |
| [Python](../internal/language/adapters/python/adapter.go) | 在 control flow 解释分支与读写，复用 reaching definitions，在 exports 按模块出口登记成员与导入，复用模块规则、guard operands、type narrowing 和 inference |
| [TypeScript、TSX](../internal/language/adapters/ecmascript/adapter.go) | 与 JavaScript 共用模块和显式导出规则，在 control flow 解释分支与块级绑定，复用 reaching definitions、guard operands、type narrowing 和 inference，另参与 contracts 和 signatures |

语言可以只参与 calls。跨阶段需要的事实必须写回图，适配器只保留语言规则。
模块语言登记各自的 exports 实现。共用的 link exports 等待所有语言提交规则，随后一次性生成[导出表](#模块导出表)。
Go 在 imports 绑定到 Package，后续类型及调用解析按包身份读取成员和来源文件。

共用的 hierarchy 阶段在 contracts 前索引显式类型关系。方法查找只沿 extends 继承，
contracts 可以同时读取 extends 和 implements。后续推导出的方法实现关系不会被当作新的源码类型子句。

## 模块导出表

```ts
// impl.tsx
export function fetchItem() { return 1 }

// bridge.ts
export { fetchItem as load } from './impl'

// app.js
import { load } from './bridge'
export function run() { return load() }
```

`module targets` 先找到 `bridge.ts` 和 `impl.tsx`。[ECMAScript](../internal/language/adapters/ecmascript/exports.go)
在 `exports` 登记公开名 `load` 的源码位置，以及它从 `impl.tsx` 转发 `fetchItem` 的规则。
[Python](../internal/language/adapters/python/exports.go) 按正常出口的定义筛选模块直接成员和模块级导入绑定。
两种适配器都用 `ImportSite` 指定转导出的来源项，声明归属始终留在定义处。

每个适配器在定义处标记声明可以出现在哪些位置。例如 TypeScript 的 interface 只用于类型位置，
class 同时提供类型和值。Python 的模块变量既能被读取，也能出现在注解里。
转导出保留定义语言给出的分类，`export type` 进一步限制该路径上可用于求值的目标。

[link exports](../internal/semantic/exports.go) 对每个公开名称保留几种查询结果。以 `bridge.ts` 的 `load` 为例，
导航沿 `aliases` 到达 `bridge.ts` 中的 Export，调用则直接使用 `impl.tsx` 中的函数声明。

| 查询 | 消费者与语义 |
|---|---|
| Items | 导航需要的公开源码项。具名转导出保留自己的位置，星号转导出沿用来源项 |
| Declarations | 具名导入可关联的最终目标 |
| Types | 类型注解、基类和接口使用的类型候选 |
| QueriedValues | `typeof load` 查询值的类型，可经过纯类型导入 |
| Values | 值位置的候选，必须存在一条允许传值的路径 |

工作队列从已知目标出发，沿转导出规则向使用方传播。相同目标只有在首次发现或证据变强时才入队。
显式名称优先于星号，未绑定的显式导出也会遮蔽同名星号目标。没有声明来源的循环保留源码项和缺口。
多条路径指向同一目标时保留最强证明，各查询在自己的候选集合内判断歧义。
规则和新增证明受 Evidence 预算约束，取消或超限时不安装部分导出表。
[编译阶段测试](../internal/compiler/passes_test.go)检查导入绑定开始前的表内容，
[链接测试](../internal/semantic/exports_test.go)覆盖循环、重复路径、证据增强和失败边界。

## 从导入项到使用位置

单文件作用域分析用 `ImportSite` 记录导入语句和语句内的项序号。即使两个局部名称相同，
或者多个名称共享一段语句范围，每个绑定仍能指回自己的源码项。单文件 Facts 不保存跨文件目标。

Python 按源码顺序处理同一条导入语句中的各项。以 `from lib import run as x, other as x` 为例，
符号表保留两个绑定。控制流记录两次写入，第二次覆盖第一次。
[exports](../internal/language/adapters/python/exports.go) 读取模块出口的定义，
因此本地调用与下游模块经 `x` 访问的都是 `other`。即使暂时找不到 `other`，也不会回退到 `run`。
完整图仍保留两个 Import 节点与各自的来源，见[导入绑定测试](../tests/semantics/python_import_bindings_test.go)。

同名导入分散在多条语句时，需要区分使用位置和模块出口。

```python
from first import run as x
x()                         # first.run
from second import run as x
x()                         # second.run
```

`Index.VisibleBindings` 用[到达定义](#到达定义)从词法候选中选择生效的导入项。下游的 `from bridge import x` 读取模块出口，
因此只转发第二项。若两次导入之间定义了一个函数，函数体可能稍后才执行，不能仅凭定义位置推断它读取第一项。
对于异常处理等缺少完整控制流边的区域，Python 适配器将其标为 `InvalidateWrites`，并用 `UnknownWrites` 记录其中可能改写的名称。
类型收窄在此丢弃路径条件。到达定义只对可能改写的名称放弃原有结论，因此无关的循环不会让已被覆盖的导入重新生效。

[imports](../internal/language/module/bindings.go) 在本轮 `Index.BoundImports` 中按源码项保存绑定。
在[模块导出表](#模块导出表)的例子中，`app.js` 的导入项同时保留供导航使用的 `bridge.ts` 转导出项和可调用的 `impl.tsx` 声明。
命名空间导入保留目标模块，在看到具体成员名时查询其导出表。纯类型导入不提供运行时的值。

引用、继承和调用先在使用位置查找可见绑定，再按该项读取所需的目标。假如 Python 文件顶层写了
`from first import run`，函数内又写了 `from second import run`，该函数内的 `run()`
只使用后一个导入项。局部参数遮蔽导入时也不会回退到外层同名声明。
[作用域回归用例](../tests/semantics/import_identity_test.go)检查这些跨文件目标。

Symbol 层直接表达 `run ─calls→ fetchItem`。导入和转导出链解释目标的来源，
调用者查询无需经过这些源码项。发布范围见[实体选择](admission.md#发布实体选择)。

## 共享索引

`BuildScope` 是本轮材料集合；`Scope` 是源码可见范围，`Binding` 是该范围的名称绑定。
`Index.Reaching` 按文档记录各读取位置与模块出口的定义，`Facts.Lexical` 始终只保留可复用的作用域信息。
`Index.Modules` 保存每条导入的模块匹配结果，`Index.Exports` 保存每个模块的公开名称及目标。
模块语言的 `Index.BoundImports` 按导入项区分导航、类型和值目标。`Index.ImportTargets` 按来源索引 `imports` 边的端点。
`semantic.Graph.Hierarchy` 引用同一份结构关系，供类型使用、方法契约、引用、调用和分派查询。
[单文件作用域分析](#单文件作用域分析)产出的 `Facts.Lexical` 供引用、调用和接收者类型线索共享。
普通函数调用复用名称绑定结果；未提取到词法父级不证明顶层可见。
未知局部绑定仍需阻止同名回退，未证明的动态行为以局部缺口表达。

显式资源语义先从通用调用参数事实产生本轮路径引用；资源 Pass 将其绑定到
已接纳的 Document，再由投影阶段写入 Index。规则不进入提取缓存，也不修改已发布的 Index。

需要写入结构关系或投影边的阶段调用 `Index.Add`：按 Source/Target/Kind/源码位置登记 occurrence，合并、去重、排序
Evidence，并派生 confidence。Organizer 的 document 根发布为 in_namespace，根可为源码声明
或合成实体；路径的组织语义留在语言适配器。Namespace 的成员与源码贡献由同一登记结果投影。
不同 Kind 或源码位置不能去重；来源不同的证据不能最后写入覆盖。语言阶段提供单条贡献时可用
内部 Edge 的 Basis/Confidence 简写，聚合后以 Evidence 为准。

以同一词法作用域内的两段 TypeScript `interface Item` 为例。两段声明共用一个 `SymbolID`，
各自保留声明位置。解析 `item.title` 时先在所有直接声明里查找 `title`，找不到才沿基类查找。
这样一段声明里的直接属性可以遮蔽另一段声明引入的继承属性。不同作用域里的同名接口保持独立。

## 投影与准入

以 `function handle() { const local = run(); }` 为例，Facts 保留 handle、local、run 的使用位置与作用域；
绑定确定 run 的目标，语义图保留 `handle ─encloses→ local ─calls→ run` 及证据。
`AnalysisAdmission()` 将普通局部变量初始化中的调用归属到所在函数，发布 `handle ─calls→ run`。
这条关系使用 `run()` 原位置的绑定结果。归属规则只适用于有明确外层 callable 的局部绑定，
不对任意 `encloses` 路径做传递推断。完整图保留原始声明归属和 CallSite。

投影使用已绑定的语义事实。选择阶段在确定依赖归属后，保留[跨文件依赖所需的端点](admission.md#跨文件依赖保留)。
装配阶段沿用同一归属和原始证据，Document 与 Directory 从实际发布的关系聚合。
[三层图一致性检查](corpus.md#跨文件依赖保留率)分别验证分析深度和发布范围变化对依赖的影响。

## 增加一个 Pass

从下一阶段缺少的事实出发。先给事实定义身份、输入依据和适用范围，再在最后一个前置条件满足后、
第一个消费者运行前插入 Pass。通用规则直接操作 `semantic.Graph`。语言专有规则若符合已有 Pass 的输入和产物，
只在适配器的 `Passes` 中登记。增加语言 Pass 时，在 [pass.ID](../internal/compiler/pass/pass.go) 定义名称，
在 `compilation.pipeline` 的对应 Phase 中指定位置，并更新[阶段测试](../internal/compiler/passes_test.go)。
只有独立的语义目标才需要新增 Phase。多个 Pass 使用相同的计算过程时，在 `semantic` 中共享算法。
存在循环依赖的分析先确定任务、合并规则和收敛条件，再使用[固定点求解](#固定点求解)。记录候选时遵守证据预算，失败或取消会丢弃本轮结果。
验证时分别断言新事实、消费它的后续结果和最终公共图，避免仅检查最终边数。

## 语言接入

[pass.Func](../internal/compiler/pass/pass.go) 定义语言 Pass 的输入，[Adapter](../internal/language/adapters/adapter.go) 组合提取、组织、阶段规则与能力说明。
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

## 模型与职责

CodeGraph 从同一快照的 Document 提取事实，由语言规则建立组织与绑定，再发布带源码证据的图。

| 能力 | 职责 |
| --- | --- |
| gotreesitter | 识别 grammar，解析和遍历语法树，提供声明头范围、outline、导入项等语法信息。 |
| Canopy `pkg/facts` | 在 gotreesitter 语法树上提取声明、签名、调用、参数等单文件语法事实。 |
| CodeGraph | 把单文件事实与本轮材料、模块上下文结合，绑定目标、登记证据，再按准入策略选择并发布节点与关系。 |
| GoGraph | 存储供查询的属性图并执行 Cypher。CodeGraph 的 graphstore 转换图值，并落实只读查询和预算契约。 |

全局职责与发布不变量见 [开发约定](../AGENTS.md)，语言覆盖见 [语言能力](languages.md)。

语义图以 Entity 统一登记 Document、源码声明及合成实体，并使用同一条物化路径。
Ref 表达身份来源，与实体是否组织成员无关。Namespace 是同一 Entity 的成员组织视图，
Package/Module、显式 Namespace 和 Class 通过相同视图查成员与源码贡献；跨文件接收者归属
在绑定后补入。继承查找在直接成员之上遍历已绑定的 extends。
词法作用域、名称遮蔽和导出规则由语言实现解释，不由 contains 自动推导。

## 验证边界

接入需要验证阶段依赖、源码身份、语言隔离、取消与预算，并为实际新增的语义建立契约。
测试适配器验证无需修改 Core 即可接入组织、绑定和关系解析；现有真实语言契约验证 grammar 兜底及语义规则。
结构调整应比较固定语料的完整图、诊断和独立评测结果，而不只比较节点数量。

这些接口是内部实现边界，公共 API 仍为 Graph、Document、Facts、Node、Relation 和查询能力。
影响传播、排序、测试选择及执行策略属于消费者。
