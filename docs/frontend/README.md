# Frontend · 从 Document 提取 Facts

[前端](../../internal/frontend)一次处理一份 Document，把语法树上的信息转换为可复用的 [Facts](../../internal/ir/facts.go)。
以 [`item.save()`](../compiler/README.md#追踪一次方法调用) 为例，前端记录 `item` 在哪里声明、接收者和方法名的范围、调用所属函数。
`save` 最终指向哪个跨文件声明，要等[语义分析](../compiler/analysis.md)结合本轮材料才能确定。

## 静态证据和运行时边界

先问使用点需要什么证明。解码器的身份、结果的静态类型、字段声明和运行时字段值可以各有不同的答案。
[Go](go.md#解码目标与字段)、[Python](python.md#从解码值恢复对象身份)、[JavaScript](javascript.md#动态键与函数值)、
[TypeScript](typescript.md#解码结果与断言) 和 [TSX](tsx.md#动态属性与组件身份) 分别给出例子。

- 单个文件能够确定的源码事实进入 [IR](../ir/README.md)。需要当前项目的判断通过 [Extension](../extension/README.md) 在相应阶段补充。
- 能列出有限候选时保留依据。只有运行时才能决定的值或执行路径到此为止，其他子表达式继续分析。
- 缺少材料、SDK 未提供证明或规则尚未实现时，保留对应缺口。将其归为动态行为需要正面证据。
  详见[静态分析边界](../static-analysis-limits.md)与[分析备注](../analysis.md#分析备注)。

## 语言专题

各篇从一个源码案例出发，说明 SDK 提供的事实、向 [Semantic IR](../ir/README.md) 的转换、[Compiler Pipeline](../compiler/pipeline.md) 中的使用位置和 CodeGraph 补充的分析。
新增 case 时按[缺口定位步骤](../verifier/README.md#定位分析缺口)核对各层证据。

| 入口 | SDK | 案例 |
|---|---|---|
| [Go](go.md) | `go/parser`、`go/ast`、`go/types` | 直接调用、方法值和方法表达式 |
| [Python](python.md) | Gopy parser、lexer、symtable | 名称遮蔽、模式捕获和多继承 |
| [JavaScript](javascript.md) | TypeScript Go SDK 的 JS 解析及项目检查 | 转导出、函数值读取和调用 |
| [TypeScript](typescript.md) | TypeScript Go SDK 的 binder 和 checker | 重载签名、唯一实现与返回类型 |
| [TSX](tsx.md) | 同一 SDK 的 TSX 解析及项目检查 | 组件读取和属性表达式中的调用 |

## 查询能力

源码前端支持 Go、Python 和 TypeScript 系列（含 TSX、JavaScript）。
`Language(path)` 返回匹配的适配器名，未知路径返回空字符串。`Languages()` 同时列出清单读取器。
`Capabilities()` 描述可产生的事实类别。未注册的语言没有能力条目。
能力声明描述适配器可能提供的证据。判断一次构建的覆盖范围，还要检查[输入材料](../document.md)和[分析报告](../analysis.md#诊断分类)。

## Manifest 格式

`Capabilities("gomod", "toml", "json")` 描述清单提取边界；普通 JSON/TOML 文件不自动成为清单。
go.mod 提取模块名并贡献 Module；pyproject.toml 和 package.json 提取显式项目元数据，
不创建同名导入命名空间。适配器使用专用清单解析器，名称和版本保留来源位置。
支持范围、缺口与查询见 [Manifest 材料](../document.md#manifest-材料)。

接纳配置文档时，Semantic Graph 增量更新[模块索引](../../internal/ir/providers.go)。
`go.mod` 按所在目录声明模块，覆盖同一目录的调用方提示。两者分开保存，更新提示后仍可检查冲突。
`package.json` 按包名登记，`tsconfig.json` 按输出目录登记。重复的包名或输出目录保留歧义，读取顺序不会决定绑定。
TypeScript 的文件列表和路径匹配规则在提取配置时生成，匹配结果取决于当前可见的文件。

例如 [`widget` 的入口](../../internal/engine/import_resolver_test.go) 指向 `./out/index.js`，
配置把它映射到 `src/index.ts`。依赖发现可以在候选目录中找到这份源码，正式绑定只能查询已接纳的文档。
两者共享配置。反向查找调用者时，扫描到的清单可能尚未接纳，因此扫描使用独立的配置索引。

## 未支持的语言

Java、Rust、C/C++、Ruby 等文件保留文档身份。请求语义分析时报告 `unsupported_language`。
它们不会阻断同一快照中[其他输入的分析](../../internal/engine/multilanguage_test.go)。

## 快照准备

提取的 Facts 只依赖一份文档。[快照准备](../../internal/frontend/scope.go)在每次求解前运行，
按照注册表的 `CompileAs` 将方言归入同一编译单元。单元的路径按文件名排序，原文档保留自己的语言标识。
例如只有一个 `.js` 文件时，也会使用 ECMAScript 适配器，且无需创建 Go 包索引或 Python 模块索引。

1. 所有单元先执行 `Configure`。例如 [Go 模块检查](../../internal/frontend/golang/manifest.go)报告声明与调用方提示的冲突。O0 也需要这些信息来组织声明。
2. O1 和 O2 再按单元执行 `Prepare`。适配器可读取全部已接纳材料，为本单元的文件准备绑定环境。
   [Go](../../internal/frontend/golang/scope.go) 遇到跨文件遮蔽时复制受影响的引用表，
   [Python](../../internal/frontend/python/scope.go) 判断模块来源，
   [ECMAScript](../../internal/frontend/ecmascript/scope.go) 根据项目配置解析导入。
3. [编译输入](../../internal/extension/pipeline.go)携带本轮作用域、分析计划及每个单元的路径、组织规则和语言级 Pipeline。
   单文件即可确定的组织根由 `Facts.Namespace` 提供。只有依赖其他文档的[组织规则](../backend/namespaces.md#构建与名称解析)才需要 `Organizer`，O0 也会运行。快照环境随本轮编译释放。

## 解析与提取

[Batch 的材料准入](../admission.md#材料准入)先决定哪些文件可以提供证据。[Extractor](../../internal/engine/extractor.go)管理缓存和解析任务。

| 输入 | 行为 | 保留的信息 |
|---|---|---|
| 只需要文件身份的材料、Gitlink、Symlink | 跳过语法解析 | 路径、行起点、适用的链接信息 |
| 没有适配器的文件 | 保留 Document 并记录 `unsupported_language` | 位置与覆盖缺口 |
| 支持的文件 | [Extract](../../internal/frontend/extract.go) 按[注册表](../../internal/frontend/registry.go)选择适配器 | SDK 提供的声明、词法绑定、调用和引用 |
| 解析失败 | 返回错误，由构建方处理 | 可按发布策略保留 Document 和诊断 |

## 语法事实与语言规则

语言适配器负责从源文件到单文件 Facts 的整个过程。SDK 对象只存在于适配器内。
[局部编译（Partial Compilation）](../compiler/README.md#局部编译)允许只有单文件或部分依赖。
跨文件查询只使用本轮接纳的材料，缺失的文件可通过补料加入下一轮绑定。

| 语言 | 单文件事实来源 | 跨文件处理 |
|---|---|---|
| Go | [go/parser](../../internal/frontend/golang/extractor.go) 提供声明、注释、签名、引用和调用 | [go/types](go.md#go-成员选择) 在快照内按包检查选择器，适配器投影已定位的声明 |
| Python | [Gopy AST](../../internal/frontend/python/extract.go) 提供声明、导入、表达式和部分控制流。同一棵树供符号表分析使用 | 模块绑定、相对导入和作用域分析 |
| TypeScript、TSX、JavaScript | [TypeScript Go SDK](../../internal/frontend/ecmascript/extract.go) 提供声明、引用、调用和模块语法 | 三种语言共享模块链接和当前快照的[编译器接收者查询](typescript.md#编译器提供的接收者类型) |
| 项目清单 | [专用读取器](../../internal/frontend/project)读取 go.mod、pyproject.toml、package.json、tsconfig.json | 项目身份和模块搜索规则 |

同步 SDK 调用在返回后检查预算，超时结果丢弃。见[解析取消与预算测试](../../internal/frontend/extract_test.go)。
当前没有通用语法兜底。新增语言要提供显式适配器。混合输入见[回归测试](../../internal/engine/multilanguage_test.go)。

## 单文件作用域分析

Python 与 TypeScript 适配器分别遍历各自的 AST，将作用域和绑定位置写入
[ScopeFacts](../../internal/ir/scope.go)。[共享辅助函数](../../internal/frontend/syntax)登记导入和引用，
每个适配器用自己的 `AnalyzeScopes` 生成符号表。

收集阶段记录绑定出现的位置，完整的符号表由分析阶段生成。[Python](../../internal/frontend/python/scopes.go) 处理类体可见性、
推导式和 `global`、`nonlocal`，[ECMAScript](../../internal/frontend/ecmascript/scopes.go) 确定
`var` 的归属。作用域分析只读取收集到的事实，无需再次遍历语法树。

作用域分析确定名称归属，例如函数体内的 `x` 是局部名称还是模块名称。[到达定义](../compiler/analysis.md#到达定义)再判断哪些写入可能影响每次读取。
引用、调用和继承提取都要使用这张表，因此它随 `Facts.Lexical` 缓存。补料时可直接复用单文件结果。
跨文件的 `names` 结合本轮导入目标解析名称。Go 在 `callables` 中提前绑定函数以推导返回值，模块语言在 `calls` 中解析调用目标。
例如局部箭头函数可以遮蔽同名模块函数并成为调用目标。未能确定值的局部绑定仍阻止同名回退，
调用诊断为 `dynamic_call`。见[作用域回归测试](../../tests/semantics/scope_analysis_test.go)。

`BindingSpace` 在词法作用域和模块导出表中区分类型和值。查找沿父级逐层进行，只有能提供所需含义的
绑定才会遮蔽外层名称。同一层的 `interface load` 和 `const load = fetch` 分别提供类型和值。
`arg: load` 读取接口，`load()` 和 `typeof load` 读取变量。后两者的导入限制不同，
类型查询可以查看仅通过类型导入可见的值，运行时调用需要可执行的值路径。

## 缓存与补料

同一份源码的单文件 Facts 可以在补料或切换分析级别时复用。跨文件目标、可达定义与类型候选属于本轮
[Semantic Graph](../ir/README.md)，补入目标文件后重新求解。调用方如何提交和复用提取结果见[独立提取与构图](../analysis.md#独立提取与构图)。

## 文件结构

Graph 通过 encloses 和声明位置保留词法嵌套，通过 contains 保留语义成员归属。
消费侧从节点和关系生成文件 outline，见 [从 Graph 读取文件结构](../backend/query.md#从-graph-读取文件结构)。

各适配器从 SDK 节点获取声明和名称位置，按词法嵌套建立所有权。

## 声明文档

`Capability.Documentation` 表示适配器支持普通声明文档提取；`Limitations` 同时声明语言规则。
文档复用已有解析过程，绑定到具体声明发生位置，不按裸名称关联，也不从普通文档推导 marker。

| 语言 | 提取范围与归属规则 |
|---|---|
| Go | AST 关联的声明、字段和接口方法前置文档注释；单项声明可继承组注释，多项组注释不分配给某个成员；不提取行尾注释 |
| Python | 类和函数体的首条普通字符串表达式，包括嵌套、decorator、async、括号和相邻字符串；排除 bytes、f-string、后续字符串与模块 docstring |
| JS / TS / TSX | 已提取声明紧邻的独立 JSDoc 块，支持 export、ambient 和单项变量声明包装；排除空行分隔、行尾及多项变量语句的共享注释 |
| 其他语言 | 尚未提供普通文档提取，Documentation 为 false |

源码原文及坐标契约见 [查询示例](../backend/query.md#读取声明文档)。空列表表示当前提取规则没有得到文档，
不能据此判断源码在所有文档约定下都没有说明。

## 共同证据规则

对同一个 `start()`，使用方可以问两个问题。哪条声明依赖 `start`，看 `calls` 的两端。
源码在何处使用这个名字、是否经过本地别名，看 `CallSite`、`binds_to` 和 `aliases`。
[源码导航](../backend/relations.md#源码使用与目标绑定)与直接依赖共享证据。作用域遮蔽会阻止错误的同名回退。

`Capability.References` 列出适配器支持的使用角色，`SourceItems` 描述模块项，`Relations` 描述关系。
Go、Python、JS / TS / TSX 共同登记 `calls`、`reads`、`writes`、`uses_type`、`captures`、`extends`。
实际能绑定的语法范围见各语言章节。`overrides` 等推导出的契约关系可以没有独立的使用位置。

| 语言 | 其他使用角色 | 模块项与修饰覆盖 |
|---|---|---|
| [Go](../../internal/frontend/golang/capability.go) | 无 | Import 保存显式别名及未解析路径，隐式本地名依赖已加载包名 |
| [Python](../../internal/frontend/python/capability.go) | `decorates` | Import 保留每项名称和别名，修饰应用连接已保留声明，隐式公开名称不生成 Export |
| [JS / TS / TSX](../../internal/frontend/ecmascript/capability.go) | `decorates`，TS / TSX 另有 `implements` | Import / Export 保留具名、default、namespace、通配、侧效应项及 typeOnly，支持嵌套具名 namespace 的显式导出 |

使用位置按[分析级别](../compiler/pipeline.md#分析目标与执行计划)和[发布范围](../admission.md#发布实体选择)保留。
`referenceKind` 表示使用角色，`occurs_in` 指向所属声明或 Document。
目标未知时可保留位置。识别为[外部依赖](../analysis.md#仓内目标与外部依赖)时，无需创建外部符号。

动态基类表达式保留角色与原文，不求值；未解析基类/接口的角色不依赖目标是否入图。
非字面量动态导入保存 dynamic 项和原文；默认导出表达式没有已保留声明时保存 Export 和诊断。
只含静态导入和带模块路径的转导出的文件直接由 SDK 解析，支持 `export type *`。
含声明与模块语句的文件也由同一个 SDK 解析。

imports 连接语言组织单元，具名导入及显式转导出还可连接最终声明。
模块绑定供引用、调用及显式类型关系共用；候选模块或目标的不确定性沿转导出链保留。
路径长度不会自动降低关系 confidence，业务传播策略由消费者定义。

`Facts.Calls` 中的 `Location` 覆盖完整调用表达式，`NameLocation` 只定位被调用的名称。
Go、TypeScript 与 TSX 的 `TypeArguments` 按书写顺序保留显式类型实参的源码范围。
这些范围供后续分析使用，不代表已经完成类型代入。
`Facts.Calls.Targets` 保存语法提出的名称、接收者类型、模块限定及依据，不表示运行时分派结果。
候选方法可以沿已绑定的 extends 查找；直接同名方法停止该分支，多个基类保留候选，重复祖先去重。
继承调用使用 constrained / inherited_method，并受导入与 extends 必要环节的精度上限约束；implements 不作为继承依据。
已知接收者或类型的调用采用 constrained；缺少接收者约束、仅按方法名提出的目标采用 speculative，
即使只有一个同名方法也不升级。具体分级由已有语义证据决定，不由 Basis 名称直接决定。
动态实现选择、运行时方法修改、未知回调及未建模闭包保留缺口。

候选解析消费已加载材料，遵守取消与预算；补料后重解析，失败批次不发布部分关系。

## 声明到图的覆盖契约

枚举值说明图能表达什么；语言能力声明说明适配器承诺什么；`analysis.GraphReport` 说明本次输入遇到了什么缺口。
测试 [static_structure_test.go](../../tests/semantics/static_structure_test.go) 同时检查类别、名称位置、签名与关系，
避免只验证存在同名节点。

| 输入结构 | 图中表达 | 覆盖边界 |
|---|---|---|
| Go `var A, B int` / 多名 const | 每个名称独立 Variable / Constant、declares、encloses；签名可共享同一源码范围 | 变量不成为其他同组变量的词法父级 |
| Go 函数、方法、类型、字段 | 具体节点、名称范围、声明头签名 | 保留显式语法；不代替 go/types |
| Python 函数、类、方法 | Function / Class / Method、词法结构、声明头签名 | 动态绑定仍按语言限制报告 |
| JS/TS 类字段、TS 接口属性与方法 | Field / Property / Method，词法和成员关系 | 未支持的计算名称、解构和签名形态记录 unsupported_declaration |
| TS/TSX 具名 namespace | Namespace、encloses、contains；内部绑定与显式导出访问 | 合并声明记录 unsupported_namespace_merge；点分声明、ambient module 保留缺口并隔离其子声明 |

普通函数的 `calls` 与对应 `CallSite` 的导航绑定共享词法依据。多个已保留绑定可提供 `constrained` 候选。
未知绑定遮蔽同名函数。未支持的容器不把子声明提升为文件顶层声明。
词法父级必须在同一文件严格包含子声明范围，因此每个已保留声明有唯一、无环的 encloses 路径。

已知缺口检测不等于全语言完备性：尚未建模的语法仍需由能力说明、语料对照和新增契约测试发现。

## 语言接入

[Adapter](../../internal/frontend/adapters/adapter.go) 负责选择编译器、组织输入、投影单文件与项目事实，并声明能力边界。
通过 `Adapter.Pipeline` 提供 [extension.Pipeline](../../internal/extension/pipeline.go)，安排本编译单元的 SDK 查询、绑定和 IR 写入。共用编译器的方言可以通过 `CompileAs` 合并路径，保留原始语言标记。
[Go](../../internal/frontend/golang)、[Python](../../internal/frontend/python) 和 [ECMAScript](../../internal/frontend/ecmascript) 分别提供语言规则。
[清单读取器](../../internal/frontend/project)提取项目元数据，Go 前端据此[组织模块](../../internal/frontend/golang/organization.go)。
Engine 通过 Frontend [准备组件](../../internal/frontend/components.go)和[查询导入候选](../../internal/frontend/imports.go)。
共用的语法提取在 [frontend/syntax](../../internal/frontend/syntax)，模块绑定在 [compiler/analysis/module](../../internal/compiler/analysis/module)。
[注册项](../../internal/frontend/registry.go)声明实际能力、限制和[参与的 Pass](../compiler/pipeline.md#语言如何选择-pass)，
不保存跨快照可变状态。适配器在[提取](#解析与提取)时借用语法树，分析时将结果写入本轮 [IR](../ir/README.md)。

语言识别、清单文件名和扩展名由 CodeGraph 注册表统一选择。语言能力变化时同步更新注册声明和契约测试，
分别验证语法识别、声明提取与引用绑定。

### 复用编译器库

优先让语言 SDK 完成其支持的编译工作。根据调用方提供的材料选择单文件或项目级查询，再把结果转换为通用 IR。
库的实现语言和它分析的源码语言彼此独立。语言专有的前端由适配器调用，通用算法可以在共享分析阶段复用。

以 Python 的作用域分析为例，编译器符号表可以区分局部名称、全局名称和闭包自由变量。
适配器还需要把这些分类关联到源码中的声明与使用位置。后续 Pass 才能读取具体的写入、到达定义和导入来源。
同一名称在函数内属于局部变量，仍不足以确定某次读取能到达哪一次赋值。

选择实现时，先核对库接受的输入和返回的事实。能直接复用当前语法树时，优先共享同一轮解析。
库需要独立 AST 时，对照固定语料验证位置映射、缺失依赖时能保留的事实，以及解析时间和内存开销。
适配器将结果转换为脱离库对象的事实，保留证据和未知项。跨文档查询只使用调用方提供的快照。
同一类事实由一个实现负责，避免两个解析器对同一位置给出互相冲突的绑定。

排查 SDK 缺口时，先用相同源码、脚本种类和配置直接调用 SDK。若 SDK 承诺提供的事实缺失，
将问题缩成独立复现，核对锁定版本和上游主线。上游已修复时升级并删除临时逻辑，仍可复现时优先向上游提交测试与修复。
必须临时补充时，记录版本、最小复现和删除条件。增删补充逻辑时同步更新[语言专题](#语言专题)。

例如 TypeScript 的 `item.save()`，先核对 checker 选中的成员声明能否按路径和源码位置映射到本轮 IR。
[ECMAScript 适配器](../../internal/frontend/ecmascript/receiver_evidence.go)核对导入约束、函数身份和声明位置。
若 SDK 只提供了接收者，仍缺成员声明，再用共享的成员查找规则。跨调用值流和仓库依赖由共享分析推导。

## 设计依据

- CPython 的 [symtable.c](https://github.com/python/cpython/blob/main/Python/symtable.c) 先收集名称事实，再分析各个代码块。
  [TypeScript Transformer Handbook](https://github.com/itsdouges/typescript-transformer-handbook#check-if-two-identifiers-refer-to-the-same-symbol)
  用同名标识符说明 Symbol 身份。CodeGraph 的单文件符号表保留绑定身份，跨文件解析沿绑定寻找目标。
