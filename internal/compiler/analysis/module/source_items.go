package module

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// sourceItemEdges uses the same namespace and export policy as terminal binding,
// retaining the intermediate source names instead of flattening them away.
func sourceItemEdges(ctx context.Context, f ir.Facts, namespaces *NamespaceIndex, limit int) ([]ir.EdgeProof, error) {
	var edges []ir.EdgeProof
	add := func(item ir.ModuleItem, target ir.Ref, kind string, c ir.Confidence, basis string) error {
		if len(edges) >= limit {
			return ErrEdgeLimit
		}
		edges = append(edges, ir.EdgeProof{
			Key:      ir.EdgeKey{Source: item.Ref, Target: target, Kind: pkg.RelationKind(kind), Path: f.Path, Span: item.Span},
			Evidence: ir.Evidence{Confidence: c, Basis: basis},
		})
		return nil
	}
	for _, item := range namespaces.ModuleItems[f.Path] {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if item.IsLocalExport() {
			for _, target := range namespaces.Nodes[item.Ref].LocalExportTargets() {
				if err := add(item, target.Ref, "aliases", target.Confidence, "local_export"); err != nil {
					return nil, err
				}
			}
			continue
		}
		row := namespaces.ModuleResolution(f.Path, item.Site.Import)
		if row.Status == ir.ModuleExternal {
			continue
		}
		imp := f.Imports[item.Site.Import]
		match := row.Match()
		c := namespaces.ImportConfidence(f, imp, len(match.Documents))
		for _, p := range match.Documents {
			if err := add(item, namespaces.Roots[p], "imports", c, namespaces.ImportBasis(f, imp)); err != nil {
				return nil, err
			}
		}
		for _, p := range match.Gitlinks {
			if err := add(item, ir.DocumentRef(p), "imports", c, "gitlink_boundary"); err != nil {
				return nil, err
			}
		}
		bound := namespaces.Nodes[item.Ref].BoundImport()
		if bound == nil || bound.Targets == nil {
			continue
		}
		if bound.Namespace != nil {
			for _, target := range bound.Targets.Declarations {
				if err := add(item, target.Ref, "aliases", target.Confidence, "namespace_import"); err != nil {
					return nil, err
				}
			}
			continue
		}
		for _, target := range bound.Targets.Items {
			if err := add(item, target.Ref, "aliases", target.Confidence, "imported_export"); err != nil {
				return nil, err
			}
		}
	}
	return edges, nil
}
