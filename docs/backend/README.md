# Backend · 从语义事实生成图

[图后端](../../internal/backend)通过 `ir.EmitIndex` 读取本轮[语义索引](../ir/README.md#共享索引)，生成带源码证据的节点、关系和诊断。
[语义分析](../compiler/analysis.md#依赖发现与细化)已经确定直接依赖和导航记录。同一份分析结果可以按不同发布策略重复投影。

| 专题 | 核心问题 |
|---|---|
| [图 ID](../resource.md#结构化身份与图-id) | 声明、使用位置和关系的身份由哪些字段决定 |
| [三层图](graph.md) | Symbol 依赖如何聚合到 Document 和 Directory |
| [Kind](kinds.md) · [关系与证据](relations.md) | 节点和关系如何分类，如何保留每次使用的依据 |
| [命名空间](namespaces.md) | package、module 和路径如何组织 |
| [查询](query.md) | 如何从图回查声明、依赖和源码位置 |

## 图生成与准入

[构建协调器](../../internal/engine/compilation.go)在 [Pipeline](../compiler/pipeline.md#编译顺序) 完成后，把同一个只读视图交给两个步骤。

1. [Selection](../../internal/backend/selection) 按准入策略选择实体，保留所需的跨文件依赖端点，并确定初始化依赖的发布来源。
2. [Emission](../../internal/backend/emission) 根据入选实体和依赖归属生成公共 ID、节点、关系与证据。

`O0` 的视图只有声明分析结果，仍执行这两个步骤。`O1` 和 `O2` 还提供使用位置及其绑定证据。

## 按源码位置查询

内部查询 [inspect.At](../../internal/backend/inspect) 读取含有使用记录和诊断的完整 `ir.View`，无需生成公共图。
传入文档路径和从零开始的 UTF-8 字节偏移，返回范围 `[Start, End)` 覆盖该位置的所有 `Use`。
例如在 `fn(Work())` 的 `W` 上，若分析记录了两个调用，结果先列出 `Work()`，再列出外层调用。
更短的范围排在前面，等长时保留分析顺序。

每个结果保留原始语义归属、解析状态和候选证据。导入别名的 `Direct` 可以指向导入项，
而 `Bindings` 指向实际声明。`Finding` 只包含该次使用产生的诊断，即使多个使用位置重叠也各自独立。
例如在 `class Child extends Parent` 的 `Parent` 上可以查询显式继承子句。若它是导入的别名，
可同时看到本地导入项和跨文件的基类声明。由方法签名推导出的实现关系没有对应子句。

查询仅覆盖本轮记录的使用位置。O0 没有使用记录，O1 中未发布为导航节点的使用仍可查询。

## 依赖与导航

一处使用已经确定目标、尚未细化角色时，图中可见 `uses`。角色明确后，图中可见相应的具体关系。
无目标的位置仍可按分析级别和准入策略保留导航节点与诊断。

例如 `run` 读取同文件的全局变量 `limit`，又调用另一个文件里的 `send`。

```text
                           O1                  O2
run → limit                uses                reads
run → send                 calls               calls
```

两次构建都能[按依赖查询](query.md#按依赖查询)这两个目标。具体的角色一旦明确，就无需额外发布一条 `uses`。
关系种类参与公共 ID 的计算，跨级别对照时用源码位置和端点识别同一处使用。
`analysis.Level` 决定推导哪些事实，`Role` 区分使用方式，`Confidence` 则描述每份证据的强度。三者相互独立。

这一设计借鉴了 Clang 索引中可组合的 [SymbolRole](https://github.com/llvm/llvm-project/blob/44a61626ed05a85ef2aecd336a8144af2ace9335/clang/include/clang/Index/IndexSymbol.h#L105-L111)
和 LLVM [LazyCallGraph](https://github.com/llvm/llvm-project/blob/44a61626ed05a85ef2aecd336a8144af2ace9335/llvm/include/llvm/Analysis/LazyCallGraph.h#L117-L123)
中调用蕴含引用的关系。CodeGraph 把这个查询原则扩展到读写、类型、资源及契约依赖。

## Selection

[`Select`](../../internal/backend/selection/selection.go) 读取 IR 提供的局部性、可调用性和初始化所属声明，返回入选的 Ref 和依赖的有效来源。
例如 [`run`](../compiler/README.md#追踪一次方法调用) 中的两次调用有不同的源码归属。

| 源码 | 分析阶段的来源 | `AnalysisAdmission()` 下的公共依赖 |
|---|---|---|
| `const item = await Factory.open()` | 初始化声明 `run.item` | `run → Factory.open` |
| `item.save()` | 函数 `run` | `run → Session.save` |

`item` 参与了类型推导。省略它的节点后，初始化调用保留原位置和目标，来源归到 `run`。
闭包捕获的绑定要保留独立身份。跨文件依赖的端点和路径保留条件见[发布实体选择](../admission.md#发布实体选择)。
`SelectionSteps` 限制选择和传播工作，报告分别记录核心实体、补入的 bridge 和上下文实体。

## Emission

[`Emit`](../../internal/backend/emission/emission.go) 为入选实体分配公共 ID，再将两端可见的关系连起来。
直接依赖与[源码使用位置](../../internal/backend/emission/references.go)共用绑定证据。导航节点的身份取决于源码位置及角色，
补入新的候选目标不会为原位置重新分配身份。若使用处直接引用导入项，`binds_to` 可以指向本地导入项，
声明间依赖仍指向解析得到的目标。
修饰器的内部绑定 `ir.DecoratorBinding` 只提供导航证据。公开的 `decorates` 从 `DecoratorUse` 指向被修饰声明，
`binds_to` 则指向修饰器定义或导入项。见[关系与证据](relations.md#源码使用与目标绑定)。

[诊断转换](../../internal/backend/emission/diagnostics.go)保留位置与原因，内部使用形式映射到公共关系种类。
[物理归属](../../internal/backend/emission/directory.go)和[符号链接](../../internal/backend/emission/symlink.go)共享 IR 中的目录身份。解析失败的路径仅参与发布。
公共节点、关系与证据分别受[发布预算](../analysis.md#构建预算)限制。失败时整批结果丢弃。

## 索引与发布

[Graph](../../internal/backend/graph/graph.go) 接管 Emission 生成的节点、关系和物理归属表，直接在这些表上[建立三层索引](../../internal/backend/graph/levels.go)。
索引构建成功后，Engine 才能发布新图。取消或失败时，调用方已经取得的图仍可继续查询。

[原生查询](../../internal/backend/graph/projections.go)读取发布索引，聚合边通过原始关系 ID 保留证据。
[Namespace 索引](../../internal/backend/graph/namespace_index.go)与 [Cypher 索引](../../internal/backend/graph/reader.go)分别在首次使用时创建。
Backend 用 `cypher.GraphReader` 将 Semantic Graph 的公开投影提供给 GoGraph。
[查询执行](../../internal/graphstore)负责预算和结果转换，GoGraph 负责计划和算子。
原生查询与 Cypher 共用发布数据，Compiler 释放工作集后仍然可用。

回到 [`item.save()`](../compiler/README.md#追踪一次方法调用)。可以沿 `run → Session.save` 查声明依赖，
沿 `app.ts → model.ts` 查文件依赖，也可以在发布了 `CallSite` 时查询源码位置。
这三种查询的共同依据是同一处调用的绑定结果。聚合保留原始关系 ID，便于[回查](query.md#回查聚合证据)。

[发布策略](../admission.md#跨文件依赖保留)定义局部初始化依赖的来源和保留跨文件依赖所需的端点。
[三层图一致性检查](../verifier/corpus.md#跨文件依赖保留率)分别验证分析深度和发布范围变化对依赖的影响。

图算法和 Cypher 使用 [GoGraph 的 release 分支](https://github.com/qiankunli/GoGraph/tree/release)。
升级时同步[根模块](../../go.mod)和 [Verifier 模块](../../tests/verifier/go.mod)的依赖版本。
下游不会继承主模块的 `replace`，两个模块都应在没有 GoGraph 替换规则的条件下使用同一版本，见[版本契约测试](../../internal/gograph_test.go)。
