package module

import (
	"context"

	"github.com/compforge/codegraph/internal/semantic"
	"github.com/compforge/codegraph/pkg"
)

func resolveTypeRelations(ctx context.Context, files map[string]semantic.Facts, names []string, namespaces *NamespaceIndex, limit int) ([]Edge, []Issue, error) {
	var edges []Edge
	var issues []Issue
	add := func(e Edge) error {
		if len(edges) >= limit {
			return ErrEdgeLimit
		}
		edges = append(edges, e)
		return nil
	}
	for _, p := range names {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		f := files[p]
		for hint := range f.CandidateTypes {
			if hint.Blocked {
				continue
			}
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
			var targets []bindingTarget
			binder := moduleBinder{ctx, files, limit - len(edges), namespaces}
			lookup := typeDeclarations
			if hint.Space == semantic.ValueSpace {
				lookup = valueDeclarations
			}
			imported, matched, err := binder.useImportTargets(f, hint.Name, hint.Module, hint.Span, semantic.Span{}, lookup)
			if err != nil {
				return nil, nil, err
			}
			targets = imported
			if matched == semantic.NotApplicable && hint.Module == "" {
				// A nested base declaration must be visible from the derived type's scope.
				scope := f.Declarations[hint.Owner].Parent
				for scope >= -1 {
					for i, d := range f.Declarations {
						if d.Parent == scope && d.Name == hint.Name && (d.Kind == "class" || d.Kind == "interface") {
							targets = append(targets, bindingTarget{Ref: semantic.SourceRef(p, i), Confidence: "exact"})
						}
					}
					if len(targets) > 0 || scope == -1 {
						break
					}
					scope = f.Declarations[scope].Parent
				}
			}
			var eligible []bindingTarget
			for _, target := range targets {
				if !target.IsDeclaration() {
					continue
				}
				kind := files[target.Path].Declarations[target.Declaration].Kind
				allowed := kind == "class"
				if hint.Space == semantic.TypeSpace {
					allowed = kind == "interface"
				}
				if allowed {
					eligible = append(eligible, target)
				}
			}
			eligible = uniqueBindingTargets(eligible)
			if len(eligible) == 0 {
				issues = append(issues, Issue{Path: p, Code: "unresolved_type_relation", Reference: hint.Name, Relation: hint.Kind, Span: hint.Span})
			}
			for _, target := range eligible {
				if err := add(Edge{Source: semantic.SourceRef(p, hint.Owner), Target: target.Ref, Kind: pkg.RelationKind(hint.Kind), Confidence: target.Confidence, Basis: hint.Basis, Path: p, Span: hint.Span}); err != nil {
					return nil, nil, err
				}
			}
		}
	}
	return edges, issues, nil
}
