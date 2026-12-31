package module

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
)

func bindImports(ctx context.Context, f ir.Facts, files map[string]ir.Facts, namespaces *NamespaceIndex, limit int) ([]ir.EdgeProof, error) {
	var edges []ir.EdgeProof
	add := func(e ir.EdgeProof) error {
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
		row := namespaces.ModuleResolution(f.Path, i)
		if row.Status != ir.ModuleResolved {
			continue
		}
		match := row.Match()
		confidence := namespaces.ImportConfidence(f, imp, len(match.Documents)+len(match.Gitlinks))
		for _, target := range match.Gitlinks {
			if err := add(ir.EdgeProof{
				Key:      ir.EdgeKey{Source: ir.DocumentRef(f.Path), Target: ir.DocumentRef(target), Kind: "imports", Path: f.Path, Span: imp.Span},
				Evidence: ir.Evidence{Confidence: confidence, Basis: "gitlink_boundary"},
			}); err != nil {
				return nil, err
			}
		}
		for _, target := range match.Documents {
			// Only module resolution knows the target file. A namespace may
			// have no declaration location or be shared by several documents.
			proof := ir.Evidence{
				Basis: namespaces.ImportBasis(f, imp), Confidence: confidence,
				Location: namespaces.Nodes[ir.DocumentRef(target)].Location,
			}
			if err := add(ir.EdgeProof{
				Key:      ir.EdgeKey{Source: ir.DocumentRef(f.Path), Target: namespaces.Roots[target], Kind: "imports", Path: f.Path, Span: imp.Span},
				Evidence: proof,
			}); err != nil {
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
