# 图模型与 Kind

`pkg` 承载独立于解析器与图引擎的公开值模型，包括 NodeKind、RelationKind、Node、Relation、Location、
Tag、Confidence 和报告。根包通过 alias 保留导入兼容；`pkg` 不依赖 `internal`。
两个 Kind 都是 string 定义的开放 enum。internal 可以定义相同类型的常量，只有发布入口检查公共词表。
Go 标识符大小写控制包可见性，序列化字符串的大小写不承担阶段或权限语义。

## 静态代码与图的对应

Graph 是输入代码在给定快照和分析范围内的静态表示。可以用下面的对应理解它保留的对象与联系：

| 静态代码 | Graph 中的表达 |
|---|---|
| Repository | Graph；可以只覆盖仓库的一部分材料 |
| 物理目录 | Directory；由已接纳材料的路径补齐祖先层级 |
| 语言组织结构 | Namespace（逻辑角色）；按语言规则表现为 Package、Module 等节点 |
| File 或 Git 材料条目 | Document；普通源码、go.mod 等文件以及 gitlink 都有材料身份，按材料种类与分析能力处理 |
| Class、Interface、Field、Function 等声明 | Symbol（逻辑角色）；节点保留具体语言类别 |
| 源码中的调用表达式与标识符使用 | 具体 occurrence Kind；目标不在当前图中也有源码身份 |
| 导入、导出及转导出项 | Import / Export；保留每项名称、别名、模块说明符与位置 |
| 源码中的包含、归属、调用、引用等联系 | Relation；不同关系保留各自的语义和来源依据 |
| 声明、名称或关系发生的文本位置 | Node / Relation 上的源码位置属性 |

目录与 Namespace 不固定一一对应：一个包可以由多个文件共同组成，一个文件也可以声明嵌套的
逻辑组织。Document 提供材料边界，Symbol 提供声明身份，Relation 把源码组织与语义联系接起来；
章节式的大纲是这些事实的一种读取方式。

[三层图](graph.md) 为 Symbol、Document、Directory 分别定义节点和边的枚举，
见 [分层枚举](../../pkg/levels.go)。例如两处调用可以共同证明一条文件间的 `depends_on`，
每次调用的 `calls` 仍保留在原始路径中。Cypher 使用 `depends_on` 返回这些聚合边，原始事实集合保持不变。

## NodeKind 与 RelationKind

**NodeKind 和 RelationKind 是我们对 Compiler IR 理解程度的一种外在体现。**
NodeKind 说明哪些对象需要独立身份，RelationKind 说明哪些联系可以从 [Compiler IR](../ir/README.md) 的证据中区分出来。

例如 Go 在 `types.go` 中定义 `Box`，在 `methods.go` 中定义方法 `func (b Box) Run()`。
仅提供方法文件时，已经知道它贡献了 `Run` 的声明（`declares`），也知道方法在文件顶层（`encloses`）。
补入类型文件并绑定接收者后，才能确认 `Box` 拥有这个方法（`contains`）。
[跨文件方法测试](../../internal/engine/source_structure_test.go)验证了补料只增加语义归属，原有词法结构保持不变。

图缺少一项区分时，先检查 Frontend 是否提供了证据，IR 能否分别表达这些事实，Pass 有没有求出关系，
最后检查 Backend 的选择和投影是否保留了区别。只有消费者需要独立查询的对象或联系才值得增加 Kind。
例如求解时可以通过到达定义分析追踪局部变量，发布调用边后仍可通过源码位置和证据解释结果，无需为求解状态增加节点。

当前节点按所表达的代码对象分组如下；分组用于解释语义，不增加图标签或新的节点身份。
完整枚举见 [pkg/model.go](../../pkg/model.go) 和[公共词表](../../pkg/kinds.go)，各语言实际提取范围见 [语言能力](../frontend/README.md)。

| 对象 | 当前 NodeKind | 分类依据 |
|---|---|---|
| 输入材料 | `Document` | 已接纳材料的身份；Tags 表达 source、documentation、resource、manifest 等可叠加物料分类；Language 记录适配器名称，Gitlink 保存子模块引用 |
| 路径结构 | `Directory` | 已提供材料的祖先目录，按路径去重，Tags 直接匹配自身路径 |
| 名称与成员组织 | `Package`、`Module`、`Namespace` | 语言中的组织实体，不将物理目录直接等同于命名空间 |
| 类型声明 | `Struct`、`Interface`、`Type`、`TypeAlias`、`Class`、`Enum`、`Record`、`Trait`、`Union` | 保留具体声明类别；Symbol 是这些实体的逻辑角色 |
| 可调用声明 | `Function`、`Method`、`Constructor` | 保留声明身份及其语言类别 |
| 数据成员与其他声明 | `Field`、`Property`、`Variable`、`Constant`、`Macro` | 按源码声明类别区分，归属另由关系表达 |
| 模块绑定项 | `Import`、`Export` | 一项源码绑定或导入/导出规则；多名称语句按项保留，不等同于目标实体 |
| 源码使用 | `CallSite / ReadSite / WriteSite / TypeUse / CaptureSite / ResourceUse / DecoratorUse` | 一次语义使用的源码身份 |

关系分类同时定义方向和含义，不能仅凭端点相同就合并：

| 联系 | 当前 RelationKind 与方向 | 保留的区别 |
|---|---|---|
| 聚合依赖 | `Document ─depends_on→ Document`、`Directory ─depends_on→ Directory` | 由直接依赖聚合，保留原始关系 ID |
| [物理归属](#物理归属) | `Symbol → Document → Directory → Directory`，每一步都用 `located_in` | 只指向直接上一级，与语义成员归属独立 |
| 源码贡献 | `Document ─declares→ 声明或组织` | 哪份材料贡献了该实体 |
| 词法嵌套 | `Document / 声明 ─encloses→ 声明` | 同一文件内最近的已保留声明层级 |
| 文件组织上下文 | `Document ─in_namespace→ 组织根` | 语言确定的 document 组织归属，根可以是源码声明或合成节点 |
| 语义归属 | `组织 / 类型等所有者 ─contains→ 成员` | 成员可以来自其他文件，与词法嵌套独立 |
| 导入依赖 | `Document / 声明 / Import / Export ─imports→ 导入目标` | 源码项连接目标模块；Document / 声明还保留模块或声明依赖的派生边 |
| 调用与引用 | `声明 / Document ─uses / calls / reads / writes / uses_type / captures→ 目标` | 对象之间的使用关系，保留每次发生的位置 |
| 类型契约 | `类型 ─extends / implements→ 类型` | 继承与实现的不同角色 |
| 方法契约 | `Method ─overrides→ 基类方法`、`Method ─implements→ 接口方法` | 方法声明间的静态对应关系，不能据此推断调用 |
| 使用归属 | `Occurrence / Import / Export ─occurs_in→ 声明 / Document` | 使用存在于源码中的位置与归属 |
| 使用目标 | `Occurrence ─binds_to→ 直接目标或 Import` | 当前材料与证据支持的绑定，允许没有目标或多个候选 |
| 导入导出别名 | `Import / Export ─aliases→ Export / Import / 声明 / 组织` | 保留直接绑定与转导出链 |
| 类型别名 | `TypeAlias ─aliases→ 类型声明` | [直接类型别名](../compiler/analysis.md#直接类型别名)逐跳导航，Symbol 层使用 `SymbolAliases`。同位置的 `uses_type` 负责依赖汇总 |
| 公开绑定 | `Module / Namespace ─exports→ Export` | 哪个组织公开了该源码项 |
| 文件引用 | `所属声明或 Document ─uses_resource→ Document` | 基于显式资源语义建立的文件关联；Resource 保留表达式与路径，不推断读写行为 |
| 修饰应用 | `DecoratorUse ─decorates→ 被修饰声明` | 此处应用了修饰；修饰器定义通过 binds_to 单独连接 |

分类是否合理，用以下标准判断：

- **对象身份**：需独立定位、连接或保留生命周期的源码对象才成为节点；名称、范围、签名等描述留作属性。
- **关系语义**：每种关系有明确方向和端点角色；源码贡献、词法嵌套、语义归属与目标绑定分别表达。
- **信息保留**：同位置的不同角色、别名和中间绑定不能因合并或只保留最终目标而消失；目标未知时，已识别的源码事实仍应可查询。
- **查询充分性**：outline、使用位置、依赖链等视图应由图派生；需要回读 Facts 或 AST 才能回答，说明图表达或发布过程存在缺口。
- **能力分层**：分别检查模型能否表达、分析器能否提取、本轮材料能否建立绑定；某个 Kind 存在不代表所有语言都支持，也不代表当前局部图完整。

类别演进需要对照已有代码图的语义及用法：
[colbymchenry/codegraph](https://github.com/colbymchenry/codegraph/blob/6560052a6f856855d3f71eee838fd66ccfa4285d/src/types.ts)
提供具体节点与关系词汇；[lzehrung/codegraph](https://github.com/lzehrung/codegraph/blob/291825b8e054e6d1ffbee03aff999069197fd91b/src/indexer/types.ts)
区分符号、模块索引和导出变体；[Kythe](https://kythe.io/docs/schema/) 区分源码 anchor 与语义实体，
其[模块规则](https://kythe.io/docs/schema/modules.html)说明导入、别名和转导出的联系；
[Joern / CPG](https://cpg.joern.io/) 区分声明、表达式、类型及绑定层。
逐项比较身份粒度、端点方向、属性与关系分工、未解析事实的保留方式，以及实际提取和消费路径，
再说明采用、映射或保留差异的理由。同名不代表同义，例如 CPG 的 BINDS_TO 表达类型实参与形参绑定，
不能直接作为导入绑定链的命名依据；各项目 Kind 的并集也不自动成为本库的模型。

全面性是持续检查程序结构覆盖的方向，不承诺保存完整 AST 或精确模拟运行时。
图保留导入项、导出及转导出、修饰应用、未解析基类与接口位置。参数、类型参数、枚举成员的
独立身份，以及 type_of、returns、instantiates 等关系仍属覆盖检查项；签名文本不能
替代这些关系，也不能将尚未实现的类别列为当前能力。具体语法支持由语言注册项和测试约束。

## 物理归属

`located_in` 从细粒度节点指向其直接物理容器。以下三条边可以沿同一个关系名连续查询。

```text
Method(Box.Run)
    └── located_in → Document(src/model/methods.go)
                         └── located_in → Directory(src/model)
                                              └── located_in → Directory(src)
```

Backend 从 [Semantic Graph](../ir/README.md#物理归属) 读取每个选中节点的直接父节点。解析失败的文档仅在发布时补入路径和缺失的祖先目录。
根目录没有父节点。只发布两端都可见的边，隐藏 Document 后不把 Symbol 改挂到 Directory。
`Node.IsSymbol()` 与 `Find`、Symbol Graph 共用同一判定。导入导出项和使用点通过 `occurs_in` 表达归属。

例如 `Box` 的定义可以位于另一个文件，`Box.Run` 仍位于方法文件。
`declares` 记录每一处声明贡献及其范围。多个文件共同贡献的包没有唯一源码位置，
可以有多条 `declares` 入边，无需指定某份文件作为它的物理父节点。

`located_in` 的身份由两个端点和关系种类确定，证据来自声明位置或材料路径。
它计入发布的关系和证据预算。`RelationKind.IsStructural()` 还包括 `declares`、`encloses`、
`contains` 和 `in_namespace`。这些结构关系都不会单独产生 `depends_on`。

## 从分析事实到公共关系

[依赖分析](../compiler/analysis.md#依赖发现与细化)按每个绑定的角色登记依赖和导航记录。[图后端](README.md)根据入选的端点生成公共关系。
以 Go 的 `ID(Input())` 为例，若 `ID` 绑定到类型，外层表达式贡献 `uses_type`，内层贡献 `calls`。
发布导航信息时还会得到 `TypeUse` 和 `CallSite`。每个角色都有自己的证据，语法上的括号不足以决定关系。

NameUse、CallTargetUse、TypeConversion、CompositeKeyUse、ReadWriteUse 等中间操作参与解析，不直接成为图的 Kind。
遮蔽记录即使没有声明目标，也必须保留，防止错误绑定同名外层声明；多个已保留的词法候选仍参与解析。

| RelationKind | 含义 | 例子 |
|---|---|---|
| Uses | 目标已有依据，角色尚未细化 | O1 对本文件内普通名称的依赖 |
| Calls | 调用目标 | `handler()` |
| Reads | 读取值或传递函数值 | `register(handler)` 的 handler |
| Writes | 写入可解析存储 | `state.value = x` |
| UsesType | 类型依赖 | 参数类型、类型转换、构造的类型 |
| Captures | 嵌套命名 callable 使用外层局部存储 | inner → outer.value |
| UsesResource | 显式 API 语义证明的文件关联 | 路径表达式 → Document |
| Aliases | 名称绑定链 | Import → Export → declaration |
| BindsTo | occurrence 的直接解析目标 | CallSite → declaration 或 Import |

`x += y` 对 x 产生 Reads 和 Writes。callee 已产生 Calls 时不再重复产生 Reads；不支持的动态调用
仍可保留已证明的值依赖及诊断。Reads / Writes 不表示文件 I/O；UsesResource 不推断文件读写效果。
Captures 与读写证据共存，admission 保留捕获的存储目标。Python 只提升被命名嵌套函数捕获的局部绑定，
未捕获且不受声明提取支持的局部仍是分析记录。匿名函数调用、Python global/nonlocal 仍受现有能力限制，
不凭 Kind 的存在承诺全语言覆盖。

发生点使用 CallSite、ReadSite、WriteSite、TypeUse、CaptureSite、ResourceUse、DecoratorUse。
`OccursIn` 表达归属，`BindsTo` 表达目标；语义依赖从所属声明或 Document 出发。
`O2` 可保留没有目标的发生点，`O1` 优先保留有跨文件目标的发生点，`O0` 跳过使用解析。
`AnalysisAdmission()` 进一步省略发生点，依赖关系无需借助中间节点才能成立。

[语义候选](../../internal/ir/candidates.go)由分析计划和[仓内范围](../analysis.md#仓内目标与外部依赖)共同确定。
语法记录、参与绑定的候选和发布对象分别计费，见[构建预算](../analysis.md#构建预算)。

调用和被调名称都未解析时，使用解析器提供的名称字节范围合并同一个调用点的诊断。
接收者、实参和内部调用的独立缺口仍会报告。Python 和 ECMAScript 的标准内建名称按词法作用域
检查，局部声明和显式导入优先。语法发生点仍保留在完整图中。

查询语义依赖时使用 `RelationKind.IsUse()` 或[通用依赖筛选](query.md#按依赖查询)。
`IsDependency()` 还包含 `depends_on`。文件依赖可以来自已定位到文件的导入，见[模块导入和声明使用](graph.md#模块导入和声明使用)。
源码导航使用 `BindsTo`、`Aliases` 和发生点的 `ReferenceKind`。验证器按标识符绑定汇总不同的使用角色，见[验证策略](../verifier/README.md)。

[依赖覆盖](../verifier/corpus.md#依赖覆盖)按使用位置和目标检验绑定，具体角色由[语义用例](../../tests/semantics)核对。
历史测量见[源码使用关系的固定基线验证](../../tests/corpus/history/occurrence-baseline.md)。
