package tsprogram

import (
	"strings"
	"testing"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
)

// +case=Only the approved occurrence is visible to the binder. Shorthand
// object keys, string literals, source text and a later parse stay intact.
// +link=component://docs/frontend/typescript.md#声明环境
func TestTSCallSummaryHost(t *testing.T) {
	const text = `import {data} from "tools"
 export const obj={runtime}; export const key=runtime.label; export const other=import("tools")`
	const path = "/src/app.ts"
	opts := ast.SourceFileParseOptions{FileName: path, PathKey: path}
	var batch Batch
	batch.Queries.BindSummary("app.ts", strings.Index(text, "\n"), "tools", ".codegraph/0.d.ts")
	// Even with a matching per-use mapping, a runtime import is not a type import.
	batch.Queries.BindImport("app.ts", strings.LastIndex(text, ")"), "tools", "/src/tools.ts")
	first, last := strings.Index(text, "runtime"), strings.LastIndex(text, "runtime")
	for _, pos := range []int{first, last} {
		batch.Queries.BindGlobal("app.ts", pos, pos+len("runtime"), "runtime")
	}
	host := Host(map[string]string{path: text})
	scoped := summaryHost{host, batch.Queries.summaries}
	f := scoped.GetSourceFile(opts)
	if f.Text() != text || len(f.Imports()) != 2 || f.Imports()[0].Text() != "/node_modules/.codegraph/0.d.ts" || f.Imports()[1].Text() != "tools" {
		t.Fatal("unexpected module scope")
	}
	names := map[int]string{}
	var visit func(*ast.Node) bool
	visit = func(n *ast.Node) bool {
		if ast.IsIdentifier(n) {
			names[n.End()] = n.Text()
		}
		return n.ForEachChild(visit)
	}
	f.ForEachChild(visit)
	if names[first+len("runtime")] != "runtime" || names[last+len("runtime")] != "@codegraph/global/runtime" {
		t.Fatalf("identifiers: %v", names)
	}
	fresh := host.GetSourceFile(opts)
	if fresh.Text() != text || fresh.Imports()[0].Text() != "tools" {
		t.Fatal("leaked into later build")
	}
}
