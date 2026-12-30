package module

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
)

func bindImports(ctx context.Context, f ir.Facts, files map[string]ir.Facts, namespaces *NamespaceIndex, limit int) ([]Edge, error) {
	var edges []Edge
	add := func(e Edge) error {
		if len(edges) >= limit {
			return ErrEdgeLimit
		}
		edges = append(edges, e)
		return nil
	}
	for i, imp := range f.Imports {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		targets := namespaces.ModulePaths(f, imp)
		gitlinks := namespaces.Modules[imp.Key(f.Path)].Gitlinks
		count := len(targets) + len(gitlinks)
		if namespaces.ResolveModule(f, i, count) != ir.ModuleResolved {
			continue
		}
		confidence := namespaces.ImportConfidence(f, imp, count)
		for _, target := range gitlinks {
			if err := add(Edge{Edge: ir.DocumentRef(f.Path).To(ir.DocumentRef(target)), RelationKind: "imports", Confidence: confidence, Basis: "gitlink_boundary", Path: f.Path, Span: imp.Span}); err != nil {
				return nil, err
			}
		}
		for _, target := range targets {
			// Only module resolution knows the target file. A namespace may
			// have no declaration location or be shared by several documents.
			proof := ir.Evidence{
				Basis: namespaces.ImportBasis(f, imp), Confidence: confidence,
				Location: namespaces.Nodes[ir.DocumentRef(target)].Location,
			}
			if err := add(Edge{Edge: ir.DocumentRef(f.Path).To(namespaces.Roots[target]), RelationKind: "imports",
				Path: f.Path, Span: imp.Span, Evidence: []ir.Evidence{proof}}); err != nil {
				return nil, err
			}
		}
	}
	binder := moduleBinder{ctx: ctx, files: files, limit: limit - len(edges), namespaces: namespaces}
	symbolEdges, err := binder.importEdges(f)
	if err != nil {
		return nil, err
	}
	edges = append(edges, symbolEdges...)
	return edges, nil
}
