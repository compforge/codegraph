package module

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +spec=An expression body has its own source identity, never a module
// binding by spelling alone. Declaration merges retain every matching part.
// +case=component://tests/semantics/value_binding_test.go
func MatchesLocalExport(f ir.Facts, item ir.ModuleItem, i int) bool {
	d := f.Declarations[i]
	if d.Name != item.LocalName || d.Parent != item.Owner || d.Kind == "property" {
		return false
	}
	if f.Values != nil {
		if _, literal := f.Values.FunctionLiterals[d.Span]; literal {
			return d.NameSpan.End > d.NameSpan.Start && item.NameSpan == d.NameSpan
		}
	}
	return true
}

// sourceItemEdges uses the same namespace and export policy as terminal binding,
// retaining the intermediate source names instead of flattening them away.
func sourceItemEdges(ctx context.Context, f ir.Facts, namespaces *NamespaceIndex, limit int) ([]Edge, error) {
	var edges []Edge
	add := func(item ir.ModuleItem, target ir.Ref, kind string, c ir.Confidence, basis string) error {
		if len(edges) >= limit {
			return ErrEdgeLimit
		}
		edges = append(edges, Edge{Edge: item.Ref.To(target), RelationKind: pkg.RelationKind(kind), Confidence: c, Basis: basis, Path: f.Path, Span: item.Span})
		return nil
	}
	for _, item := range namespaces.ModuleItems[f.Path] {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if item.Site.Import < 0 {
			targets := []bindingTarget{}
			// Exporting an imported local name preserves that binding in the chain.
			if ref, ok := namespaces.LocalImport(f, item.LocalName, item.Span, ir.BothSpaces); ok {
				targets = append(targets, bindingTarget{Ref: ref, Confidence: ir.Exact})
			} else {
				for i := range f.Declarations {
					if MatchesLocalExport(f, item, i) {
						targets = append(targets, bindingTarget{Ref: ir.DeclarationRef(f.Path, i), Confidence: ir.Exact})
					}
				}
			}
			for _, target := range namespaces.UniqueBindingTargets(targets) {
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
