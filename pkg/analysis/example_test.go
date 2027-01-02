package analysis_test

import (
	"context"
	"fmt"
	"io/fs"
	"strings"

	"github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

type files map[string]string

func (f files) ReadDocument(_ context.Context, path string) (codegraph.Document, error) {
	text, ok := f[path]
	if !ok {
		return codegraph.Document{}, fs.ErrNotExist
	}
	return codegraph.Document{Path: path, Content: []byte(text)}, nil
}

// +case=One request can be run to completion or observed at each publication.
// +link=component://docs/analysis.md#分批发布
func ExampleRequest() {
	source := files{
		"app.ts": "import { save } from './lib'; export function run(){ save() }",
		"lib.ts": "export function save() {}",
	}
	snapshot := analysis.Snapshot{ID: "revision", Documents: []string{"app.ts", "lib.ts"}}
	session, err := codegraph.NewSession(snapshot, source, codegraph.Options{})
	if err != nil {
		panic(err)
	}
	defer session.Release()
	req := analysis.Request{
		Goal:  analysis.Callees,
		Roots: []analysis.Root{analysis.SymbolRoot("app.ts", strings.Index(source["app.ts"], "run"))},
		Level: analysis.O1,
	}
	ctx := context.Background()
	graph, report, err := session.Analyze(ctx, req)
	if err != nil {
		panic(err)
	}
	fmt.Println(report.Status, len(graph.RelationsFrom(report.SubjectID, codegraph.Calls)))
	_, _, err = session.Stream(ctx, req, func(g *codegraph.Graph, r analysis.Report) {
		coverage := r.Coverage()
		fmt.Println(coverage.Status, coverage.Pending, len(g.RelationsFrom(r.SubjectID, codegraph.Calls)))
	})
	if err != nil {
		panic(err)
	}
	// Output:
	// complete 1
	// partial 1 0
	// complete 0 1
}

// +case=Following two command entrypoints reaches their shared library but
// leaves an independent tool out of the working set.
// +link=component://docs/analysis.md#组件入口
func ExampleComponentRoot() {
	source := files{
		"app/server.ts": "import '../lib/shared'",
		"app/worker.ts": "import '../lib/shared'",
		"app/tool.ts":   "export const tool=1",
		"lib/shared.ts": "export const shared=1",
	}
	session, err := codegraph.NewSession(analysis.Snapshot{
		ID:        "revision",
		Documents: []string{"app/server.ts", "app/worker.ts", "app/tool.ts", "lib/shared.ts"},
		Components: []codegraph.Component{
			{Root: "app", Entrypoints: []string{"app/server.ts", "app/worker.ts"}},
			{Root: "lib"},
		},
	}, source, codegraph.Options{})
	if err != nil {
		panic(err)
	}
	defer session.Release()
	req := analysis.Request{
		Scope: analysis.Scope{Components: []string{"app", "lib"}},
		Roots: []analysis.Root{analysis.ComponentRoot("app")},
		Goal:  analysis.Dependencies,
	}
	_, r, err := session.Analyze(context.Background(), req)
	if err != nil {
		panic(err)
	}
	fmt.Println(r.Documents)
	// Output:
	// [app/server.ts app/worker.ts lib/shared.ts]
}
