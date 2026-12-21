package module

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/pass"
)

// Rules capture only the language policy. Each invocation receives the graph
// for its own snapshot, including facts produced by other languages.
type Rules struct {
	Policy  Policy
	Library ir.Library
}

// BasePasses binds imports, heritage, references and calls for module languages.
func (r Rules) BasePasses() pass.Set {
	return pass.Set{
		pass.ModuleTargets: r.moduleTargets,
		pass.Imports:       r.imports,
		pass.Heritage:      r.heritage,
		pass.Names:         r.names,
		pass.Callables:     r.callables,
		pass.References:    r.references,
		pass.Calls:         r.calls,
	}
}

func (r Rules) imports(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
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

func (r Rules) heritage(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	if g.Scope.Resolution.TypeScriptDeclarations != nil {
		for _, path := range paths {
			if err := ctx.Err(); err != nil {
				return err
			}
			r.recordDeclarationBases(g, g.Scope.Files[path])
		}
	}
	return g.RecordRelations(resolveTypeRelations(ctx, g.Scope.Files, paths, &NamespaceIndex{g.Index, r.Policy}, limit))
}
