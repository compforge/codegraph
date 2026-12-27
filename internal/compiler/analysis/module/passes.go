package module

import (
	"context"

	"github.com/compforge/codegraph/internal/compiler/analysis/dependency"
	"github.com/compforge/codegraph/internal/compiler/ir"
)

// Rules capture only the language policy. Each invocation receives the graph
// for its own snapshot, including facts produced by other languages.
type Rules struct {
	Policy Policy
}

func (r Rules) Imports(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	ns := &NamespaceIndex{g.Index, r.Policy}
	if ns.BoundImports == nil {
		ns.BoundImports = make(map[Ref]ir.BoundImport)
	}
	files := g.Scope.Files
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		edges, gaps, err := bindImports(ctx, files[path], files, ns, limit)
		if err != nil {
			return err
		}
		items, err := sourceItemEdges(ctx, files[path], ns, limit-len(edges))
		if err := g.RecordRelations(append(edges, items...), gaps, err); err != nil {
			return err
		}
		limit -= len(edges) + len(items)
	}
	return nil
}

func (r Rules) Heritage(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	binder := moduleBinder{ctx: ctx, files: g.Scope.Files, namespaces: &NamespaceIndex{g.Index, r.Policy}}
	return dependency.BindHeritage(ctx, g, paths, limit, binder.heritageTargets)
}
