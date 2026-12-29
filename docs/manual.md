# CodeGraph 使用手册

[README](../README.zh-CN.md#快速开始) 用单个文件演示了怎样查询函数的调用方。本手册从一次跨包改动开始，介绍如何选择输入、构图、核对依赖证据，以及在材料不完整时继续分析。

| 我想做什么 | 从这里开始 |
|---|---|
| 查一个库函数被哪些文件调用 | [从文件依赖追到调用位置](#从文件依赖追到调用位置) |
| 核对符号绑定、查看路径或查找调用方 | [选择查询方式](#选择查询方式) · [查询示例](backend/query.md) |
| 生成大纲、选择候选测试或做源码导航 | [选择分析目标](#选择分析目标) · [选择构图入口](#选择构图入口) |
| 让跨包导入指向仓内代码 | [准备材料](#准备材料) · [清单与构图上下文](#清单与构图上下文) · [仓内目标与外部依赖](#仓内目标与外部依赖) |
| 只分析部分文件，后续按需补齐 | [按种子扩展](#按种子-document-构建局部图) · [复用提取结果](#独立提取与构图) · [异步补料](#异步构建与补料) |
| 解释缺失的边或失败的构建 | [理解构建结果](#理解构建结果) · [诊断分类](#诊断分类) · [构建预算](#构建预算) |

## 从文件依赖追到调用位置

假设你要改动 `lib.Work`，需要找出直接调用它的源码位置。这个项目只有三个文件。
`go.mod` 给出模块名，`app/run.go` 导入库，`lib/work.go` 声明函数。三份内容都在内存中，路径相对于同一个快照根目录。

在已有的 Go 模块中执行 `go get github.com/compforge/codegraph`，把下面的程序保存为 `main.go`，运行 `go run main.go`。
Go 版本要求见 [go.mod](../go.mod)。示例里的 `rev-1` 是调用方给这批材料的标识。

```go
package main

import (
    "context"
    "fmt"

    "github.com/compforge/codegraph"
)

func main() {
    ctx := context.Background()
    docs := []codegraph.Document{
        {Path: "go.mod", Content: []byte("module example.org/demo\n")},
        {Path: "app/run.go", Content: []byte(`package app
import "example.org/demo/lib"
func Run() { lib.Work() }
`)},
        {Path: "lib/work.go", Content: []byte("package lib\nfunc Work() {}\n")},
    }
    g, report, err := codegraph.Build(ctx, "rev-1", docs, codegraph.Options{
        Level: codegraph.O1,
        Components: []codegraph.Component{{Root: ".", Manifests: []string{"go.mod"}}},
    })
    if err != nil {
        panic(err)
    }
    for _, d := range report.Diagnostics {
        fmt.Println(d.Location.Path, d.Code)
    }

    calls := make(map[string]codegraph.Relation)
    for _, r := range g.Relations() {
        if r.Kind == codegraph.Calls {
            calls[r.ID] = r
        }
    }
    for _, dep := range g.DocumentDependencies() {
        if dep.Target != codegraph.DocumentID("lib/work.go") {
            continue
        }
        for _, id := range dep.SourceRelationIDs {
            call, ok := calls[id]
            if !ok {
                continue
            }
            from, _ := g.Node(call.Source)
            to, _ := g.Node(call.Target)
            fmt.Printf("%s:%d  %s → %s  %s\n",
                call.Location.Path, call.Location.Line, from.Name, to.Name, call.Confidence)
        }
    }
}
```

输出如下。

```text
app/run.go:3  Run → Work  exact
```

这里的 `Document` 提供实际文件，`Component` 把模块根与已提交的清单关联起来。清单路径不会触发文件读取。
如果只有这个 Go 模块，直接提供这三份 `Document` 也能从 `go.mod` 取得模块身份。

读这行结果时，先看依赖方向，再看证据。

1. **找到使用方。** 文件依赖从使用方指向被依赖方。查谁依赖 `lib/work.go`，就筛选 `Target` 等于该文件 ID 的边。查这个文件依赖谁，则筛选 `Source`。
2. **核对关系。** 一个文件可以导入库却没有调用 `Work`。上面的程序用 `SourceRelationIDs` 回查同一张图的原始关系，只展示 `calls`。若库中有多个函数，还要核对目标声明的 ID。可用 [Cypher 查询](backend/query.md) 按名称、文件或路径缩小范围。
3. **返回源码。** `call.Location` 标记调用位置，`to.Location` 标记目标声明。输出中的第 3 行属于调用方。要展示源码片段，按路径取回对应快照的原始字节，用 `[StartByte:EndByte]` 切片。

试着在 `Run` 里再调用一次 `lib.Work()`。同一对文件仍只有一条直接依赖，原始调用位置会增加一个。
若要汇总目录之间的影响，使用 `g.DirectoryDependencies()`，它聚合文件所在的直接父目录。逐个查看发布的符号可用 `g.SymbolIDs()` 和 `g.Node(id)`。
三个层级的端点和证据见[图模型](backend/graph.md)。

**没看到预期的调用时**，先确认目标文件和导入它的文件都在本轮材料里，检查模块名和相对路径，再检查分析级别与[准入策略](admission.md)。
最后查看 [`report.Gaps()`](#分析备注)，区分材料缺失、静态分析能力和运行时才能决定的目标。部分材料中的空查询结果无法证明整个仓库没有调用方。

## 选择查询方式

如果工具要保存整张文件依赖表，用上面的原生接口就够了。要查特定函数、过滤关系或沿调用链走多跳，可以在同一张图上执行 Cypher。
例如在示例的 `main` 函数末尾加入下面的代码，直接按函数名反查调用方。

```go
rows, err := g.Query(ctx, `
    MATCH (caller:Function)-[:calls]->(:Function {name:$name})
    RETURN caller.name AS caller`, map[string]any{"name": "Work"})
if err != nil {
    panic(err)
}
for _, row := range rows {
    fmt.Println(row["caller"])
}
```

本例输出 `Run`。如果仓库里有多个同名函数，这条查询会命中多个声明。做精确导航时，先[定位声明](backend/query.md#读取调用与引用位置)，再用同一张图中的节点 ID 限定端点。

| 要回答的问题 | 建议 |
|---|---|
| 函数 A 是否沿调用链到达函数 B | 沿 Symbol 层的 `calls` 查询，限制最大跳数。两个文件互相依赖，并不意味着文件内任意两个函数互相调用 |
| 改动某个文件后先跑哪些测试 | 在 Document 层[反查候选测试](backend/query.md#从改动文件查找候选测试)，再回看原始关系，由调用方决定选测范围 |
| 哪些目录之间存在直接依赖 | 读取 Directory 层的有向边，再按[聚合证据](backend/query.md#回查聚合证据)定位具体文件和符号 |

**如何理解 `exact`？** 在提供的材料和支持的静态语义下，这处调用的绑定已确定。`constrained` 表示候选受已知证据约束，
`speculative` 表示证据较弱，例如只有名字匹配。聚合边保留最强的置信度，判断某一次调用时要看原始关系自身的[证据](backend/relations.md#relation-与-evidence)。

## 选择构图入口

一次构建分析同一快照内的仓库材料。调用方提供源码、相关清单与配置，CodeGraph 在这批材料中绑定依赖并发布只读图。
[局部编译](compiler/README.md#局部编译)适用于所有入口。已选好文件时直接用 `Build`，需要从候选中按依赖选择文件时再用 `BuildLocal`。

| 输入和目标 | 入口 |
|---|---|
| 已确定同一快照的全部或部分 Document | `Build` |
| 给定种子和候选，按依赖选择补充文件 | [`BuildLocal`](#按种子-document-构建局部图) |
| 自行提取、检查 Facts 或提供解析上下文 | [`Extractor` 与 `Builder.Build`](#独立提取与构图) |
| 分批提交材料并查看最新结果 | [`AddDocuments` 与 `Wait`](#异步构建与补料) |

所有入口共用同一套[语义编译流程](compiler/README.md)。每次成功发布都包含 [Symbol、Document 和 Directory 三层图](backend/graph.md)。

## 选择分析目标

`Options.Level` 在创建 Builder 时确定。省略该字段或使用空字符串时，默认执行 `O2` 完整分析。
按消费方所需的事实选择分析级别。三个级别都会发布三层图，各层可查询的事实取决于本轮分析。

| 消费目标 | 建议起点 | 需要的事实 |
|---|---|---|
| 展示文件大纲 | `O0` | 声明、归属和嵌套 |
| [从改动文件查找候选测试](backend/query.md#从改动文件查找候选测试) | `O1` | Document 之间的有向 `depends_on`，包括导入和跨文件符号依赖 |
| 导航到文件内的读写和调用位置 | `O2` | 完整的局部关系和源码使用节点 |

例如优先分析跨文件依赖时，可使用下列配置。

```go
graph, report, err := codegraph.Build(ctx, snapshot, documents, codegraph.Options{
    Level: codegraph.O1,
})
```

构建成功后，`report.Analysis.Level` 记录实际使用的级别。`O1` 会省略一部分局部读写和导航节点，
仍会推导跨文件调用所依赖的局部接收者和函数值。只需改变计算范围时可保持 `Admission` 为空。
若还要排除部分输入或只发布部分声明，再配置 [Admission](admission.md)，此时跨文件关系也可能随端点被过滤。

三个级别共享提取过程。比较计划时可向不同 Builder 提交同一份 Facts，再核对 `Uses`、`FlowSteps`、`TypeSteps` 和目标关系的证据。
详见[分析目标与执行计划](compiler/pipeline.md#分析目标与执行计划)。

## 准备材料

调用方负责获取同一快照的材料，将完整源码放入 Document.Content，并提供快照内的逻辑路径。
路径不必对应本地文件，但需要为语言识别和相对导入提供上下文。
源码、项目清单、无 grammar 材料和 gitlink 的处理见 [Document 契约](document.md)。

将相关清单和配置作为普通 `Document` 一起提交。下面的 `mainGo` 和 `workGo` 是同一快照中的完整文件内容。
即使源码直接从 Git 读取，也可以保留模块根和包目录的相对位置。

```go
documents := []codegraph.Document{
    {Path: "go.mod", Content: []byte("module example.org/app\n")},
    {Path: "main.go", Content: mainGo},
    {Path: "lib/work.go", Content: workGo},
}
```

若 `main.go` 同时导入 `example.org/app/lib` 和 `fmt`，`go.mod` 为前者提供模块身份。
`lib.Work()` 可以绑定到 `lib/work.go` 中的声明。分析 `fmt.Println(lib.Work())` 时，无需提供 `fmt` 的源码。

`Extract` 提取单 Document 事实而不发布图状态，适合构图前探索 import 或其他线索。
这些 Facts 用于生产侧选择材料和提供组件和导入证据，语句线索的语言覆盖见 [语言能力](frontend/README.md)。
同内容的后续构建复用提取缓存。消费侧从已发布 Graph 的 Node + Relation 读取代码事实；
outline、声明文档展示和调用链等结果均从图生成。

## 清单与构图上下文

同一份快照可以包含一个或多个项目。调用方可根据 DocumentTag 和工程布局选择相关清单、
构建配置与源码。CodeGraph 在绑定前组织这些材料，按实际引用跨目录连接声明。
文件归属哪个 Component、哪些测试应当运行由消费方决定。

| 问题 | 通用机制 | 语言或格式规则 |
|---|---|---|
| 快照提供了什么 | 按路径接纳材料，保留来源和声明位置 | Go 用 module 路径标识模块，JS/TS 用包名查找入口，Python 的打包项目名可能与 import 名不同 |
| import 指向哪里 | 用文件、位置及绑定标识匹配导入，显式空候选也有效 | Go 使用最具体的模块路径，JS/TS 按入口和输出布局查找文件，Python 按包与模块规则查找 |
| 能确定到什么程度 | 只绑定已接纳的目标，保留证据和置信度，缺失与歧义可诊断 | 语言适配器判断何时可认定为外部引用、哪些候选可参与绑定 |

`project` 适配器按文件格式提取事实。`Manifest` 保留项目名称、版本等显式声明，
内部的 `ImportConfig` 保留解析导入所需的配置。例如，`package.json` 同时提供包名和入口，
`tsconfig.json` 只提供输出布局。语言适配器结合当前快照解释这些事实，确定导入目标。

声明依赖与提供身份是两种证据。某个依赖可以由同仓另一个模块提供。即使没有 import，
同一 Go package 也可能跨文件引用。配置只参与定位，具体 Symbol 仍由导出和使用点绑定。
更换快照或补充材料时重新建立解析上下文，单文件提取缓存不保存跨文件选择。

完整图直接提交相关 Document 即可。按需构图的调用方可先用 Extractor 提取配置和种子文件的 Facts，
再用 `NewImportResolver(paths, configs...)` 在同一快照的候选路径中查询 JS/TS 的配置映射。
`Resolve(document, imp)` 命中时返回 ImportResolution，可据此选择补料并填入 Options.Imports。
未命中时继续使用语言默认规则。候选路径不会触发读取，也不会提前创建图节点。

## 仓内目标与外部依赖

构图目标是仓内声明之间的依赖。**清单帮助确定仓内范围，调用方无需提供第三方库或标准库源码。**
CodeGraph 不下载依赖。若候选集已经包含依赖源码，由调用方在提交前排除，或使用
[`AnalysisAdmission()`](admission.md#材料准入) 排除带 `dependency` 标签的材料。默认 `Admission: nil` 接纳所有提交材料。

[准备本轮上下文](../internal/frontend/scope.go)时，语言规则结合导入位置、清单和可见材料判断归属。
同仓的另一个模块可能正是所需依赖。仅凭 import 名称或清单中的依赖声明无法确定目标在仓外。

| 语言 | 判断依据 | 仍需尝试仓内绑定的情况 |
|---|---|---|
| [Go](../internal/frontend/golang/external.go) | 导入方的模块已知时，检查本轮全部 `go.mod` 和模块提示 | 其他已提供模块、相对导入、属于仓内模块但尚缺文件的路径 |
| [JS / TS / TSX](../internal/frontend/ecmascript/module_resolver.go) | 所在目录或祖先的 `package.json`、仓内包名和入口映射。TS / TSX 也可用[声明环境](frontend/typescript.md#声明环境)中的精确模块名。`node:` 可直接识别 | 相对路径、仓内 workspace 包、显式映射及尚不能排除的路径别名 |
| [Python](../internal/frontend/python/external.go) | 所在目录或祖先的 `pyproject.toml` 和本轮可见的顶层模块、包 | 相对导入、已有模块或包、显式映射和已提供的 gitlink 边界 |

只跳过能归为外部的使用。`fmt.Println(lib.Work())` 仍要解析实参里的 `lib.Work()`。
同名局部变量遮蔽导入时，按实际绑定处理。缺少上下文时保留不确定性。补入模块或配置后重新判断，
先前没有仓内目标的调用也能获得绑定。见[外部导入与补料测试](../tests/semantics/external_imports_test.go)。

完整图可保留外部 `Import` 和 `CallSite` 的源码位置，既不创建外部声明，也不将已识别的外部目标计为未解析缺口。
外部调用、引用与类型关系计入 `RawUses`，被排除的语义候选不消耗 `Uses`。
导航记录是否发布由[分析计划](compiler/pipeline.md#分析目标与执行计划)和[发布策略](admission.md#发布实体选择)共同决定。

## 按种子 Document 构建局部图

`Build` 已支持仅提交部分 Document。需要从一批候选材料中挑选补充文件时，用 `BuildLocal`。
例如调用方掌握同一快照的 doc1、doc2 和一些可能相关的文件，想保留两者之间的调用路径。

```go
g, report, err := codegraph.BuildLocal(ctx, snapshot, []codegraph.Document{doc1, doc2},
    codegraph.DocumentExpansion{
        Policy: codegraph.BetweenSeeds,
        Candidates: candidates,
        SourceKinds: []codegraph.RelationKind{codegraph.Calls},
        MaxHops: 2,
        MaxAdded: 8,
    }, codegraph.Options{})
if err != nil { return err }
fmt.Println(report.Added, report.Omitted, g.Report().Documents)
```

| Policy | 补入哪些 Document | 适用场景 |
|---|---|---|
| `SeedsOnly`（默认） | 无，忽略候选 | 已明确分析范围 |
| `BetweenSeeds` | 不同种子之间连续有向依赖路径上的中间文件，默认最多两跳 | 解释多处改动如何协作 |
| `DirectDependencies` | 种子直接依赖的文件 | 检查下游实现和契约 |
| `DirectDependents` | 直接依赖种子的文件 | 检查上游调用方 |

例如 `doc1.A → doc3.B → doc2.C` 使 doc3 入选。若两端只共同调用 doc3 中的函数，
`DirectDependencies` 会选择 doc3，`BetweenSeeds` 不会。路径在下一个种子处结束。
直接补料的 `SourceKinds` 默认接受语义依赖和已定位到文件的导入，可用 `[]codegraph.RelationKind{codegraph.Imports}`
只选直接导入。使用 `[]codegraph.RelationKind{codegraph.Uses}` 时，已细化的依赖也会参与补料，单独的导入不参与。
`BetweenSeeds` 要求中间声明连续，导入和别名不能拼成声明路径。
`Aliases` 用于导航，不作为补料条件。

**补充上限。** `MaxAdded` 限制最终补入的不同文件数，种子不占额度，共享文件只计一次。
零值沿用构图预算，不额外限制数量。要禁用补充，选择 `SeedsOnly`。负数无效。
额度有限时优先短路径，再比较路径中最弱一条边的置信度，最后按文件路径稳定排序。
只有剩余额度容得下整条路径所缺的文件时才补入，否则继续考察其他路径。
`report.Omitted` 列出因额度未入选的相关文件，排除无关候选。该上限不减少探索阶段的输入。

**范围与成本。** 调用方提供同一快照的种子和有界候选集。可以利用导入解析、包成员清单或反向索引
准备候选。CodeGraph 不读取磁盘，未提供的文件无法补入。未发现上游仅说明本轮材料中缺少证据。
探索阶段对种子和候选一起构图，所有准入候选都可能被解析，候选集不宜直接使用整个仓库。
无需探索时直接走 `Build`。如调用方已有覆盖这些文件的图，可以直接使用[Cypher 查询](backend/query.md#查询三层图)。

**证据与预算。** `report.Exploration` 记录探索图的范围和诊断，`Added` 记录按策略选中的非种子路径。
缩小范围后复用提取缓存并重新绑定，最终关系以返回的 Graph 为准。两次构图分别遵守相同的准入和预算，
探索时跳数按原始关系计算，行数按符合条件的证据路径计算，字节数按路径的 JSON 大小计量。超出预算返回错误，不静默丢弃种子。最终材料和缺口见 `report.BuildReport`。

## 提取、缓存与快照发布

Document 提供逻辑路径及内容或 gitlink；材料身份、标签与清单契约见 [Document](document.md)。
Extractor 负责有界解析并产出脱离 AST 的 Facts，包括词法线索、语言证据、候选关系与局部诊断。
解析的复用单位是 Facts，关系绑定的单位是 Builder 当前接纳的材料集合；Facts 的公开检查视图
服务生产侧依赖探索，修改该视图不会改变内部构图材料。

Extractor 限制并发、单文件字节和解析时间；共享 Extractor 可统一多个快照的解析容量。
调用方持有有界 ExtractionCache，缓存身份包含路径、材料类型及内容，容量不足时照常提取。
显式传递 Facts 不依赖缓存命中；缓存契约见 [源码材料](document.md#源码材料)。

Builder 接纳 Facts 和快照专属的组件和导入证据；后者承载调用方已获得的模块根与导入路径证据，
其精度限制后续绑定。新增、删除或重命名依赖，以及模块上下文变化，都需要对本轮全部材料重新组织与绑定。
语言适配器解释显式材料中的清单；文件获取、工程边界与探索范围由调用方负责。

## 统一发布三层图

包级 `Build` 和 `Builder.Build` 都会返回一份只读的 Graph。Symbol、Document 和 Directory 三层索引全部就绪后，
Builder 才替换上一次成功的 Result。补料会重新绑定依赖，已返回的图仍可查询。取消、预算耗尽或材料冲突时，
继续使用上一次成功的图，并向使用方说明它对应的快照。单个文件提取失败时，可用 `AddFailure` 记录缺口。

`BuildReport.Publication.Duration` 包含建立三层索引的耗时。节点与关系统计不重复计算索引。
[原生接口](backend/query.md)可以直接读取文件和目录依赖。首次执行 Cypher 时会额外建立查询索引，
查询结果的行数和字节上限在读取时生效。内部实现见 [Engine 的发布流程](engine.md#输出和失败)。

## 独立提取与构图

需要探索依赖或比较快照时，显式传递 Facts，避免把解析与构图绑定在一起：

```go
extractor, err := codegraph.NewExtractor(codegraph.ExtractionOptions{})
if err != nil { return err }
facts, err := extractor.Extract(ctx, document)
if err != nil { return err }
builder, err := codegraph.NewBuilder("revision-1", codegraph.Options{})
if err != nil { return err }
if err := builder.Add(facts); err != nil { return err }
g, report, err := builder.Build(ctx)
if err != nil { return err }
_ = g
_ = report
```

`Extractor.Submit` 有界异步提取并复制输入，任务的每次 Wait 返回独立检查视图。
Facts 内部持有完整只读材料，公开字段用于检查；修改字段不改变构图输入，`View` 可重新取得视图。
`Builder.Add` 原子接纳一个 Facts 批次；同路径不同内容需要另建 Builder。
`Build` 返回只读 Graph，后续补充材料或替换组件和导入证据 不改变既有结果。
失败构建保留 `Builder.Result`。单文件解析错误可用 `AddFailure` 保留材料身份与诊断，
取消和预算失败应直接返回。

调用方通过 `Options.Components` 提供快照内的组件。`Root` 是仓库相对目录，仓库根写作 `.`。
同根重复输入会报错。文档选择最深的匹配根，未归属的文档仍参与分析。
`Manifests` 列出组件根下的仓库相对路径，供 JS / TS 与 Python 判断包边界。
路径只提供存在性证据。要解析清单内容，仍须把对应 Document 交给 Builder。
CodeGraph 不扫描工作区、安装依赖或创建 Component 图节点。

```go
opts.Components = []codegraph.Component{
    {Root: "service", GoModule: "example.org/service"},
    {Root: "web", Manifests: []string{"web/package.json"}},
}
```

`Component.GoModule` 提供模块根映射；ModulePath 填充缺省根，显式 `.` 映射优先，
已提供的 go.mod 声明优先于同根提示并报告冲突，包组织与导入解析使用同一份模块上下文。`Imports` 提供具体导入位置的模块候选、
精度上限和依据。省略的导入沿用语言规则，显式空候选表示已知未解析。
上下文在接纳时复制，可用 `Builder.SetInputs(components, imports)` 在下一次 Build 前替换。

跨快照共享 Extractor，并通过其 `ExtractionOptions.Cache` 配置有界缓存；
也可直接复用已持有的 Facts。两种方式都不复用绑定关系，不绕过构图预算。

## 异步构建与补料

一次性处理材料可使用 Build；需要逐批提供材料时，先 NewBuilder，再 AddDocuments。
以下片段放在已引入 context、fmt、codegraph 的调用方函数中，ctx 为该操作的上下文：

```go
builder, err := codegraph.NewBuilder("revision-1", codegraph.Options{})
if err != nil {
    return err
}
main := codegraph.Document{
    Path: "main.go", Content: []byte("package demo\nfunc Entry(){ Work() }"),
}
if err := builder.AddDocuments(ctx, main,
    codegraph.Document{Path: "work.go", Content: []byte("package demo\nfunc Work(){}")},
); err != nil {
    return err
}
task, err := builder.GetDocument(main.ID())
if err != nil {
    return err
}
facts, err := task.Wait()
if err != nil {
    return err
}
_ = facts // 可用于发现依赖，不表示跨文件关系已经发布。
report, err := builder.Wait(ctx)
if err != nil {
    return err
}
g := builder.Result() // 此后补料不会改变 g。
fmt.Println(g.Snapshot(), report.Diagnostics)
```

相关入口各自负责：

| 入口 | 用途 |
|---|---|
| AddDocuments | 接纳批次并启动后台构建 |
| AddDocument | 提交单份材料，直接取得构图材料任务 |
| GetDocument | 按已提交的 Document ID 获取构图材料任务 |
| FindAsync | 从已提交材料的单文件结果中提前查声明 |
| Wait | 等待调用前已提交工作完成，并取得构建报告 |

后台构建自行解析和发布，不依赖 Wait 触发。构建期间通过 Builder.Result 查询上一已发布批次；后续提交可能与等待中的
工作共享一次发布。GetDocument 对未提交 ID 返回 ErrDocumentNotFound。

提取任务只保存编译所需的原始 IR。单纯调用 Build 或 AddDocuments 时，无需为每份文档构造公开的 Facts。
调用者等待 AddDocument 或 GetDocument 返回的任务时才生成独立的 Facts，重复等待复用同一份提取结果。
修改一次返回的声明或源码位置不会影响后续读取和后台发布。

补充依赖后可以再次提交并等待，关系会基于全部已加载材料重新解析。
before / after 应使用不同 Builder；同路径不同内容会产生 ErrSnapshotChanged。

重复分析相邻快照时，可创建 `NewExtractionCache(maxDocuments, maxSourceBytes)`，
将同一个缓存通过 `Options.ExtractionCache` 传给两个 Builder，复用未变文件的提取结果。
缓存只保留单文件事实，不复用已绑定关系；容量与生命周期见 [Document 契约](document.md)。

### 取消与容量

- 提交上下文取消会使对应构建失败；取消 Wait 仅结束本次等待，不取消后台构建。
- 单文件解析失败保留 Document 与诊断，其他文件的可用事实仍可发布。
- 预算失败、快照冲突及构建取消阻止整个失败批次发布；查询错误不返回部分行。
- Options 为材料、分析、发布及查询分别提供有限预算；MaxEvidence 与 MaxRelations 分别限制公开证据及关系发生数。
- 用 `errors.Is(err, ErrBuildBudget)` 判断构建预算失败。分析、实体选择、目录结构和源码使用节点发布阶段返回 `*BuildBudgetError`，可用 `errors.As` 读取 `Stage`、`Resource`（对应发布额度或 Analysis 中的资源）、`Used`、`Adding` 和 `Limit`，无需解析错误文本；其他阶段可能只提供错误类别。
- ExtractionOptions.Concurrency 限制共享 Extractor 的提取并发；Builder 的材料提交接口使用 Options.Resources.Concurrency。

配置字段及默认值见 [Options](../builder.go)。材料接纳与内存所有权见 [Document 契约](document.md)。

## 理解构建结果

先检查 `error`。构建成功后，结合 `BuildReport.Diagnostics` 判断局部事实的适用范围。

- 多个候选各自保留证据。缺少仓内目标时检查导入上下文、能力和诊断。已识别的外部使用可有源码位置而没有未解析诊断。
- 诊断标记受影响的 subject、源码范围和已知的关系类别，便于按本次任务筛选缺口。
- outline 计数描述提取候选，不代表源码全部声明；上游未提供遗漏范围时使用完整文档位置。
- 候选去重不等于事实遗漏；已有导入、声明和无关关系继续可用。

CodeGraph 不给整个局部图作业务可用性判定。是否补料、传播影响或扩大检查范围由消费者决定。
判断语言能力时同时阅读 [语言能力](frontend/README.md) 与本次报告，不能只看诊断总数。

### 分析备注

`BuildReport.Diagnostics` 列出需要检查的输入、语法、支持范围和资源问题。构建预算耗尽等致命错误仍通过 `error` 返回。
`BuildReport.Remarks` 解释语义分析的结果，保留失败位置的 Code、Reason、ImportFailure 和源码范围。

| 读取方式 | 含义 |
|---|---|
| `report.Remarks.Passed` | 在发布裁剪前得到 `resolved` 的语义使用数。外部和内建使用可以解析到边界。与 `Analysis.Resolutions` 一样排除继承结构子句，同一使用只计一次 |
| `report.Remarks.Missed` | 没有完成的引用、调用、类型关系、导入项或资源匹配。未能证明的接收者仍属此项 |
| `report.Remarks.Analysis` | 已能解释的动态访问或外部边界，例如显式 `any` 上的读取 |
| `report.Gaps()` | 按源码顺序合并 Diagnostics、Missed 和 Analysis，适合核对所有缺口 |

普通构图只保留 Passed 计数。通过 `Compile` 得到 Semantic IR 后，可用 `for use := range compiled.Passed("app.ts")`
按文档读取已解析使用的名称、位置和来源。计数单位是语义使用或缺口记录，不能相加推算总关系数。
`Missed` 不能直接证明漏边，`Passed` 也不能证明目标正确。请用[独立参照](verifier/levels.md)检查。

### 诊断分类

`report.DiagnosticCounts()` 只统计 Diagnostics。用 `d.Category()` 查看任意缺口记录的证据来源，包括两组备注。
每条诊断只计一次。同一个导入可能影响多个引用，计数保留每个位置，不能直接换算成缺失的依赖数。

| 分类 | 当前构建掌握的证据 |
|---|---|
| `internal` | 已定位到仓内的绑定问题，例如已加载的模块找不到具名导出，或 Go 方法缺少包内接收者声明 |
| `external` | 记录明确指向内建或外部目标。正常解析到这些边界的使用计入 `Analysis.Resolutions` 和 `Remarks.Passed` |
| `environment` | 当前没有可用的静态导入目标、资源或材料，或模块上下文冲突。仍需检查路径、配置和准入范围 |
| `dynamic` | 动态导入、已证实的动态成员访问，以及没有更具体绑定失败原因的动态调用 |
| `unsupported` | 提取或分析能力受限，例如仅能提供声明大纲 |
| `unknown` | 证据不足，例如接收者类型未知、无法判断归属的成员或名称 |

例如 `import {run} from "./lib"` 在缺少模块时记录 `ImportFailure=module_not_loaded`。
补入模块后，若仍找不到导出，记录 `export_not_bound`。只有直接绑定到同一个导入项的失败引用和调用
才能沿用这份证据。同名局部变量不继承导入失败。两种情况都不推定最终目标存在。
导入路径无法静态提取时，`dynamic_specifier` 将它与缺少模块的情况分开。
仓内模块也能[转导出](compiler/analysis.md#模块导出表)外部名称。唯一来源命中[声明摘要](frontend/typescript.md#声明环境)时，
导入项可直接使用外部契约。只知道外部边界时，`external_reexport` 归入 `external`，
模块候选不唯一或转导出链无法判明来源时保留 `unknown`。

成员绑定优先保留已解析的目标。未绑定时，若接收者在使用点仍具有明确的动态类型证据，
读写记录 `dynamic_reference`，调用记录 `dynamic_call`，两者均为 `Status=dynamic`、
`Reason=dynamic_receiver`。例如 TypeScript 的显式 `any` 注解、断言和声明返回 `any` 的调用
（如 `JSON.parse`）。检查器可以沿同文件的 `const` 别名追踪来源。类型守卫恢复具体类型后
按正常规则绑定。隐式 `any`、错误恢复类型和 `unknown` 本身不足以证明动态访问。
场景和回归用例见[静态分析的边界](static-analysis-limits.md)。

当调用覆盖了被调表达式的诊断时，`Reason` 保留被调表达式的绑定失败原因。
例如 `x.start()` 可以同时具有 `Code=dynamic_call` 和 `Reason=receiver_type_unknown`，
此时归入 `unknown`。分类不改变绑定、关系置信度或发布策略。

## 构建预算

如果要控制进程内存，请同时测量实际占用。下列额度按材料、操作和发布对象计量，无法直接换算为峰值内存。
中间数据的保留、释放与重算见[构图的资源管理](resource.md)。

MaxNodes / MaxRelations / MaxEvidence 分别限制实际发布的节点、关系和证据数量。
`AnalysisAdmission()` 在装配前选择实体，省略的 occurrence 不再消耗发布额度。
`Options.Resources.Analysis` 独立限制本轮计划的工作量，超过上限时构建失败，保留上一次发布的结果。
同一 Builder 再次构建时，沿用上一次成功构建的 IR 关系数和发布的节点、关系数估算初始容量。
每轮重新绑定全部材料，各项预算按当轮实际工作量和发布数量独立计算。
即使使用 `O0`，提取到的原始使用记录仍占用 `RawUses` 额度。此时 `Uses`、`TypeSteps` 和 `FlowSteps` 均为零。

```go
opts := codegraph.Options{
    Admission: codegraph.AnalysisAdmission(),
    Resources: codegraph.ResourcePolicy{
        MaxNodes: 250000, MaxRelations: 1000000,
        Analysis: codegraph.AnalysisLimits{
            Entities: 250000, RawUses: 4000000, Uses: 1000000,
            Relations: 1000000, Evidence: 2000000,
            TypeSteps: 4000000, FlowSteps: 4000000, SelectionSteps: 10000000,
        },
    },
}
```

示例中的 `Analysis` 数值也是零值配置的默认额度，负值无效。

| 预算 | 计量口径 |
|---|---|
| `RawUses` | 已接纳材料的调用、引用、类型关系及资源引用，包含外部使用 |
| `Uses` | [实际参与语义解析的候选](../internal/ir/candidates.go)与资源引用。未绑定的候选也计费，已排除的外部使用不计费 |
| `Entities`、`Relations`、`Evidence` | 本轮语义图的实体、关系和证据。语言 Pass 展开候选时使用剩余证据额度 |
| `TypeSteps` | 名称操作数求解、[接收者查询](frontend/typescript.md#编译器提供的接收者类型)、类型推导任务与候选处理的工作量 |
| `FlowSteps` | [控制流与数据流](compiler/analysis.md#控制流与绑定)的建图、状态传播和函数值追踪工作量 |
| `SelectionSteps` | 选择实体和传播 bridge 的工作量 |

`BuildReport` 按预算统计工作量。`Materials` 统计材料，`Analysis` 统计语义分析写入 IR 的实体、关系和证据，包括 `dependency.Finalize` 登记的依赖及其证据。
`Selection` 记录选择理由与步数，`Publication` 统计公共值生成和索引建立的成本。
`O0` 跳过依赖分析，声明仍经过[实体选择和图生成](backend/README.md#图生成与准入)。
Duration 是本次执行的实测耗时；比较两次构建的语义一致性时排除耗时，继续比较节点、关系、证据、
诊断及规模计数。查询额度独立于构图预算。
