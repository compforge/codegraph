# CodeGraph

English | [简体中文](README.zh-CN.md)

CodeGraph is a Go library that turns source files into a **queryable dependency graph**.
Find who calls a function, see which files a change might affect, or trace a directory dependency back to the source line that explains it.

It analyzes **Go, Python, JavaScript, TypeScript and TSX** in your process. You supply files from one snapshot, in memory or on disk. CodeGraph doesn’t crawl your repository, download dependencies or require a database server.

## How it works

![CodeGraph architecture. The scheduler selects documents, the frontend and compiler share a semantic IR, and the backend publishes symbol, document and directory views.](docs/architecture.svg)

The [scheduler](docs/scheduler.md) uses compiler feedback to choose the next batch of documents.
Each batch publishes a read-only graph. The [three views](docs/backend/graph.md) let you follow the same dependency from directories (`app → lib`) to files (`run.ts → save.ts`) to a specific call (`run → save`).

## Find the callers of a function

Use [Go 1.27](go.mod) or later. CodeGraph uses the [GoGraph fork](https://github.com/qiankunli/GoGraph/tree/release) for graph algorithms and Cypher. The fork retains the upstream module path.
Go only applies replacements from the main module, so pin the fork in your own module before installing CodeGraph. Save the example as `main.go`.

```sh
go mod edit -replace=github.com/FlavioCFOliveira/GoGraph=github.com/qiankunli/GoGraph@v0.0.0-20270101085513-b9c728451ad5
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

Run `go run .` to print **`run → save`**. The query starts at the declaration in `lib/save.ts`, so another function named `save` in a different file won’t match.

## Working with larger snapshots

Use a [Session](pkg/analysis/example_test.go) to supply paths up front and read files on demand. Limit a request to selected components, ask for callers or callees, and stream results as they become available.

If a caller search returns no matches, check the [report](docs/analysis.md#按声明查找调用者). `Partial` means some work remains. `Complete` covers the requested scope at the selected analysis level. [Calls determined only at runtime](docs/static-analysis-limits.md) can still be missing.

## Guides

The topic guides are in Chinese.

- [Supply files and manifests](docs/analysis.md) · [Choose an analysis level](docs/analysis.md#选择分析目标)
- [Query with Go or Cypher](docs/backend/query.md) · [Inspect evidence and confidence](docs/backend/relations.md)
- [Language support](docs/frontend/README.md) · [Compiler walkthrough](docs/compiler/README.md) · [Verification](docs/verifier/README.md)
