# 从源码到 Semantic IR

## 设计理念

**语言编译器负责理解源码，Language Adapter 把编译结果转换为 CodeGraph 的通用 Semantic IR。**
适配器主导本语言的编译，选择 SDK 和编译单元，把 AST、符号和类型信息转换成带源码位置的事实。
CodeGraph 负责限定本轮输入、合并证据、维护通用身份和索引。不同 Backend 可以按需选择和转换这些事实。

例如，只有 `export type * from "./model"` 的文件可由 [TypeScript 适配器](../internal/language/adapters/ecmascript/adapter.go)
直接从 SDK 取得模块路径、通配符位置和类型空间限制。即使缺少 `model.ts`，这些事实也能独立缓存。
加入目标文件后，解析出的类型依赖属于本轮快照。

**接入契约以 IR 中的事实为准。** 语言适配器可以直接投影编译器结果，无需在共享 Pipeline 中复现 SDK 的内部阶段。
当前各语言的 SDK 接入深度不同。[共享分析](pass.md)仍为未直接取得的绑定、控制流、值和调用目标提供推导，
并完成跨文档链接。迁移一类事实时，用声明身份、源码位置、补料前后的绑定和后端图验证替代路径，随后移除重复规则和空置的调度点。

**Semantic IR（语义中间表示）** 是语义分析与后端之间共享的程序表示。
编译期间，`ir.Graph` 组织作用域、控制流、类型和绑定。分析完成后，`ir.Result` 中的索引、引用绑定、使用点和缺口构成可查询的语义结果。
当前的[图后端](backend.md)从中选择有源码证据的关系，生成只读的公共 `Graph`。
其中的 **Symbol Graph** 表达已发布声明之间的关系，Document Graph 和 Directory Graph
把依赖聚合到文件和目录。材料不完整时，图后端仍能发布已知关系，并保留候选和诊断。

同一份图可以支持多种消费方式。影响分析沿反向依赖查找调用者和候选测试，
[社区发现](query.md#从选定关系发现社区)根据选定的关系和权重识别紧密协作的代码，
Coding RAG 可以从相关符号取回定义和调用上下文。传播范围、聚类权重和检索排序由消费者选择，
这些策略不参与判定一次调用能否绑定到某个声明。

### 局部编译

**局部编译（Partial Compilation）是 CodeGraph 的一等能力。** 调用方可以只提供同一快照中的一个或几个文件。
每份源码 Document 仍提供完整内容。即使仓库其余部分不可用，CodeGraph 也能从已接纳的材料构建 Semantic IR，
由图后端发布有证据的依赖。局部图中查不到某条边，不能据此断定整个仓库没有这条依赖。

输入范围和[分析级别](#分析目标与执行计划)可以独立选择。例如，单个文件可以用 `O2` 追踪局部调用，
整个仓库也可以用 `O0` 提取声明。所有范围共用同一条 Pipeline。

| 同一快照中逐次提供的 Go 文件 | 默认分析下，同一处 `Work()` 的绑定 |
|---|---|
| 仅 `entry.go`，其中有 `func entry() { Work() }` | 保留调用位置，尚无目标 |
| 加入同包的 `work.go`，其中定义了 `Work` | 精确绑定到该声明（`Exact`） |
| 再加入同包的 `other.go`，也定义了 `Work` | 两个声明都成为候选（`Constrained`），撤销原先的唯一性判断 |

[补料测试](../references_test.go)验证调用位置的身份保持稳定，旧图仍可查询。每次构建可以复用未变文件的 Facts，
但要按本轮材料和解析上下文重新绑定。增加材料也可能使某条边消失，例如 Python 的
[包边界变化](../tests/semantics/python_import_paths_test.go)会改变导入目标。

语言适配器调用编译器 SDK 时也要遵守这个边界。只使用本轮接纳的源码、调用方显式提供的环境和内置库，
尊重显式导入约束。依赖缺失时保留能独立确定的事实，不能把编译器错误恢复产生的类型当作绑定证据。
外部签名可辅助推导，仓内依赖的端点仍须来自本轮材料。若构建取消、执行失败或超出预算，
[保留上一次成功发布的结果](build.md#取消与容量)。

### 编译阶段与术语

| 阶段 | LLVM 中的术语 | CodeGraph 中的职责 |
|---|---|---|
| Frontend | Clang 从 AST 生成 LLVM IR | 适配器调用语言 SDK，将可缓存的单文件结果投影到 [Facts](../internal/ir/facts.go)，保留源码位置，按快照准备编译单元和语言环境 |
| Middle-end | 分析和变换 Pass 在 LLVM IR 上工作 | 适配器提供本轮编译证据，共享分析按需链接、推导并将依赖和导航记录写入 Semantic IR |
| Backend 输入 | 一份 LLVM IR module，由 `llvm::Module` 承载 | 本轮语义索引的[只读视图](ir.md#共享索引) `ir.View` |
| Backend 内部 | 指令选择等阶段使用 Machine IR（MIR） | 图后端按发布策略选择实体，把已有依赖和导航记录转换为公共节点与关系 |
| 输出 | 汇编或目标文件，目标文件可参与链接 | 当前输出带源码证据的公共 Graph，支持符号、文件和目录查询 |

LLVM IR 是表示形式，Module 是组织函数、全局变量等内容的容器。中端优化前后都可以使用 LLVM IR。
[`.ll` 和 `.bc`](https://github.com/llvm/llvm-project/blob/44a61626ed05a85ef2aecd336a8144af2ace9335/llvm/docs/LangRef.md#introduction)
分别是它的文本和位码形式。[Machine IR](https://github.com/llvm/llvm-project/blob/44a61626ed05a85ef2aecd336a8144af2ace9335/llvm/docs/MIRLangRef.md)
则表达面向目标机器的指令。表中对照的是阶段职责。CodeGraph 的 Facts 可以独立缓存，
一次 `ir.Graph` 可以覆盖多个模块，后端也可以使用自己的中间表示。

### 共享语义与后端目标

用 `const row = await load().then(convert)` 为例，语言适配器说明哪个签名提供回调参数，
以及怎样从回调返回值获得异步结果。共享的[类型投影](analysis.md#库签名实例化)和求解器把
`row` 的类型记入 IR。后续 Pass 可以直接读取它。图后端由此获得 `row.save()` 的目标和证据，
即便局部变量 `row` 没有作为节点发布，这个中间事实仍然有用。

这种分工可参考 LLVM 的 [Module](https://github.com/llvm/llvm-project/blob/44a61626ed05a85ef2aecd336a8144af2ace9335/llvm/include/llvm/IR/Module.h)、
[Pass Manager](https://github.com/llvm/llvm-project/blob/44a61626ed05a85ef2aecd336a8144af2ace9335/llvm/include/llvm/IR/PassManager.h)
和 [PassBuilder 的扩展点](https://github.com/llvm/llvm-project/blob/44a61626ed05a85ef2aecd336a8144af2ace9335/llvm/include/llvm/Passes/PassBuilder.h)。
CodeGraph 共享的是事实的表示、Pass 的输入输出和接入规则。具体语法、内建库契约和协议名称由语言扩展提供。

后端目标决定需要哪些事实和多强的保证。图后端可以保留不确定性。若要生成可执行文件，还要为支持的语言子集
明确求值顺序、数据布局、调用约定和运行时语义，将其降低到可执行的 IR，再生成目标文件并链接。
当前实现提供图后端，尚不生成机器码。

### 符号与关系的逐步求精

**共享能力可以持续积累，每次构建只推导当前目标需要的事实。** 多语言共享 Semantic IR。
Pipeline 负责跨编译单元同步和图投影。Language Adapter 通过 [pass.Plan](pass.md#编译顺序) 编排本单元的 SDK 查询和语义步骤。
同一套符号身份、作用域、控制流、值来源、类型和证据模型支撑不同深度的分析。

在 `const item = factory.open(); item.save()` 中，符号解析和关系分析相互促进。

1. 先从声明和导入确定 `factory` 的来源。即使暂时无法确定 `open`，已绑定的名称也有独立的依赖证据。
2. 找到 `open` 的声明后，它的返回类型可以沿赋值传给 `item`，进而确定另一个文件里的 `save`。
3. 对每个已确定的目标，按证据细化关系。只知道依赖时可保留 `uses`，明确调用后可发布 `calls`。
   目标、角色和置信度相互独立。知道某处是调用，也可能还不知道它会调用谁。

这种螺旋式求精发生在共享 IR 中。Pass 之间传递已经建立的事实，互相依赖的 Analysis
通过[固定点求解](#固定点求解)在输入变化时重算相关任务。Backend 在求解完成后生成图。
同一条边可以直接得到精确的证据，无需先发布较弱版本。

[分析级别](pass.md#分析目标与执行计划)选择本次构建要回答的问题。级别不规定迭代次数，也不代表某条边的置信度。
`O1` 为了解析一个跨文件调用，可以和 `O2` 一样深入地追踪局部值。若另一处读取只涉及本文件，
`O1` 可以[停止独立推导](pass.md#成员读取的推导需求)。改进共享的值流或泛型推导，两种计划都能受益。
`O2` 覆盖 CodeGraph 支持的仓内依赖和导航需求。即使在这个级别，也只需保留能解释仓内依赖的外部边界和库规则，
无需遍历三方库源码。

### 分析能力如何演进

**越基础、获取成本越低的语义事实，越应优先建立。** 事实之间的依赖决定哪些分析可以先做。
在前提已经满足的分析中，优先使用成本低、可复用的证据。只有这些证据还不足以回答当前问题时，才继续投入推导。

例如，声明和作用域支撑名称绑定，名称绑定和到达定义帮助追踪值的来源。
知道值的来源后，才能结合签名和实参解释更多成员调用。调用目标又可以提供返回类型，帮助解析下一次调用。
这些依赖决定 Pass 的先后顺序和[需要联合求解的部分](#固定点求解)。

例如，解析 `unwrap<Row>(box).save()` 时，调用点写明的 `Row` 已经给出类型实参，可以直接用于返回类型替换。
如果调用点省略了类型实参，先检查 `box` 的类型能否直接提供该实参。只有需要结构匹配时，才展开字段约束。
成本决定求证顺序，证据强度决定可以得出什么结论。仅凭同名只能保留查找机会。

能力在三个地方积累。共享 IR 保存可复用的概念和事实，Pipeline 组织推导与调度，
语言适配器将各语言的语法和语义规则接到相同的分析上。新增能力既可以扩展更深的计划，
也可以改进已有级别。例如，改进[签名查询](analysis.md#按需读取签名)后，轻量计划可以省去无关工作，
完整计划仍能复用同一份返回类型和泛型约束。

可以把未来的 `O3`、`O4`、`O5` 想象成逐步加深的分析目标。目标越深，可能需要更多 Pass、
更大范围的跨函数传播和更多轮固定点求解，时间与内存开销也会随之增长。具体增加哪些工作，
取决于更深一层需要回答什么问题。简单的直接调用在较浅级别就可以得到完整答案。

当前只定义 `O0` 到 `O2`。若把生成可执行文件视作这个设想的远端例子，除了更完备的语言语义，
还要增加面向目标平台的代码生成和链接等环节。CodeGraph 目前专注于生成仓内依赖图。

### 仓内依赖与分析边界

**优先回答仓内哪些声明依赖哪些其他文件里的声明，以及每条边有多可靠。**
调用方提供同一快照的源码、清单和配置。清单帮助确定模块边界和导入路径，
Frontend 从源码提取声明。声明构成初始候选集，后续分析还可以发现成员和隐式声明。
目标是为实际使用位置找到有证据的端点，避免把所有同名声明两两相连。

控制流、数据流和类型系统为这个目标服务。以 `items.map(x => x.row)[0].save()` 为例，
只要能确定数组的元素、回调返回值和 `save` 的声明，就能发布调用边。
这里需要理解局部变量和标准库签名，消费者可以只取跨文件结果。
分析无需计算数组的内容、执行回调或载入标准库源码。仓内类也可能声明 `map`，
只有接收者证据支持时才能套用库规则。

按[分析级别](#分析目标与执行计划)选择所需事实。先确定依赖端点，再按已有证据细化角色。
目标明确但角色尚不明确时可以保留 `uses`。候选并存时分别记录证据与置信度，
缺乏证据时保留未知。新增分析应说明它能恢复或纠正哪些[跨文件符号对](corpus.md#依赖覆盖)，
也要衡量多消耗的推导步数。诊断计数用于定位原因。

### 语义环境

[Semantic Environment](../internal/language/module/external.go) 提供仓内声明之外的分析依据。
模块语言的适配器给出清单名、全局名称所在的声明空间和本文件可见的外部名称。
[每轮构建](../internal/language/scope.go)结合本轮材料、显式映射和词法作用域判断来源。
可复用的单文件 Facts 不保存模块是否位于仓外的结论。

以 TypeScript 的 `rows.push(make()).toFixed()` 为例，`rows` 的数组类型让分析器选中
`push`，返回的 `number` 又能解释 `toFixed`。两次调用都可以归为 builtin。
实参中的 `make` 独立绑定，仍然能形成指向仓内声明的调用边及文件、目录依赖。
如果 `rows` 是仓内类，就按该类查找成员。接收者未知时保留缺口。

内建来源与结果类型可以分别确定。只知道方法存在时，不能从名字猜出结果。
外部导入仍需[项目边界证据](build.md#仓内目标与外部依赖)。
例如 `client: Client` 中的 `Client` 确认来自仓外时，类型推导保留这个来源，
`client.send(make())` 的 `send` 归为 external，`make` 继续独立绑定。
调用方可用[声明环境](languages.md#声明环境)补充宿主和外部模块信息。
[适配器](../internal/language/adapters/ecmascript/environment.go)负责声明摘要的可见范围和外部基类查询。
例如 `client.send().save()` 需要 checker 在使用位置确认 `save` 的声明，仅知道 `send` 属于外部模块还不够。
补入仓内模块或更新显式映射后，重新求解这些使用位置。
分析报告按来源汇总使用位置，图中只发布有仓内端点的依赖。
见[标准库类型模型](languages.md#标准库类型模型)和[语义环境测试](../tests/semantics/semantic_environment_test.go)。

### Go 成员选择

[Go 适配器](../internal/language/adapters/golang/checker.go)在 imports 完成后对每个包视图运行一次 `go/types`。
只向 importer 提供能唯一定位到本轮生产包的导入。普通文件使用生产视图，包内测试文件使用包含测试的视图，
导入其他包始终读取生产视图。适配器按物理文件和字节位置索引 `Defs`、`Uses`、`Implicits`、
`Types`、`Instances` 和 `Selections`。这些 SDK 对象随编译计划释放，补料重建时只复用脱离 AST 的单文件事实。

[位置索引](../internal/language/adapters/golang/sites.go)区分已绑定、明确排除和证据不足。
例如 `Info.Selections` 没有条目时，若接收者类型可用，按可取址性和当前包查询 `LookupFieldOrMethod`。
歧义、私有成员和不可取址的指针方法会留下已知的空选择，阻止同名回退。缺失导入、重复声明和无法唯一映射的
源码位置仍可使用局部的语法线索。其他位置的检查结果继续有效。函数签名提供参数与结果，运行时目标仍需独立的值来源。

例如 `(<-jobs).Run()` 的接收者类型来自 channel 的元素。checker 在 `Info.Selections` 中给出
所选字段或方法，适配器按物理文件和字节位置关联已有声明，沿用 `ir.Selection` 供引用和调用共享。
当 `Selection.Recv()` 能定位到仓内具名类型时，`Receiver.Symbol` 记录这个类型的声明身份。
例如 `Item` 嵌入 `Base`，通过 `*Item` 调用提升方法 `Save` 时，接收者符号指向 `Item`，
成员目标指向 `Base.Save`。接收者符号只表示具名类型的身份，指针层次和实例化参数仍由 Go SDK 解释。
同一源码位置对应多个字段归属时，例如 `A, B struct{ Value int }` 中的 `Value`，
仍需沿接收者定位。嵌入字段按选择路径判断提升。

Go 的接口方法集会把签名相同的同名方法合为一个。假设接口 `Both` 嵌入 `A` 和 `B`，
两者都声明了 `Run()`。只取 `Selection.Obj()` 会让跨文件依赖随嵌入顺序变化。
适配器沿 SDK 选定的字段路径到达接口，再沿每条嵌入分支查找显式声明。
方法身份与实例化后的签名都匹配才贡献目标。显式声明截断所在分支，重复到达同一源码声明只计一次。
匿名接口的别名可能具有完全相同的方法集，仍需按声明位置区分来源。调用和方法值读取共用这组来源。
单文件提取按选择器记录接收者线索，直接调用与局部复制后的调用都复用原位置的线索。

对 `(<-in).Open().Send()`，即使单文件语法没有提供接收者类型，适配器也会保留 `Open` 的位置。
若 SDK 在本轮材料中选中了方法，结果推导就能读取对应签名，在声明文件的导入环境中解释返回值。
普通函数、函数类型变量和形参从调用标识符的 `Info.Uses` 取得签名。结果槽位完整时直接投影。
当局部变量写明了函数类型，例如 `var load func() model.Local = ext.Open`，
即使缺少 `ext` 的源码，`load` 和它的局部复制仍能从签名取得返回类型。
反过来，若 `var load Factory = client.Open` 缺少 `Factory` 的声明，仍可沿初始化表达式读取签名。
对 `Client[Item]` 的方法或函数类型字段，适配器从 `Selection.Type()` 读取已代入实参的结果槽位。
泛型函数则从 `types.Info.Instances` 读取签名，按原函数标识符的源码位置区分同一函数的多次实例化。
例如 `var load Factory = factory.Open[key.ID, model.Item]` 缺少 `Factory` 时，
仍可沿 `Open` 的实例化签名将第二个结果槽位 `map[K][]*T` 投影成 `map[key.ID][]*model.Item`。
键与元素分别保留声明身份，索引和 `range` 复用已有的容器规则。
map 的键和值独立投影。例如 `map[any]*T` 的键没有具名声明，仍能从值取得 `*T` 的实例化类型。
缺少的分支可以从声明补齐，沿用声明文件的导入环境。

Go SDK 展开别名后，具名结果仍保留声明身份和 `Named.TypeArgs()` 给出的实参顺序。
例如 `type Rows[T any] = map[int]Pair[any, *T]` 实例化为 `Rows[model.Item]` 时，
即使第一个实参没有可投影的声明，第二个槽位仍指向 `*model.Item`。
适配器把实参交给已有的类型替换机制。遇到具名类型时只投影实参，避免递归展开底层类型。
匿名结构体按直接字段保留类型，字段的可见性由声明文件所在的包决定。

接收操作 `<-stream()` 读取可接收 channel 的元素类型。若所有已知路径都指向只发送的 channel，
且没有未决路径，求解结束后将后续成员选择标为 `Known` 并保留空目标，阻止按名猜测。
若操作数类型未知，仍允许保留推测候选。

#### 不完整的泛型结果

缺少 `Missing` 的声明时，Go SDK 可能把 `Pair[Missing, *T]` 整体标为 `invalid type`。
对于 `Open[model.Item]`，`Info.Uses` 和 `Info.Instances` 仍可能分别给出原函数与实参。
适配器从 `Info.Uses` 取得返回类型中每个形参的声明身份，用 `TypeParam.Index()` 定位实参槽位。
若无效别名让 SDK 跳过了部分类型实参，适配器在原包和原位置用 `types.CheckExpr` 单独检查这些标识符。
调用点按生产文件和测试文件隔离。即使只有同包测试使用这个函数，也能从生产声明取回参数槽位。
因此读取第二个分量时仍能找到 `model.Item`，而 `Missing` 的诊断会保留到补入声明为止。

结果不完整时，适配器沿书写的类型表达式恢复嵌套实参。以 `[]Row[T]` 为例，若
`Row[T]` 是 `map[int]Pair[Missing,*T]` 的别名，SDK 展开的 map 可能只剩下键类型。
保留 `Row[T]` 的实参后，仍可在别名的声明文件里解析 `Pair`，再替换第二个实参。
点导入引入的类型由 `Info.Uses` 确认，推导和成员选择共享该位置的绑定。

方法从 SDK 选中的声明接收者取得实参。具体方法可以重新命名接收者的形参，槽位归方法声明所有。
接口方法直接使用声明该方法的接口形参。例如 `Source[X,Y]` 嵌入 `Loader[Y,X]` 时，
`Loader[A,B]` 中的 `Load() Row[B]` 使用 `Loader` 的第二个实参，也就是 `Source` 的第一个实参。

同一方法经不同接口实例合并时，结果推导保留每个实例的实参。若各分支签名一致，优先使用 SDK 的选择。
结果不完整时，按实例恢复所需的槽位。缺失的分支不影响其他分支，别名由 SDK 展开后比较接收者身份。
例如两条路径的 `Load()` 分别返回 `Pair[Missing,*A]` 与 `Pair[Missing,*B]`，
两者都能确定 `Pair.Value`。若 `Value` 的类型分别指向 `A` 和 `B`，则不能据此认定 `Value.Save()` 的目标。
若一个分支仍缺少结果类型，保留其他分支中签名一致的方法声明。补齐 `Missing` 后，
如果实例化签名冲突，SDK 恢复时选中的单个方法及其派生结果也不能单独证明目标。

函数字段沿 `Selection.Index()` 指定的嵌入路径
找到接收者，再沿底层类型的定义将实参映射到 SDK 选中的字段声明。
例如 `Outer[X,Y]` 嵌入 `*Defined[X,Y]`，且 `type Defined[X,Y any] Client[Y,X]`，
`Client` 的第二个参数对应 `Outer` 的第一个参数。容器和匿名结构体中 SDK 已确定的分量保留原有身份。
这条路径只确定字段的签名，不能证明运行时调用目标。匿名结构体的字段可以独立恢复。
例如 `struct{Remote svc.Item; Local *T}` 中，`Remote` 保留声明文件的导入来源，
`Local` 仍可使用本次调用的实参。无法确认实例时继续沿声明查找。

补入源码只补全缺失的证据，函数类型本身不能证明回调目标。见[结果类型与补料用例](../tests/semantics/go_result_types_test.go)。

单文件 Facts 脱离语法树。第一次查询包时，适配器从接纳的源码重建本轮 `token.FileSet` 中的语法树。
导入沿本轮绑定的唯一 Package 解析。普通源码和导入方只看生产文件，同包测试可同时使用生产声明。
循环导入和缺失依赖保留局部信息。重复声明只使相关对象的恢复结果失去唯一性。
缺少可用证据的位置沿用已有接收者推导。查询位置和每个采用的声明各消耗一个 `TypeSteps`。
只有可映射到源码声明的候选才占用 `Evidence` 额度。匿名嵌入接口中没有对应声明的方法不占用该额度。
单次 SDK 解析和类型检查在返回后检查取消，内部工作量不计入该预算。
见[补料、测试隔离与预算用例](../tests/semantics/go_member_references_test.go)。

### 编译器提供的接收者类型

调用或下标取值可以改变对象的来源。例如 `Object.values(table)[0].save()` 中，
`Object.values` 属于标准库，`save` 可能定义在仓内。适配器从 SDK 节点识别计算得到的接收者，
在引用和调用上记录 `ComputedReceiver`，推迟来源判断，让 checker 查询最终成员。
[跨文件测试](../tests/semantics/checker_projection_test.go)在 O1 和 O2 检查该调用及其文件、目录依赖。

例如 `read().toFixed()` 中，`read` 的返回类型可能由含有 `infer` 的条件类型计算得出。
JavaScript、TypeScript 和 TSX 在 [inference](pass.md#编译顺序) 阶段向同一项目查询属性访问。
TypeScript 和 TSX 的[方法契约](languages.md#方法契约)候选也进入这次查询。仅有方法候选时也会查询。
`O1` 先按构建目标筛选读取位置，`O2` 覆盖全部候选。适配器把 SDK 选中的声明映射为
共享 IR 的 `Selection`，供后续引用和调用绑定使用。只有接收者类型时，仍可通过已知的类层次或库模型查找成员。
[tsgo](../semantics/typescript/tsgo/provider.go) 负责冻结调用方配置，和内置适配器共用 [tsprogram](../internal/language/adapters/ecmascript/tsprogram/provider.go) 对 `github.com/buke/typescript-go-internal/v7` 的封装。
默认适配器在同一次查询里核对实际到达的[操作数](../internal/language/adapters/ecmascript/tsprogram/projection.go)。
例如，`x.row` 在两个分支分别写入不同的工厂结果，`x.row.save()` 要在两个结果上各自核对 `save` 的声明。
若任一路径缺少证据，适配器保留缺口。对写入后再调用的函数，须在实际调用位置核对参数及签名，才能用返回类型查找下一跳成员。
例如 `job.run = save` 后，`job.run().id` 不能沿用旧方法的返回类型。`run` 的声明可供导航，`calls` 的目标由[到达的函数值](analysis.md#属性中的函数值)确定。
显式配置 `TypeScriptProvider` 时，适配器按请求位置接收结果，跳过默认的操作数查询和[摘要转换](languages.md#声明环境)。
根包会链接这个 SDK。[生成声明环境](languages.md#声明环境)可以同时准备共享分析用的声明摘要和 checker 用的虚拟项目。
也可以直接提供虚拟项目。

```go
// import "github.com/compforge/codegraph"
library := &codegraph.TypeScriptLibrary{
    Files: map[string]string{"models/index.d.ts": "export declare function read(): number"},
    Paths: map[string][]string{"@models": {"../node_modules/models/index.d.ts"}},
}
opts.Components = []codegraph.Component{{Root: "app", TypeScriptLibrary: library}}
```

Builder 接收配置时复制声明项目。每次有待查成员时，适配器把本轮接纳的 JS、TS 和 TSX 源码放到虚拟目录
`/src`，每个有查询的组件使用独立的单线程 Program，启用 `allowJs`。仅本组件源码作为根文件，跨组件导入可继续访问同一快照中的源码。`Files` 提供 `/node_modules` 下的文件，`Roots` 可指定其中要主动加载的声明文件。
两者都使用相对路径。`Paths` 的映射以 `/src` 为基准。

当本轮接纳的 `package.json` 把包名或子路径唯一映射到仓内源码时，适配器将这个入口交给 checker。
例如，`"exports": {"./api": "./api.ts"}` 让 `@demo/core/api` 指向本轮的 `lib/api.ts`。
只给某个导入位置指定目标，不能把它推广到其他文件。调用方显式指定的精确或通配路径优先，
解析冲突时仍由下述检查拒绝证据。配置推导的依赖保持 `Constrained`，不会因此升级为 `Exact`。
[补料测试](../semantics/typescript/tsgo/provider_test.go)覆盖缺清单、补入清单和同名包冲突。

[编译器宿主](../internal/language/adapters/ecmascript/tsprogram/program.go)使用 strict、bundler 模块解析和内嵌 ES2023 声明，不读取工作区或启动 Node。
[标准库事实](languages.md#标准库类型模型)从独立的空程序按需提取一次。项目查询按当前快照创建程序，补料或调用
`SetInputs` 后，下次构建会重新查询。`O0` 或没有待查成员时跳过项目 checker。
`tsconfig.json` 由 SDK 独立解析，只为输出路径映射提供事实，项目查询的编译选项保持固定。

查询按文档路径、成员名、接收者和成员的 UTF-8 字节区间匹配。
自定义 `ReceiverProvider` 可按 `MemberSite.StartByte` 所在的语法节点区分两类查询。
属性访问仍以接收者表达式为范围。对于类的方法声明，成员范围覆盖实现方法名，
接收者范围覆盖一条 `extends` 或 `implements` 子句中的最后一个类型名标识符。
例如 `class C implements api.Sink<number> { take(x: number) {} }` 对应 `take` 和 `Sink`。
只处理属性访问的提供方可跳过方法声明。证明签名可赋值后，提供方只返回 `Method: true`
和 `Member` 指向的目标方法名位置。适配器对照已绑定的唯一候选发布方法关系，
方法查询不写入接收者的表达式类型。


只有成员声明全部来自内嵌标准库时，才接纳 `string`、`number`、`boolean` 或元素未知的数组。
编译器还可以单独证明成员来源。例如，虚拟依赖声明 `interface Client { size: number; send(): void; callback: () => void }`。
当接收者类型无法映射到共享 IR 时，`client.size` 的读取和 `client.send()` 的调用仍可归入外部依赖。
`client.callback` 的属性读取有来源，但调用目标仍需独立证据。调用实参照常绑定。
`ReceiverType.CallableProperty` 表示提供方已检查这个位置的函数属性调用。
它和方法声明分别进入成员选择，`ExternalCallable` 表示可确认调用来源。
分析调用时，若发现属性已被写入，撤销该调用的外部来源，继续按可达写入解析。
所有根声明须一致来自内嵌标准库或本轮提供的外部声明。属性冲突或混有仓内声明时保留缺口。
仓内可选字段的[读写证据](languages.md#联合与交叉类型)按操作分别检查。默认适配器对[声明摘要](languages.md#声明环境)中的可选属性单独核对读取和可选调用。
`ir.Selection.MemberOrigin` 记录来源。来源本身不能推出返回类型，也不增加图的端点。

已有类型和成员选择保持原样。`any`、`unknown` 或位置不匹配时保留缺口。
变量或属性声明冲突、绑定错误时保留缺口。[联合类型的普通属性](languages.md#联合与交叉类型)可以分别来自多个无冲突的声明。
对于调用方显式指定的导入，只有编译器解析到同一份唯一且确定的仓内文件时才能采用它的证据。
同一文件可以同时使用 `import type { Result } from "sdk"` 和 `import("sdk").Input`。
默认适配器按[各自的导入位置](../tests/semantics/semantic_environment_test.go)应用显式映射，保留原始源码和字节范围。
运行时调用 `import("sdk")` 不参与这类静态改写。
若指定目标为空、存在歧义或解析不一致，该文件及其传递导入方均沿用常规分析结果。
此检查不验证整个项目的类型正确性。
当 checker 选中唯一的仓内成员声明时，适配器将声明名的路径和 UTF-8 字节区间写入
`ReceiverType.Member`。共享层用本轮单文件事实校验位置、名称和声明种类，将结果写入
`ir.Selection`。对象字面量按键定位，只有被选中的键才需要成为图节点。
`ReceiverType.Class` 可以单独给出接收者的类。例如，`Child` 继承 `Base.save` 时，
接收者是 `Child`，调用指向 `Base.save`。只返回类的自定义 provider 仍走共享成员查找。

对于 `identity(box.current).save()`，泛型实例化由 TypeScript checker 完成。
例如 `const load = fetchItem; const item = load(); item.save()` 中，checker 给出 `save` 的声明和工厂签名。
适配器沿 `item` 和 `load` 的不可变初始化值定位调用及实际函数，核对签名的声明路径和字节范围。
这条校验可以跨过值导入和重导出，`load` 的读取仍指向局部绑定。重赋值、循环别名和同一执行体内先读后初始化会中断证明。
对于导入的实例（包括 `ns.item`），共享名称绑定必须找到唯一、稳定的值导出。局部 `let` 接收者使用 checker 在读取位置推导的类型。
构造器写入 `this.save` 或显式写入类的 `prototype.save` 时，受影响实例仍可导航到声明，调用需有独立的函数值证据。
[跨文件回归](../tests/semantics/ecmascript_checker_test.go)核对目标、来源与冲突用例。

若同一类型参数从不同类实参推导，
即使结构相容，也不足以确定唯一的方法实现。函数值属性的读取也不能单独证明调用实现。
重载签名的返回类型可以不同，但用于成员选择的回调形参类型必须一致。
[局部编译回归](../tests/semantics/type_arguments_test.go)覆盖缺少依赖、补入文件、显式撤销导入三个快照。
[位置校验](../semantics/typescript/tsgo/provider_test.go)覆盖错误名称、范围和未纳入的路径。

查询位置及成员求解消耗 `TypeSteps`。调用方需要单独控制补充文件的规模，
SDK 内部构建和检查开销不计入该预算。可在创建 Program 前后及遍历期间取消，单次 SDK 操作需等待返回。

### 从用例提炼共享语义

IR 表达语义概念和事实，Pass 组织分析流程，Analysis 实现推导算法。
每个 Pass 读取已有事实，将推导结果写回 IR，供后续分析直接使用。

从真实代码中找出无法解释的依赖，沿证据链定位最早缺失的事实。对照不同编译器如何表示同一概念、
如何求解、何时求解，再根据图需要的证据和分析预算选择方案。能跨语言成立的概念与算法沉淀到共享层，
有独立输入和产出的阶段纳入 Pipeline，语言特有的规则由适配器提供。用例同时验证中间事实和最终的图。

例如，TypeScript 的 `let item = await load()` 和 Python 的 `f = run` 都涉及一次写入和随后对变量的读取。
[局部值流](analysis.md#局部值流)复用控制流和到达定义，回答这次读取的值可能来自哪些表达式。
TypeScript 可以借此推导 `item.save()` 的接收者类型，Python 可以借此识别 `f()` 的函数目标。
两者共享值的来源，`await` 的类型规则与名称绑定规则仍由相应语言提供。

同一类语义可以来自语言结构，也可以来自库封装。例如 `for…of` 的循环变量与 `map` 的回调形参都需要元素类型。
适配器从语法和[库模型](analysis.md#库签名实例化)提取各自的约束，交给共享类型分析求解。
库模型只描述能得到证据的输入、回调和输出关系。控制流分析仍以实际源码为依据，库内部的循环不会凭空出现在调用者的 CFG 中。

### 声明、写入与使用点类型

以 `Pair<A, B>.item` 的声明类型为 `B` 为例。两次读取可以指向同一声明，在
`Pair<Row, Note>` 上得到 `Note`，在 `Pair<Note, Row>` 上得到 `Row`。
若读取后调用 `save()`，图后端还需要仓内方法目标。把实例化结果写回共享声明会混淆这两次调用。
分析时分别保留三个事实。

| 问题 | CodeGraph 中的证据 | 编译器参照 |
|---|---|---|
| 这次读取能看到哪些值？ | [到达定义](analysis.md#到达定义)沿前驱查找局部名称的写入。[成员使用](analysis.md#成员值流)依赖适配器提供的证据。 | [LLVM MemorySSA](https://llvm.org/docs/MemorySSA.html) 用 MemoryDef、MemoryUse 和 MemoryPhi 组织内存依赖。具体属性和数组的效果仍由源语言决定。 |
| 这次使用的类型是什么？ | [实参位置和替换环境](analysis.md#泛型实例化)将参数映射到使用点的类型。外部摘要可以提供同样的映射，无需创建外部节点。 | [Clang 模板实例化](https://github.com/llvm/llvm-project/blob/44a61626ed05a85ef2aecd336a8144af2ace9335/clang/lib/Sema/SemaTemplateInstantiate.cpp#L2633-L2673) 按深度和位置查找参数。[TypeScript checker](https://github.com/microsoft/TypeScript/blob/936387e23bdb49cda89ab1bd81b8e04b2a7eb077/tsc/internal/checker/checker.go#L17039-L17052) 保留原符号和类型映射。 |
| 应发布哪条关系？ | 声明支持导航，当前可达的函数值提供调用证据。仅有返回类型时仍可继续推导下一级成员。 | 由图后端选择实体和关系。生成可执行代码还需确定运行时调用方式。 |

[TypeScript 的数组流分析](https://github.com/microsoft/TypeScript/blob/936387e23bdb49cda89ab1bd81b8e04b2a7eb077/tsc/internal/checker/flow.go#L1410-L1440)
根据调用和数字下标写入更新元素类型。[TypeScript 适配器](../internal/language/adapters/ecmascript/adapter.go)
查询 checker 选中的声明。共享层不会再次求解属性写入或数组更新。
[Python](../internal/language/adapters/python/adapter.go) 通过到达定义与表达式推导确定接收者。
[Go](../internal/language/adapters/golang/passes.go) 在相同的 Pass 位置使用自己的表达式与成员规则。
新增语言接入时，可以借鉴 [MLIR 的外部接口模型](https://mlir.llvm.org/docs/Interfaces/#external-models-for-attribute-operation-and-type-interfaces)，
让扩展把本语言的声明和操作翻译为共享事实。判断能否复用时，先检查另一种语言能否在不读取原语言语法和摘要格式的情况下消费这些事实。

## 从源码到图

以 `item.save()` 为例。解析器可以识别调用语法。要确定目标声明，还需要知道 `item` 来自哪次赋值、
这次赋值的表达式返回什么类型、该类型有哪些成员。每个答案都可以成为下一步的输入。
最终，调用者可以从图中查到这条依赖及其依据。

```text
同一快照的 Document（源码、清单、配置等）
    ↓ Frontend 提取单文件事实
Facts + 本轮解析上下文
    ↓ Frontend 按适配器准备快照与编译单元
pass.Input
    ↓ Compiler 在 ir.Graph 上运行 Pipeline，O1 和 O2 由 dependency.Finalize 生成依赖和导航记录
Semantic IR（ir.Result）
    ↓ 图后端通过 ir.View 读取结果，依次执行 Selection → Emission
公共 Node、Relation 和证据
    ↓ 构建 Symbol / Document / Directory 索引，原子发布
只读 Graph
```

| 产物 | 回答的问题 | 生命周期 |
|---|---|---|
| [Facts](../facts.go) | 这一份文件写了什么，名称出现在哪个作用域 | 脱离语法树，可在补料或切换分析目标时复用 |
| [Semantic IR](../internal/ir/graph.go) | 在这批材料和解析上下文中，每个名称、表达式和调用能绑定到谁 | 按快照生成，可保存、加载和重复发布 |
| [Graph](graph.md) | 消费者能查询哪些声明、源码位置、依赖及证据 | 一次成功发布的只读结果，后续构建不改变它 |

公共图的 Symbol 层记录被选中的声明及其依赖。例如，局部绑定可以参与类型推导，最终只需发布调用者到方法的依赖。
源码导航可以另外保留 `CallSite`。能定位到文件的导入还可直接支撑 Document 依赖。
[三层图](graph.md#直接关系如何形成)按发布的证据建立索引，查询无需读取编译器状态。

## 模型与职责

[Extractor](../extractor.go) 逐份处理 Document。[Builder](../builder.go) 持有同一快照接纳的材料。
[一次构建](../compilation.go)根据分析级别制定计划，把 Facts、清单和调用方的解析上下文组织为 `BuildScope`。
[Frontend](../internal/language/scope.go) 按编译单元准备[外部依赖](build.md#仓内目标与外部依赖)的判定环境。
[pass.Input](../internal/pass/pass.go) 将准备好的快照、分析计划和有序单元交给 Compiler。
预算计数和分析读取同一份快照。Pipeline 只调度单元声明的步骤和共享分析，无需查询语言注册表。
绑定和调用分类完成后，适配器提供调用操作数，依赖准备阶段结合成员证据和可见导入，确定[依赖发现的输入](pass.md#依赖发现的输入)。
此时可写入[检查点](ir.md#恢复依赖分析)，在另一个进程中解析直接调用、绑定实参、分派接口和回调，再完成发现、细化与依赖生成。

| 编译阶段 | 交付的事实 | 实现入口 |
|---|---|---|
| [Frontend](frontend.md) | 语法结构、单文件词法绑定、源码位置和本轮编译单元 | [提取](../internal/frontend)与[快照准备](../internal/language/scope.go) |
| [Semantic Analysis](analysis.md) | 名称、类型、调用候选、直接依赖与导航记录 | [analysis/](../internal/analysis) |
| [Backend](backend.md) | 可发布的节点、关系和诊断 | [backend/](../internal/backend) |

| 共享契约 | 负责的问题 | 实现入口 |
|---|---|---|
| [IR](ir.md) | 如何标识和保存事实，哪些结果可以复用 | [ir/](../internal/ir) |
| [Pass 与 Pipeline](pass.md) | 各步何时执行，需要哪些输入，提供哪些结果 | [pass/](../internal/pass) |
| [语言适配器](languages.md#语言接入) | 哪些语法和分析规则由语言提供 | [language/](../internal/language) |

共享分析直接消费 IR，后端只读取已有语义事实。[目录依赖测试](../internal/layers_test.go)检查这些边界。
[Graph Store](../internal/graphstore)承接发布后的只读查询。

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
| `dependency.Finalize` | `item.save()` 产生 `run → Session.save`。初始化中的调用按声明归属记录 | 发布时可以保留局部声明，也可以把初始化依赖归给 `run` |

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

`O0` 建立声明结构。`O1` 优先推导跨文件依赖，保留求出 `item.save()` 所需的局部事实。
`O2` 进一步解析文件内的使用位置。调用方可以分别选择[分析深度](pass.md#分析目标与执行计划)、
[准入策略](admission.md)和[工作预算](build.md#构建预算)。预算耗尽会让本轮构建失败。

## 编译顺序

[默认 Pipeline](pass.md#编译顺序) 让所有参与语言完成当前 Pass，再把结果交给下一步。
例如 `link exports` 汇总导出表后，`imports` 才能确认 `Factory` 的来源。

## 如何扩展语义分析能力

先用[最小案例](../tests/cases/README.md)固定输入、使用位置、期望目标和不应出现的目标。
检查文档、清单、依赖声明、分析级别与发布策略，排除材料或查询范围的差异。
用相同输入对照 SDK 的原始结果、提取后的 Facts、有关阶段的 IR 和最终依赖，找出最早出错的事实。

| 可复核的观察 | 归属 | 下一步 |
|---|---|---|
| 使用相同脚本种类、源码和配置，直接调用 SDK 就缺少它承诺提供的语法、绑定或类型事实 | Language SDK | 缩成不依赖 CodeGraph 的复现，核对锁定版本和上游主线。上游已修复时升级并删除补充逻辑，仍可复现时优先向上游提交测试与修复 |
| SDK 已有答案，适配器漏了节点、查询位置、名称空间或声明映射 | [Frontend 与语言适配器](frontend.md) | 修正 SDK 输入或事实转换，检查原始字节位置和作用域，保留语言特有规则 |
| 两个应有不同结果的案例，在忠实转换后仍无法用现有身份、操作数或证据区分 | [Compiler IR](ir.md#什么时候需要扩展-ir) | 补足最小的共享表示和校验，说明生命周期 |
| 输入在使用前已经齐全，分析仍无法推出应有结论 | [Analysis](analysis.md) | 修正绑定、类型或数据流规则。跨语言可复用的推导放在共享分析中 |
| 正确的输入在消费后才产生，或只在某个计划、恢复路径中缺失 | [Compiler Pipeline](pass.md#按阶段定位缺口) | 对比阶段输出，检查执行计划、交接顺序和检查点。相互依赖的事实可以在一个 Pass 内[求解到固定点](#固定点求解) |
| IR 的使用、目标和证据正确，公共边或聚合依赖不同 | [Backend](backend.md) | 检查端点选择、关系生成和聚合依据 |

SDK 没有提供跨调用值流或仓库依赖图，通常属于其职责边界。
例如 Gopy 的模式节点曾丢失子模式，可以只用解析器复现，见 [Python](python.md)。
而同一方法的三个声明如何成为一个调用目标，属于 CodeGraph 的[声明身份和分派规则](typescript.md)。
凡是需要运行时数据才能区分的结果，按[静态分析边界](static-analysis-limits.md)保留不确定性。

修复时，在最早出错的位置验证中间事实，再断言实际调用或引用目标。若只能临时补充 SDK 的缺口，
记录对应版本、最小复现和删除条件。Frontend 尽量只做 SDK 输入准备和事实转换，避免在单文件遍历中重写类型检查或跨文件求解。

例如解析 TypeScript 的 `item.save()` 时，先检查 checker 选中了哪个声明，
再检查该声明是否能通过本轮接纳的路径和源码范围映射到 IR。
[ECMAScript 适配器](../internal/language/adapters/ecmascript/receiver_evidence.go)根据本轮输入和导入约束查询 SDK，
核对函数身份和声明位置，将源码目标或外部来源写入共享 IR。只有提供方给出接收者而缺少成员声明时，才调用共享的成员查找规则。

## 固定点求解

Go 和 Python 的表达式可能通过别名、赋值互相依赖。[表达式求解器](analysis.md#固定点求解)
在候选增加或证据增强时重新调度读取过该输入的表达式。没有独立证据的环仍可没有目标。
成员选择只消费稳定的接收者。JS、TS 和 TSX 在 SDK 内处理链式表达式，直接投影 checker 的结果。

### 数据流求解

`reaching definitions` 和 `flow conditions` 共用前向数据流求解器。前者保留任一路径可能到达的定义，
后者只保留所有可达路径都支持的谓词，供类型收窄与表达式推导消费。它们在不同 Pass 运行，各自收敛后交付结果。
具体的合并规则、回边和取消行为见[基本块上的数据流求解](analysis.md#数据流求解)。

## 依赖发现与细化

[分析阶段](analysis.md#依赖发现与细化)先按使用位置汇集目标，再为每个目标补充角色。
流水线末尾的 `dependency.Finalize` 按角色登记直接依赖和导航记录。`item.save()` 的调用角色已经明确，
因此直接依赖为 `calls`，无需再为相同目标发布 `uses`。若缺边，依次检查目标、角色和[端点是否入选](backend.md#selection)。

## 验证边界

用[阶段测试](../internal/pass/pipeline/passes_test.go)检查每一步交付的事实，用[语义用例](../tests/semantics)检查最终调用目标与位置。
语言接入还要检查 grammar 兜底、适配器隔离、取消和预算。结构调整时固定输入、分析级别和准入策略，
逐项比较节点、关系、诊断和[三层依赖](corpus.md#跨文件依赖保留率)。同一文件对可能由多个调用支撑，核对文件对后还要回查符号目标。

## 设计依据

- Lattner 和 Adve 的 [LLVM: A Compilation Framework for Lifelong Program Analysis & Transformation](https://llvm.org/pubs/2004-01-30-CGO-LLVM.pdf) §2.1、§3.2 和图 4 说明了显式控制流及公共中间表示如何支撑不同前端复用分析。CodeGraph 保留名称绑定、源码位置和证据精度，语言规则将具体条件翻译成共享的控制流事实。
