package module

import (
	"context"

	"github.com/compforge/codegraph/internal/analysis"
)

func bindImports(ctx context.Context, f analysis.Facts, files map[string]analysis.Facts, methods *methodIndex, limit int) ([]Edge, []Issue, error) {
	var edges []Edge
	var issues []Issue
	add := func(e Edge) error {
		if len(edges) >= limit {
			return ErrEdgeLimit
		}
		edges = append(edges, e)
		return nil
	}
	for i, imp := range f.Imports {
		if f.External != nil && f.External.Import(i) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		targets := methods.namespaces.ModulePaths(f, imp)
		gitlinks := methods.namespaces.GitlinkPaths(methods.namespaces.ImportPaths(f, imp))
		confidence := methods.namespaces.ImportConfidence(f, imp, len(targets)+len(gitlinks))
		if len(targets)+len(gitlinks) == 0 {
			issues = append(issues, Issue{Path: f.Path, Code: "unresolved_import", Reference: imp.Path, Relation: "imports", Span: imp.Span})
		}
		for _, target := range gitlinks {
			if err := add(Edge{Source: analysis.DocumentRef(f.Path), Target: analysis.DocumentRef(target), Kind: "imports", Confidence: confidence, Basis: "gitlink_boundary", Path: f.Path, Span: imp.Span}); err != nil {
				return nil, nil, err
			}
		}
		for _, target := range targets {
			if err := add(Edge{Source: analysis.SourceRef(f.Path, -1), Target: methods.namespaces.Roots[target], Kind: "imports", Confidence: confidence, Basis: methods.namespaces.ImportBasis(f, imp), Path: f.Path, Span: imp.Span}); err != nil {
				return nil, nil, err
			}
		}
	}
	binder := moduleBinder{ctx, files, limit - len(edges), methods.namespaces}
	symbolEdges, gaps, err := binder.importEdges(f)
	if err != nil {
		return nil, nil, err
	}
	edges = append(edges, symbolEdges...)
	issues = append(issues, gaps...)
	return edges, issues, nil
}
