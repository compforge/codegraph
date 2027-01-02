# 语言案例

[tests/cases](../../tests/cases/) 中的每个案例用一组源码和一份 `case.toml` 说明 CodeGraph 应该产生的结果。案例通过公共 API 构图，
默认使用 `Options{}`，声明[分批分析](#分批分析的一致性)预期的案例还会分别验证 O1 和 O2。Go 依赖已就绪后可以离线运行，无需安装示例项目的依赖、启动解释器或下载真实仓库。

## 运行

从仓库根目录执行。`CASE` 匹配完整目录段，两个条件同时提供时取交集。没有匹配项会失败。

```sh
make test-cases
make test-cases LANGUAGE=python
make test-cases CASE=go/calls
make test-cases CASE=go/calls/method-values
```

语言案例默认开启[阶段验证](../compiler/pipeline.md#阶段验证与调试)。调试单个案例时，`CASE_TRACE=1` 输出各 Pass 的耗时和工作量增量，
`DUMP_AFTER` 选择阶段，`DUMP_PATH` 可选填案例内的源文件路径。例如，下面的命令可以看到 `q.Send()` 通过接收者类型解析到 `Queue.Send`，
而 `copy()` 通过可调用值绑定指向同一方法。

```sh
make test-cases CASE=go/calls/method-values CASE_TRACE=1 DUMP_AFTER="call resolution" DUMP_PATH=app/use.go
```

常规 `go test ./...` 也会运行这些案例。需要对照编译器时，首次执行 `make setup-typescript-corpus`，
再运行 `make test-case-oracles`。它使用相同的 `CASE` 和 `LANGUAGE` 筛选规则，只运行[启用独立参照的案例](#固定语义场景)。

需要精确控制取消、预算或自定义补料流程时，使用
[公共 API 测试](../../tests/semantics/)。真实项目见[仓库评测](corpus.md)，选择验证方式见[验证策略](README.md)。

## 增量测试

`make test TEST_FILES="..."` 接受以空格分隔的仓库相对路径，保留 Go 的 race 检查。
`tests/cases/testdata/` 内的任一文件都选择所属案例，同一案例只运行一次。
日常迭代也可以直接用 `make test-cases CASE=...`。

```sh
make test TEST_FILES="tests/cases/testdata/typescript/properties/declared-captures/app/main.ts"
make test TEST_FILES="tests/semantics/typescript_flow_test.go"
```

Go 测试按所属包编译，纯测试文件可以按顶层测试名运行。RepoCLI 通过 `TEST_SYMBOLS` 提供函数名时，
[测试选择器](../../tests/testfiles/main.go)直接保留命中的 `TestXxx`。命中 helper 时才扫描同目录的
`*_test.go`，按标识符引用反查到顶层测试。跨文件调用、间接调用和传作回调的引用都参与选择。
多个入口取并集，使用带首尾锚点的 `-run` 表达式。相同名称可能多选测试。

```sh
make test TEST_FILES="tests/semantics/helpers_test.go" TEST_SYMBOLS="tests/semantics/helpers_test.go:query"
```

只有文件路径的混合测试文件、普通源码、失效的符号提示、解析失败、无法追溯到测试的 helper，
以及涉及 `TestMain`、`init`、包级共享数据或方法的引用，都会保留所属包的完整测试。
文件列表为空或有无法识别的文件类型时运行完整套件。
`repocli validate --plan` 可查看输入文件和符号提示，实际的 `-run` 表达式见执行日志。
若计划未包含改动的示例，用 `CASE` 单独验证。

## 添加案例

从真实仓库提炼案例时，保留决定语义的最少条件。先写出应该出现的目标，再只改变一个条件，检查旧目标是否消失。
例如[实例字段调用](../../tests/cases/testdata/typescript/calls/instance-fields/)只在两次操作之间增加一次实例替换。
一组正反例既能防止漏报，也能防止规则放宽后误连。设计依据见 [Compiler 的能力积累](../compiler/README.md#分析能力如何演进)。

1. 在 `tests/cases/testdata/<language>/<feature>/<case>/` 建目录。语言使用 `go`、`python`、`javascript` 或 `typescript`，TSX 放在 `typescript` 下。
2. 写能复现行为的最小源码项目。除了根目录的 `case.toml` 和已启用的 `oracle/` 配置，所有普通文件都以相对路径送入 `Analyze`，包括 `go.mod` 等清单。保留语法错误用例的原始内容，避免加入生成物和缓存。
3. 写明 `description` 和至少一项断言。用 `make test-cases CASE=…` 验证。目录自动发现，未知字段会报错。

例如，[Python 多继承](../../tests/cases/testdata/python/calls/multiple-bases/)要求调用保留两个独立来源。

```toml
description = "Keep both declarations from independent bases"
diagnostics = []

[[relations]]
source = "main.py#Child.entry"
kind = "calls"
expression = "self.run()"
targets = ["main.py#A.run", "main.py#B.run"]
basis = "inherited_method"
confidence = "constrained"
```

## 断言范围

- `[[symbols]]` 的 `name` 使用 `文件相对路径#限定名`，`kind` 使用公共节点类型，如 `Method`。所有符号引用必须唯一定位一份声明。同名声明可用名称所在的行号区分，例如[方法重载](../../tests/cases/testdata/typescript/calls/method-overloads/)中的 `api/store.ts:4#Store.add`。
- `[[relations]]` 用 `source` 和 `kind` 选定一个来源声明的一种使用关系（如 `calls` 或 `reads`）或[类型别名关系](../../tests/cases/testdata/typescript/types/direct-alias/) `aliases`。列全该组的所有表达式及各自的目标。遗漏、重复、多余目标都会失败。其他组不受约束。
- `expression` 按关系位置对应的源码原文匹配。调用包含实参列表，属性读取通常只写属性名。同组内用不同表达式区分位置。
  例如，[联合类型收窄](../../tests/cases/testdata/typescript/properties/variant-field/)用 `entry["note"]` 和 `entry.note` 分别断言条件和分支中的读取。
  重复的写法可拆到不同函数。若必须保留在同一函数中，可在 [tests/semantics](../../tests/semantics/typescript_filtering_test.go) 补充逐位置断言。
  `targets = []` 断言此处没有目标，见 [implements](../../tests/cases/testdata/typescript/calls/implements/)。
- 可选的 `basis` 要求每条命中关系恰有一条对应依据，`confidence` 检查关系的置信度。见 [Go 方法值](../../tests/cases/testdata/go/calls/method-values/)。
- 顶层 `diagnostics`、`missed`、`analysis` 分别断言诊断、未完成的绑定和已知分析边界。设置任一项即检查三组完整代码，未列出的组应为空。顺序无关，保留重复次数。全部省略则跳过检查。对照[循环继承](../../tests/cases/testdata/typescript/diagnostics/cyclic-inheritance/)和[动态接收者](../../tests/cases/testdata/typescript/diagnostics/dynamic-receiver/)。
- `[[callees]]` 用 `source` 指定目标声明，`reads` 按顺序列出默认首批大小下必须读取的文档。每个目标都从空缓存开始，
  同时核对目标 ID、完整状态、实际读取顺序和与全量图相同的直接调用边及证据。
  可选的 `extraRoots` 按顺序追加文档根，见[共享模块的依赖闭包](../../tests/cases/testdata/typescript/calls/dependency-closure/)。
  可选的 `gaps` 按源码顺序核对目标声明直接拥有的全部缺口代码。`gaps = []` 要求目标没有直接缺口，
  其他声明可以有缺口。见[嵌套函数](../../tests/cases/testdata/typescript/calls/finding-owners/)。
  见 [TypeScript 导入别名](../../tests/cases/testdata/typescript/calls/callee-imports/) 和 [Python 导入](../../tests/cases/testdata/python/calls/callee-imports/)。
- `[[callers]]` 用 `target` 指定被调用声明，`reads` 检查默认首批大小下的冷查询读取顺序，`documents` 检查最终图中按路径排列的文档。
  将目标的全部直接调用入边及证据与全量图比较。见 [TypeScript 重导出与同名遮蔽](../../tests/cases/testdata/typescript/calls/caller-imports/)。
- `[[callers]]` 和 `[[callees]]` 可用 `missedCalls` 核对[目标覆盖范围](../analysis.md#目标覆盖范围)内未解析的调用记录数。
  显式写 `0` 会检查没有这类记录，省略时不检查。见[同一声明的两个查询方向](../../tests/cases/testdata/typescript/calls/finding-owners/)。
- `[[callers]]` 和 `[[callees]]` 均可用 `deferredImports` 和 `missingImports` 按报告顺序列出最终发布中主动跳过与真正缺失的静态导入。
  声明任意一组会同时检查两组，省略的一组应为空。见[导入覆盖示例](../../tests/cases/testdata/typescript/calls/import-coverage/)。
- `[[documents]]` 和 `[[directories]]` 通过 `source`、`target` 路径检查有向 `depends_on`。`absent = true` 要求两端存在且没有这条边。见 [JavaScript 重导出](../../tests/cases/testdata/javascript/imports/reexport/)。

每个案例还会自动检查能定位到两端源码的直接依赖。跨文件时，文件依赖必须包含原始关系 ID；
跨目录时，两端文件所在的直接父目录也必须保留该 ID。同一文件或同一目录内的使用不能产生对应层的自依赖。

## 分批分析的一致性

包含 `[[callers]]`、`[[callees]]` 或 `[prefix]` 的案例会通过 [Session.Stream](../../tests/cases/goals_test.go) 检验增量分析。
O1 和 O2 各自以同级别、一次性分析所有文档的结果为基准。一次性分析和分批分析可能共享同一处语义错误，因此仍需保留源码目标断言。

- `All` 按路径正序和逆序读取，首批分别请求 1 和 2 份文档，最终都要覆盖全部文档。
- [调用查询](../../tests/cases/call_goals_test.go)分别以 1 和 2 为首批大小启动独立会话。每次发布都要能找到目标声明，最终只对照该声明的直接调用入边或出边及证据。
  `reads` 记录实际读取，允许同一路径出现多次。例如 [Go 的反向查询](../../tests/cases/testdata/go/calls/package-callees/)先扫描 `init/init.go`，读到调用方的空白导入后再读取它参与编译。
- 对所有目标，每批都按报告中的 `Documents` 独立构图，逐项比较节点、关系及证据、文件和目录依赖、去除耗时的报告。会话释放后再检查每份历史图。
  独立构图看不到原始目录中未参与求解的候选。比较时仅将带 `DeferredImport` 的分析备注按原始诊断重新归类，
  仍逐条比较代码、位置和原因。

若补入文档会改变先前的判断，可用 `[prefix]` 指定额外一次 `All` 请求的首批文档及其关系。首批应为非空真子集。
例如[同名星号导出](../../tests/cases/testdata/typescript/types/ambiguous-alias/)在首批只有一个可见目标。

```toml
[prefix]
documents = ["app.ts", "api.ts", "one.ts"]

[[prefix.relations]]
source = "app.ts#Item"
kind = "aliases"
expression = "Entry"
targets = ["one.ts#Entry"]
```

加入 `two.ts` 后，顶层 `[[relations]]` 要求撤回唯一的 `aliases` 边，并保留两个置信度为 `constrained` 的 `uses_type` 候选。

## 固定语义场景

[Verifier](../../tests/verifier/evaluation/case_oracles_test.go) 与快速测试使用[同一个案例加载器](../../tests/cases/loader.go)。
要增加独立对照，在 `case.toml` 末尾添加 `[oracle]`。例如 [Go 方法值](../../tests/cases/testdata/go/calls/method-values/case.toml) 使用下面的配置。

```toml
[oracle]
calls = 1
```

该案例有四次调用。Go 类型检查器能直接确认 `q.Send()` 的声明，另三次通过方法值或函数变量调用，
静态参照将其归入运行时分派。快速测试仍对四个目标逐一断言。独立参照只对一个可判定位置计分，
另外三个位置各计一次未评估，即使图上有多条候选边。

| 字段 | 含义 |
|---|---|
| `calls` | 必填。独立参照确定的仓内静态调用位置数，可为零。分母变化、错误候选或未审定的遗漏会使对照失败 |
| `references` | 可选。固定独立参照可评估的仓内引用数，要求每个位置命中目标，且没有错误候选 |
| `propertyTargets` | 可选。检查属性目标总数、命中数和多余目标，见 [TypeScript 案例](../../tests/cases/testdata/typescript/imports/alias-shadowing/case.toml) |
| `symbolPairs` | 可选。固定[跨文件符号对](corpus.md#依赖覆盖)的期望数量，每对都须达到 constrained 或更高置信度。见[重载签名归属](../../tests/cases/testdata/typescript/types/signature-owners/case.toml) |
| `checkShadowing` | 可选。打开后注入另一个 namespace 的同名错误目标，确认评分器能识别误连。案例须有这样的声明对 |

### 各语言的参照输入

- Go 从案例内的 `go.mod` 取得模块根和模块路径。参照通过 `go/packages` 加载各模块，CodeGraph 接收选中的文档与对应的 `Component.GoModule`。
- Python 使用 CPython 提取结构，在 [oracle/bindings.json](../../tests/cases/testdata/python/imports/alias-shadowing/oracle/bindings.json) 中记录人工审定的位置和目标。源码根是案例根目录。
- TypeScript 和 JavaScript 使用 [oracle/profile.json](../../tests/cases/testdata/javascript/imports/alias-shadowing/oracle/profile.json) 指定项目配置和源码范围。JavaScript 需开启 `includeJavaScript`。项目自身的 `tsconfig.json` 放在源码中。

`oracle/` 中的配置和答案留在案例目录，编译器在临时目录读取复制的源码。CodeGraph 只分析本次参照选中的文档。

### 执行与结果

```sh
make test-case-oracles
make test-case-oracles LANGUAGE=go
make test-case-oracles CASE=go/calls/method-values
```

若选定范围中没有开启对照的案例，命令会失败。默认在 `.case-results/` 写入 `summary.md` 和 `summary.json`。
每个案例有自己的目录，如 `go/calls/method-values/`，包含 `oracle.json`、`graph.json` 和 `result.json`。
可用 `CASE_REPORT_DIR` 指定其他位置。`make test` 也运行独立对照，默认不写报告。
`make eval` 和 `make test-corpus` 只运行真实仓库。案例配置和源码不参与真实项目的评测器摘要。

每组材料在单 worker / 四 worker 下分别逆序整批、逐文件及调用方优先提交，比较完整 Node、Relation、
Evidence 和诊断，并检查重复提交幂等与所有历史 Graph 不变。这是构建一致性检查，独立参照才负责
语义正确性。失败重试、取消、预算及跨快照拒绝由 Engine 的 Extractor、Session、Batch 契约测试覆盖。

`contracts=passed` 表示组织、绑定和构建行为符合场景契约，不表示每个静态目标都已解析。
Go 场景要求结构体的提升方法命中原声明。JS 和 TS 场景要求 `fn: () => run()` 中的 `run()` 命中导入的函数。
可选的 `oracle/known-call-gaps.json` 按唯一源码表达式记录尚未解析的调用。缺口仍保留在召回分母中，必须有对应局部诊断。
新增遗漏、静默遗漏和错误目标都会失败。缺口被修复后须审定并删除对应记录。
动态目标另列未评估，不加入这份缺口清单。
