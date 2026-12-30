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
		fmt.Println(r.Status, len(g.RelationsFrom(r.SubjectID, codegraph.Calls)))
	})
	if err != nil {
		panic(err)
	}
	// Output:
	// complete 1
	// partial 0
	// complete 1
}
