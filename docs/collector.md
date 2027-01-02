# Collector · 语义数据的回收

[Scheduler](scheduler.md) 判断下一批需要读哪些文档。[Collector](../internal/collector) 判断当前求解结果中哪些数据还有读者。
两个判断都依赖 Semantic Graph。各 Pass 仍在最后一次使用后主动 [Release](resource.md#计算与释放契约) 自己的临时数据。

## 文档求解完成时

Compiler 的[到达定义 Pass](../internal/compiler/analysis/flow/reaching.go) 每完成一份文档，就把结果、函数摘要和仍需使用的守卫 CFG 写入 Semantic Graph，
然后调用 `CollectDocument`。Collector 只检查这个路径。图中已有该文档的到达定义记录，即使结果为空，也说明结构化控制流已完成本轮求解任务。
Collector 只放开工作图中的 `StructuredFlow`。缓存和其他批次仍可读取原始输入。

例如 TypeScript 在绑定阶段提前求解 `factory.ts`，稍后分析 `app.ts` 的接收者时仍要确认工厂返回的表达式。
Frontend 将[返回位置](frontend/typescript.md#编译器提供的接收者类型)留在文档上，这次查询可以直接读取。
如果下一份文档求解失败，重试时直接复用前一份的结果，失败文档仍有完整输入。
[回归用例](../internal/compiler/analysis/flow/reaching_test.go)覆盖部分完成后的重试。

## 直接发布前

[Engine](engine.md#按批次执行分析) 在每次直接发布前同步执行一次回收。Compiler 已完成验证和统计，
Scheduler 也已读完本轮的模块和调用缺口。此时可以放开 `Uses`、原始绑定和声明分组索引，
保留诊断、节点、边、声明归属和源码位置供 Backend 使用。

只有本次发布独占的求解结果允许这样处理。只为调度而求解时，读完缺口就能丢弃整个结果。
`Compile`、检查点和可重复发布的 `SemanticIR` 仍需支持后续查询或更换策略，保留完整数据。
回收中取消请求时，Engine 丢弃本轮候选，上一批已发布的图保持可读。

## 哪些语法记录还有读者

Compiler 按分析级别生成导航位置（`Occurrence`）。Collector 再按本次发布允许的节点种类，逐文档找到仍会被读取的语法表。

- 即使 `save()` 暂无目标边，只要保留调用位置，仍要能读到它的名字和源码范围。
- 类型引用和继承都可以发布为 `TypeUse`。前者读取引用表，后者读取继承表，由原始语法形式决定。
- 没有读者的表可以整体放开。仍有读者时，保留到最后一个被引用的原始序号，减少 `EmitIndex` 的复制量。
  截短切片不会释放底层数组。源码缓存和下一批可能共享这些数组，因此不清空、不重排其中的记录。

## Level 与后续读者

Level 和 Gap 反映当前证据是否满足分析目标。一个文档达到 O1 后，下一批新增的声明仍可能改变它的调用效果。
当前每批会重新求解已接纳的文档，[到达定义缓存](resource.md#跨批次复用到达定义)仍有读者。
请求内继续复用，最后一批由 Engine 移交给 Compiler。Collector 不根据 Level 单独淘汰它。

[回归用例](../internal/collector/collector_test.go)覆盖导航位置和原始序号。[分阶段采样](verifier/resources.md)可以分别观察回收和构建发布索引后的存活堆。
