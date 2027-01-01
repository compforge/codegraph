# Doctor 和 Pi 的按需调度基线

在 [#411](https://github.com/compforge/codegraph/pull/411) 合并后的 `763228d3` 上用
[`make test-scheduler`](../../../../docs/verifier/corpus.md#按需调度评测) 测量。
[Doctor](../../projects/typescript/doctor/scheduler.json) 固定在 `2c6dd6ed`，共 578 份文档。
[Pi](../../projects/typescript/pi/scheduler.json) 固定在 `99807607`，共 290 份。
每个项目按方向各选两个跨文件调用较多的函数，结果仅代表这些查询。

## 冷查询

O1 和 O2 的计数相同，合并展示。8 和 32 两列是对应文档预算下的命中边数。
其余列来自完整预算查询。首条边一列按首次命中时已经读取的不同文档数计，包含同文件调用。
最终覆盖列按命中数和同级 `All` 的参照边数展示。所有查询的额外边数均为 0。

| 项目 | 目标 | 函数 | 8 | 32 | 最终覆盖 | 首条边 | 读取次数 | 去重文档 | 已编译文档 |
|---|---|---|---:|---:|---:|---:|---:|---:|---:|
| Doctor | Callers | `useLogger` | 2 | 2 | 316/316 | 5 | 824 | 578 | 572 |
| Doctor | Callers | `escapeHtml` | 3 | 3 | 156/156 | 1 | 878 | 578 | 572 |
| Doctor | Callees | `createDoctorProgram` | 29 | 51 | 109/109 | 1 | 569 | 569 | 569 |
| Doctor | Callees | `prepareLogBatch` | 4 | 22 | 22/22 | 3 | 166 | 166 | 166 |
| Pi | Callers | `opt` | 0 | 0 | 89/89 | 278 | 560 | 290 | 284 |
| Pi | Callers | `sanitizeSurrogates` | 0 | 15 | 54/54 | 9 | 442 | 290 | 284 |
| Pi | Callees | `createTelemetryAdapterConformance` | 93 | 93 | 93/93 | 1 | 6 | 6 | 6 |
| Pi | Callees | `builtinProviders` | 5 | 12 | 43/43 | 3 | 213 | 213 | 213 |

## 如何解读

- 四个 `Callers` 冷查询都扫描了项目全部文档。Pi 的 `opt` 在读到第 278 份不同文档时才发布首条命中边，当时仅编译了 7 份。优化候选发现顺序时应同时看首条边和小预算覆盖率。
- `prepareLogBatch` 在 32 份文档预算下已命中全部 22 条边，此时请求仍为 `partial`。完整请求编译了 166 份。只有对照全量结果才知道此处已经找齐，调度器提前停止需要独立的语义依据。
- 同一 Session 重复完整请求时，8 个查询的源码读取次数均降为 0，编译文档数和覆盖率保持不变。预算为 32 时，重复查询 `opt` 仍需读取 31 次，首次请求留下的部分索引无法复用。
