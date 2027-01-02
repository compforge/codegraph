# Verifier · CodeGraph 验证策略

从一个具体的使用位置开始，先确定它应该依赖哪份声明，再检查这条依赖如何投影到文件和目录。
[语言案例](cases.md)固定可逐条审定的答案，[真实仓库](corpus.md)用于发现遗漏、误连和成本变化。
[分析级别与可观察的错误](levels.md)说明 O0、O1、O2 各自的验收范围。[资源测量](resources.md)在同一批文档上比较各级别的内存与构建时间。两类材料共用公共构图 API。阶段验证和独立参照分别检查中间事实与最终目标。

| 目录 | 职责 |
|---|---|
| [tests/cases](../../tests/cases/) | 最小项目、手写断言和可选的独立参照配置。默认测试只依赖主 Go 模块 |
| [tests/corpus](../../tests/corpus/) | 固定项目清单、评测范围、人工审定答案及历史实测记录 |
| [tests/verifier](../../tests/verifier/) | 独立 Go 模块。两类输入共用[语言参照](../../tests/verifier/oracle/)、[公共 API 观测](../../tests/verifier/evaluation/observation_test.go)和[评分](../../tests/verifier/evaluation/evaluate_test.go) |

案例报告以完整案例路径区分输入，真实仓库报告按项目名汇总。两者独立计分，新增语言案例不会改变真实项目的评分分母。

## 评价指标

CodeGraph 的质量取决于在给定快照、Scope、Goal 和 Level 下，使用者能否依据图得到正确、完整、有源码依据的答案，并知道答案的边界。
例如查 `save` 的调用者，经过别名、转导出的调用要找得到，同名局部函数不能误连，两个调用点要分别可追溯。
预算用尽时应明确哪些文件还没查，动态目标应保留不确定性。

| 维度 | 先看什么 | 怎样解释 |
|---|---|---|
| 质量 · 语义正确性 | [独立参照](corpus.md#依赖覆盖)的声明、跨文件 Symbol pair recall、Call / Reference recall、Target precision、Wrong exact | 分开看漏掉的目标和错误目标，列出分母、额外候选和未评估项。按位置、符号对、文件对、目录对分别核对，聚合边可能掩盖错绑 |
| 质量 · 证据与边界 | Complete call evidence、置信度、[级别验收](levels.md)、`Status`、`Pending`、`Unindexed` | 检查源码位置、证据链、目标是否超出静态可知范围。诊断和 Passed / Missed / Analysis 帮助归因，条数下降也可能来自漏提取 |
| 质量 · 按需结果保留 | [Coverage@Budget](corpus.md#按需调度评测)、Final Coverage、`extra`、[跨文件依赖保留率](corpus.md#跨文件依赖保留率) | 同级 `All` 检查裁剪损失，独立参照检查双方共同的错误。覆盖率达到 100% 时请求仍可能是 `partial` |
| 资源 · 工作量 | 读取次数、去重读取路径、最终编译文档、发布次数、各次已发布文档数之和 | 分开识别重复读取、只扫描未编译的文件和反复发布大图的成本。缓存命中可以省读取，仍可能要重新求解。文档计数不能直接换算为 CPU 时间 |
| 资源 · 求解 | [类型与数据流步数、分配次数](corpus.md#分析级别与增量补料基准) | 同样多的文件可能需要不同的求解工作量。对照 Compiler 阶段耗时和最终关系判断原因 |
| 资源 · 空间 | [峰值 RSS、累计分配、阶段存活堆、导出堆增量](resources.md) | 峰值影响能容纳多大的项目，累计分配反映临时对象开销。用同一输入、并发度、GC 设置重复采样 |
| 速度 · 等待时间 | 首次发布、首次命中参照边、请求返回的耗时 | 首份图可能只有根声明。交互查询关注首个可用答案，离线构图关注总耗时。冷查询和同一 Session 重复查询分列 |

选择方案时通常按 **质量 → 架构 → 资源 → 速度** 权衡，顺序表示相对权重。架构由评审判断，
重点看新规则能否复用 Semantic Graph 的事实、职责是否清楚，以及下次增加一种语言或修复一类场景的改动范围。
例如为了补一条罕见调用边而让每次查询都构建全仓索引，应先报告这类漏边的频率、误判后果、额外内存和等待时间，
再考虑能否限定在有相关证据的请求或更高分析级别。保留各项原始数据和取舍理由，避免总分掩盖局部回退。

## 常见使用路径

先固定[请求范围与目标](../analysis.md#选择分析目标)，再选[分析级别](levels.md)。Goal 决定需要覆盖哪些文档，Level 决定要保留多细的事实。
表中每行给出适合关注的指标，现有测量入口列在最后一列。

| 使用路径 | 质量 | 资源 | 速度 | 当前验证 |
|---|---|---|---|---|
| 文件大纲或查看指定文档 · `RootsOnly`，O0 起 | 声明、范围和嵌套准确，未读文件不作结论 | 根以外的读取、重复提取 | 首份大纲 | [Engine 测试](../../internal/engine/)与 [cases](cases.md) |
| 从入口理解局部依赖 · `Dependencies`，O1 起 | 静态导入闭包、跨文件目标、环和边界，区分未读与无法解析 | 补入文件、重复读取、无关分支 | 入口可见时间与闭包完成时间 | [依赖探索](../analysis.md#按静态导入补充文档)与 Engine 测试 |
| 查函数直接调用了谁 · `Callees`，O1 / O2 | 对照同级 `All` 的出边，检查别名、接收者和调用位置 | 为目标补入的依赖与同文件无关函数带来的开销 | 首条命中、请求总耗时 | [调度评测](corpus.md#按需调度评测) |
| 查谁直接调用了函数 · `Callers`，O1 / O2 | 对照入边，单看同名误连、转导出漏边以及预算下的覆盖 | 冷扫描范围、实际编译范围、累计发布量、重复查询读取 | 首条命中与确认搜索结束分别计时 | [调度评测](corpus.md#按需调度评测) |
| 仓库或多个组件构图、变更影响分析 · `All`，O1 起，逐位置导航用 O2 | 独立参照与三层图的依赖方向、证据、分批与一次性结果一致性 | 峰值 RSS、分配量、阶段堆和发布开销 | 首批可浏览时间与全程耗时 | [仓库评测](corpus.md)与[资源测量](resources.md) |
| 向已有材料补入文件 · `Batch.Add` 后再次分析 | 比较补料后与一次性构图的目标和证据，检查旧图仍可读 | 追加一份 Facts 后的分配量、求解步数 | 追加与再次发布的耗时 | [SupplementO1 基准](corpus.md#分析级别与增量补料基准)和阶段验证 |

`Analyze` 适用于已备齐材料的构图。`Session.Stream` 让每个 Goal 都能逐批观察。
`RootsOnly` 和 `Dependencies` 目前主要验证行为，还没有固定真实项目的延迟基线。
复测时记录项目版本、输入范围、Level、预算和缓存状态。一次只改变要比较的条件，耗时用多次样本观察分布。

## 按问题选择验证方式

| 要回答的问题 | 验证入口 | 重点检查 |
|---|---|---|
| 语言 SDK 的事实是否完整 | [语言专题](../frontend/README.md#语言专题)与[适配器测试](../../internal/frontend/) | 同一源码、脚本种类和配置下，比较 SDK 原始结果、声明身份、作用域与字节范围 |
| 某个阶段是否交付了下游需要的事实 | [IR 校验](../../internal/ir/verify_phases.go)与[阶段测试](../../internal/compiler/pipeline/verification_test.go) | 声明、绑定、操作数、调用目标和最终索引是否满足阶段约束 |
| 语言特性是否生成了预期的图 | [tests/cases](cases.md#断言范围) | 使用位置、完整目标集合、证据、诊断和两级聚合 |
| 补料、预算或恢复是否改变结果 | [公共 API 测试](../../tests/semantics/)、[Batch](../../internal/engine/batch_test.go) 与[检查点](../../internal/engine/semantic_checkpoint_test.go) | 控制构建顺序和选项，检查旧图、失败行为与恢复结果 |
| 与独立答案是否一致 | [固定语义场景](cases.md#固定语义场景) | 按案例选择编译器或人工审定的答案，另测提交顺序与并发 |
| 在真实工程中是否仍然成立 | [tests/corpus](corpus.md) · [Go](go.md) · [Python](python.md) · [TypeScript](typescript.md) | 固定输入和评分口径，比较命中、误连、未评估项、依赖保留和成本 |

## 定位分析缺口

先固定快照、范围、组件配置、清单、分析级别和发布策略。选一个使用位置，写出预期目标和应当排除的目标。
检查请求是否完成、输入是否有诊断。对调用查询，再用同级 `All` 区分按需探索遗漏与共同的语义错误。
[按需调度评测](corpus.md#按需调度评测)逐条比较完成查询的调用关系，双方共同的遗漏还需用独立参照或手写断言发现。

| 可复核的观察 | 下一步 |
|---|---|
| `All` 有调用边，按需查询没有 | 核对[导入需求](../analysis.md#demand-与-gap)扩大后是否重新检查导入。查 `Callers` 时区分扫描过的文档与实际参与求解的文档 |
| 结果随批次大小或缓存状态变化 | 在[同一快照](../engine.md#会话与单次分析)上比较冷查询、重复查询与切换目标后的结果。核对复用的事实和请求私有状态 |
| SDK 已能确定声明，Facts 或 IR 丢失了映射 | 对照[适配器](../frontend/README.md#复用编译器库)的 SDK 输入、作用域、源码字节范围和声明映射 |
| 两个预期结果不同的案例在转换后无法区分 | 检查身份、操作数和证据，按需[扩展 IR](../ir/README.md#什么时候需要扩展-ir)并定义生命周期 |
| 输入齐全却推不出目标 | 检查[绑定、类型与数据流规则](../compiler/analysis.md)。若输入产生得太晚或仅在特定计划、恢复路径下丢失，检查 [Pass 顺序与交接](../compiler/pipeline.md#按阶段定位缺口) |
| IR 正确，公开关系缺失或聚合方向有误 | 检查 [Backend](../backend/README.md) 的端点选择、关系生成和聚合依据 |

在最早出现差异的层验证修复，再用同一案例断言最终目标。若关系正确但首条边出现过晚，检查[候选排序](../scheduler.md#根据导入事实调度)和发布时机。

## 以一次重载调用为例

[TypeScript 案例](../../tests/cases/testdata/typescript/calls/method-overloads/)中，`Store.add` 有两个签名和一个实现。
两个调用都应指向实现。重载选择仍决定各自的返回类型，随后才能分别找到 `Single.inspect` 和 `Batch.flush`。

```sh
make test-cases CASE=typescript/calls/method-overloads
make test-cases CASE=typescript/calls/method-overloads DUMP_AFTER="call resolution" DUMP_PATH=app/main.ts
```

1. 对照 [SDK 和 IR](../frontend/typescript.md#如何转换为-semantic-ir)，确认三个声明都可导航，且实现是同一符号的锚点。
2. 在[阶段输出](../compiler/pipeline.md#阶段验证与调试)里检查两次 `add` 的目标，再对照 [case.toml](../../tests/cases/testdata/typescript/calls/method-overloads/case.toml) 检查链式调用。只要多连一个签名，目标集合就不再相等。
3. 回查文件与目录关系的原始证据。把实现错连到同文件中的签名，仍可能得到相同的 `app → api`。阶段校验通过也只说明 IR 满足结构约束。

## 从真实差异到回归案例

1. 在[报告](corpus.md#执行与证据)里选一个漏掉或多出的目标，记录快照、输入文档、配置、使用位置和期望声明。先确认参照覆盖了该位置。
2. 保留影响绑定的导入、遮蔽和类型条件，缩减到能手工解释的[最小项目](cases.md#添加案例)。若结论依赖运行时输入，按[静态分析边界](../static-analysis-limits.md)检查应当保留的未知项。
3. 按[缺口定位步骤](#定位分析缺口)找出最早出错的事实，在该层验证修复，并用同一个案例检查最终目标。
4. 在相同输入和评测器下复测原项目。分别查看[目标覆盖](corpus.md#依赖覆盖)和[依赖保留](corpus.md#跨文件依赖保留率)。诊断减少时也要检查有没有静默遗漏或多连目标。

## 常用命令

从仓库根目录执行。首次使用 TypeScript 参照前运行 `make setup-typescript-corpus`，工具要求见[环境准备](corpus.md#执行与证据)。

| 命令 | 范围 |
|---|---|
| `make test-cases CASE=go/calls` | 按语言与功能快速运行本地源码案例，默认开启阶段验证 |
| `make test-case-oracles` | 对照固定语义场景并写出 `.case-results/` |
| `make lint test build` | 常规检查，包含 race、语言案例和评测器本地契约，跳过真实仓库下载 |
| `make test-corpus CORPUS=doctor` | 复测选定项目并写出 `.corpus-results/doctor/` |
| `make test-scheduler` | 比较 Doctor 与 Pi 上的 Callers 和 Callees，区分预算、冷查询与重复查询 |
| `make measure-resources RESOURCE_MODE=compare < files.txt` | 在同一文档清单上核对两种构图方式的结果、时间和空间 |
| `make eval` | 按项目清单评测所有固定仓库，允许下载仓库快照和 Go 依赖 |
