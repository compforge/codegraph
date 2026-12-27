package module

import (
	"context"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

func bindImports(ctx context.Context, f ir.Facts, files map[string]ir.Facts, namespaces *NamespaceIndex, limit int) ([]Edge, []Issue, error) {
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
		if namespaces.Resolution.ExternalImport(f.Path, i) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		targets := namespaces.ModulePaths(f, imp)
		gitlinks := namespaces.Modules[imp.Key(f.Path)].Gitlinks
		confidence := namespaces.ImportConfidence(f, imp, len(targets)+len(gitlinks))
		if len(targets)+len(gitlinks) == 0 {
			issue := Issue{Path: f.Path, Code: "unresolved_import", Reference: imp.Path, Relation: "imports", Span: imp.Span}
			if imp.Form == ir.FormDynamic {
				issue.ImportFailure = "dynamic_specifier"
			}
			issues = append(issues, issue)
		}
		for _, target := range gitlinks {
			if err := add(Edge{Source: ir.DocumentRef(f.Path), Target: ir.DocumentRef(target), Kind: "imports", Confidence: confidence, Basis: "gitlink_boundary", Path: f.Path, Span: imp.Span}); err != nil {
				return nil, nil, err
			}
		}
		for _, target := range targets {
			// Only module resolution knows the target file. A namespace may
			// have no declaration location or be shared by several documents.
			proof := ir.Evidence{
				Basis: namespaces.ImportBasis(f, imp), Confidence: confidence,
				Location: namespaces.Entities[ir.DocumentRef(target)].Location,
			}
			if err := add(Edge{Source: ir.DocumentRef(f.Path), Target: namespaces.Roots[target], Kind: "imports",
				Path: f.Path, Span: imp.Span, Evidence: []ir.Evidence{proof}}); err != nil {
				return nil, nil, err
			}
		}
	}
	binder := moduleBinder{ctx: ctx, files: files, limit: limit - len(edges), namespaces: namespaces}
	symbolEdges, gaps, err := binder.importEdges(f)
	if err != nil {
		return nil, nil, err
	}
	edges = append(edges, symbolEdges...)
	issues = append(issues, gaps...)
	return edges, issues, nil
}
