package module

import (
	"context"

	"github.com/compforge/codegraph/internal/analysis"
)

// Rules capture only the language policy. Each invocation receives the graph
// for its own snapshot, including facts produced by other languages.
type rules struct{ policy Policy }

func Passes(policy Policy) analysis.Passes {
	r := rules{policy}
	return analysis.Passes{
		analysis.ModuleTargets: r.moduleTargets,
		analysis.Imports:       r.imports,
		analysis.Heritage:      r.heritage,
		analysis.References:    r.references,
		analysis.Calls:         r.calls,
	}
}

func (r rules) imports(ctx context.Context, g *analysis.SemanticGraph, paths []string, limit int) error {
	ns := &NamespaceIndex{g.Index, r.policy}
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

func (r rules) heritage(ctx context.Context, g *analysis.SemanticGraph, paths []string, limit int) error {
	return g.RecordRelations(resolveTypeRelations(ctx, g.Scope.Files, paths, &NamespaceIndex{g.Index, r.policy}, limit))
}

func (r rules) methods(g *analysis.SemanticGraph) *methodIndex {
	return &methodIndex{namespaces: &NamespaceIndex{g.Index, r.policy}, shared: g.Hierarchy, types: g.Types}
}

func (r rules) references(ctx context.Context, g *analysis.SemanticGraph, paths []string, limit int) error {
	return resolveReferences(ctx, g, g.Scope.Files, paths, r.methods(g), limit)
}
