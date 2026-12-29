# 构图资源测量

[测量工具](../../tests/verifier/cmd/resources)只读取标准输入中逐行列出的文件。路径相对于 `RESOURCE_ROOT`，默认是 CodeGraph 仓库根目录。
固定文档内容、顺序、Go 版本、`GOMAXPROCS` 和 GC 配置，比较同一批输入的多个样本。

```sh
git ls-files 'internal/ir/*.go' > /tmp/ir-files.txt
GOMAXPROCS=4 make measure-resources < /tmp/ir-files.txt
GOMAXPROCS=4 make measure-resources RESOURCE_ROOT=/path/to/project LEVEL=O1 < files.txt
```

默认依次运行 O0、O1、O2，每个级别输出一行 JSON。每行合并两个独立进程的结果。
两个进程使用同一份路径清单，运行期间请保持文件内容不变。接收文档数、源码字节数或节点和关系总数不一致时停止。

| 字段 | 采样方式 | 适合回答的问题 |
|---|---|---|
| `build_ns` | 普通进程只计 `Analyze` 调用时间 | 同一输入构图需要多久 |
| `peak_rss_bytes` | 普通进程在构图返回后读取进程 RSS 高水位，包含进程启动和读文件。macOS 和 Linux 支持，无法读取时省略 | 构建时进程达到多大的驻留内存 |
| `stages[].heap_bytes` | 采样进程在阶段边界主动 GC 后读取整个 Go 堆的 `HeapAlloc` | 到下一阶段时仍有什么量级的数据存活 |
| `stages[].allocated_bytes` | 相邻采样点的 `TotalAlloc` 之差，首次输入采样为零 | 哪一段分配量大，即使临时对象已被回收 |
| `export_heap_delta_bytes` | 同时持有 Graph 和五份导出结果时相对 `graph` 的堆增量 | 全量读取额外保留多少内存 |

`input` 持有文档，`extraction` 已完成提取。Compiler 沿用 Pipeline 的阶段名，在阶段清理结束后采样。
`preparation complete` 已释放准备阶段的临时数据。`emit index` 在 Selection 之前，`emission` 在释放选择工作表之后。
`graph` 在 `Analyze` 返回后保活图，`export` 同时保活节点、关系、符号 ID、文档依赖和目录依赖的导出副本。
小样本的堆差值可能受运行时噪声影响。阶段差值包含整个区间的变化，不能直接归因于一个对象。
主动 GC 会改变耗时和进程峰值，所以这些指标取自普通进程。阶段采样可能漏掉阶段内部的短时峰值。

工具以输入总量设置文档数和源码字节预算，图上限为 100 万节点、400 万关系、400 万证据。
其余沿用默认选项。它不扫描仓库、不推断 Component。材料被排除、提取失败或超过预算都会报错。
