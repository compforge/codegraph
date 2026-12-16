package module

import (
	"context"

	"github.com/compforge/codegraph/internal/semantic"
	"github.com/compforge/codegraph/pkg"
)

// sourceItemEdges uses the same namespace and export policy as terminal binding,
// retaining the intermediate source names instead of flattening them away.
func sourceItemEdges(ctx context.Context, f semantic.Facts, namespaces *NamespaceIndex, limit int) ([]Edge, error) {
	var edges []Edge
	add := func(item semantic.ModuleItem, target semantic.Ref, kind string, c semantic.Confidence, basis string) error {
		if len(edges) >= limit {
			return ErrEdgeLimit
		}
		edges = append(edges, Edge{Source: item.Ref, Target: target, Kind: pkg.RelationKind(kind), Confidence: c, Basis: basis, Path: f.Path, Span: item.Span})
		return nil
	}
	for _, item := range namespaces.ModuleItems[f.Path] {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if item.Import < 0 {
			targets := []bindingTarget{}
			// Exporting an imported local name preserves that binding in the chain.
			if ref, ok := semantic.LocalImport(f, item.Binding.LocalName, item.Span, semantic.BothSpaces); ok {
				targets = append(targets, bindingTarget{Ref: ref, Confidence: semantic.Exact})
			} else {
				for i, d := range f.Declarations {
					if d.Name == item.Binding.LocalName && d.Parent == item.Owner {
						targets = append(targets, bindingTarget{Ref: semantic.DeclarationRef(f.Path, i), Confidence: semantic.Exact})
					}
				}
			}
			for _, target := range uniqueBindingTargets(targets) {
				if err := add(item, target.Ref, "aliases", target.Confidence, "local_export"); err != nil {
					return nil, err
				}
			}
			continue
		}
		if f.External != nil && f.External.Import(item.Import) {
			continue
		}
		imp := f.Imports[item.Import]
		paths := namespaces.ModulePaths(f, imp)
		c := namespaces.ImportConfidence(f, imp, len(paths))
		for _, p := range paths {
			if err := add(item, namespaces.Roots[p], "imports", c, namespaces.ImportBasis(f, imp)); err != nil {
				return nil, err
			}
		}
		for _, p := range namespaces.Modules[imp.Key(f.Path)].Gitlinks {
			if err := add(item, semantic.DocumentRef(p), "imports", c, "gitlink_boundary"); err != nil {
				return nil, err
			}
		}
		if item.Binding.Form == "namespace" {
			// An unaliased Python a.b import binds a, not the loaded a.b module.
			if namespaces.policy.NestedImport(imp) {
				continue
			}
			for _, p := range paths {
				if err := add(item, namespaces.Roots[p], "aliases", c, "namespace_import"); err != nil {
					return nil, err
				}
			}
			continue
		}
		if item.Binding.Form == "wildcard" || item.Binding.Form == "side_effect" {
			continue
		}
		var targets []bindingTarget
		for _, p := range paths {
			found := namespaces.Exports[semantic.ExportKey{Path: p, Name: item.Binding.ImportedName}].Items
			if len(found) > limit-len(targets) {
				return nil, ErrEdgeLimit
			}
			targets = append(targets, found...)
		}
		for _, target := range uniqueBindingTargets(targets) {
			if err := add(item, target.Ref, "aliases", target.Confidence.Weaker(c), "imported_export"); err != nil {
				return nil, err
			}
		}
	}
	return edges, nil
}
