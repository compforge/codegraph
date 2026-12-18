# Backend · 从语义事实生成图

[后端](../internal/backend)读取本轮 [Semantic Graph](ir.md)，生成带源码证据的节点、关系和诊断。
名称解析、接收者推导和分派候选由[语义分析](analysis.md)提供。后端不再查找同名声明。

## 图生成与准入

[Pipeline](pass.md#编译顺序) 调度 Lowering，随后由[构建协调器](../compilation.go)依次执行 Selection 和 Emission。

1. [Lowering](../internal/backend/lowering) 将绑定及角色转换为直接依赖和导航记录。这个阶段仍写入本轮 IR，与分析共用关系和证据预算。`O0` 跳过这一步。
2. [Selection](../internal/backend/selection) 根据准入策略选择实体，确定需要保留的跨文件依赖端点，并记录初始化依赖应归属的调用者。
3. [Emission](../internal/backend/emission) 使用选中的实体和依赖归属生成公共 ID、节点、关系与证据。Selection 和 Emission 都只读语义索引。

## Lowering

[Graph Lowering](../internal/backend/lowering/dependencies.go) 把每个已知角色投影为具体关系。已有目标、角色尚未细化时才发布 `uses`。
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

## Selection

[`Select`](../internal/backend/selection/selection.go) 在语义索引上选择实体，返回入选的 Ref 和依赖的有效来源。
这一步会使用未发布的局部绑定。例如 [`run`](compiler.md#追踪一次方法调用) 中的两次调用有不同的源码归属。

| 源码 | 分析阶段的来源 | `AnalysisAdmission()` 下的公共依赖 |
|---|---|---|
| `const item = await Factory.open()` | 初始化声明 `run.item` | `run → Factory.open` |
| `item.save()` | 函数 `run` | `run → Session.save` |

`item` 参与了类型推导。省略它的节点后，初始化调用保留原位置和目标，来源归到 `run`。
闭包捕获的绑定要保留独立身份。跨文件依赖的端点和路径保留条件见[发布实体选择](admission.md#发布实体选择)。
`SelectionSteps` 限制选择和传播工作，报告分别记录核心实体、补入的 bridge 和上下文实体。

## Emission

[`Emit`](../internal/backend/emission/emission.go) 为入选实体分配公共 ID，再将两端可见的关系连起来。
直接依赖与[源码使用位置](../internal/backend/emission/references.go)共用绑定证据。导航节点的身份取决于源码位置及角色，
补入新的候选目标不会为原位置重新分配身份。若使用处直接引用导入项，`binds_to` 可以指向本地导入项，
声明间依赖仍指向解析得到的目标。见[关系与证据](relations.md)。

[诊断转换](../internal/backend/emission/diagnostics.go)保留位置与原因，内部使用形式映射到公共关系种类。
[目录](../internal/backend/emission/directory.go)和[符号链接](../internal/backend/emission/symlink.go)依据已提供的材料生成。
公共节点、关系与证据分别受[发布预算](build.md#构建预算)限制。失败时整批结果丢弃。

## 索引与发布

[构建协调器](../compilation.go)取得公共值后[建立三层索引](../levels.go)，成功后由 Builder 一次发布。
[Graph Store](../internal/graphstore) 为只读查询提供存储与执行能力。后端无需了解查询引擎。

回到 [`item.save()`](compiler.md#追踪一次方法调用)。可以沿 `run → Session.save` 查声明依赖，
沿 `app.ts → model.ts` 查文件依赖，也可以在发布了 `CallSite` 时查询源码位置。
这三种查询的共同依据是同一处调用的绑定结果。聚合保留原始关系 ID，便于[回查](query.md#回查聚合证据)。

[发布策略](admission.md#跨文件依赖保留)定义局部初始化依赖的来源和保留跨文件依赖所需的端点。
[三层图一致性检查](corpus.md#跨文件依赖保留率)分别验证分析深度和发布范围变化对依赖的影响。
