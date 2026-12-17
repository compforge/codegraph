# 使用指南

第一次构图可运行 [README 的示例](../README.zh-CN.md#快速开始)。先确定消费方需要哪些事实，再选能提供这些事实的最低[分析级别](build.md#选择分析目标)。
分析级别决定构图时推导多少语义，查询图层决定结果以符号、文件还是目录为单位。

## 从改动文件查找候选测试

如果上游只要列举测试文件，可直接用项目的测试发现规则。若要找出**哪些测试可能受这次改动影响**，
可以从 `O1` 开始。在同一快照中提供实现、测试及中间依赖文件，沿 Document Graph 的 `depends_on` 入边反查。
下面以两跳为例，`isTestFile` 由调用方提供。

```go
g, _, err := codegraph.Build(ctx, snapshot, documents, codegraph.Options{Level: codegraph.O1})
if err != nil { return err }
rows, err := g.Query(ctx, `
    MATCH (dependent:Document)-[:depends_on*1..2]->(:Document {path:$path})
    RETURN DISTINCT dependent.path AS path ORDER BY path`, map[string]any{"path": "math.ts"})
if err != nil { return err }
for _, row := range rows {
    path := row["path"].(string)
    if isTestFile(path) {
        fmt.Println(path)
    }
}
```

例如 `add.test.ts → helper.ts → math.ts`。先反查再筛选，才能经过普通源码文件 `helper.ts` 找到测试。
[回归用例](../analysis_level_test.go)覆盖了测试只通过副作用导入依赖辅助文件的情况。

调用方根据项目选择跳数和测试发现规则。文件路径只证明静态依赖，无法保证覆盖所有运行时行为。
需要检查同一文件内的符号使用点时再选 `O2`。缺少测试文件或中间依赖时应先补充材料。

## 阅读入口

| 想解决的问题 | 阅读入口 |
|---|---|
| 三层图各自有哪些节点、关系和证据 | [Graph](graph.md) |
| 从几个种子文件出发，补入中间文件或直接上下游 | [局部构图](build.md#按种子-document-构建局部图) |
| 复用提取结果、分批补料或解释构建报告 | [构建与发布](build.md) |
| 用 Cypher 选择层次、关系和跳数，回查聚合证据 | [查询三层图](query.md#查询三层图) |
| 导航到声明、调用位置、使用位置和文档 | [源码查询](query.md#从-graph-读取文件结构) |
| 编写只读 Cypher 查询 | [查询关系与证据](query.md#查询关系与证据) |
| 检查分析范围、材料过滤和各阶段预算 | [准入](admission.md) · [材料契约](document.md) |
| 了解源码如何编译成语义图、如何扩展语言 Pass | [语义编译](compiler.md) |
| 确认某种语言支持哪些关系 | [语言能力](languages.md) · [绑定证据](relations.md) |
