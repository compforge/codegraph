# CodeGraph

English | [简体中文](README.zh-CN.md)

CodeGraph is a multilingual static semantic analyzer for Go applications. It compiles a source snapshot into a queryable dependency graph.
The [frontend](docs/frontend/README.md) extracts reusable facts from each document. Languages share a graph-based [Semantic IR](docs/ir/README.md) and a default [semantic analysis pipeline](docs/compiler/pipeline.md#编译顺序). The [engine](docs/engine.md) coordinates each build. Adapters register [extensions](docs/extension/README.md) for language rules and on-demand queries. The [analysis level](docs/compiler/pipeline.md#分析目标与执行计划) determines how far to refine the facts.
[Semantic analysis](docs/compiler/analysis.md#依赖发现与细化) derives dependencies from bindings and their roles. The [backend](docs/backend/README.md) reads the results through a read-only view, selects entities and emits graph nodes and relations with source evidence.
Supply all or part of a snapshot and query the result at symbol, document and directory levels.

CodeGraph provides a **static view of symbol dependencies**. In the [analysis preset](docs/admission.md),
the key question for a local binding is whether its impact crosses a declaration boundary.
A local such as `i` in `const i = count()` participates in scope and type analysis. The graph records
the call from the enclosing function to `count`. A captured local can retain its own node because its
identity matters across function boundaries.

It runs in your process, without a separate database service or a requirement to write source files to disk.
[Partial Compilation](docs/compiler/README.md#局部编译) works from the files you supply. The Go frontend uses Go's parser,
Python uses the Gopy AST and symbol table, and TypeScript, TSX and JavaScript share the TypeScript Go SDK.
Unsupported languages retain document identity without syntax extraction.
The graph backend uses GoGraph for Cypher queries and community analysis.

## What it helps you answer

Code tools often start from a change or a symbol and need to find code worth examining next:

- **Calls and references:** Who calls this function? Which declarations reference this type?
- **Structure and dependencies:** What members belong to a type? Which modules does a file import?
  Which types declare inheritance or implementation relationships?
- **File references:** Which expressions refer to supplied files under explicitly configured API semantics? See [resource references](docs/resources.md).
- **Evidence:** Where does a connection occur in the source? Is its target established or only a candidate?
  Which locations remain unresolved?

CodeGraph [compiles source into a graph](docs/compiler/README.md#设计理念) so tools can share dependency evidence.
repocli uses it to assess change impact and select tests. CCR uses it to scope reviews and assemble context.
Other consumers can choose edges and weights for [community detection](docs/backend/query.md#从选定关系发现社区)
or follow dependencies to retrieve source snippets for coding RAG.

## Inputs and results

```text
Documents → Analyze / AnalyzeLocal → Graph → Symbol / Document / Directory
```

**A Document is an input material.** It usually contains a logical path and complete source content,
obtained from memory, a working tree, or a Git revision. The path need not exist on disk, but all materials
in one graph must belong to the same snapshot. You supply the files. CodeGraph analyzes them without scanning
repositories or downloading dependencies. Include manifests and configuration files to resolve
[imports across local modules](docs/analysis.md#仓内目标与外部依赖). Third-party and standard library source files are unnecessary.

**[Analyze a snapshot on demand](docs/analysis.md#同一快照上的多次请求).** Give a Session the paths, components and a DocumentSource. Each [`analysis.Request`](pkg/analysis) selects individual documents or all documents within its scope. Use [`analysis.Dependencies()`](docs/analysis.md#按静态导入补充文档) to load local dependencies from the selected roots. Use [`analysis.CalleesAt`](docs/analysis.md#按声明查找直接调用) to request direct calls from a declaration by byte offset. Use [`analysis.CallersAt`](docs/analysis.md#按声明查找调用者) to find its callers within a scope. Use `Session.Stream` to observe each publication. Requests can reuse extraction results across analysis levels.

**[Partial compilation](docs/compiler/README.md#局部编译).** Start with a single file. CodeGraph can retain a call site
when its target is missing and resolve it when you supply more files. `Analyze` accepts an explicit set of documents.
`AnalyzeLocal` can add intermediate files or direct neighbors from supplied candidates.

**Analyze once and query at three levels.** Read-only Cypher queries can follow symbol relationships or traverse `depends_on` between
files or directories. Each aggregate edge points back to the original relationship IDs. See [analysis requests](docs/analysis.md), [the graph model](docs/backend/graph.md) and [queries](docs/backend/query.md).

Functions, types, and fields are symbol nodes. When `Entry()` calls `Work()`, follow `Entry ─calls→ Work`
in either direction to find callees or callers. Imports help bind names and can independently establish
[document dependencies](docs/backend/graph.md#模块导入和声明使用) when they resolve to files.

The default configuration also publishes source locations such as `CallSite`. You can locate a call
even if the supplied files omit its target. Adding documents recomputes targets and evidence in a new
graph. Previously returned graphs stay unchanged.

**Evidence and diagnostics tell you what conclusions a result supports.** Each relationship retains its
derivation and confidence. Some targets are established within the supplied materials; others are
candidates constrained by names, imports, or type information. Inspect `report.Diagnostics` for input and support issues.
[Analysis remarks](docs/analysis.md#分析备注) count resolved uses and distinguish missed bindings from known dynamic or external boundaries.
[Level checks](docs/verifier/levels.md) compare graph targets with independent observations. A candidate may warrant further inspection, and an absent relationship does
not prove that no connection exists elsewhere in the repository.

Go, Python, JavaScript, TypeScript, and TSX have language-specific name binding and relationship analysis.
Supplied go.mod, pyproject.toml, and package.json files expose manifest metadata; go.mod also establishes Go module ownership.
Document paths also produce Directory nodes. Both retain their NodeKind; material classification uses Tags.
Recognized formats contribute source, documentation or resource tags. Configurable TagRule patterns add tags such as
manifest, generated, and dependency to documents and directories; tags classify paths independently of admission policy.
See [directory and tag semantics](docs/document.md#directory-与路径标签) for customization.

Choose the lowest analysis level that supplies the facts your task needs.
For example, start with `Options{Level: analysis.O1}` to [find candidate tests](docs/backend/query.md#从改动文件查找候选测试) through document dependencies.
It retains local inference needed to resolve calls and members while omitting some local reads, writes and navigation records.
A local name may yield a `uses` edge when its target is known but its role is still open.
Query `g.RelationsFrom(id, codegraph.Uses)` for direct dependencies at any level of refinement.
Select `analysis.O0` for declaration structure alone. The default `analysis.O2` runs all supported analyses.

For a focused analysis graph, set `Options{Admission: codegraph.AnalysisAdmission()}`.
Publication selects types, functions, global data declarations
and structural context, plus local values or fields connecting distinct core entities.
Import items and source-use nodes are omitted; original relationships survive when both endpoints are selected. Material admission runs before parsing.
Leaving Admission unset publishes the graph produced by the selected analysis level. See [admission semantics](docs/admission.md).

See [language support and limitations](docs/frontend/README.md) for SDK coverage and known gaps.
Go and TypeScript use compiler type information for member selection. A partial graph cannot establish whole-project type correctness or every runtime dispatch target.

## Quick start

Use the Go toolchain required by [go.mod](go.mod), then add the library to your application:

```sh
go get github.com/compforge/codegraph
```

This program builds a graph and finds callers of `Work`:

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

Output: `Entry`. Successful construction may still report local analysis gaps; callers decide
which gaps matter to their task. More executable examples are in [example_test.go](example_test.go).

## Language cases

Run `make test-cases` to check small source projects with the public graph API.
Use `make test-cases CASE=go/calls` to focus on one feature. See the
[case guide](docs/verifier/cases.md) for examples and the assertion format.

Use `make test-case-oracles` for cases with an `[oracle]` section. Select one with `make test-case-oracles CASE=go/calls/method-values`.
Run `make setup-typescript-corpus` before the first compiler check.

## Evaluate real projects

Run `make eval` to compare pinned Go, Python and TypeScript
repositories with independent language references. The scorecard separates symbols, call/reference
targets and namespace organization, retaining missing and unassessed facts. See
[project configuration](docs/verifier/corpus.md#添加项目) and [corpus evaluation](docs/verifier/corpus.md) for prerequisites, metrics and evidence.

## Further reading

The topic guides are in Chinese.

| Task | Guides |
|---|---|
| Supply source and manifests, choose an analysis level, or add files in batches | [Documents](docs/document.md) · [Analysis](docs/analysis.md) · [Admission](docs/admission.md) |
| Query dependencies and trace them to source locations | [Graph levels](docs/backend/graph.md) · [Queries](docs/backend/query.md) · [Namespaces](docs/backend/namespaces.md) |
| Interpret an edge and its evidence | [Graph model and kinds](docs/backend/kinds.md) · [Relations and evidence](docs/backend/relations.md) |
| Distinguish dynamic access from missing inputs and analysis gaps | [Limits of static analysis](docs/static-analysis-limits.md) · [Diagnostics](docs/analysis.md#诊断分类) |
| Check language coverage or configure file references for a library | [Languages](docs/frontend/README.md) · [Resources](docs/resources.md) |
| Trace a method call | [Compiler overview](docs/compiler/README.md) · [Frontend](docs/frontend/README.md) · [Semantic analysis](docs/compiler/analysis.md) · [Backend](docs/backend/README.md) |
| Trace SDK facts through the compiler IR and pipeline | [Go](docs/frontend/go.md) · [Python](docs/frontend/python.md) · [JavaScript](docs/frontend/javascript.md) · [TypeScript](docs/frontend/typescript.md) · [TSX](docs/frontend/tsx.md) |
| Add a pass or a language adapter | [IR](docs/ir/README.md) · [Passes and pipeline](docs/compiler/pipeline.md) · [Language adapters](docs/frontend/README.md#语言接入) · [Contributor guide](AGENTS.md) |
| Check language behavior and cross-file dependencies | [Verification strategy](docs/verifier/README.md) · [Cases](docs/verifier/cases.md) · [Corpus](docs/verifier/corpus.md) |
