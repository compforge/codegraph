# 在 CodeGraph 中开发

CodeGraph 是可嵌入 Go 程序的多语言静态分析库。它从同一快照的源码生成带证据的符号依赖图，再聚合为文档和目录依赖。
优先保证仓内跨文件、跨包的声明关系。局部变量、表达式和外部类型可以提供证据，是否发布为节点由消费需求决定。
接入示例见 [README](README.zh-CN.md)，请求与结果见[分析模型](docs/analysis.md)。

## 模型与职责

| 模块 | 代码 | 改动归属 |
|---|---|---|
| [Analysis API](docs/analysis.md#analysis-api) | [pkg/analysis](pkg/analysis) | 请求、目标、级别与报告。根包提供 Go API |
| [Engine](docs/engine.md) | [internal/engine](internal/engine) | Session 和 Batch 的读取、缓存、求解与发布时机 |
| [Scheduler](docs/scheduler.md) | [internal/scheduler](internal/scheduler) | 根据目标和导入缺口排序候选，选择下一批文档 |
| [Collector](docs/collector.md) | [internal/collector](internal/collector) | 根据文档求解进展和发布需求回收不再使用的事实 |
| [Frontend](docs/frontend/README.md) | [internal/frontend](internal/frontend) | 单文件提取、模块查找，通过 [Extension](docs/extension/README.md) 提供语言规则 |
| [Semantic IR](docs/ir/README.md) | [internal/ir](internal/ir) | 事实、身份与完整性规则，独立于分析实现和语言适配器 |
| [Compiler](docs/compiler/README.md) | [pipeline](internal/compiler/pipeline) · [analysis](internal/compiler/analysis) | 编排 Pass，共享名称绑定、类型、数据流和依赖分析 |
| [Backend](docs/backend/README.md) | [internal/backend](internal/backend) | 只读求解结果，生成[三层图](docs/backend/graph.md)供 Go 与 [Cypher](docs/backend/query.md) 查询 |

## 从源码到图

- **一次请求**用 Scope 限定可读范围，Roots 指定起点，Goal 定义完成条件，Level 决定推导深度。
  [导入需求与证据缺口](docs/analysis.md#demand-与-gap)影响候选发现和排序。Engine 交替组织探索、求解与发布，直到目标完成或请求中断。
- **一次求解**从已接纳文档的 Facts 出发。Compiler 在语义图上结合本轮上下文重新绑定并推导依赖。
  例如导入已解析，仍需独立证明 `item.save()` 的接收者和方法目标。详见[追踪一次方法调用](docs/compiler/README.md#追踪一次方法调用)。
- **一次发布**产生只读图。补料、取消或预算耗尽都不能改变已交付的图。会话可复用单文件事实和完整反向索引，需求按请求重算。
  请求完成后仍可有未解析的调用，结合[覆盖报告](docs/analysis.md#目标覆盖范围)和[关系证据](docs/backend/relations.md)判断结果。

## 如何扩展语义分析能力

先用[最小案例](docs/verifier/cases.md#添加案例)固定使用位置、预期目标和应排除的目标，找出[最早出错的事实](docs/verifier/README.md#定位分析缺口)。
若同范围、同级别的 `All` 正确而 `Callers` 或 `Callees` 漏边，先查候选发现和需求传播。若两者都错，再沿 SDK、Facts、IR、公开图逐层核对。
优先[复用上游能力](docs/frontend/README.md#复用编译器库)，语言特有规则留在适配器，跨语言推导放在[共享分析](docs/compiler/README.md#从用例提炼共享语义)。

## 开发约定

- 只读取调用方提供且范围允许的[材料](docs/document.md)。适配器不扫描工作区、不操作图存储。区分[材料准入与发布选择](docs/admission.md)，预算不足时返回错误。
- 遵守[包依赖边界](internal/layers_test.go)。公共值与 Kind 放在 `pkg`，内部表示在发布时转换。保留不确定性，缺少端点证据时不造边。
- 区分[结构化身份](docs/resource.md#结构化身份与图-id)和[物理归属](docs/backend/kinds.md#物理归属)。先复用[图视图和邻接索引](docs/resource.md#图视图与邻接索引)，按[消费范围](docs/resource.md#计算与释放契约)释放中间数据。
- 工具链和依赖以 [go.mod](go.mod) 为准。升级 GoGraph 时遵守[两个模块的版本约束](docs/backend/README.md#索引与发布)，见[契约测试](internal/gograph_test.go)。

## 验证与版本

- 新增或修复语言能力时更新 [tests/cases](tests/cases)。在 `internal` 验证中间事实，在 [tests/semantics](tests/semantics) 验证公开行为。修改依赖分析时还要核对符号、文件、目录和原始证据。
- 先运行相关案例，例如 `make test-cases CASE=go/calls`。常规检查用 `make lint test build`，含 race。独立参照与真实项目评测见 [Verifier](docs/verifier/README.md#常用命令)。
- 代码改动在同一提交更新 [VERSION](VERSION)。数据格式按当前需求设计，无需兼容历史数据。专题契约写入对应文档，保留源码标记引用的章节锚点。
