# 使用指南

第一次构图可运行 [README 的示例](../README.zh-CN.md#快速开始)。先确定要回答的问题和图层，再按[该层的节点和关系类型](query.md#查询三层图)编写只读 Cypher。
例如要查哪些文件直接依赖指定文件，选择 Document 层的 `depends_on` 入边。

```go
g, _, err := codegraph.Build(ctx, snapshot, documents, codegraph.Options{})
if err != nil { return err }
rows, err := g.Query(ctx, `
    MATCH (dependent:Document)-[:depends_on]->(:Document {path:$path})
    RETURN dependent.path AS path`, map[string]any{"path": "store.go"})
if err != nil { return err }
for _, row := range rows {
    fmt.Println(row["path"])
}
```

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
