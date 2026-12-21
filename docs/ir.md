# Semantic IR

[Semantic IR](compiler.md#编译阶段与术语) 是本轮语义分析产生的程序表示。它的图结构称为 Semantic Graph，
由 `ir.Graph` 承载。例如跨文件转导出可以指向一份外部声明摘要。这个来源能帮助推导调用结果，
即使公共图中没有对应的外部声明节点。

[IR 包](../internal/ir) 定义各阶段可以共享的事实、身份和索引。[Pass](pass.md) 约定何时能读取这些事实，
[Analysis](analysis.md) 负责推导，[Backend](backend.md) 决定哪些事实进入公共图。

## 事实的生命周期

| 持有者 | 保存的内容 | 复用边界 |
|---|---|---|
| [`ir.Facts`](../internal/ir/facts.go) | 单文件声明、作用域、表达式与源码范围 | 同一份材料可跨构建复用 |
| [`ir.Graph`](../internal/ir/graph.go) | 本轮 BuildScope、Index、控制流、类型、绑定、候选和缺口 | 当前编译的 Pass 共享，补料后重建 |
| [公共 Graph](graph.md) | 已发布的节点、关系、证据和三层索引 | 每次成功构建独立发布，后续构建保留旧结果 |

以 [`item.save()`](compiler.md#追踪一次方法调用) 为例，只有调用方时就能记录调用位置。
补入 `model.ts` 后，同一位置可以绑定到 `Session.save`。位置没有改变，目标和证据随本轮材料变化。

## 分支与路径条件

[StructuredFlow](../internal/ir/structured_flow.go) 属于 `Facts`。第一项是模块，后续各项是独立执行的函数或类体。
每项按求值顺序保存读写、分支、循环、多路选择、异常处理、跳转和失效操作。`SwitchCase` 分开保存标签求值与分支体，
`Fallthrough` 指定正常完成后是否继续执行下一段代码。
`FlowTry` 保存保护体、有序的处理分支、正常完成分支和清理操作。`MatchSubgroups` 区分按子组处理与首次匹配。
`FlowHandler` 保存筛选动作、分支体及是否接收所有剩余异常。`FlowAssume` 在已选中的路径上引入谓词，不生成额外的真假分支。
[ControlFlow](../internal/ir/flow.go) 属于本轮 `Graph`。共享的[建图算法](analysis.md#结构化控制流)为这些操作分配基本块，
按执行路径连接边，并保存可达的返回值位置。后续分析只读取 CFG。

[Guard](../internal/ir/flow.go) 把词法绑定与[Predicate](../internal/ir/conditions.go) 关联起来。
`FlowEdge.Truth` 表示分支对应的条件结果，`Predicate.Positive` 表示该边肯定还是否定谓词。
例如 `x.kind !== "a"` 的真边否定 `LiteralMatch`。单次比较提供一个字面量，多路分派可以一次允许或排除一组字面量，
汇合后的正向匹配可以保留同一成员的多个允许值。每条边独立持有 Guard，字面量集合按不可变值共享。
`ValueFlow.ConditionAliases` 按不可变绑定的写入操作（`FlowAccess`）保存一个 Guard，方向对应别名为真。
[条件分析](analysis.md#控制流与类型收窄)在分支处按实际方向读取它，单文件事实保持不变。

[`RuntimeCheck`](analysis.md#运行时类型检查) 用 `RuntimeKinds` 表达允许的最外层值类别。
语言适配器把检查结果映射为集合，`SwitchCase.Kinds` 保存该分支匹配的类别。否定边进入基本块时取补集。
空集合表示条件相互矛盾，缺少谓词表示没有约束。
`Truthiness` 成立时，成员值可以排除空值，所属对象仍可使用原谓词判断布尔标签。
`Path` 相对于词法根绑定。静态键中包含点号时跳过路径收窄，避免与嵌套访问混淆。

`FlowCondition` 是同一读取位置已知成立的谓词合取。它可以先于接收者类型存在。
`Graph.Conditions` 保存这些事实，[类型收窄](analysis.md#控制流与类型收窄)按需读取，
公共图仅发布能据此确定的目标与证据。

## 共享索引

语义图以 Entity 统一登记 Document、源码声明及合成实体，并使用同一条物化路径。
Ref 表达身份来源，与实体是否组织成员无关。Namespace 是同一 Entity 的成员组织视图，
Package/Module、显式 Namespace 和 Class 通过相同视图查成员与源码贡献。跨文件接收者归属
在绑定后补入。继承查找在直接成员之上遍历已绑定的 extends。
词法作用域、名称遮蔽和导出规则由语言实现解释，不由 contains 自动推导。

`BuildScope` 包含本轮材料及解析上下文。`Scope` 是源码可见范围，`Binding` 是该范围的名称绑定。
`Index.Reaching` 按文档记录各读取位置与模块出口的定义，`Facts.Lexical` 始终只保留可复用的作用域信息。
`Index.Modules` 保存每条导入的模块匹配结果，`Index.Exports` 保存每个模块的公开名称及目标。
模块语言的 `Index.BoundImports` 按导入项区分导航、类型和值目标。`Index.ImportTargets` 按来源索引 `imports` 边的端点。
`ir.Graph.Hierarchy` 引用同一份结构关系，供类型使用、方法契约、引用、调用和分派查询。
[单文件作用域分析](frontend.md#单文件作用域分析)产出的 `Facts.Lexical` 供引用、调用和接收者类型线索共享。
普通函数调用复用名称绑定结果。即使未提取到词法父级，也不能据此推断名称在顶层可见。
未知局部绑定仍需阻止同名回退，未证明的动态行为以局部缺口表达。

[资源规则](resources.md)从单文件调用参数中提取本轮路径引用。资源 Pass 将引用绑定到已接纳的 Document，
再由 Lowering 写入 Index。规则只作用于本轮构建，提取缓存和已发布的图保持不变。

`Index.Add` 按来源、目标、关系种类与源码位置登记边，合并并排序去重后的证据，再由证据推导置信度。Organizer 的 document 根发布为 `in_namespace`，根可为源码声明
或合成实体。路径的组织语义留在语言适配器。Namespace 的成员与源码贡献由同一登记结果投影。
不同种类或源码位置的边分别保留。同一条边可以有多份独立证据。语言阶段提供单条贡献时可用
内部 Edge 的 Basis/Confidence 简写，聚合后以 Evidence 为准。

以同一词法作用域内的两段 TypeScript `interface Item` 为例。两段声明共用一个 `SymbolID`，
各自保留声明位置。解析 `item.title` 时先在所有直接声明里查找 `title`，找不到才沿基类查找。
这样一段声明里的直接属性可以遮蔽另一段声明引入的继承属性。不同作用域里的同名接口保持独立。

## 表达式、值、类型与绑定

| 概念 | 身份与作用 |
|---|---|
| [ExpressionKey](../internal/ir/values.go) | 标识一次求值的对象。`Role` 区分同一位置的声明类型、表达式类型、函数返回类型、接收者类型和期望类型。内联回调的 `FunctionResult` 以函数表达式的范围为键。TS 和 Python 使用文件与字节范围，Go 使用定义文件和本轮不可变的类型或表达式结构。 |
| [FunctionSummary](analysis.md#返回值来源) | 按函数记录可达返回表达式、异步边界、显式注解与可能缺值的出口。`Graph.ResultBindings` 按调用表达式定位被调声明，实参替换留在本次调用环境。 |
| [ArgumentBinding](analysis.md#跨函数值流) | 调用位置、被调声明和槽位共同标识一次实参绑定。`ValueFlow.ParameterSites` 记录形参入口位置，`Graph.ParameterInputs` 按入口定义索引本轮调用。 |
| [TypeContext](analysis.md#上下文类型) | 每个表达式只记录到直接上下文的一步。`AssignmentContext` 指向赋值目标，`Awaited` 标记异步返回表达式需要的类型投影。`ExpectedTypeKey` 按需求出期望类型，与同一位置的表达式值分开缓存。 |
| [ReceiverBinding](analysis.md#接收者绑定) | 以绑定点的源码范围记录显式形参、类成员或对象来源。各次 `this` 读取通过 `ReceiverValue.Input` 共享该位置的 `ReceiverType`。 |
| [ComputedBases](analysis.md#接收者绑定) | 按接口名称位置保存需要求值的基类型表达式，供成员查找在使用处代入实参并应用键限制。 |
| [Value](../internal/ir/values.go) | 某个表达式的静态求值结果。`Inputs` 指向求值规则直接读取的表达式，`Types` 保存候选类型。 |
| Type | 具名类型引用 `SymbolID`，结构类型保留定义位置。`IntrinsicType` 标识无需仓内声明的内建类型。类型判等保留内建身份、字面量、可空性、外层顺序、成员限制、应用位置和有序操作数。 |
| [部分类型信息](analysis.md#部分类型信息) | `Unknown` 表示显式的顶类型。`Known()` 表示已有类型事实，`IsUnknown()` 只识别没有外层的顶类型。`Unknown` 携带 `ArrayLayer` 时可以迭代，取出的元素仍是 `Unknown`。 |
| [Literal](analysis.md#控制流与类型收窄) | `ValueExpr.Literal` 和 `Type.Literal` 保存字面量的种类和值。多个取值用联合类型表示。字段可否缺席由 `ValueExpr.Optional` 和使用点的 `Presence` 决定，`Nullable` 则表示类型路径包含空值。 |
| [MemberRules](analysis.md#成员可选性) | `Filters` 决定可以选择哪些成员，`Presence` 决定已声明成员是否必选。规则随使用点参与实例化和判等。 |
| [AssertedValue](analysis.md#表达式类型) | `Input` 记录原始操作数，槽位 0 提供目标类型。只提供上下文的表达式沿用 `AliasValue`，期望类型单独记录。 |
| [ObjectLiteral](analysis.md#对象字面量) | 以结构类型的定义位置索引。每个键保存最后一次直接写入的键和值位置或已有成员声明，以及写入前的展开次数。展开操作数按源码顺序保存。[对象剩余绑定](analysis.md#解构与剩余绑定)以单个展开来源和 `MemberFilter` 表达浅拷贝。 |
| [接口属性](analysis.md#联合类型筛选) | `ValueFlow.Properties` 记录声明体内的必选和可选属性。`PropertyBases` 保留每个基接口的源码范围，供分析时与 `TypeHierarchy` 中的绑定逐项核对。 |
| [属性拓宽](analysis.md#缺失属性与类型拓宽) | `Type.Fresh` 标识参与同一次字面量推导的对象及其联合类型。`Selection.Optional` 记录读取时已证实的缺失分支。`Undefined` 是已知的空值，区别于尚未求出的类型。`ValueFlow.NonNull` 标识可以排除空值的使用位置。 |
| [TypeReference](analysis.md#泛型实例化) | 实参有两种来源。`Application` 定位调用点或类型书写处，`Operands` 保存分析合成的有序类型。未决条件可以用已实例化的分支替换槽位 0，其他槽位仍从书写处读取。 |
| [TypeMapper](analysis.md#泛型实例化) | 由内向外排列的替换环境。每一层把形参的声明位置关联到一组 `TypeReference` 实参。分配条件类型时，单槽位替换只覆盖被检查的形参。实例化结果保留所需环境，原声明可复用。 |
| [IndexSignature](analysis.md#索引签名) | 在结构或声明位置保存键域、有限键名与值类型的求值位置。 |
| [Library](analysis.md#库签名实例化) | 语言适配器声明的内建接收者、方法签名、回调签名和迭代类型。模型形参使用局部槽位，无需源码声明。 |
| [LibraryCallback](../internal/ir/signatures.go) | `Argument` 是回调在调用表达式中的位置，`Parameters` 提供回调内的形参类型。`ElementParameter` 指定谓词要测试的形参。所有位置从零开始。 |
| [Iteration](../internal/ir/iteration.go) | `IterationMode` 表达消费方式。`IterableLayer`、`AsyncIterableLayer` 表达来源能提供的迭代协议，`ArrayLayer` 还支持数字下标。`LibraryMethod.Collect` 选择收集时的迭代协议，`Flatten` 控制结果展开。`IntegerArguments` 区分明确写出的零与未知深度。`IterationTransform` 描述回调对元素的变换，`IterationState` 关联初值与回调的状态参数，并声明初值省略时可用的迭代协议。 |
| [TypePredicate](analysis.md#库签名实例化) | 在声明处保存被测试的参数位置和断言类型，供元素筛选和直接调用的条件收窄读取。谓词的返回值和断言类型各自独立。 |
| [Tuple](analysis.md#迭代与位置投影) | 书写的元组用 `Application` 定位各个 `TypeArgument`，常量元组按槽位读取原始值表达式，合成的元组用 `Operands` 保存有序类型。`BindingSuffix` 记录剩余元素的起点。`TupleView` 保留[形参列表](analysis.md#形参位置与剩余参数)的固定部分、尾部和起始位置，按需投影元素。`AwaitElements` 在替换所选槽位的类型参数后应用 `Awaited`。若库签名提供 `CollectedElement`，再将当前结果代入其第一个类型参数，输入元组保持不变。 |
| [TypeExpression](analysis.md#类型求值) | 保留运算符和静态选择条件。`Application` 指向书写处，槽位 0 对应运算的输入，槽位 1 为 `Pick` 与 `Omit` 提供键集合，为 [`ConditionalType`](analysis.md#条件类型求值)提供目标类型。`Bindings` 保存该使用点的替换环境。运算和选择条件一起参与类型判等。 |
| `TypeBranch` | 条件的真、假分支可以读取槽位 2、3，也可以直接选择当前输入或 `Never`。`Distributive` 控制分配，`CheckedParameter` 标识需要重绑定的形参。 |
| [`Never`](analysis.md#类型归约) | 内建的空类型。`IsNever()` 只识别没有外层容器和可空标记的 `Never`。未决表达式和缺失的分析事实各自保留原有表示。 |
| [TypeProjection](../internal/ir/signatures.go) | 泛型推导路径中的一步。按声明或内建类型身份读取实参槽位，按键域读取索引签名的值类型，或投影返回函数的形参与结果。每一步都需要匹配外层结构。 |
| [Binding](../internal/ir/scope.go) | 词法作用域中的名称和声明位置。缺少声明目标的绑定仍可以遮蔽外层名称。 |
| [ValueFlow](../internal/ir/expressions.go) | `WriteSources` 记录文件内写入到右值的映射。`Graph.ValueSources` 结合本轮到达定义，按读取位置取得[局部值流](analysis.md#局部值流)来源。 |
| [CaptureName](../internal/ir/flow.go) | 在闭包创建点记录捕获的存储身份和延迟读取的位置。[闭包捕获](analysis.md#闭包捕获)验证稳定性后，将来源写入该次读取的到达定义。`Creations` 关联唯一创建点，`ValueFlow.CapturedWrites` 标记可能被闭包改写的存储，供路径条件分析检查。 |
| [MemberFlow](../internal/ir/members.go) | 按局部复制关系组织接收者，按读取位置索引前驱。`ParameterWrite` 保存形参槽位与静态键，`Effects` 保存本轮调用绑定后实例化的写入。`MemberSources` 保留该次[成员读取](analysis.md#成员值流)的右值来源和仍需合并的初始值，属性键的声明身份独立保留。 |
| [DefinitionSet](../internal/ir/reaching.go) | 按文件内的源码范围标识可能到达的写入，另行记录是否有路径未赋值。 |
| [NameBinding](../internal/ir/bindings.go) | `Targets` 保存导航所需的候选声明，`ValueSite` 记录本次求值可以依赖的定义位置。类型专用导入不提供值。 |
| [CallableBinding](../internal/ir/bindings.go) | 按被调用名称或具名回调实参的位置记录[函数值来源](analysis.md#函数值绑定)。`Targets` 保存已知函数声明，`Operands` 保存各路径上仍需成员选择的原始表达式。两类来源分别计入证据预算。`ValueFlow.FieldInitializers` 指向稳定的字段初始值，`FunctionLiterals` 将函数表达式关联到持有函数体的声明。参数的 `DefaultValue` 可以提供签名，无法证明调用目标。 |
| [TypeQuery](../internal/ir/expressions.go) | 在类型位置查询值声明。函数查询以 `SymbolID` 保留声明身份，[回调推导](analysis.md#上下文类型)按位置读取其 `Signature`。 |
| [TypeParameter](../internal/ir/values.go) | 声明位置与槽位共同标识类型形参。`ValueFlow.TypeBounds` 保留书写的[上界](analysis.md#泛型上界与成员查找)表达式，`BoundKey()` 索引本轮求解结果。调用点的 `TypeArgument` 独立索引。 |
| [TypeParameterDefault](analysis.md#泛型默认实参) | `DefaultKey()` 在声明处索引默认类型模板。`Inputs` 记录可能影响该槽位的值形参位置，`Substitution.Defaults` 限制实例化时可访问的位置。 |
| [Signature](../internal/ir/signatures.go) | 按声明 Ref 索引的[形参与结果类型](analysis.md#按需读取签名)，以及按类型形参槽位分组的[推导约束](analysis.md#泛型实参推导)。`InferenceConstraints` 从值实参沿 `TypeProjection` 路径取证，可组合具名属性、索引、迭代元素、类型实参槽位和函数返回类型。`Signature = ReturnType` 在路径当前位置读取签名结果。`InferenceConstraint.Contextual` 标记返回路径上的回调也直接接收同一类型参数，独立来源优先。`Width` 可要求元组具有指定长度。`ResultConstraints` 来自调用位置的期望结果。`Graph.PropertyConstraints` 按具名类型的 `SymbolID` 索引字段推导路径。三者都用 `SlotConstraints` 按各自声明的类型参数分组。`Parameters` 保存固定形参，`Rest` 单独保存剩余参数类型。保留声明环境、参数顺序和未知槽位。 |
| [构造签名](analysis.md#泛型实参推导) | `ValueFlow.Constructors` 从类名位置索引唯一构造器声明。构造器的 `Signature` 引用类的类型参数。`LibraryType.Constructor` 直接提供按槽位分组的构造约束，省去仓外声明。 |
| [Selection](../internal/ir/bindings.go) | 按文件与成员 token 范围索引，保留选中的声明和继承证据。对象字面量的 `Property` 标识键的源码位置，`Operand` 标识值来源，`Receiver` 保留其泛型环境。`BuiltinProperty` 保存从 `LibraryType.Properties` 选中的属性类型，读取时按接收者的类型实参替换，不创建仓外声明。已知接收者上没有合法成员时，禁止按同名方法猜测。 |
| [ReferenceBinding](../internal/ir/bindings.go) | 本轮对某个引用位置的解释。按文档与引用序号记录操作、候选目标、依据及未解析原因。 |

## 使用位置与候选证据

[`UseSite`](../internal/ir/use.go) 通过所属文件、语法形式和原始序号找回源码位置。`Direct` 可以指向本地导入项。
同一次使用的 `Use.Bindings` 保存零个或多个目标。每个 `UseBinding` 独立记录目标、角色集合、依据、置信度和证据位置。

每个 `Use` 在依赖发现时记录两项独立事实。目标归属 `Origin` 为仓内、外部、内建或未知，
解析状态 `Status` 可表示已解析、多目标、动态、暂不支持或未解析。
语言规则提供导入、词法遮蔽和标准库成员证据。分派完成后，仓内绑定优先，
同一目标的多条证据只算一个候选。仅确定外部或内建边界也可以结束本次解析，
此时没有可供 Lowering 发布的仓内端点。单个候选仍可能只有 `constrained` 置信度。

`BuildReport.Analysis.Resolutions` 在发布筛选之前按归属和状态统计语义使用位置，
`CrossDocument` 统计至少有一个跨文件目标的位置。调用与名称读取可各有一个位置，
已被调用覆盖的声明读取不重复记录。该口径包含资源使用，导入和继承子句单独处理。
`OmittedMemberReads` 单独统计[成员读取计划](pass.md#成员读取的推导需求)省去的独立读取。它们已经参与名称绑定，
计入 `RawUses` 和预算计数 `Uses`，省去的读取不计入 `Resolutions`，也不会产生未解析诊断。
与解析有关的诊断携带归属和状态，
不适用的材料级诊断可以省略两者。

例如 `x += y` 只出现一次 `x`，同一目标同时有读和写两个角色。若只有目标证据，角色集合可以为空。
若连目标也没有，仍然可以记录使用位置，供诊断和导航使用。
[Lowering](backend.md#lowering) 按角色生成边，`Occurrence` 引用已登记的边，避免重复记录证据。

`ir.Selection` 表达一次成员选择的结果。[后端的 Selection](backend.md#selection) 决定哪些实体在公共图中可见。
一个参与成员解析的局部声明可以保留在 IR 中，最终图只发布它所帮助确定的跨文件依赖。
