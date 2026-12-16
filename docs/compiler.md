# 从源码到 Symbol Graph

CodeGraph 用一组 Pass 把源码编译成静态依赖图。每次编译都创建一张 [Semantic Graph](../internal/semantic/graph.go)。
它保存声明、引用、值、类型和推导依据。每个 Pass 读取已知事实，把新事实写回图。
[投影](../internal/semantic/projection.go)将语义操作转换为直接依赖和导航记录。调用方按准入策略得到可查询的 Symbol Graph。

```text
Document → language.Extract → Facts
                                ↓
                      compiler.Config.Compile
                                ↓
         semantic.Graph → Pass → 更多语义事实
                ↑                     │
                └─────────────────────┘
                                ↓
                     Projection → Index
                                ↓
              Selection → Assembly → Graph
```

| 要回答的问题 | 从哪里读 |
|---|---|
| 哪一步需要哪些事实 | [执行顺序](../internal/compiler/passes.go) 与 [阶段测试](../internal/compiler/passes_test.go) |
| 事实如何标识、查询和复用 | [语义图](../internal/semantic) 与 [共享索引](#共享索引) |
| 某种语言如何参与编译 | [语言注册表](../internal/language/registry.go) 与 [适配器契约](../internal/language/adapters/adapter.go) |
| 哪些事实成为公共节点与关系 | [Kind 与 lowering](kinds.md) 和 [准入](admission.md) |
| 如何提供材料和控制构建 | [构建与局部材料扩展](build.md) |

## 追踪一次方法调用

```ts
// client.ts
export class Client { send() {} }

// app.ts
import { Client } from './client'
export function run(client: Client) {
  const alias = client
  alias.send()
}
```

1. 提取器记录两个文件的声明、词法作用域、类型注解和调用位置。此时还不知道导入的 `Client` 对应哪个声明。
2. 模块解析找到 `client.ts`，导入绑定把 `Client` 关联到导出的类，成员索引记录类的 `send` 方法。
3. `values` 从调用接收者 `alias` 出发。词法绑定找到局部声明，初始化表达式指向参数 `client`，参数注解提供 `Client` 类型。图保留沿途读取的表达式和推导出的类型。
4. `references` 读取接收者类型并查找 `send`，`calls` 使用已绑定的方法。两步都只读已求出的类型。
5. `operations` 记录调用位置、所属声明和目标依据。投影输出 `run ─calls→ Client.send`，导航与依赖共用同一份证据。

[对应测试](../internal/compiler/passes_test.go) 分别检查接收者的输入、跨文件类型、方法绑定和调用目标，并确认求值步数在 `values` 之后保持不变。

## 表达式、值、类型与绑定

| 概念 | 身份与作用 |
|---|---|
| [ExpressionKey](../internal/semantic/values.go) | 标识一次求值的对象。TS 和 Python 使用文件与字节范围，Go 使用定义文件和本轮不可变的类型或表达式结构。 |
| [Value](../internal/semantic/values.go) | 某个表达式的静态求值结果。`Inputs` 指向求值规则直接读取的表达式，`Types` 保存候选类型。 |
| Type | 具名类型引用 `SymbolID`，结构类型保留定义位置。外层容器顺序、成员限制和泛型应用位置参与类型判等。 |
| [Binding](../internal/semantic/scope.go) | 词法作用域中的名称和声明位置。缺少声明目标的绑定仍可以遮蔽外层名称。 |
| [ReferenceBinding](../internal/semantic/bindings.go) | 本轮对某个引用位置的解释。按文档与引用序号记录操作、候选目标、依据及未解析原因。 |

提取阶段的 [ValueFlow](../internal/semantic/expressions.go) 只描述单文件内的表达式操作与注解。
求值规则沿词法绑定、导入和类型层次推导候选。值之间的依赖只表达类型计算读过哪些输入，
不能证明运行时对象流向，也不会自动生成公共依赖边。

[ValueGraph.Solve](../internal/semantic/inference.go) 只求解候选接收者和调用注解可达的表达式。
当输入增加候选或证据变强时，工作队列重新计算依赖它的表达式，直到收敛。
无独立依据的环得到空候选集。`Lookup` 区分已求值但无证据和从未求值。
每次求解在收敛后才写入结果，预算失败或取消会终止本轮编译。
`Analysis.TypeSteps` 限制求值和候选处理次数，`BuildReport.Analysis.TypeSteps` 记录实际消耗。

[Go](../internal/language/adapters/golang/values.go) 对调用结果、成员、下标和 range 等需要传播的接收者求值。
[模块语言](../internal/language/module/values.go) 读取 TS / TSX 的表达式操作及 Python 参数注解。
没有值线索的文档跳过求值。每种语言决定哪些证据允许传播，例如未能收窄的联合类型可以保留未知。

## 编译顺序

单文件提取产生脱离 AST 的 Facts。跨文件的 [Pass 列表](../internal/compiler/passes.go) 明确规定执行顺序。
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
| values | 候选接收者、参数注解、词法绑定、类型层次 | 表达式的直接输入及收敛后的类型集合 |
| references | 作用域、值的候选类型、成员索引 | 引用目标、操作类别、未解析原因 |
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
[阶段测试](../internal/compiler/passes_test.go) 在投影前分别检查这些中间事实。

## 语言如何选择 Pass

[语言注册表](../internal/language/registry.go) 在编译前装配各适配器的 `Passes`。
[编译器](../internal/compiler/passes.go) 规定全局顺序，语言按需登记其中的阶段。
每个语言 Pass 接收上下文、本轮语义图、该语言的文档路径和剩余证据额度。下表按登记情况分组，执行顺序以上表为准。

| 语言 | 参与的语言 Pass |
|---|---|
| [Go](../internal/language/adapters/golang/passes.go) | imports、receivers、heritage、contracts、values、references、calls、arguments、dispatch |
| [JavaScript](../internal/language/adapters/ecmascript/adapter.go) | [共享模块规则](../internal/language/module/passes.go)提供 module targets、imports、heritage、references、calls |
| [Python](../internal/language/adapters/python/adapter.go) | 共享模块规则，另在 values 求解参数注解 |
| [TypeScript、TSX](../internal/language/adapters/ecmascript/adapter.go) | 共享模块规则，另在 contracts 推导方法覆写和实现，在 values 求解表达式类型 |

语言可以只参与 calls。跨阶段需要的事实必须写回图，适配器只保留语言规则。
例如，`app.js` 通过 `bridge.ts` 重导出使用 `impl.tsx` 的函数。三个语言单元先完成 module targets，
所以即使 imports 先处理 JavaScript，也能读取 TypeScript 已解析的模块目标。
Go 在 imports 绑定到 Package，后续类型及调用解析按包身份读取成员和来源文件。

共用的 hierarchy 阶段在 contracts 前索引显式类型关系。方法查找只沿 extends 继承，
contracts 可以同时读取 extends 和 implements。后续推导出的方法实现关系不会被当作新的源码类型子句。

## 共享索引

`BuildScope` 是本轮材料集合；`Scope` 是源码可见范围，`Binding` 是该范围的名称绑定。
`Index.Modules` 保存逐条导入的模块匹配结果，`Index.ImportTargets` 按来源返回已绑定的导入目标。
`semantic.Graph.Hierarchy` 引用同一份结构关系，供类型使用、方法契约、引用、调用和分派查询。
Python/ECMAScript 的 dialect 在单文件提取中登记脱离 AST 的 SymbolTable，后续引用、调用和
接收者类型线索共享其查找结果；语言实现负责声明位置、父级跳转、参数和块等规则。
普通函数调用复用标识符引用的绑定结果；未提取到词法父级不证明顶层可见。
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

选择理由与预算见[材料准入与发布范围](admission.md)。

## 增加一个 Pass

从下一阶段缺少的事实出发。先给事实定义身份、输入依据和适用范围，再在最后一个前置条件满足后、
第一个消费者运行前插入 Pass。通用规则直接操作 `semantic.Graph`。语言专有规则若符合已有阶段的输入和产物，
只在适配器的 `Passes` 中登记。需要新阶段时，在 [Phase](../internal/compiler/pass/pass.go) 定义名称，
在 `compilation.passes` 中指定位置，并更新[阶段测试](../internal/compiler/passes_test.go)。
存在循环依赖的类型推导使用[值求解工作队列](#表达式值类型与绑定)。记录候选时遵守证据预算，失败或取消会丢弃本轮结果。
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
