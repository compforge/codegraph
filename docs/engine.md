# Engine · 一次构建的生命周期

调用方提交同一快照的 Document 和 Component。根包负责串起各阶段，决定何时交付产物。
[Builder](../builder.go) 持有可以继续补充的材料，[Engine](../engine.go) 只处理一次获准参与构建的快照。
[Pipeline](compiler/pipeline.md) 决定这次编译运行哪些 Pass 及其先后顺序。

```text
Document → Frontend → ir.Facts
                          ↓
              Engine 准备快照和编译单元
                          ↓
             Compiler 运行共享 Pipeline
                │                 ↕ 本轮 Extension
                │            Frontend 的语言规则和 SDK
                ↓
            ir.Result → ir.View → Backend → Symbol → Document → Directory
```

## 在哪里停止

| 入口 | 本次完成的工作 | 下次还能做什么 |
|---|---|---|
| `Extract` | 取得单份文档的事实 | 复用提取结果，结合其他材料重新分析 |
| `WriteSemanticCheckpoint` | 完成语言扩展、调用操作数与依赖输入的准备 | `ResumeSemanticIR` 只运行检查点后的通用分析 |
| `Compile` | 完成语义分析并保留只读视图 | `SemanticIR.Publish` 可按不同发布策略生成图 |
| `Build` | 直接从本轮视图生成图和索引 | Builder 可补充材料，启动新一轮分析 |

[单文件提取](frontend/README.md)可以由 Builder 提前或并发执行。Engine 接手这些事实，调用
`frontend.Prepare` 配置本轮上下文和[扩展](extension/README.md)，再将 `extension.Input` 交给
`pipeline.Config.Begin`。`pipeline.Finish` 只需要工作图和预算。普通构建直接借用结果，
需要跨进程或反复发布时才保留[独立视图](ir/README.md#跨进程复用)。

## 输出和失败

当前只提供[图后端](backend/README.md)。图后端先选择实体，再生成关系与证据。
文件和目录依赖由同一份语义结果聚合。选用 O1 或 O2 会改变分析工作量，发布策略只改变可见结果。
若缺少必要材料，补入文档后要重做快照分析。只调整显示范围时可以复用已编译的 IR。

取消、超出预算或扩展返回错误时终止本轮，Builder 保留前一次成功发布的图。
单个位置证据不足时按[报告契约](build.md#分析备注)记录局部缺口，其他位置继续分析。
[生命周期测试](../semantic_checkpoint_test.go)检查 O0、恢复和重复发布不会调用成员查询。
