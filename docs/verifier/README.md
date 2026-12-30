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

## 按问题选择验证方式

| 要回答的问题 | 验证入口 | 重点检查 |
|---|---|---|
| 语言 SDK 的事实是否完整 | [语言专题](../frontend/README.md#语言专题)与[适配器测试](../../internal/frontend/) | 同一源码、脚本种类和配置下，比较 SDK 原始结果、声明身份、作用域与字节范围 |
| 某个阶段是否交付了下游需要的事实 | [IR 校验](../../internal/ir/verify_phases.go)与[阶段测试](../../internal/compiler/pipeline/verification_test.go) | 声明、绑定、操作数、调用目标和最终索引是否满足阶段约束 |
| 语言特性是否生成了预期的图 | [tests/cases](cases.md#断言范围) | 使用位置、完整目标集合、证据、诊断和两级聚合 |
| 补料、预算或恢复是否改变结果 | [公共 API 测试](../../tests/semantics/)、[Batch](../../internal/engine/batch_test.go) 与[检查点](../../internal/engine/semantic_checkpoint_test.go) | 控制构建顺序和选项，检查旧图、失败行为与恢复结果 |
| 与独立答案是否一致 | [固定语义场景](cases.md#固定语义场景) | 按案例选择编译器或人工审定的答案，另测提交顺序与并发 |
| 在真实工程中是否仍然成立 | [tests/corpus](corpus.md) · [Go](go.md) · [Python](python.md) · [TypeScript](typescript.md) | 固定输入和评分口径，比较命中、误连、未评估项、依赖保留和成本 |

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
3. 按[缺口定位步骤](../../AGENTS.md#如何扩展语义分析能力)找出最早出错的事实，在该层验证修复，并用同一个案例检查最终目标。
4. 在相同输入和评测器下复测原项目。分别查看[目标覆盖](corpus.md#依赖覆盖)和[依赖保留](corpus.md#跨文件依赖保留率)。诊断减少时也要检查有没有静默遗漏或多连目标。

## 常用命令

从仓库根目录执行。首次使用 TypeScript 参照前运行 `make setup-typescript-corpus`，工具要求见[环境准备](corpus.md#执行与证据)。

| 命令 | 范围 |
|---|---|
| `make test-cases CASE=go/calls` | 按语言与功能快速运行本地源码案例，默认开启阶段验证 |
| `make test-case-oracles` | 对照固定语义场景并写出 `.case-results/` |
| `make lint test build` | 常规检查，包含 race、语言案例和评测器本地契约，跳过真实仓库下载 |
| `make test-corpus CORPUS=doctor` | 复测选定项目并写出 `.corpus-results/doctor/` |
| `make eval` | 按项目清单评测所有固定仓库，允许下载仓库快照和 Go 依赖 |
