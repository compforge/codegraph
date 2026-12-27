# 在 CodeGraph 中开发

CodeGraph 是可嵌入 Go 程序的多语言静态语义分析器。它把同一快照的代码编译为可查询的依赖图。
多语言共享 [Semantic IR](docs/compiler.md#编译阶段与术语)，由 `ir.Graph` 承载，共用一条默认的 Semantic Analysis Pipeline。
语言适配器预先声明参与哪些 Pass、提供哪些规则。每个 Pass 读取已有事实，把下一步需要的事实写回图中。
从真实用例定位缺失的语义事实，参考不同编译器的表示、求解与调度方式，结合构图所需的证据和预算，
[提炼共享语义](docs/compiler.md#从用例提炼共享语义)。用中间事实和最终依赖共同验证，语言特有规则留在适配器中。

图是编译产物。影响分析、社区发现和 Coding RAG 共享带源码证据的依赖，各自选择遍历、分组和排序策略。
优先保证**仓内跨 Document 的 Symbol 依赖**，尤其是跨 package 或 module 的依赖。
例如 `client.Send()` 的目标在另一份文件中，就要追踪局部变量 `client` 的来源。
先判断局部细节是否影响跨声明依赖，再决定分析深度和是否发布独立节点。
快速上手见 [README](README.zh-CN.md)，完整例子见[追踪一次方法调用](docs/compiler.md#追踪一次方法调用)。

## 编译核心

| 设计文档 | 代码目录 | 主要职责 |
|---|---|---|
| [Frontend](docs/frontend.md) | [frontend/](internal/frontend) | 识别材料、解析源码并提取脱离语法树的单文件 Facts |
| [Semantic Analysis](docs/analysis.md) | [analysis/](internal/analysis) | 名称绑定、控制流、数据流、类型运算与依赖分析。相互依赖的事实由 [fixpoint/](internal/analysis/fixpoint) 求解 |
| [Backend](docs/backend.md) | [backend/](internal/backend) | 通过 `ir.View` [按源码位置查询使用记录](docs/backend.md#按源码位置查询)，或选择实体并生成公共图的节点、关系与证据 |
| [IR](docs/ir.md) | [ir/](internal/ir) | 定义事实、身份与索引。IR 不依赖分析实现或语言适配器 |
| [Pass 与 Pipeline](docs/pass.md) | [pass/](internal/pass) | 约定 Pass 的输入和参与方式。[pipeline/](internal/pass/pipeline) 按分析级别和语言登记安排执行顺序 |
| [语言适配器](docs/languages.md#语言接入) | [language/](internal/language) | 提供语法提取与语言规则。多语言共享的类型运算放在 [types/](internal/analysis/types)，例如[泛型实例化](docs/analysis.md#泛型实例化) |

详见[模型与职责](docs/compiler.md#模型与职责)。移动规则时一起检查[目录依赖](internal/layers_test.go)。

## 一次构建

| 边界 | 负责的工作 | 代码入口 |
|---|---|---|
| 调用方 → Document | 获取同一快照的仓内源码、清单和配置，指定候选范围及可用的解析上下文 | [材料契约](docs/document.md) · [局部构图](local.go) |
| Document → Facts | 按材料策略接纳文件，提取脱离语法树、可复用的单文件事实 | [Extractor](extractor.go) · [Frontend](internal/frontend/extract.go) · [语言注册](internal/language/registry.go) |
| Facts → Semantic Graph | 按分析目标推导声明、绑定与使用。`O1`、`O2` 在流水线末尾生成直接依赖和导航记录 | [构建协调](compilation.go) · [Pipeline](internal/pass/pipeline/pipeline.go) · [依赖分析](internal/analysis/dependency) |
| Semantic Graph → Graph | 从同一只读视图选择实体并生成公共节点和关系，再建立三层索引 | [Selection](internal/backend/selection) · [Emission](internal/backend/emission) · [分层](levels.go) |
| Graph → 消费者 | 查询 Symbol、Document、Directory 依赖及原始证据 | [只读图](graph.go) · [Cypher](cypher.go) · [社区发现](internal/community) |

Builder 只在三层索引就绪后替换结果。补料可复用单文件 Facts，必须按本轮材料重新绑定。
取消、执行失败和预算超限保留上一次成功结果。局部缺口通过诊断表达，已发布的 Graph 保持只读。

## 修改前先定位缺口

从一个具体使用位置和预期目标开始，沿数据流找出**最早缺失或出错的事实**。

| 要检查的问题 | 责任边界与专题 |
|---|---|
| 目标文件及所属模块是否参与本轮构建 | [构建与补料](docs/build.md) · [外部依赖](docs/build.md#仓内目标与外部依赖) · [材料准入](docs/admission.md#材料准入) |
| 语法事实是否齐全，语言规则是否适用 | [前端提取](docs/frontend.md) · [适配器](internal/language/adapters) · [语言接入](docs/languages.md#语言接入) |
| 推导所需的事实何时可用 | [编译顺序](docs/pass.md#编译顺序) · [共享索引](docs/ir.md#共享索引) · [固定点求解](docs/analysis.md#固定点求解) |
| 绑定已有目标，为什么没有期望的边 | [图生成](docs/backend.md) · [Kind](docs/kinds.md) · [证据](docs/relations.md) · [发布范围](docs/admission.md#发布实体选择) |
| 声明依赖如何支持文件、目录或组织查询 | [三层图](docs/graph.md) · [命名空间](docs/namespaces.md) · [资源引用](docs/resources.md) |
| 如何核对消费者看到的结果 | [查询与回查](docs/query.md) · [真实仓库评测](docs/corpus.md) |

新增或修复 case 时，按[缺口定位步骤](docs/compiler.md#如何扩展语义分析能力)对照 SDK 原始结果、适配后的 Facts、阶段 IR 和图上的目标。
说明最早缺失的事实和对应证据，区分 SDK 能力、适配遗漏、IR 表达、共享分析、Pipeline 时序与发布问题。
Frontend 尽量只适配 SDK。能在 SDK 独立复现的问题先核对上游，新增或移除补充逻辑时同步更新[语言专题](docs/languages.md#语言专题)。

## 开发约定

- **先检查上游。** 语言适配器负责调用 Go 标准库、Gopy 或 TypeScript Go SDK，并将编译器结果投影为共享 IR。
  优先复用上游规则，语法缺口给出最小复现并优先在上游修复。临时适配注明缺口和退出条件，上游覆盖后删除。
  图存储和查询复用 GoGraph，有界调度复用 pond。
- **守住输入边界。** 只解析显式接纳的材料，清单用于识别仓内模块和解释导入。无需抓取或建模第三方库和标准库的声明。
  保留有依据的仓内候选、遮蔽和独立实参。适配器不读工作区、不操作图存储。库与平台的资源规则由 `semantics/` 或调用方显式提供。
- **区分四个选择。** 材料准入决定可用证据，`AnalysisLevel` 决定推导深度，发布策略决定可见实体，预算限制工作量。
  预算超限返回错误。发布节点的裁剪不能代替分析计划，降低分析级别也不能补足缺失材料。
- **保持公共模型独立。** 公共值和 Kind 定义在 [pkg](pkg)，根包组合生命周期，`internal` 不依赖根包。
  中间 Kind 在发布前映射到公共词表。AST 与引擎对象留在实现内部。消费者从 Node 和 Relation 读取事实。
- **区分身份和组织。** `declares`、`encloses`、`contains` 分别表达源码贡献、词法嵌套和成员归属。
  Scope 与 Binding 决定可见性。导入导出形式由适配器按语法记录，名称与形式分别传递。Directory 表达路径，Namespace 遵循语言规则。材料用可叠加的 Tags 分类，祖先标签不复制。
- **保留不确定性。** 源码项有独立身份，缺少目标时不造占位符号。关系身份包含端点、种类和发生位置，与执行顺序及引擎编号无关。
  独立证据取最高档，必要推导链取最低档。Confidence 表达静态证据强度。
- **让调用方决定策略。** 文件可达性与连续声明路径分别取证。工程边界、变更影响、测试选择、评审单元及执行策略由消费者决定。

## 验证与版本

1. 在 `internal` 验证中间事实与阶段顺序，在 [tests/cases](tests/cases/README.md) 用最小源码项目验证语言行为。
   运行 `make test-cases CASE=go/calls` 可聚焦单项能力。需要多次构建、补料或预算控制时，在 [tests/semantics](tests/semantics) 编写公共 API 测试。
   语言能力变化同步更新注册声明与契约测试，区分 grammar、声明提取和引用绑定。
2. 根包验证公共模型、补料、预算、失败原子性和查询。改动依赖分析时，分别核对 Symbol 目标、文件对、目录对和原始证据。
3. 工具链和依赖以 [go.mod](go.mod) 为准。常规检查运行 `make lint test build`，含 race。
   真实仓库评测运行 `make eval`。用 `make test-case-oracles` 单独核对四组语言案例与编译器答案，见[环境准备与证据](docs/corpus.md#执行与证据)。
4. 代码改动在同一提交更新 [VERSION](VERSION)。专题契约放在对应的 `docs/` 文档，保留源码 marker 引用的章节锚点。
5. 数据格式按当前需求设计，开发时无需兼容历史数据。
