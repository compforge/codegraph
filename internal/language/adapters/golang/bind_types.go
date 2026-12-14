package golang

import (
	"context"

	"github.com/compforge/codegraph/internal/analysis"
	"github.com/compforge/codegraph/pkg"
)

func goTypeTargets(f analysis.Facts, name, qualifier string, files map[string]analysis.Facts, namespaces *NamespaceIndex, module string) []bindingTarget {
	paths := namespaces.ScopeFiles(f)
	if qualifier != "" {
		paths = nil
		for _, imp := range f.Imports {
			for _, p := range namespaces.GoImportFiles(imp.Path) {
				alias := imp.Alias
				if alias == "" {
					alias = files[p].Package
				}
				if alias == qualifier {
					paths = append(paths, p)
				}
			}
		}
	}
	allowed := map[string]bool{}
	for _, p := range paths {
		allowed[p] = true
	}
	seen := map[analysis.Ref]bool{}
	var out []bindingTarget
	for _, p := range paths {
		key := namespaces.Roots[p]
		if seen[key] {
			continue
		}
		seen[key] = true
		for _, ref := range namespaces.Namespace(key).Members(name) {
			if !allowed[ref.Path] || qualifier != "" && !exported(name) {
				continue
			}
			switch files[ref.Path].Declarations[ref.Declaration].Kind {
			case "struct", "interface", "type", "type_alias":
				out = append(out, bindingTarget{Ref: ref, Confidence: "exact"})
			}
		}
	}
	return uniqueBindingTargets(out)
}

func resolveTypeRelations(ctx context.Context, files map[string]analysis.Facts, names []string, module string, namespaces *NamespaceIndex, limit int) ([]Edge, []Gap, error) {
	var edges []Edge
	var issues []Gap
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
		for _, hint := range f.TypeRelations {
			if hint.Blocked {
				continue
			}
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
			var targets []bindingTarget
			targets = goTypeTargets(f, hint.Name, hint.Module, files, namespaces, module)
			var eligible []bindingTarget
			for _, target := range targets {
				if !target.IsDeclaration() {
					continue
				}
				kind := files[target.Path].Declarations[target.Declaration].Kind
				sourceKind := f.Declarations[hint.Owner].Kind
				allowed := kind == "class" || kind == "interface"
				if f.Language == "go" || hint.Kind == "implements" || sourceKind == "interface" {
					allowed = kind == "interface"
				}
				if allowed {
					eligible = append(eligible, target)
				}
			}
			eligible = uniqueBindingTargets(eligible)
			if len(eligible) == 0 {
				issues = append(issues, Gap{Path: p, Code: "unresolved_type_relation", Reference: hint.Name, Relation: hint.Kind, Span: hint.Span})
			}
			for _, target := range eligible {
				if err := add(Edge{Source: analysis.SourceRef(p, hint.Owner), Target: target.Ref, Kind: pkg.RelationKind(hint.Kind), Confidence: target.Confidence, Basis: hint.Basis, Path: p, Span: hint.Span}); err != nil {
					return nil, nil, err
				}
			}
		}
	}
	return edges, issues, nil
}
