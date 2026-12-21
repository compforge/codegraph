# Frontend · 从 Document 提取 Facts

[前端](../internal/frontend)一次处理一份 Document，把语法树上的信息转换为可复用的 [Facts](../internal/ir/facts.go)。
以 [`item.save()`](compiler.md#追踪一次方法调用) 为例，前端记录 `item` 在哪里声明、接收者和方法名的范围、调用所属函数。
`save` 最终指向哪个跨文件声明，要等[语义分析](analysis.md)结合本轮材料才能确定。

## 解析与提取

[Builder 的材料准入](admission.md#材料准入)先决定哪些文件可以提供证据。[Extractor](../extractor.go)管理缓存和解析任务。

| 输入 | 行为 | 保留的信息 |
|---|---|---|
| 只需要文件身份的材料、Gitlink、Symlink | 跳过语法解析 | 路径、行起点、适用的链接信息 |
| 没有注册 grammar 的文件 | 保留 Document 并记录 `unsupported_language` | 位置与覆盖缺口 |
| 有 grammar 的文件 | 调用 [Extract](../internal/frontend/extract.go)，按注册项选择适配器 | 声明、词法绑定、调用、引用等可用事实 |
| 语法树不完整 | 拒绝该树，由构建方处理解析失败 | 可按发布策略保留 Document 和诊断 |

[语言注册表](../internal/language/registry.go)根据 gotreesitter 识别的语言选择前端。
每个前端直接接收源码、文件路径、行起点和解析预算，自行选用语言 SDK 或[共享解析器](../internal/language/adapters/tree.go)。
单文件缓存只保留脱离解析器的 Facts。项目级证据在本轮 Pipeline 中计算，遵循[局部编译（Partial Compilation）](compiler.md#局部编译)的输入边界。

| 语言 | 单文件事实来源 | 跨文件处理 |
|---|---|---|
| Go | [go/parser](../internal/language/adapters/golang/extractor.go) 解析一次。声明、注释、签名、引用和调用共用这棵 AST | 按本轮包、导入和方法集绑定，未运行完整的 go/types 包检查 |
| Python | [gopy](../internal/language/adapters/python/compiler.go) 分析函数和 lambda 的符号表。共享解析器提供位置、注释与控制流。没有匹配的编译器作用域时沿用词法规则 | 共享模块绑定和数据流分析 |
| JavaScript | TypeScript Go SDK 提取模块语法，含其他语法的文件再由共享解析器提供声明和表达式 | 共享模块链接和调用绑定 |
| TypeScript、TSX | SDK 提取模块语法、接口符号身份、`tsconfig.json` 和标准库事实。共享解析器补充声明、表达式、调用与控制流 | 在引用绑定前合并同一快照中的 TS 和 TSX，向[编译器](compiler.md#编译器提供的接收者类型)查询待定的接收者 |
| 其他已注册语言 | 共享解析器和适配器提供的规则 | 只执行该语言注册的 Pass |

共享解析器通过 `LangEntry.ParseStrict` 执行解析超时。同步 SDK 解析在返回后检查超时，超时结果会被丢弃。
同一文件的多次解析共用一份预算。后续事实提取继续受调用方的 context 控制。
见[解析取消与预算测试](../internal/frontend/extract_test.go)。

## 语法事实与语言规则

[共享语法提取](../internal/frontend/syntax)使用 Canopy `pkg/facts` 和 gotreesitter 提供的结构信息。
[语言适配器](languages.md#语言接入)根据语言规则补充作用域和源码位置。

- Canopy 的 FactProgram 提供声明、结构化签名与调用参数。JS/TS 的构造调用来自 `FactConstructorCalls`，后续分析结合词法作用域、导入项和接收者线索绑定目标。
- `grammars.HeaderRange` 提供声明头的字节范围。CodeGraph 将范围关联到声明，供 Node.Signature 与 SignatureLocation 使用。Go 直接由 AST 得到签名范围，同一个 `var a, b int` 产生两个声明。
- 通过 FactProgram 补充规则登记局部声明和 namespace 内的绑定。通用 outline 使用上游 Outliner，命名节点遍历复用上游 Walk。
- [JS/TS 模块投影](../internal/language/adapters/ecmascript/syntax.go)从 TypeScript AST 读取模块项。只含静态导入和带模块路径的转导出时直接返回单文件事实。TSX 的泛型箭头函数可能与 JSX 歧义，TSX 解析失败后可在剩余预算内尝试 TS 模式，仅接受无语法错误的结果。
- Python 适配器请求 Canopy 的 `FactImports`，配合 `grammars.ImportItems` 定位别名。Python 和 JS/TS 共享模块绑定、转导出及候选汇总算法。继承表达式及范围来自 `FactHeritage`。
- Python、TS 和 TSX 按求值顺序提取 [StructuredFlow](ir.md#分支与路径条件)。语言适配器记录条件、循环更新、跳转、异常处理区域和选择分支的贯穿规则，基本块由后续的 `control flow` Pass 创建。
- 文档、marker 与声明的归属由语言适配器确定。Go 入口识别复用已有语法树，Go 类型传播所需的证据由 Extension 携带。

## 单文件作用域分析

在 Python 表达式 `[run() for run in run()]` 中，最右侧调用读取外层的 `run`，左侧调用读取循环变量。
同一段语法内的名称可以有不同的求值环境，绑定也可能由后面的语句决定。
Python 和 JS/TS 共用[单文件前端](../internal/frontend/syntax/module.go)的两个 Pass。

| Pass | 输入 | 产物 |
|---|---|---|
| `CollectScopes` | 语法树、声明、签名、导入项 | [ScopeFacts](../internal/ir/scope.go) 记录作用域范围、语法嵌套、绑定位置和语言指令 |
| `AnalyzeScopes` | 当前文件的完整 ScopeFacts | [SymbolTable](../internal/ir/scope.go) 按名称和所属作用域索引绑定，确定查找父级和重定向 |

收集阶段记录绑定出现的位置，完整的符号表由分析阶段生成。[Python](../internal/language/adapters/python/scopes.go) 处理类体可见性、
推导式和 `global`、`nonlocal`，[ECMAScript](../internal/language/adapters/ecmascript/scopes.go) 确定
`var` 的归属。作用域分析只读取收集到的事实，无需再次遍历语法树。

作用域分析确定名称归属，例如函数体内的 `x` 是局部名称还是模块名称。[到达定义](analysis.md#到达定义)再判断哪些写入可能影响每次读取。
引用、调用和继承提取都要使用这张表，因此它随 `Facts.Lexical` 缓存。补料时可直接复用单文件结果。
跨文件的 `names` 结合本轮导入目标解析名称，`callables` 再判断该绑定可能持有哪些函数。
例如局部箭头函数可以遮蔽同名模块函数并成为调用目标。未能确定值的局部绑定仍阻止同名回退，
调用诊断为 `dynamic_call`。见[作用域回归测试](../tests/semantics/scope_analysis_test.go)。

`BindingSpace` 在词法作用域和模块导出表中区分类型和值。查找沿父级逐层进行，只有能提供所需含义的
绑定才会遮蔽外层名称。同一层的 `interface load` 和 `const load = fetch` 分别提供类型和值。
`arg: load` 读取接口，`load()` 和 `typeof load` 读取变量。后两者的导入限制不同，
类型查询可以查看仅通过类型导入可见的值，运行时调用需要可执行的值路径。

## 缓存与补料

[语法程序](../internal/frontend/syntax/programs.go)按 grammar 实例、规则和提取配置复用只读的 FactProgram 与 Outliner。
程序可以跨文件复用，每次提取单独持有源码和结果缓冲。

同一份源码的单文件 Facts 可以在补料或切换分析级别时复用。跨文件目标、可达定义与类型候选属于本轮
[Semantic Graph](ir.md)，补入目标文件后重新求解。调用方如何提交和复用提取结果见[独立提取与构图](build.md#独立提取与构图)。

## 设计依据

- CPython 的 [symtable.c](https://github.com/python/cpython/blob/main/Python/symtable.c) 先收集名称事实，再分析各个代码块。
  [TypeScript Transformer Handbook](https://github.com/itsdouges/typescript-transformer-handbook#check-if-two-identifiers-refer-to-the-same-symbol)
  用同名标识符说明 Symbol 身份。CodeGraph 的单文件符号表保留绑定身份，跨文件解析沿绑定寻找目标。
