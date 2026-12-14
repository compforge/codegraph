# 使用指南

第一次构图可运行 [README 的示例](../README.zh-CN.md#快速开始)。下例查询同一快照的三层直接关系。
`documents` 来自调用方，可以只包含仓库中的部分文件。

```go
g, report, err := codegraph.Build(ctx, snapshot, documents, codegraph.Options{})
if err != nil { return err }
opts := codegraph.ProjectionOptions{}
symbols, err := g.SymbolGraph(ctx, opts)
if err != nil { return err }
files, err := g.DocumentGraph(ctx, opts)
if err != nil { return err }
dirs, err := g.DirectoryGraph(ctx, opts)
if err != nil { return err }
fmt.Println(report.Documents, len(symbols.Edges), len(files.Edges), len(dirs.Edges))
```

| 想解决的问题 | 阅读入口 |
|---|---|
| 三层图各自有哪些节点、关系和证据 | [Graph](graph.md) |
| 从几个种子文件出发，补入中间文件或直接上下游 | [局部构图](build.md#按种子-document-构建局部图) |
| 复用提取结果、分批补料或解释构建报告 | [构建与发布](build.md) |
| 只查指定端点、限制关系类型和跳数 | [查询三层图](query.md#查询三层图) |
| 导航到声明、调用位置、使用位置和文档 | [源码查询](query.md#从-graph-读取文件结构) |
| 编写只读 Cypher 查询 | [查询关系与证据](query.md#查询关系与证据) |
| 检查分析范围、材料过滤和各阶段预算 | [准入](admission.md) · [材料契约](document.md) |
| 确认某种语言支持哪些关系 | [语言能力](languages.md) · [绑定证据](relations.md) |
