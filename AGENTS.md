# 在 CodeGraph 中开发

CodeGraph 是可嵌入 Go 程序的多语言静态语义分析器。它把同一快照的代码编译为可查询的依赖图。
多语言共享 [Semantic IR](docs/ir/README.md)，由 `ir.Graph` 承载，共用一条默认的 Semantic Analysis Pipeline。
语言适配器预先声明参与哪些 Pass、提供哪些规则。每个 Pass 读取已有事实，把下一步需要的事实写回图中。
从真实用例定位缺失的语义事实，参考不同编译器的表示、求解与调度方式，结合构图所需的证据和预算，
[提炼共享语义](docs/compiler/README.md#从用例提炼共享语义)。用中间事实和最终依赖共同验证，语言特有规则留在适配器中。

目标是生成仓内 Symbol Graph 及其衍生图。编译阶段只需推导足以解释依赖的语义。
局部变量、临时表达式和库类型可为仓内关系提供证据，避免为纯局部计算和外部库内部实现扩展分析范围。

图是编译产物。影响分析、社区发现和 Coding RAG 共享带源码证据的依赖，各自选择遍历、分组和排序策略。
优先保证**仓内跨 Document 的 Symbol 依赖**，尤其是跨 package 或 module 的依赖。
例如 `client.Send()` 的目标在另一份文件中，就要追踪局部变量 `client` 的来源。
先判断局部细节是否影响跨声明依赖，再决定分析深度和是否发布独立节点。
快速上手见 [README](README.zh-CN.md)，完整例子见[追踪一次方法调用](docs/compiler/README.md#追踪一次方法调用)。

## 模型与职责

Frontend 贡献语义事实（IR）、分析过程（Pass）和语义能力（Resolver）。Frontend 可以保留语言特有的中间语义，在各阶段将已有证据转换为[共享 IR](docs/ir/README.md#语言特有语义何时进入共享-ir)。
Compiler 统一编排各语言的分析过程，负责通用分析与求解。Backend 将求解结果转化为 Symbol Graph 及其衍生图。

[Engine](docs/engine.md) 负责一次构建的生命周期。Frontend 与 Compiler 通过 [IR](docs/ir/README.md) 交换事实，通过 [Extension](docs/extension/README.md) 约定 Pass 和 Resolver 的参与方式。
语言可以特化类型关系的判断规则。关系的表示、传播和求解尽量跨语言共享。

| 设计文档 | 代码目录 | 主要职责 |
|---|---|---|
| [Analysis API](docs/analysis.md#analysis-api) | [pkg/analysis](pkg/analysis) | 定义快照、范围、请求、查询目标、分析级别和报告 |
| [Engine](docs/engine.md) | [engine/](internal/engine) | 管理 Session 和 Batch，按调度结果提取材料、组织编译、发布只读图 |
| [Scheduler](docs/scheduler.md) | [scheduler/](internal/scheduler) | 按分析目标和 IR 的导入身份与缺口筛选、排序候选，选择下一批 Document，判断是否满足目标的覆盖要求 |
| [Frontend](docs/frontend/README.md) | [frontend/](internal/frontend) | 识别材料、解析源码并提取脱离语法树的单文件 Facts |
| [语言适配器](docs/frontend/README.md#语言接入) | [适配契约](internal/frontend/adapters/adapter.go) · [注册表](internal/frontend/registry.go) | 登记各语言的提取、组织和分析规则。多语言共享的类型运算放在 [types/](internal/compiler/analysis/types)，例如[泛型实例化](docs/compiler/analysis.md#泛型实例化) |
| [IR](docs/ir/README.md) | [ir/](internal/ir) | 定义事实、身份与索引。IR 不依赖分析实现或语言适配器 |
| [Extension](docs/extension/README.md) | [extension/](internal/extension) | 定义语言级 Pipeline、Pass 与按需查询契约。SDK 实现留在 Frontend |
| [Pipeline](docs/compiler/pipeline.md) | [pipeline/](internal/compiler/pipeline) | 按分析级别组装各编译单元的 Pipeline，调度 Pass，消费和补全同一套 IR |
| [Semantic Analysis](docs/compiler/analysis.md) | [analysis/](internal/compiler/analysis) | 名称绑定、控制流、数据流、类型运算与依赖分析。相互依赖的事实由 [fixpoint/](internal/compiler/analysis/fixpoint) 求解 |
| [Backend](docs/backend/README.md) | [backend/](internal/backend) | 通过 `ir.View` [按源码位置查询使用记录](docs/backend/README.md#按源码位置查询)，或选择实体并生成公共图的节点、关系与证据 |

Engine 通过 [Frontend](internal/frontend) 识别材料、接收组件配置和准备编译单元。各语言在 Frontend 内部调用 SDK 并登记规则。
[Compiler](internal/compiler) 的 Pass 契约和 Pipeline 调度分开维护。共享分析只依赖 IR 和声明的规则，Backend 只读语义结果，并将符号依赖聚合到 [Document Graph 和 Directory Graph](docs/backend/graph.md)。
[发布图](internal/backend/graph)接管 Emission 生成的节点、关系和物理归属表，负责三层依赖索引、Namespace 与查询。
根包通过类型别名提供 `codegraph.Graph`，Engine 使用图的查询和统计结果，避免读取或复制底层表。
[目录依赖测试](internal/layers_test.go)检查分层。发布图实现 [GraphReader](internal/backend/graph/reader.go)，[Cypher 执行层](internal/graphstore) 通过该接口查询同一份公开投影。

## 从源码到图

以 `item.save()` 为例。解析器可以识别调用语法。要确定目标声明，还需要知道 `item` 来自哪次赋值、
这次赋值的表达式返回什么类型、该类型有哪些成员。每个答案都可以成为下一步的输入。
最终，调用者可以从图中查到这条依赖及其依据。

```text
同一快照的 Document（源码、清单、配置等）
    ↓ Frontend 提取单文件事实
Facts + 本轮解析上下文
    ↓ Frontend 按适配器准备快照与编译单元
extension.Input
    ↓ Compiler 在 ir.Graph 上运行 Pipeline，O1 和 O2 由 dependency.Finalize 生成依赖和导航记录
Semantic IR（ir.Result）
    ↓ 图后端通过 ir.EmitIndex 读取结果，依次执行 Selection → Emission
公共 Node、Relation 和证据
    ↓ 构建 Symbol / Document / Directory 索引，原子发布
只读 Graph
```

| 产物 | 回答的问题 | 生命周期 |
|---|---|---|
| [Facts](internal/engine/facts.go) | 这一份文件写了什么，名称出现在哪个作用域 | 脱离语法树，可在补料或切换分析目标时复用 |
| [Semantic IR](internal/ir/graph.go) | 在这批材料和解析上下文中，每个名称、表达式和调用能绑定到谁 | 按快照生成，可保存、加载和重复发布 |
| [Graph](docs/backend/graph.md) | 消费者能查询哪些声明、源码位置、依赖及证据 | 一次成功发布的只读结果，后续构建不改变它 |

公共图的 Symbol 层记录被选中的声明及其依赖。例如，局部绑定可以参与类型推导，最终只需发布调用者到方法的依赖。
源码导航可以另外保留 `CallSite`。能定位到文件的导入还可直接支撑 Document 依赖。
[三层图](docs/backend/graph.md#直接关系如何形成)按发布的证据建立索引，查询无需读取编译器状态。

[Session](internal/engine/session.go) 按[请求](pkg/analysis/request.go)从固定快照读取材料。请求之间可以复用原始 Facts，每轮独立绑定和发布。
[Extractor](internal/engine/extractor.go) 逐份处理 Document。[Batch](internal/engine/batch.go) 持有同一快照接纳的材料。
[每批编译](internal/engine/compilation.go)根据分析级别制定计划，把 Facts、清单和调用方的解析上下文组织为 `AnalysisScope`。
[Frontend](internal/frontend/scope.go) 按编译单元准备[外部依赖](docs/analysis.md#仓内目标与外部依赖)的判定环境。
[extension.Input](internal/extension/pipeline.go) 将准备好的快照、分析计划和有序单元交给 Compiler。
预算计数和分析读取同一份快照。Pipeline 只调度单元声明的步骤和共享分析，无需查询语言注册表。
绑定和调用分类完成后，适配器提供调用操作数，依赖准备阶段结合成员证据和可见导入，确定[依赖发现的输入](docs/compiler/pipeline.md#依赖发现的输入)。
此时可写入[检查点](docs/ir/README.md#恢复依赖分析)，在另一个进程中解析直接调用、绑定实参、分派接口和回调，再完成发现、细化与依赖生成。

Batch 只在三层索引就绪后替换结果。补料可复用单文件 Facts，必须按本轮材料重新绑定。
取消、执行失败和预算超限保留上一次成功结果。局部缺口通过诊断表达，已发布的 Graph 保持只读。

## 如何扩展语义分析能力

先用[最小案例](docs/verifier/cases.md)固定输入、使用位置、期望目标和不应出现的目标。
检查文档、清单、依赖声明、分析级别与发布策略，排除材料或查询范围的差异。
用相同输入对照 SDK 的原始结果、提取后的 Facts、有关阶段的 IR 和最终依赖，找出最早出错的事实。

| 可复核的观察 | 归属 | 下一步 |
|---|---|---|
| 使用相同脚本种类、源码和配置，直接调用 SDK 就缺少它承诺提供的语法、绑定或类型事实 | Language SDK | 缩成不依赖 CodeGraph 的复现，核对锁定版本和上游主线。上游已修复时升级并删除补充逻辑，仍可复现时优先向上游提交测试与修复 |
| SDK 已有答案，适配器漏了节点、查询位置、名称空间或声明映射 | [Frontend 与语言适配器](docs/frontend/README.md) | 修正 SDK 输入或事实转换，检查原始字节位置和作用域，保留语言特有规则 |
| 两个应有不同结果的案例，在忠实转换后仍无法用现有身份、操作数或证据区分 | [Semantic IR](docs/ir/README.md#什么时候需要扩展-ir) | 补足最小的共享表示和校验，说明生命周期 |
| 输入在使用前已经齐全，分析仍无法推出应有结论 | [Analysis](docs/compiler/analysis.md) | 修正绑定、类型或数据流规则。跨语言可复用的推导放在共享分析中 |
| 正确的输入在消费后才产生，或只在某个计划、恢复路径中缺失 | [Compiler Pipeline](docs/compiler/pipeline.md#按阶段定位缺口) | 对比阶段输出，检查执行计划、交接顺序和检查点。相互依赖的事实可以在一个 Pass 内[求解到固定点](docs/compiler/README.md#固定点求解) |
| IR 的使用、目标和证据正确，公共边或聚合依赖不同 | [Backend](docs/backend/README.md) | 检查端点选择、关系生成和聚合依据 |

SDK 没有提供跨调用值流或仓库依赖图，通常属于其职责边界。
例如 Gopy 的模式节点曾丢失子模式，可以只用解析器复现，见 [Python](docs/frontend/python.md)。
而同一方法的三个声明如何成为一个调用目标，属于 CodeGraph 的[声明身份和分派规则](docs/frontend/typescript.md)。
凡是需要运行时数据才能区分的结果，按[静态分析边界](docs/static-analysis-limits.md)保留不确定性。

修复时，在最早出错的位置验证中间事实，再断言实际调用或引用目标。若只能临时补充 SDK 的缺口，
记录对应版本、最小复现和删除条件。Frontend 尽量只做 SDK 输入准备和事实转换，避免在单文件遍历中重写类型检查或跨文件求解。

例如解析 TypeScript 的 `item.save()` 时，先检查 checker 选中了哪个声明，
再检查该声明是否能通过本轮接纳的路径和源码范围映射到 IR。
[ECMAScript 适配器](internal/frontend/ecmascript/receiver_evidence.go)根据本轮输入和导入约束查询 SDK，
核对函数身份和声明位置，将源码目标或外部来源写入共享 IR。只有提供方给出接收者而缺少成员声明时，才调用共享的成员查找规则。

新增或移除 SDK 补充逻辑时同步更新[语言专题](docs/frontend/README.md#语言专题)。

## 文档与代码

- [Frontend](docs/frontend/README.md) 收录通用适配契约和各语言专题。[IR](docs/ir/README.md) 说明共享表示，[Extension](docs/extension/README.md) 说明语言能力。[Compiler](docs/compiler/README.md) 说明 Pipeline 和分析规则。[Backend](docs/backend/README.md) 说明图生成、公共模型和查询。

- 公共输入和构建契约见 [Document](docs/document.md)、[分析请求](docs/analysis.md)和[准入](docs/admission.md)。[构图的资源管理](docs/resource.md)说明中间数据的保留与重算原则。
- 跨语言专题包括[静态分析边界](docs/static-analysis-limits.md)和[文件资源引用](docs/resources.md)。

- [Verifier](docs/verifier/README.md) 说明验证策略、[语言案例](docs/verifier/cases.md)、[真实项目评测](docs/verifier/corpus.md)和差异归因。

## 开发约定

- **先检查上游。** 语言适配器负责调用 Go 标准库、Gopy 或 TypeScript Go SDK，并将编译器结果投影为共享 IR。
  优先复用上游规则，语法缺口给出最小复现并优先在上游修复。临时适配注明缺口和退出条件，上游覆盖后删除。
  图算法和 Cypher 直接依赖 [qiankunli/GoGraph](https://github.com/qiankunli/GoGraph/tree/release) 的 `release` 分支。
  升级时同步根模块和 `tests/verifier` 的依赖版本，确保下游无需配置 GoGraph 的 `replace`。有界调度复用 pond。
- **守住输入边界。** 只解析显式接纳的材料，清单用于识别仓内模块和解释导入。无需抓取或建模第三方库和标准库的声明。
  保留有依据的仓内候选、遮蔽和独立实参。适配器不读工作区、不操作图存储。库与平台的资源规则由 `semantics/` 或调用方显式提供。
- **区分四个选择。** 材料准入决定可用证据，`analysis.Level` 决定推导深度，发布策略决定可见实体，预算限制工作量。
  预算超限返回错误。发布节点的裁剪不能代替分析计划，降低分析级别也不能补足缺失材料。
- **明确身份的有效范围。** [pkg/identity](pkg/identity) 约定可比较的 Key 与可复现的 ID。身份字段由各层定义，见[结构化身份与图 ID](docs/resource.md#结构化身份与图-id)。
- **按图视图遍历。** [pkg/graph](pkg/graph) 约定节点键和双向边遍历。优先借用已有关系，按需建立[邻接索引](docs/resource.md#图视图与邻接索引)。算法使用的连续节点编号仅在对应投影中有效。
- **按消费范围管理工作数据。** [pkg/resource](pkg/resource) 约定按需分析与释放。实现时明确最后一个借用者和结果归属，见[计算与释放契约](docs/resource.md#计算与释放契约)。
- **保持公共模型独立。** 公共值和 Kind 定义在 [pkg](pkg)，根包提供 SDK，Engine 管理执行过程，`internal` 不依赖根包。
  中间 Kind 在发布前映射到公共词表。AST 与引擎对象留在实现内部。消费者从 Node 和 Relation 读取事实。
- **区分身份和组织。** [`located_in`](docs/backend/kinds.md#物理归属) 表达直接物理归属。 `declares`、`encloses`、`contains` 分别表达源码贡献、词法嵌套和成员归属。
  Scope 与 Binding 决定可见性。导入导出形式由适配器按语法记录，名称与形式分别传递。Directory 表达路径，Namespace 遵循语言规则。材料用可叠加的 Tags 分类，祖先标签不复制。
- **保留不确定性。** 源码项有独立身份，缺少目标时不造占位符号。关系身份包含端点、种类和发生位置，与执行顺序及引擎编号无关。
  独立证据取最高档，必要推导链取最低档。Confidence 表达静态证据强度。
- **让调用方决定策略。** 文件可达性与连续声明路径分别取证。工程边界、变更影响、测试选择、评审单元及执行策略由消费者决定。

## 验证与版本

1. 每次新增或修复语言能力，都要在 [tests/cases](docs/verifier/cases.md#添加案例) 新增或扩展一个可读的最小示例，直接断言预期行为。
   用 `make test-cases CASE=go/calls` 等命令运行相关案例。在 `internal` 验证中间事实与阶段顺序，
   在 [tests/semantics](tests/semantics) 补充源码位置、多次构建、补料或预算控制等公共 API 断言。
   语言能力变化同步更新注册声明与契约测试，区分 grammar、声明提取和引用绑定。
2. 根包验证公共 API、请求取消和分析结果一致性。Engine 验证补料、预算、失败原子性和查询。改动依赖分析时，分别核对 Symbol 目标、文件对、目录对和原始证据。
3. 工具链和依赖以 [go.mod](go.mod) 为准。常规检查运行 `make lint test build`，含 race。
   真实仓库评测运行 `make eval`。[独立验证模块](tests/verifier)共用语言参照和评分逻辑。用 `make test-case-oracles CASE=go/calls` 核对[启用独立参照的案例](docs/verifier/cases.md#固定语义场景)。
4. 代码改动在同一提交更新 [VERSION](VERSION)。专题契约放在对应的 `docs/` 文档，保留源码 marker 引用的章节锚点。
5. 数据格式按当前需求设计，开发时无需兼容历史数据。
