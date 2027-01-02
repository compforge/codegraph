# 构图资源测量

[测量工具](../../tests/verifier/cmd/resources)只读取标准输入中逐行列出的文件。路径相对于 `RESOURCE_ROOT`，默认是 CodeGraph 仓库根目录。
固定文档内容、顺序、Go 版本、`GOMAXPROCS` 和 GC 配置，比较同一批输入的多个样本。

```sh
git ls-files 'internal/ir/*.go' > /tmp/ir-files.txt
GOMAXPROCS=4 make measure-resources < /tmp/ir-files.txt
GOMAXPROCS=4 make measure-resources RESOURCE_MODE=stream LEVEL=O2 < /tmp/ir-files.txt
GOMAXPROCS=4 make measure-resources RESOURCE_MODE=compare RESOURCE_ROOT=/path/to/project < files.txt
```

默认依次运行 O0、O1、O2。可以用 `LEVEL` 指定一个级别。`RESOURCE_MODE` 选择测量路径。

| 模式 | 分析入口 | 每个级别的输出 |
|---|---|---|
| `direct`（默认） | `Analyze` 一次接收全部文档 | 一行 JSON |
| `stream` | `Session.Stream` 以 `analysis.All` 按默认调度策略分批发布 | 一行 JSON，含 `batches` |
| `compare` | 依次运行上述两条路径 | 同级别的最终图摘要一致后，依次输出两行 JSON |

每行合并两个独立进程的结果。两者都先把清单中的文档读入内存。分批模式用这些文档创建 Session，按调度请求提供内容。
运行期间请保持文件内容不变。接收文档数、源码字节数、节点数、关系数、批次数或各批累计文档数不一致时停止。

采样进程在最后一个采样点之后计算 `graph_sha256`，覆盖五份公开导出、文档清单、诊断和分析备注。
构建耗时、调度过程和求解工作量不参与摘要。比较只在同一分析级别内进行。

## 资源指标

| 字段 | 采样方式 | 适合回答的问题 |
|---|---|---|
| `build_ns` | 普通进程计 `Analyze` 或 `Stream` 调用时间，不含预读、创建和释放 Session | 同一输入构图需要多久 |
| `peak_rss_bytes` | 普通进程在构图返回后读取进程 RSS 高水位，包含进程启动和读文件。macOS 和 Linux 支持，无法读取时省略 | 构建时进程达到多大的驻留内存 |
| `allocated_bytes` | 采样进程从 `input` 到 `graph` 的累计分配，含采样开销 | 整个分析过程产生了多少分配 |
| `stages[].heap_bytes` | 采样进程在阶段边界主动 GC 后读取整个 Go 堆的 `HeapAlloc` | 到下一阶段时仍有什么量级的数据存活 |
| `stages[].allocated_bytes` | 相邻采样点的 `TotalAlloc` 之差，首次输入采样为零 | 哪一段分配量大，即使临时对象已被回收 |
| `export_heap_delta_bytes` | 同时持有 Graph 和五份导出结果时相对 `graph` 的堆增量 | 全量读取额外保留多少内存 |

`input` 持有文档，`extraction` 已完成提取。Compiler 沿用 Pipeline 的阶段名，在阶段清理结束后采样。
`preparation complete` 已释放准备阶段的临时数据。直接发布时，`collection` 在 [Collector](../collector.md) 完成后、构建发布索引之前采样。
`emit index` 在 Selection 之前，`emission` 在释放选择工作表之后。
`graph` 在分析返回并释放 Session（如有）后保活最终图，`export` 同时保活节点、关系、符号 ID、文档依赖和目录依赖的导出副本。
小样本的堆差值可能受运行时噪声影响。阶段差值包含整个区间的变化，不能直接归因于一个对象。
主动 GC 会改变耗时和进程峰值，所以这些指标取自普通进程。阶段采样可能漏掉阶段内部的短时峰值。

## 分批发布

`batches` 按回调顺序记录每次发布。第一条的 `elapsed_ns` 是首份结果的等待时间。
`documents`、`elapsed_ns` 和 `allocated_bytes` 分别是累计文档数、从调用开始经过的时间和从 `input` 开始的累计分配。
相邻两条相减可得到单批成本。`heap_bytes` 是回调时 GC 后的存活堆。工具只记录数值，回调结束后不持有历史图。

按 `stages[].batch`（从 1 开始）查看每批的编译和发布阶段。对照以下采样点判断数据的生命周期。

- `emission` 时新图正在生成，Engine 还持有上次成功发布的图，以便失败时返回。
- `published` 时新图已经提交。中间批保留累计文档，末批在编译时已[移交文档表](../resource.md#文档顺序与资源开销)。
- `session` 时 `Stream` 已返回。Session 仍持有文档来源和快照身份。测量使用新建会话，`All` 默认不会把新提取的 Facts 放进会话缓存。
- `graph` 时 Session 已释放。与 `session` 的差值反映释放整个会话后减少的存活堆，包含输入来源等开销。

工具以输入总量设置文档数和源码字节预算，图上限为 100 万节点、400 万关系、400 万证据。
其余沿用默认选项。它不扫描仓库、不推断 Component。材料被排除、提取失败或超过预算都会报错。
