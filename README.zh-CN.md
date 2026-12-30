# CodeGraph

[English](README.md) | 简体中文

CodeGraph 是可嵌入 Go 程序的多语言静态语义分析器，将源码快照编译为可查询的依赖图。
[前端](docs/frontend/README.md)逐份提取可复用的单文件事实。多语言共享图结构的 [Semantic IR](docs/ir/README.md)，共用一条默认的[语义分析流水线](docs/compiler/pipeline.md#编译顺序)。
[Engine](docs/engine.md) 协调每次构建。适配器通过 [Extension](docs/extension/README.md) 登记语言规则与按需查询。编译器按[分析级别](docs/compiler/pipeline.md#分析目标与执行计划)逐步细化语义事实。
[语义分析](docs/compiler/analysis.md#依赖发现与细化)根据绑定和使用方式确定依赖。[后端](docs/backend/README.md)从只读的分析结果中选择实体，生成带有源码证据的节点和关系。
提供同一快照的全部或部分文件，即可从符号、文件和目录三个层次查询依赖，追溯到原始调用位置或声明。

CodeGraph 提供静态代码的**符号依赖视图**，重点描述声明之间的关系及其依据。
局部绑定是否需要独立节点，取决于它的影响能否跨越声明边界。
例如，在[影响分析预设](docs/admission.md#局部绑定与依赖归属)下，`const i = count()` 中的 `i` 参与作用域和类型分析，
图中保留所在函数对 `count` 的调用。被捕获的局部变量有跨函数的依赖意义，仍可作为独立节点。

它运行在调用方进程内，无需独立数据库服务，也不要求源码落盘。
[局部编译（Partial Compilation）](docs/compiler/README.md#局部编译)只需要调用方提供的材料。
Go 使用标准库解析器，Python 使用 Gopy AST 和符号表，TS、TSX 和 JavaScript 共用 TypeScript Go SDK。
其他源码语言保留文档身份，暂不提取语法。
图后端复用 GoGraph 执行 Cypher 查询和社区分析。

## 解决什么问题

构建代码工具时，经常需要从一个改动或符号出发，找到值得进一步检查的代码：

- **调用与引用**：谁调用了这个函数？哪些声明引用了这个类型？
- **结构与依赖**：一个类型有哪些成员？这个文件导入了哪些模块？哪些类型声明了继承或实现关系？
- **结果依据**：关联发生在哪段源码？目标是否已确定，还是只有候选？哪些位置尚未解析？

CodeGraph [将源码编译成图](docs/compiler/README.md#设计理念)，让不同工具复用同一份依赖证据。
repocli 用它确定改动影响和测试范围，CCR 用它确定评审范围并组织上下文。
调用方还可以选择关系和权重做[社区发现](docs/backend/query.md#从选定关系发现社区)，或沿依赖检索源码片段，为 Coding RAG 提供上下文。

## 输入与结果

```text
Documents → Analyze / AnalyzeLocal → Graph → Symbol / Document / Directory
```

**Document 是输入材料。** 通常由一个逻辑路径和完整源码组成，可来自内存、工作区或 Git 中的某个
版本。路径不必在磁盘存在，但同一张图的材料必须属于同一份快照。调用方负责选择并读取材料，
CodeGraph 在提供的范围内分析，不自动扫描仓库或下载依赖。
将相关清单和配置与源码一起提交，帮助解析[仓内跨模块依赖](docs/analysis.md#仓内目标与外部依赖)。无需提供第三方库或标准库源码。

**[按需分析快照](docs/analysis.md#同一快照上的多次请求)。** 向 Session 登记路径、组件和 DocumentSource。每轮 [`analysis.Request`](pkg/analysis) 可选择具体文件或范围内的全部文件。用 [`analysis.Dependencies()`](docs/analysis.md#按静态导入补充文档) 可沿静态导入补入仓内依赖。用 [`analysis.CalleesAt`](docs/analysis.md#按声明查找直接调用) 按声明名的字节位置查询直接调用，用 [`analysis.CallersAt`](docs/analysis.md#按声明查找调用者) 在指定范围内查找调用者。用 `Session.Stream` 观察每次发布。切换分析级别时可复用提取结果。

**[局部编译](docs/compiler/README.md#局部编译)。** 从一个文件就能开始。缺少定义时可以保留调用位置，补入文件后重新解析目标。
`Analyze` 接受已选定的材料，`AnalyzeLocal` 还可以从候选材料中补入
两个种子文件之间的中间文件或直接上下游。

**一次构建，三层查询。** 通过只读 Cypher 查询声明的调用、继承和实现，或沿 `depends_on` 查询文件与目录依赖。
聚合边保留原始关系 ID，可回查每个发生位置。
见[分析请求](docs/analysis.md)、[三层模型](docs/backend/graph.md)和[查询示例](docs/backend/query.md)。

函数、类型、字段等声明构成符号节点。`Entry()` 调用 `Work()` 时，沿 `Entry ─calls→ Work`
可以查找被调用方，也可以反查调用者。导入项参与名称绑定，能定位到文件时还可直接支撑[文件依赖](docs/backend/graph.md#模块导入和声明使用)。

默认配置还会发布 `CallSite` 等源码位置。即使只提供调用方文件，也可以查询调用发生在哪里。
补入依赖后，新图重新计算目标和证据。先前返回的图保持不变。

**证据和诊断说明结果能支持什么判断。** 一条关系保留建立它的依据与置信等级；有些目标可以在当前
材料中确定，有些只能提出受名称、导入或类型线索约束的候选。`report.Diagnostics` 定位输入和能力问题，[分析备注](docs/analysis.md#分析备注)区分已解析的使用、尚未完成的绑定和已知分析边界。[级别验收](docs/verifier/levels.md)用独立参照核对目标。
因此，查到候选值得进一步核实，未查到关系也不能直接解释为仓库中没有关联。

各语言的 SDK 能力和已知缺口见[语言能力与限制](docs/frontend/README.md)。
提供 go.mod、pyproject.toml、package.json 可查询清单元数据，go.mod 还参与 Go 模块组织。
材料路径自动形成 Directory 节点；可配置 TagRule 为文件和目录添加 manifest、generated、dependency
等多个标签，供消费者选择处理策略。使用方式见 [目录与标签](docs/document.md#directory-与路径标签)。
Go 和 TypeScript 使用编译器类型信息选择成员。局部图无法证明整个项目类型正确，也无法覆盖所有运行时分派目标。

## 快速开始

使用 [go.mod](go.mod) 声明的 Go 工具链，在应用中添加依赖：

```sh
go get github.com/compforge/codegraph
```

以下程序构建图并查询 `Work` 的调用方：

```go
package main

import (
    "context"
    "fmt"

    "github.com/compforge/codegraph"
)

func main() {
    ctx := context.Background()
    g, report, err := codegraph.Analyze(ctx, "revision-1", []codegraph.Document{
        {Path: "main.go", Content: []byte("package demo\nfunc Entry(){Work()}\nfunc Work(){}")},
    }, codegraph.Options{})
    if err != nil {
        panic(err)
    }
    for _, diagnostic := range report.Diagnostics {
        fmt.Printf("%s: %s\n", diagnostic.Location.Path, diagnostic.Code)
    }
    rows, err := g.Query(ctx, `
        MATCH (caller:Function)-[:calls]->(:Function {name:$name})
        RETURN caller.name AS caller`, map[string]any{"name": "Work"})
    if err != nil {
        panic(err)
    }
    for _, row := range rows {
        fmt.Println(row["caller"])
    }
}
```

输出为 `Entry`。构建成功仍可能伴随局部分析缺口，由调用方判断其与当前任务的关系。
更多可执行示例见 [example_test.go](example_test.go)。

Document、Directory 的图身份由 NodeKind 表达，物料分类统一使用 Tags；Language 与 Gitlink 分别保存语法格式和子模块引用。

## 分析目标与图准入

按任务选择能提供所需事实的最低分析级别。例如根据文件依赖[查找受改动影响的候选测试](docs/backend/query.md#从改动文件查找候选测试)，
可从 `Options{Level: analysis.O1}` 开始。
它保留调用和成员解析需要的局部推导，省去部分局部读写和使用位置导航。
部分文件内名称可以只确定依赖目标，保留为 `uses`。用 `g.RelationsFrom(id, codegraph.Uses)`
[查询直接依赖](docs/backend/query.md#按依赖查询)时，已细化的调用、读写等关系也会返回。
仅查看声明结构时使用 `analysis.O0`。默认 `analysis.O2` 执行全部支持的分析。
各级别的范围见[分析目标与执行计划](docs/compiler/pipeline.md#分析目标与执行计划)。

面向代码阅读和影响分析时，还可设置 `Options{Admission: codegraph.AnalysisAdmission()}`。
发布图保留类型、函数、全局数据声明及结构上下文，并补入连接核心实体的局部变量或字段。
import 和源码使用节点不发布。
材料分类在解析前生效，关系随入选端点保留。默认不设置 Admission 时发布所选级别产生的图。
配置、证据与预算边界见 [分析材料与图准入](docs/admission.md)。

## 评估覆盖

用 `make test-cases` 运行本地语言案例。需要编译器或人工审定的独立参照时，运行
`make test-case-oracles`，也可用 `CASE=go/calls/method-values` 选择[单个案例](docs/verifier/cases.md#固定语义场景)。

首次运行 `make setup-typescript-corpus`，随后用 `make eval` 对固定 Go、Python、TypeScript 仓库
进行独立参照评测。评分表分别呈现符号、调用／引用目标和 namespace 组织结构，保留缺失与未评估项。
环境准备、指标口径和证据入口见[真实仓库评测](docs/verifier/corpus.md)。

## 深入使用

| 要解决的问题 | 专题 |
|---|---|
| 提交源码与清单、选择分析级别、分批补料 | [材料](docs/document.md) · [分析](docs/analysis.md) · [准入](docs/admission.md) |
| 查询声明、文件和目录的依赖，回查源码位置 | [三层图](docs/backend/graph.md) · [查询示例](docs/backend/query.md) · [命名空间](docs/backend/namespaces.md) |
| 判断一条边表达什么、依据有多强 | [图模型与 Kind](docs/backend/kinds.md) · [关系与证据](docs/backend/relations.md) |
| 区分运行时决定的目标、材料缺失和分析缺口 | [静态分析的边界](docs/static-analysis-limits.md) · [诊断分类](docs/analysis.md#诊断分类) |
| 理解各语言覆盖范围，为库或平台配置文件引用 | [语言能力](docs/frontend/README.md) · [资源引用](docs/resources.md) |
| 跟踪一次方法调用 | [编译总览](docs/compiler/README.md) · [前端](docs/frontend/README.md) · [语义分析](docs/compiler/analysis.md) · [后端](docs/backend/README.md) |
| 追踪语言 SDK 如何接入 Semantic IR 和 Pipeline | [Go](docs/frontend/go.md) · [Python](docs/frontend/python.md) · [JavaScript](docs/frontend/javascript.md) · [TypeScript](docs/frontend/typescript.md) · [TSX](docs/frontend/tsx.md) |
| 增加 Pass 或接入语言 | [IR](docs/ir/README.md) · [Pass 与 Pipeline](docs/compiler/pipeline.md) · [语言适配器](docs/frontend/README.md#语言接入) · [开发约定](AGENTS.md) |
| 检查语言行为和跨文件依赖 | [验证策略](docs/verifier/README.md) · [语言案例](docs/verifier/cases.md) · [真实仓库](docs/verifier/corpus.md) |
