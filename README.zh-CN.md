# CodeGraph

[English](README.md) | 简体中文

CodeGraph 是一个 Go 库，把源码转换成**可查询的依赖图**。你可以查找谁调用了某个函数、评估一次改动可能影响哪些文件，也可以从两个目录之间的依赖追溯到具体的源码行。

支持 **Go、Python、JavaScript、TypeScript 和 TSX**。你从内存或磁盘提供同一快照的文件，CodeGraph 在进程内完成静态分析，无需独立的数据库服务。它不会自行扫描仓库或下载依赖。

## 工作原理

![CodeGraph 架构。调度器选择文档，前端与编译器共享语义 IR，后端发布符号、文件和目录三个层次的依赖图。](docs/architecture.svg)

[调度器](docs/scheduler.md)根据编译反馈选择下一批文档。每批分析完成后，CodeGraph 发布一张只读图。
通过[三个层次的视图](docs/backend/graph.md)，你可以从目录依赖 `app → lib`，经由文件依赖 `run.ts → save.ts`，追溯到函数调用 `run → save`。

## 查找函数的调用者

使用 [Go 1.27](go.mod) 或更高版本。CodeGraph 依赖 [GoGraph fork 的逆后序遍历](https://github.com/qiankunli/GoGraph/tree/08f32f4b7776/search)。
Go 只采用主模块的 `replace`，请先在自己的模块中固定 fork 版本，再安装 CodeGraph。将示例保存为 `main.go`。

```sh
go mod edit -replace=github.com/FlavioCFOliveira/GoGraph=github.com/qiankunli/GoGraph@v0.0.0-20261231154609-08f32f4b7776
go get github.com/compforge/codegraph@main
```

```go
package main

import (
    "context"
    "fmt"

    "github.com/compforge/codegraph"
)

func main() {
    docs := []codegraph.Document{
        {Path: "app/run.ts", Content: []byte(`
            import { save } from "../lib/save"
            export function run() { save() }
        `)},
        {Path: "lib/save.ts", Content: []byte("export function save() {}")},
    }
    g, _, err := codegraph.Analyze(context.Background(), "rev-1", docs, codegraph.Options{})
    if err != nil {
        panic(err)
    }
    for _, target := range g.Find("lib/save.ts", codegraph.Function, "save") {
        for _, call := range g.RelationsTo(target.ID, codegraph.Calls) {
            caller, _ := g.Node(call.Source)
            fmt.Println(caller.Name, "→", target.Name)
        }
    }
}
```

运行 `go run .`，输出 **`run → save`**。查询从 `lib/save.ts` 中的声明出发，其他文件里的同名函数不会混入结果。

## 分析更大的项目

用 [Session](pkg/analysis/example_test.go) 先登记文件路径，按需读取内容。每次请求可以限定一个或多个组件，指定查找调用者或被调用者，并在分析过程中逐批获取结果。

如果没查到调用者，先看[报告](docs/analysis.md#按声明查找调用者)。`Partial` 表示还有工作未完成，`Complete` 表示已按选定的分析级别查完指定范围。[只有运行时才能确定的调用](docs/static-analysis-limits.md)仍可能缺失。

## 使用指南

- [提供源码与清单](docs/analysis.md) · [选择分析级别](docs/analysis.md#选择分析目标)
- [用 Go 或 Cypher 查询](docs/backend/query.md) · [查看关系依据与置信度](docs/backend/relations.md)
- [语言支持](docs/frontend/README.md) · [追踪一次方法调用](docs/compiler/README.md) · [验证策略](docs/verifier/README.md)
