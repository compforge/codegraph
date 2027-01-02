# 真实仓库评测

先核对跨文件 Symbol 依赖，再核对文件对与目录对。评测从两个方向检查结果。

- [依赖覆盖](#依赖覆盖)用独立参照检查使用位置和目标。目标漏绑时，同一对文件间的其他证据仍可能支撑聚合边。
- [依赖保留](#跨文件依赖保留率)在相同材料上比较分析级别和发布策略。即使保留率达到 100%，两次构建也可能漏掉同一条依赖。

[Verifier](../../tests/verifier/) 按 [Corpus](../../tests/corpus/) 中的项目清单准备输入，通过公共 API 观察结果。运行方式见[执行与证据](#执行与证据)，本地案例与独立参照见[固定语义场景](cases.md#固定语义场景)。

## 项目目录

每个 [project.toml](../../tests/corpus/projects/go/go-stdx/project.toml) 固定一份源码。项目目录名是 `CORPUS` 选择器和报告目录名，父目录指定语言。

| 目录 | 职责 |
|---|---|
| [projects/](../../tests/corpus/projects/) | 仓库、完整提交、归档摘要和分析范围 |
| [verifier/oracle/](../../tests/verifier/oracle/) | Go 编译器、CPython 和 TypeScript Compiler API 提供的独立参照 |
| [verifier/evaluation/](../../tests/verifier/evaluation/) | 输入校验、公共 API 观测、评分、基线对比与报告 |
| [history/](../../tests/corpus/history/) | 已发布版本的评测记录 |

## 添加项目

1. 在 `tests/corpus/projects/<language>/<name>/` 写 `project.toml`。项目名在各语言之间唯一，保留 `all` 和逗号给选择器使用。
2. 填入 GitHub 仓库地址、完整 commit 和下载归档的 `archiveSHA256`。归档缓存在本机，校验通过后才解包。
3. Go 使用根模块的生产包。Python 填写 `sourceRoot` 并提供人工核对的 [bindings.json](../../tests/corpus/projects/python/agentue/bindings.json)。
   TypeScript 用 [profile.json](../../tests/corpus/projects/typescript/doctor/profile.json) 指定 tsconfig、源码根和工作区。
4. 运行 `make test-corpus CORPUS=<name>`。对照源码和独立参照核实差异，将可复现的问题缩减为最小语言案例。

## 仓库输入与评测范围

固定仓库评测只为有参照的仓内目标计分。区分参照工具读取的配置和实际提交给 CodeGraph 的材料，
才能解释缺少绑定的原因。

| 语料 | CodeGraph 的输入 | 独立参照 |
|---|---|---|
| [Go](go.md#go-语料与参照) | 所选 Go 源码和 `ModulePath` | Go 工具链使用原仓库的模块配置 |
| [Python](python.md) | 指定源码根下的 Python 源码 | CPython AST 和人工审定的有限绑定清单 |
| [TypeScript](typescript.md#输入与独立参照) | 源码及 workspace 清单和共享 tsconfig 给出的显式入口映射，另设纯源码对照 | TypeScript Compiler API 按原始 tsconfig 建立 Program |

[仓库评测入口](../../tests/verifier/evaluation/corpus_test.go)没有统一把原始清单作为 Document 提交。
清单字段由[格式参照](../../tests/verifier/evaluation/manifest_oracle_test.go)验证，外部使用、遮蔽和补料由[语义用例](../../tests/semantics/external_imports_test.go)验证。
排查 `unresolved_import` 时先核对实际提供的[项目上下文](../analysis.md#仓内目标与外部依赖)，不能把诊断总数直接计作仓内漏绑数。

## 依赖覆盖

TypeScript 对象字面量中，按需发布的属性通过 `relation_occurrences/declares/object_property` 单独计分。
分母来自编译器 AST 中的普通属性赋值和简写属性，排除已纳入声明契约的函数属性及计算键。
对每条声明边核对文件、目标和完整赋值范围，重复或范围错误都记为额外事实。
未读取的属性也保留在分母里，便于区分发布范围与错误绑定。

按声明边界从外向内检查仓内依赖。参照提供 workspace 归属时，跨文件分为跨 workspace 和同一
workspace 内跨文件。其他语料统一列出跨文件。文件内部单列。workspace 归属只用于评测分组。
模块导入按目标组织唯一对应的源码文件分组，多文件 package 继续按组织关系评分。

`summary.md` 按语言分别展示跨文件与文件内的结果。边界由参照中的使用位置和目标声明确定，
跨文件汇总包含同一 workspace 内跨文件和跨 workspace 两组。各项使用不同的分母。

| 指标 | 评分依据 |
|---|---|
| Symbol pair recall | 按跨文件的来源声明 → 目标声明去重。重复出现的直接依赖取最强置信度，分别报告 exact、至少 constrained、全部三个门槛下的召回率 |
| Cross-document targets | 以使用位置衡量跨文件引用和调用。召回率按参照中指向其他文件的目标计数。精确率按图中指向其他文件的候选计数，包含参照目标在本文件而图给出跨文件候选的情况 |
| Dependency recall | 仓内引用与调用按来源 Document → 目标声明去重。原图中同一文件到该目标的任意直接使用即可命中，包括 `uses`。仅有导入或导航关系不计入 |
| Reference recall | 对参照可确定的仓内引用，标识符的源码位置和声明目标都必须匹配。同一声明在另一个位置命中不能补足本处引用 |
| Call recall | 参照能静态确定的仓内调用。`calls` 必须同时匹配调用表达式范围和目标声明。仅有读取或其他位置的调用不能计入 |
| Target precision | 在有仓内参照的引用和调用位置，正确目标命中数除以命中数与额外目标数之和，包含各置信度。未发布任何目标的位置只影响召回 |
| Complete call evidence | 已命中的调用中，有非空依据、合法置信度、有效的可选证据范围，且最强证据与边置信度一致的比例。该项检查证据完整性，无法独立验证推导过程 |

同一符号对可能在多个位置出现。即使一个位置已经命中，另一个位置漏掉目标或给出多余候选，
也会影响 `Cross-document targets`。每个位置按声明身份去重，引用和调用分开评分。
参照目标沿用 Symbol pair 的声明范围，包含可独立定位的属性和方法签名。
未知目标、动态派发和无法比较的声明（例如对象字面量的键）不进入精确率分母。
`Other targets` 表示与参照不一致、需核实的候选，`Unassessed` 记录缺少参照或目标位置的候选。

[符号对评测](../../tests/verifier/evaluation/symbol_pairs_test.go)从独立参照的仓内调用和引用出发，
取包围使用位置的最内层可识别声明作为来源。来源和目标都接纳有独立名称位置的属性声明、参数属性和方法签名。
这些成员可以超出原有声明范围评分契约，因此符号对与下方按位置计分的指标分母不同。普通对象字面量的键不单独拥有初始化表达式中的引用。
[TypeScript 具名函数签名](typescript.md#评分与边界)还可以作为来源，分别核对各签名中的类型依赖。
顶层语句、并列且无法唯一确定的来源另计。导入、包含关系和同文件中的另一个调用者都不能替代期望的边。
`missing_symbol_pair` 保留来源名称位置和目标声明键。基线比较逐对检查，新增命中无法抵消既有符号对的丢失。
参照覆盖有限，符号对之外的边无法据此判为误报。目标精度仍按有独立参照的使用位置计算。

`FactCall.Location` 表示完整调用表达式，`NameLocation` 表示被调名称的 token。参照分别检查两者。
例如 `a.reader.load(load)` 的调用目标只能回填到选择器 `load`，实参按自己的绑定计分。
间接调用中，函数变量、形参或字段的名称绑定由其读取证据提供，调用关系单独保留实际目标。
旧产物没有名称位置时，评测只采用调用范围内名称及接收者均匹配的唯一引用。
读取、写入等其他角色由独立语义用例验证。见[绑定评测](../../tests/verifier/evaluation/semantic_projection_test.go)和[分层用例](../../tests/verifier/evaluation/boundary_test.go)。

同一批仓内引用与调用还提供两层独立的检查。

| 指标 | 参照中的有向端点对 |
|---|---|
| `boundary/document_pairs` | 使用位置所在文件 → 目标声明所在文件，排除同一文件 |
| `boundary/directory_pairs` | 上述两份文件各自的直接父目录，排除同一目录，仓库根目录记作 `.` |

每层独立去重，方向相反的依赖分别计数。评测直接查询发布图中的 `depends_on`，
只要相同方向的直接边存在就算命中。例如某次调用漏绑，同一文件中的类型引用仍可支撑文件边。
反过来，即使 Symbol 命中，投影未发布对应的边也会计为该层的缺口。
单独的模块导入不扩充以上分母。继承、资源引用等其他依据也能支撑依赖，因此这里只评召回率。
这些指标只涵盖参照可判断的仓内目标，不能直接证明运行时调用或测试覆盖。

`report.json` 的 `evaluation.measurements` 以 `boundary/` 分组并参与基线比较。
`missing_dependency/` 记录整份文件都未命中的跨文件依赖，可按边界和声明类别定位。
`missing_document_pair` 和 `missing_directory_pair` 分别记录未命中的文件对和目录对，
`site.path` 是使用方，`expected` 是依赖目标。
Analysis admission 保留率另行比较完整图与裁剪图，不参与参照命中率计算。

## 诊断归因

[级别验收](levels.md)使用独立参照的声明、符号对和使用位置。`evaluation.remarks` 分别统计 Passed、Missed 和 Analysis。`diagnosticGroups` 保留诊断和两类有位置的备注，便于追溯未命中的原因。

每个仓库的 `summary.md` 和 `report.json` 同时给出语义使用统计与[诊断分类](../analysis.md#诊断分类)。
`evaluation.diagnosticCategories` 直接统计本次构建的诊断，包含零值，分类不读取独立参照。
[归因](../../tests/verifier/evaluation/diagnostics_test.go)按诊断码和原因分组，分析器自身的目标归属与解析状态单独统计，
再按文件、UTF-8 字节范围和操作匹配独立参照。未匹配的位置归入 `unassessed`。
TypeScript 使用引用声明或调用签名区分同文件、跨文件、标准库、外部库、支持文件、混合与未知。
仓内调用再区分有函数体和仅有签名。签名可解释诊断，无法单独证明运行时目标。

固定语料沿用原项目配置与仓内 workspace，不安装目标项目的第三方依赖。
缺失类型导致的未知不能自动归为外部。使用本地已安装依赖的抽查要单独报告。
基线身份一致时，`delta` 汇总诊断分组和各级工作量变化。阶段耗时是语义分析、选择和发布的实测时间之和，
不含获取材料和语法提取。时间和诊断变化只供观察，回归判断看依赖、目标及其证据。

## 命中与误连

`found / expected` 表达召回；`unexpected` 保留无法对应参照的输出。声明整体口径与契约口径同时
展示，避免缩小支持范围掩盖真实缺口。关系的目标命中率也不代表所有这些绑定形式都已被库承诺支持。

关系按 exact、constrained、speculative 分别记录命中、其他目标和未评估数量。
exact 的其他目标属于错误绑定，维持严格失败门禁；较低档的其他目标需结合规则审定。
目标集合最大大小覆盖所有档位，独立于 confidence，防止通过扩大集合掩盖质量退化。
比较实现变更时分别核对节点、端点、种类与 occurrence 的变化，以及相同关系的分级变化；
不能把重分级解释为目标召回提升或退化。

函数变量调用、接口动态分派等没有完整静态运行时答案的调用保持未评估。外部依赖目标不纳入内部
目标召回分母；但如果误连到本仓库目标，仍能发现与编译器答案的差异。

未命中的内部目标按同位置的关系诊断、文档级诊断和静默遗漏分别统计。诊断数下降不是通过条件。
Package/Module 使用独立来源身份、名称、限定名和完整贡献文件集合核对；declares、contains、
已支持的源码模块 imports，以及内部引用/调用的来源和发生位置由 `relation_occurrences/*` 单独评分。
Go 接收者归属来自 go/types；同组字段是兄弟成员。Python 包树来自源文件与 initializer，
只在明确源码包布局下评估 import 目标，不把纳入语料的目录误当搜索根。TS 模块 import 目标来自编译器。
组织评测不读取生产 Organizer，也不复刻 CodeGraph ID。类型关系、符号转导入、Evidence 的推导语义、
marker 与运行时完整调用图仍未评估；Evidence 合并、置信派生和复制隔离由库契约测试覆盖。

查询验证将节点和关系的 Cypher 投影与公共访问器逐项比较。这证明已发布证据可以读出，不把两个
CodeGraph 接口相互一致当成语义正确的 ground truth。

## 执行与证据

从仓库根目录执行。首次使用 TypeScript 参照先安装锁定的编译器依赖。

```sh
make setup-typescript-corpus             # 首次安装锁定的 TypeScript 编译器参照
make lint test build                     # 库测试和评测器本地契约；真实仓库评测显示 skipped
make eval                                # 三语言统一评分表与证据；所有固定仓库
make test-corpus                         # 同一评测入口，允许下载源码及 Go 依赖
make test-python-corpus                  # python-stdx、agentue、pydump-analyzer，仅静态分析源码
make test-typescript-corpus              # Doctor 与 Pi，仅静态分析源码
make test-corpus CORPUS=go-stdx,agentgo    # 精确选择语料
```

只加载源码、类型检查和构图，不执行目标仓库的 init、业务测试或服务。每仓最多运行五分钟；构图与
查询有显式预算。无需模型凭据、数据库或 Kubernetes 环境。普通 Go 测试仍需要其正常的模块依赖缓存。评测器的 Python 契约测试需要 CPython 3.11+；
`make fix` / `make lint` 还需要 PATH 中的 Ruff。`PYTHON` 可指定解释器路径。TypeScript 参照契约需要
Node.js 20+、npm 和锁定的 TypeScript 5.9.3；安装入口只安装评测器依赖，不安装目标应用依赖。

`make eval` 复用同一 corpus 评测，支持 `CORPUS`、`PYTHON`、`NODE` 和基线参数。
终端及 `.corpus-results/summary.md` 按语言并列展示三个维度，`summary.json` 保留分项计数与比率：

| 维度 | 核对内容 |
|---|---|
| 符号与语法事实 | 声明类别、名称与范围；引用、调用表达式和 import 的发生位置 |
| 调用与引用目标 | 内部目标命中率、已评分 exact 边的正确率、错误目标与未知／动态／外部目标数量 |
| 代码组织 | Package/Module/Namespace 的身份及贡献文件；Document 的 `in_namespace`；组织节点间的 `contains` 嵌套 |

组织嵌套的分母单独计算，不与大量普通声明成员边混算；比较包含端点、种类和发生位置。
Go 以 module/package 组织，Python 以已知包与子模块组织，TypeScript 源文件模块不因同目录而成为父子。
统计中的源码位置来自独立参照，图中 Node ID 不作为标准答案。符号与组织节点、目标和组织关系从图读取；
语法发生位置仍复用已有 Extractor Facts 评分，报告明确区分两者。

汇总先累加同语言各仓的计数再计算百分比，不平均仓库百分比，也不把不同维度拼成一个“总体准确率”。
事实匹配率为 `found / (found + unexpected)`，召回率为 `found / expected`；额外语法输出是待核对的参照差异，
不能直接认定为误报。契约内声明只报告召回，避免杜撰其未匹配输出分母。零分母显示 N/A，JSON 比率为 null。

报告只聚合本轮所选仓库，列出 measured/selected 与失败状态；不会扫描旧产物目录补数据。
运行开始写入 running 状态，正常结束后更新为 measured、failed 或 error。质量门禁失败保留测量结果，
加载／解析失败保留错误且退出非零。没有被选择的语言不视为通过。
Python 的 `ast` 是[标准库](https://docs.python.org/3/library/ast.html)，但不提供完整跨模块绑定答案；
当前关系评分限于审定样本。TypeScript 当前固定仓库不代表独立 JavaScript 语料覆盖。
Go 适配器与参照侧共用标准库编译器组件，评分衡量的是图中表达与独立采集结果的一致性。

默认产物在 gitignored `.corpus-results/<repo>/`，可通过 `CORPUS_REPORT_DIR` 指定：

- `summary.md`：本轮执行状态、主要指标及证据入口。
- `report.json`：输入范围、版本/构建信息、评测器摘要、分项计数及全部差异。
- `oracle.json`：独立参照，保留每个定义、使用位置、目标和未评估原因。
- `graph.json`：实际节点、关系、单文件事实与局部诊断。`dependencies` 保存查询得到的文件和目录依赖端点 ID。

报告的执行状态 `measured` 表示完成测量，评测 verdict `measured` 表示尚未作全面质量认证。
错误 exact 目标使 verdict 为 `failed` 并使测试退出非零。没有错误 exact 也不能推出“完备”，
必须同时阅读召回与未评估范围。失败报告及原始证据仍保留。

## 跨文件依赖保留率

重新构图时，评测复用同一份 Facts 和解析上下文，分别检查分析范围和发布范围。重评历史产物时不补算这些指标。

**分析目标**。保持准入策略不变，对照 `O2` 与 `O1`。
从 Symbol Graph 中提取跨文件语义依赖，按关系 ID 逐条核对两端、类型、位置、置信度和全部证据。
新增、缺失或变更都会使评测失败。`report.json` 的 `projection.matchedRelations` 记录匹配数，
`projection.levels.O1` 和 `projection.levels.O2` 分别记录 Uses、FlowSteps、TypeSteps、节点和关系数量。
评测还通过同一条 Cypher 查询比较两个级别发布的全部 Document 和 Directory 有向 `depends_on` 端点对。
这一步覆盖只有导入、没有显式符号使用的文件依赖。`projection.matchedDocumentPairs` 和
`projection.matchedDirectoryPairs` 分别记录匹配的文件对数和目录对数。
一致性只能证明这个语料上的依赖得到保留，目标正确性仍需独立参照验证。

**发布范围**。固定 `O2`，比较完整图和 `AnalysisAdmission()`，关闭两者的材料过滤差异。
评测逐条核对跨文件语义依赖，保留目标、操作、位置、置信度和全部证据。被省略的普通局部变量或常量
可以把初始化依赖交给直接外层声明，被捕获的绑定仍需独立保留。对 Document 和 Directory 再比较全部
有向 `depends_on` 端点对。任一层新增、丢失或错配都会让评测失败。

各仓库 `report.json` 的 `projection` 记录完整图和分析图的节点数 `fullNodes`、`nodes`。
为便于比较使用位置的保留率，`total` 和 `retained` 单独统计 `uses`、`calls`、`reads`、`writes` 和
`uses_type`，按使用位置、目标声明 ID、关系种类和置信度去重。逐条检查还覆盖继承和覆写等其他直接依赖。

## 按需调度评测

[Scheduler](../scheduler.md) 选择的文档能多快支撑目标调用关系？用固定的
[Doctor](../../tests/corpus/projects/typescript/doctor/scheduler.json) 和
[Pi](../../tests/corpus/projects/typescript/pi/scheduler.json) 查询比较策略，见[首次测量](../../tests/corpus/history/typescript/scheduler.md)和[按导出名筛选后的取舍](../../tests/corpus/history/typescript/scheduler.md#按导出名缩小调用者的编译范围)。

```sh
make setup-typescript-corpus
make test-scheduler
make test-scheduler CORPUS=pi CORPUS_REPORT_DIR=/tmp/pi-scheduler
```

每个项目的 `scheduler.json` 用路径和函数限定名固定起点。Verifier 在独立 Session 中用同一快照、
workspace 映射和分析级别执行单批 `All`，从唯一声明取得字节偏移和参照边。
`Callers` 取指向它的 `Calls`，`Callees` 取从它发出的 `Calls`。同一对符号间的不同调用点分别计数。
这个对照衡量按需分析能保留多少全量结果。判断两者共同漏掉或误连的调用仍需[独立参照](#依赖覆盖)。

每个查询分别在 O1、O2 下运行，`MaxDocuments` 依次取 8、32 和该项目的文档总数。
每个预算都新建 Session 执行 `cold`，随后在同一 Session 重复原请求得到 `repeat`。
文档上限会影响调度决策，因此每档预算都实际执行。受限请求可能只缓存部分提取结果，
只有完成的反向索引才能复用。

报告写入 `CORPUS_REPORT_DIR/<项目>/scheduler.json`，默认根目录为 `.corpus-results`。
准备归档、加载源码、计算 workspace 映射和运行 `All` 的工作均在计数范围外。

| 指标 | 口径 |
|---|---|
| Documents Read | `reads` 统计本次请求对 `DocumentSource` 的调用次数，`distinct` 按路径去重。反向扫描和随后编译可能重复读取同一文件，缓存命中无需读取 |
| Documents Compiled | `compiled` 取最终发布的 `Report.Documents` 长度。只为索引读取的文件、未发布的批次和重复求解次数均不计入 |
| Publication work | `publications` 为回调次数，`publishedDocuments` 为每次发布的累计文档数之和。例如依次发布 1、3、7 份，最终范围为 7，累计为 11。增量复用会减少实际求解，这个和只反映发布规模 |
| Elapsed time | `elapsedNs` 从调用 `Stream` 起计至返回，单位纳秒。含读取内存中的源码、调度、构图和回调检查，不含创建 Session 和准备参照 |
| First Edge | `firstEdge` 记录首次发布任一参照边时的三项文档计数及从调用开始到该次回调的 `elapsedNs`。未命中为 `null`，重复查询可能读 0 次就命中 |
| Coverage@Budget 与 Final Coverage | 每档用最后一次发布中与参照重合的 Relation ID 数 `matched` 除以 `expected`。完整预算给出最终覆盖率。额外边单列为 `extra`，中间已撤回的边不计入 |

`status` 描述请求进度。文档预算耗尽且已有发布时保留 `partial`，即使恰好命中全部参照边也保留该状态。
查询起点无效、参照为空、完整预算未完成或发生其他执行错误时，评测失败。对每次 `complete` 的冷查询和重复查询，Verifier 在计时结束后逐条比较同级别 `All` 的调用关系，
调用点、置信度或证据有差异也会使评测失败。`partial` 只记录覆盖差异。

## 分析级别与增量补料基准

[BenchmarkAnalysisLevels](../../tests/verifier/evaluation/level_benchmark_test.go) 使用固定的 TypeScript 工程。
`-corpus` 可选 `doctor`、`pi` 或两者。每个项目只提取一次 Facts，各场景共用同一组文档、顺序和 workspace 解析上下文。

```sh
make setup-typescript-corpus
go -C tests/verifier/evaluation test -v -run '^$' -bench '^BenchmarkAnalysisLevels$' -benchtime=3x -benchmem -count=3 -corpus=doctor,pi
```

- `O0`、`O1`、`O2` 从创建 Batch 和添加全部 Facts 计时，直到三层图发布完成。
- `SupplementO1` 在每次迭代中先用新 Batch 构建前 N−1 份文档，再计量最后一份 Facts 的 `Add` 和随后的 `Analyze`。
  日志里的 `supplement` 给出追加路径。第二轮复用已提交的材料，仍对全部文档求解和发布。
  这个场景测量 `Batch.Add` 补料。`Session.Stream` 的[跨批次复用](../resource.md#跨批次复用到达定义)由[资源测量工具](resources.md)单独覆盖。

例如只测 Pi 补料，使用项目名和场景名筛选子基准。

```sh
go -C tests/verifier/evaluation test -v -run '^$' -bench '^BenchmarkAnalysisLevels$/^pi$/^SupplementO1$' -benchtime=1x -benchmem -corpus=pi
```

| 指标 | 统计范围 |
|---|---|
| `ns/op`、`B/op`、`allocs/op` | 每轮计时区间内的平均耗时、累计分配字节和分配次数。累计分配与峰值内存含义不同 |
| `analysis-ns/op` | 其中 Compiler 的平均执行时间，读取 `GraphReport.Analysis.Duration` |
| `flow-steps/op`、`type-steps/op` | 平均数据流和类型求解步数，反映预算计费工作量 |
| `nodes/op`、`relations/op`、`diagnostics/op` | 每组最后一次发布的节点、关系和诊断数量 |

下载、独立参照、解析、查询与摘要计算均在计时区间外。每组结束后，日志记录语料 commit、文档数和最后一次发布的 `digest`。
摘要与[资源测量](resources.md)共用实现，覆盖节点、关系、符号 ID、文档与目录依赖、文档清单、诊断和 Remarks，排除执行统计。
比较版本时固定 verifier、语料和运行环境，先核对相同项目和场景的摘要，再比较工作量和多组耗时。
同一次运行包含同一项目的 `O1` 和 `SupplementO1` 时，补料后的摘要必须与完整 O1 一致，否则基准失败。语义正确性仍由独立参照检验。

[Doctor 与 Pi 的 SCC 对照](../../tests/corpus/history/typescript/flow-order.md)记录了控制流求解顺序调整前后的测量。

### Doctor 历史测量

1.13.13 在 Doctor `2c6dd6edaf045ce126f3ad176d5036e68407561c` 的 578 份文档上使用相同的 workspace 解析上下文，
不设置 Admission。下表为 Apple M4 Pro、Go 1.26.0 上三组测量的中位数，每组构图三次。

| 级别 | 构图与发布 | 其中编译器执行 | 累计分配 |
|---|---:|---:|---:|
| O0 | 173 ms | 45 ms | 203 MB |
| O1 | 555 ms | 263 ms | 656 MB |
| O2 | 798 ms | 309 ms | 939 MB |

该样本的 15,182 条跨文件语义依赖在 `O2` 和 `O1` 中逐条一致。从 `O2` 切换到 `O1` 后，FlowSteps 从 796,373 降至 74,419，
TypeSteps 从 58,264 降至 58,262，说明这次主要节省了数据流传播和导航记录装配的工作，类型推导的范围基本不变。
上述耗时仅代表该样本，累计分配与峰值内存是不同指标。

从 1.13.16 起，`TypeSteps` 也包含[联合推导](../compiler/analysis.md#固定点求解)中的成员分析任务和成员候选。
升级时，若设置了自定义上限，应在同一批材料上重新测量 `analysis.GraphReport.Analysis.TypeSteps`。
跨版本比较耗时请使用上面的基准命令。

## 回归与语料维护

经审定的历史报告目录可显式作为基线，测试不会自动更新或接受基线：

```sh
make test-corpus CORPUS=go-stdx \
  CORPUS_BASELINE_DIR=/path/to/reviewed-report \
  CORPUS_REPORT_DIR=/path/to/new-report
```

报告 schema 3 分离三种身份：

- InputIdentity：仓库固定快照、profile 与材料清单及内容摘要。
- EvaluatorIdentity：评分/oracle 源码、工具链、实际 evaluator 依赖闭包。Go oracle 记录
  go/packages、项目清单解码器及其传递依赖的版本、校验和和所用源码摘要（本地 replace 的内容变化也可识别）；
  TypeScript 编译器依赖由锁文件与实际版本约束。项目配置按本次评测的项目单独计算摘要。
- SubjectIdentity：被测 CodeGraph 的 revision、改动摘要、源码摘要及构建依赖信息。

比较要求 InputIdentity、EvaluatorIdentity 和 schema 一致，允许 SubjectIdentity 改变。
单独升级 parser 不会再误判为 oracle 变化；如果升级同时改变 oracle 的共享依赖，则仍拒绝比较。
独立参照的分母变化会拒绝比较。调用证据只评估命中的目标，其样本数必须等于同一边界的调用命中数。
命中数增加时，完整证据数不能减少，证据不完整的调用数不能增加。
召回下降、额外输出增加、错误 exact 增加、候选膨胀或静默目标缺口增加会触发回归门禁。
跨文件引用还按使用位置和目标声明逐项比较。`missing_target/references/` 的 `boundary` 标出来源和目标
之间的边界。即使总命中数不变，新增一处跨文件缺口也会触发回归。原有缺口只改变诊断类别时，
位置和目标仍相同，静默缺口数量由原有规则独立检查。
错误 exact 的零容忍条件独立存在，不能通过接受失败基线将其绕过。

参照或评分规则变更后先审定新的测量；不能把口径变化解释成库质量变化。升级固定仓库也应独立进行。
真实语料发现的差异先核对参照和源码，再缩减为人工可审定的契约用例。没有足够证据的差异保持待审。

参照器自身的契约覆盖错误目标注入、删除输出后分母不变、动态分派未评估、字段键与类型同名、链式
调用与导入别名、类型加载失败、输入平台过滤、基线身份漂移及压缩包路径边界。

组织节点使用 `organizations/*` 分母，不混入源码声明分母。删除某个 occurrence、改错组织身份、
重复一条关系的破坏性用例验证评分器不会靠端点去重掩盖错误；Python 包嵌套与 TS 编译器模块导入
有独立 oracle 契约。

### 显式重评旧产物

修改 oracle 或 schema 后，可以显式用当前 oracle 重新评分历史 `graph.json`，输出到新目录：

```sh
make test-corpus CORPUS_REEVALUATE_DIR=/path/to/original-report \
  CORPUS_REPORT_DIR=/path/to/reevaluated-report
make test-corpus CORPUS_BASELINE_DIR=/path/to/reevaluated-report \
  CORPUS_REPORT_DIR=/path/to/new-report
```

重评仍校验输入身份，并重新生成独立 oracle；不重新运行旧版 CodeGraph。
新报告沿用原 SubjectIdentity，记录原 graph/report 的 SHA-256。schema 1 的单 Basis 只在评测器
读取旧产物时转换为一条 Evidence；库 API 不保留兼容字段。原报告与原图保持不变。
schema 1/2 的 candidate 仅在评测器中保留为历史未分级档，不根据 Basis 强行映射到新三档；
本版重新构建的图只产生四个当前值；schema 3 的重评报告需保留来源才能继续读取历史档位。
三档统计不会混入历史 candidate。
跨 schema 基线必须显式重评；总目标命中、其他目标和目标集合规模仍可比较。
重评时，若旧图缺少 `dependencies` 或该字段为 null，文件对和目录对均标为未测。
空数组则表示查询没有返回依赖，参照中存在的端点对全部计为遗漏。

关系与组织模型的六仓比较见 [0.8 评测记录](../../tests/corpus/history/semantic-contracts.md)；
历史四档 confidence 的拓扑与分级对照见 [0.9 评测记录](../../tests/corpus/history/confidence-tiers.md)。

## 固定 Doctor 语料的发布成本

使用项目固定的 Doctor `2c6dd6edaf045ce126f3ad176d5036e68407561c` 源码，选取评测 profile 的
四个源码目录中 575 个非声明 TypeScript 文件。比较 CodeGraph `50c5a1a` 与选择后装配的版本 `706caaa`，使用相同
AnalysisAdmission、500000 节点和 1000000 关系额度，独立进程顺序运行三组；下表为中位数。

| 指标 | 构图后裁剪 | 选择后装配 |
| --- | ---: | ---: |
| 发布节点 / 关系 | 9163 / 55712 | 9163 / 55712 |
| 构建耗时 | 1.226 s | 0.753 s |
| 构建累计分配 | 1.568 GB | 1.185 GB |
| 进程峰值 RSS | 720 MB | 636 MB |

六次运行的节点、关系和诊断序列 SHA-256 均为
`1230832977712646063602d4a2afd73ce59c228d14342427837e99371c1d706d`。
将发布节点额度改为 10000 时，旧实现触限，新实现仍发布相同的 9163 个节点且不生成 occurrence。
新实现分析了 25185 个内部实体、114981 条使用记录及 111442 条关系。

累计分配覆盖 Analyze；峰值 RSS 通过 macOS time -l 记录，包含输入加载及结果摘要计算。
这些数值只描述该固定语料和本机测量，不是跨机器性能承诺；图语义仍由独立参照与回归验证。
