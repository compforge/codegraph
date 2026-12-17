# AGENTS.md

## 项目定位与边界

CodeGraph 是可嵌入 Go 程序的多语言静态语义分析器。多种语言以 Semantic Graph 为共享 IR，
共用一条按语义目标划分 Phase、按事实依赖排列 Pass 的 [Semantic Analysis Pipeline](docs/compiler.md#编译顺序)。
各 Pass 逐步发现、细化和传播语义事实。相互依赖的 Analysis 在一个 Pass 内[联合求解](docs/compiler.md#固定点求解)，
事实变化时只重新调度读取它的任务。消费者决定所需事实，语言适配器登记参与的 Pass 和语义规则。
编译器按 [Analysis Level](docs/compiler.md#分析目标与执行计划) 制定本轮执行计划，
将语义事实投影为面向消费者的 Symbol Graph，聚合文件和目录依赖，最后一次性发布三层索引。
快速上手见 [README](README.zh-CN.md)。本文件说明全局模型和开发约束，机制和用法按下方专题维护。

CodeGraph 提供静态代码的**符号依赖视图**。Symbol 的建模价值取决于其影响能跨越多大的声明边界。
扩展分析能力时遵循[由外向内](docs/graph.md#由外向内理解依赖)的原则。优先保证仓内跨 Document 的 Symbol 依赖准确、完整，
尤其关注跨 package 或 module 的依赖。这些关系是推导文件和目录依赖的重要依据。
局部绑定按需参与类型推导。判断是否值得深入局部细节，先看缺少这一步是否会漏掉或误判跨声明的依赖。
是否独立发布局部声明见[局部绑定与依赖归属](docs/admission.md#局部绑定与依赖归属)。

仓库读取和候选发现由调用方负责。CodeGraph 支持通用的材料选择、构图和查询。
Directory 表达路径层级，package 和 module 归属遵循语言语义。Component、Repository 的工程边界、
变更影响、测试选择和评审单元划分由消费者负责。

## 核心模型与主流程

```text
Document → Extract → Facts → Semantic Graph → Projection → Select → Assemble
                                  ↑     │                            │
                                  └ Pass┘                            ▼
                                                    Symbol / Document / Directory
```

- **演进**。先明确下一步需要哪种语义事实。缺少独立的推导步骤时增加一个 [Pass](docs/compiler.md#增加一个-pass)，
  将产物写入语义图，后续阶段直接消费。语言适配器[预先登记参与的阶段](docs/compiler.md#语言如何选择-pass)，
  跨阶段事实由本轮语义图持有。装配只负责公共表示、准入和预算。
- **范围**。全仓和局部材料使用同一模型。BuildLocal 在给定候选中选择补充材料，
  AnalysisLevel 选择分析深度，AnalysisLimits 限制计算量，Admission 决定材料准入和发布实体。补料时可复用单文件 Facts，重新绑定本轮材料。
- **粒度**。三层使用各自的节点和关系枚举，直接关系索引在发布前建立。查询按端点、关系类型、
  跳数和预算返回独立结果。调用方把业务问题映射为参数化 Cypher。文件或目录可达性与连续的声明路径分别取证。
- **证据**。消费侧以已发布的 Node 和 Relation 为事实源。聚合边保留原始关系身份和 Evidence。
  单次构建只在三层就绪后替换 Graph，执行失败保留上一次发布，局部诊断标明覆盖缺口。

根包组合生命周期与机制；公共值定义于 pkg，internal 不依赖根包。
compiler 编排 Pass，analysis 提供语言无关的求解算法，semantic 持有单轮语义事实，language 提供语言规则。graphstore 封装属性图和 Cypher 查询预算。
internal/community 从调用方选定的节点与关系端点发现社区，独立于查询索引。
AST 与引擎对象不穿透公共 API；材料获取、工程 Component、影响判断、评审及执行策略属于消费者。

## 代码地图与核心模块

```text
VERSION                                # 项目版本
pkg/                                   # 公共 Kind、图值类型、诊断、报告与证据精度
model.go                               # 根包兼容别名及装配辅助函数
document.go、document_node.go、facts.go # 输入材料、类型化 Document 节点与 Facts 检查视图
directory.go、tags.go                   # Directory 路径结构与开放 Tag 分类规则
extractor.go                           # 生产侧有界提取、任务与缓存
builder.go、graph.go                    # 接纳、构图发布及只读查询结果
local.go                               # 按种子和候选构建局部图
levels.go、pkg/levels.go、level_kinds.go # 三层直接关系索引与各层节点和关系枚举
cypher.go                              # 三层 Cypher 索引和聚合依赖证据
compilation.go、build_limits.go          # 单轮构建协调、独立分析额度及失败原子性
selection.go、assembly.go                # 内部实体选择与按需公共图装配
resource_semantics.go、semantics/       # 通用资源引用机制与显式启用的平台语义包
namespaces.go、namespace_index.go       # 从图派生带证据的 namespace 祖先与共同归属
references.go                          # 将源码使用位置及其候选目标发布为图事实
session.go、builder_documents.go        # Builder 的异步材料提交与构建调度
internal/
  analysis/fixpoint/                    # 工作队列、事实订阅和固定点求解
  compiler/                             # 分析目标、执行计划、Phase 编排和跨语言 Pass 屏障
    pipeline.go                         # 按分析计划和语言登记生成执行序列
    pass/                               # 语言 Pass 的标识、函数签名和注册表类型
  semantic/                             # 单文件事实和本轮 Semantic Graph
    plan.go                             # 各 Pass 对候选、数据流和导航记录的选择
    graph.go、entities.go                 # 编译状态与实体索引
    scope.go                            # 单文件作用域事实、名称归属与符号表查找
    flow.go、dataflow.go                 # 控制流图和共享的前向数据流求解器
    reaching.go、narrowing.go           # 到达定义与使用位置的类型收窄
    module_items.go、exports.go          # 导入导出项、转导出规则和按公开名称索引的导出表
    bindings.go、signatures.go            # 名称与函数值绑定、成员选择、引用证据与声明签名
    expressions.go、values.go、inference.go # 表达式操作、值与类型、表达式与成员联合推导
    calls.go、candidates.go              # 调用候选和待绑定引用
    use.go、discovery.go、refinement.go    # 使用位置、候选证据及各自的角色
    projection.go                       # 直接依赖和引用同一证据的导航记录
  language/                             # 内置语言注册、单文件解析提取及能力声明
    adapters/                           # 阶段接口的具体实现
      golang/、python/、ecmascript/       # 语言专有提取、组织、绑定与关系规则
      project/                           # 项目清单与构建配置的格式识别、事实提取及模块声明
      generic/                          # 通用 grammar 兜底适配器
    syntax/、module/                     # 共享语法提取、模块绑定、签名与表达式规则
  graphstore/                           # GoGraph 属性图、Cypher 查询限制及引擎值转换
  community/                            # 关系投影、社区发现算法、重叠度限制与划分调整
*_test.go                              # 按核心对象组织的机制测试、公共契约与可执行示例
tests/semantics/                         # 通过公共 API 验证语言绑定、关系与多阶段语义回归
tests/corpus/                            # 独立 Go 测试模块：固定仓库、Go / Python / TypeScript 独立参照、覆盖测量与差异证据
docs/                                   # 按主题维护模型、构建、关系、材料与查询机制
```

## 关键约定

1. **上游已有能力直接复用**。gotreesitter 负责语法解析与语法树遍历，Canopy 的 `pkg/facts` 提取声明、签名、调用等单文件语法事实。
   CodeGraph 根据语言语义判断哪些事实构成符号依赖。例如，上游提取方法签名和 `override` 修饰符，CodeGraph 绑定具体覆写目标，即使两个方法在同一文件中也遵循这一分工。
   图存储及通用查询复用 GoGraph，有界调度复用 pond。
   先核对当前依赖输出；可扩展规则时优先补规则，上游已覆盖的实现必须删除。语法缺口先给最小复现，优先提交上游修复；临时适配写清缺口及退出条件。CodeGraph 负责语义绑定、证据、准入和发布，不建设平行解析器或图引擎。
2. **一种代码事实来源**：消费侧只读 Node + Relation，缺少信息时补图表达。Node 使用具体类别，declares、encloses、contains 与 Scope/Binding 分别表达源码贡献、声明嵌套、成员归属和可见性；Directory 路径层级不代替 Namespace。
3. **保留身份及不确定性**：源码使用、Import/Export 独立于目标是否已绑定而存在，不虚构外部目标。关系身份包含端点、种类和发生位置；独立 Evidence 取最高档，必要推导链取最低档，Confidence 不是概率。身份不依赖任务完成顺序或引擎内部编号。
4. **快照与生命周期分离**：Extractor 拥有解析和缓存，Builder 拥有材料、预算与原子发布，Graph 只读。补料重新组织和绑定，可以修订已有目标和证据，旧结果不变。语言适配器只消费显式材料和阶段索引，不获取文件或操作图存储。
5. **模型与策略分层**：NodeKind/RelationKind 位于 pkg，internal 可扩展中间 Kind，lowering 后只发布公共词表。Document/Directory 的物料分类使用开放式 Tags；直接格式与路径标签累加，祖先标签不复制。Admission 决定解析及图准入；清单语义属于格式适配器，工程边界属于消费者。
6. **领域效果显式接入**：库/平台 API 的资源语义由 semantics 包或调用方提供，语言适配器和核心不写平台 API 名称特判。uses_resource 表达文件关联，不推断读写或执行行为；语言原生入口由适配器识别，消费者决定分析与执行策略。
7. **失败、缺口与预算可区分**：执行失败通过 error 表达，预算失败不返回伪完整结果，局部诊断不否定无关事实。grammar 可用、声明可提取、引用可绑定是不同能力，新增语言能力同步更新注册声明及契约测试。消费者自行验证影响结论、回退与执行行为。
8. **验证与版本**：根包验证公共契约，internal 验证机制，tests/semantics 验证跨阶段语义，固定 corpus 用独立参照测量覆盖。入口为 `make lint test build`（含 race），`make eval` 单独评测；准备命令见 [评测入口](docs/corpus.md#执行与证据)。依赖及工具链版本以 go.mod 为准。代码改动需在同一提交更新 `VERSION`。

## References

- [语义编译与阶段契约](docs/compiler.md) · [使用指南](docs/usage.md) · [三层图模型](docs/graph.md) · [图查询](docs/query.md)
- [构图、局部扩展与补料](docs/build.md) · [准入与预算](docs/admission.md) · [材料契约](docs/document.md)
- [Kind 与 lowering](docs/kinds.md) · [关系与证据](docs/relations.md) · [命名空间](docs/namespaces.md)
- [语言能力](docs/languages.md) · [资源引用](docs/resources.md)
- [真实仓库评测](docs/corpus.md) · [Python](docs/corpus/python.md) · [TypeScript](docs/corpus/typescript.md)
