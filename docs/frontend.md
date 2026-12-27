# Frontend · 从 Document 提取 Facts

[前端](../internal/frontend)一次处理一份 Document，把语法树上的信息转换为可复用的 [Facts](../internal/ir/facts.go)。
以 [`item.save()`](compiler.md#追踪一次方法调用) 为例，前端记录 `item` 在哪里声明、接收者和方法名的范围、调用所属函数。
`save` 最终指向哪个跨文件声明，要等[语义分析](analysis.md)结合本轮材料才能确定。

[语言专题](languages.md#语言专题)按 SDK 说明哪些结果可以直接使用、哪些需要转换成共享身份、哪些要交给后续分析。
调试新 case 时，保留相同文档和配置，对照 SDK 输出与 `Facts`，再按[缺口定位步骤](compiler.md#如何扩展语义分析能力)检查后续阶段。

## 快照准备

提取的 Facts 只依赖一份文档。[快照准备](../internal/language/scope.go)在材料准入后执行一次，
按照注册表的 `CompileAs` 将方言归入同一编译单元。单元的路径按文件名排序，原文档保留自己的语言标识。
例如只有一个 `.js` 文件时，也会使用 ECMAScript 适配器，且无需创建 Go 包索引或 Python 模块索引。

1. 所有单元先执行 `Configure`。例如 [go.mod](../internal/language/adapters/golang/manifest.go) 声明覆盖调用方的冲突提示并保留诊断。O0 也需要这些信息来组织声明。
2. O1 和 O2 再按单元执行 `Prepare`。适配器可读取全部已接纳材料，为本单元的文件准备绑定环境。
   [Go](../internal/language/adapters/golang/scope.go) 遇到跨文件遮蔽时复制受影响的引用表，
   [Python](../internal/language/adapters/python/scope.go) 判断模块来源，
   [ECMAScript](../internal/language/adapters/ecmascript/scope.go) 根据项目配置解析导入。
3. [编译输入](../internal/pass/pass.go)携带本轮作用域及每个单元的路径、组织规则和分析步骤。
   参与预算计数、组织和绑定的文档来自同一次分组。快照环境随本轮编译释放。

## 解析与提取

[Builder 的材料准入](admission.md#材料准入)先决定哪些文件可以提供证据。[Extractor](../extractor.go)管理缓存和解析任务。

| 输入 | 行为 | 保留的信息 |
|---|---|---|
| 只需要文件身份的材料、Gitlink、Symlink | 跳过语法解析 | 路径、行起点、适用的链接信息 |
| 没有适配器的文件 | 保留 Document 并记录 `unsupported_language` | 位置与覆盖缺口 |
| 支持的文件 | [Extract](../internal/frontend/extract.go) 按[注册表](../internal/language/registry.go)选择适配器 | SDK 提供的声明、词法绑定、调用和引用 |
| 解析失败 | 返回错误，由构建方处理 | 可按发布策略保留 Document 和诊断 |

## 语法事实与语言规则

语言适配器负责从源文件到单文件 Facts 的整个过程。SDK 对象只存在于适配器内。
[局部编译（Partial Compilation）](compiler.md#局部编译)允许只有单文件或部分依赖。
跨文件查询只使用本轮接纳的材料，缺失的文件可通过补料加入下一轮绑定。

| 语言 | 单文件事实来源 | 跨文件处理 |
|---|---|---|
| Go | [go/parser](../internal/language/adapters/golang/extractor.go) 提供声明、注释、签名、引用和调用 | [go/types](compiler.md#go-成员选择) 在快照内按包检查选择器，适配器投影已定位的声明 |
| Python | [Gopy AST](../internal/language/adapters/python/extract.go) 提供声明、导入、表达式和部分控制流。同一棵树供符号表分析使用 | 模块绑定、相对导入和作用域分析 |
| TypeScript、TSX、JavaScript | [TypeScript Go SDK](../internal/language/adapters/ecmascript/extract.go) 提供声明、引用、调用和模块语法 | 三种语言共享模块链接和当前快照的[编译器接收者查询](compiler.md#编译器提供的接收者类型) |
| 项目清单 | [专用读取器](../internal/language/adapters/project)读取 go.mod、pyproject.toml、package.json、tsconfig.json | 项目身份和模块搜索规则 |

Python 适配器通过 Gopy 的 AST 节点身份关联符号表中的作用域。节点和编译器对象只在单文件提取期间有效。
[源码位置映射](../internal/language/adapters/python/positions.go)用词法单元的字节偏移定位逻辑行，
将 BOM、CRLF 和字符串续行映射回原始文档。函数和类的范围结束于最后一个代码 token，
排除尾部注释和下一条语句前的缩进。这样同一声明的范围可与 CPython AST 直接对照。

同步 SDK 调用在返回后检查预算，超时结果丢弃。见[解析取消与预算测试](../internal/frontend/extract_test.go)。
当前没有通用语法兜底。新增语言要提供显式适配器。混合输入见[回归测试](../multilanguage_test.go)。

## 单文件作用域分析

Python 与 TypeScript 适配器分别遍历各自的 AST，将作用域和绑定位置写入
[ScopeFacts](../internal/ir/scope.go)。[共享辅助函数](../internal/frontend/syntax)登记导入和引用，
每个适配器用自己的 `AnalyzeScopes` 生成符号表。

收集阶段记录绑定出现的位置，完整的符号表由分析阶段生成。[Python](../internal/language/adapters/python/scopes.go) 处理类体可见性、
推导式和 `global`、`nonlocal`，[ECMAScript](../internal/language/adapters/ecmascript/scopes.go) 确定
`var` 的归属。作用域分析只读取收集到的事实，无需再次遍历语法树。

作用域分析确定名称归属，例如函数体内的 `x` 是局部名称还是模块名称。[到达定义](analysis.md#到达定义)再判断哪些写入可能影响每次读取。
引用、调用和继承提取都要使用这张表，因此它随 `Facts.Lexical` 缓存。补料时可直接复用单文件结果。
跨文件的 `names` 结合本轮导入目标解析名称。Go 在 `callables` 中提前绑定函数以推导返回值，模块语言在 `calls` 中解析调用目标。
例如局部箭头函数可以遮蔽同名模块函数并成为调用目标。未能确定值的局部绑定仍阻止同名回退，
调用诊断为 `dynamic_call`。见[作用域回归测试](../tests/semantics/scope_analysis_test.go)。

`BindingSpace` 在词法作用域和模块导出表中区分类型和值。查找沿父级逐层进行，只有能提供所需含义的
绑定才会遮蔽外层名称。同一层的 `interface load` 和 `const load = fetch` 分别提供类型和值。
`arg: load` 读取接口，`load()` 和 `typeof load` 读取变量。后两者的导入限制不同，
类型查询可以查看仅通过类型导入可见的值，运行时调用需要可执行的值路径。

## 缓存与补料

同一份源码的单文件 Facts 可以在补料或切换分析级别时复用。跨文件目标、可达定义与类型候选属于本轮
[Semantic Graph](ir.md)，补入目标文件后重新求解。调用方如何提交和复用提取结果见[独立提取与构图](build.md#独立提取与构图)。

## 设计依据

- CPython 的 [symtable.c](https://github.com/python/cpython/blob/main/Python/symtable.c) 先收集名称事实，再分析各个代码块。
  [TypeScript Transformer Handbook](https://github.com/itsdouges/typescript-transformer-handbook#check-if-two-identifiers-refer-to-the-same-symbol)
  用同名标识符说明 Symbol 身份。CodeGraph 的单文件符号表保留绑定身份，跨文件解析沿绑定寻找目标。
