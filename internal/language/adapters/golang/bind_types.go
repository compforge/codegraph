package golang

import (
	"context"
	"go/types"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

func goTypeTargets(f ir.Facts, name, qualifier string, files map[string]ir.Facts, namespaces *NamespaceIndex) []bindingTarget {
	var paths []string
	if qualifier != "" {
		paths = namespaces.importedFiles(f)[qualifier]
	} else {
		paths = namespaces.ScopeFiles(f)
	}
	allowed := map[string]bool{}
	for _, p := range paths {
		allowed[p] = true
	}
	seen := map[ir.Ref]bool{}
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

func (c *checker) resolveTypeRelations(ctx context.Context, files map[string]ir.Facts, names []string, namespaces *NamespaceIndex, limit int) ([]Edge, []Gap, error) {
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
		for hint := range f.CandidateTypes {
			if hint.Blocked {
				continue
			}
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
			var eligible []bindingTarget
			if obj := c.uses[ir.SourceLocation{Path: p, Span: hint.Operand}]; obj != nil {
				if t, ok := obj.(*types.TypeName); ok && types.IsInterface(t.Type()) {
					if ref := c.decls[obj.Pos()]; ref.IsDeclaration() {
						eligible = append(eligible, bindingTarget{Ref: ref, Confidence: ir.Exact})
					}
				}
			} else {
				for _, target := range goTypeTargets(f, hint.Name, hint.Module, files, namespaces) {
					if files[target.Path].Declarations[target.Declaration].Kind == "interface" {
						eligible = append(eligible, target)
					}
				}
			}
			if len(eligible) == 0 {
				issues = append(issues, Gap{Path: p, Code: "unresolved_type_relation", Reference: hint.Name, Relation: hint.Kind, Span: hint.Span})
			}
			for _, target := range eligible {
				if err := add(Edge{Source: ir.SourceRef(p, hint.Owner), Target: target.Ref, Kind: pkg.RelationKind(hint.Kind), Confidence: target.Confidence, Basis: hint.Basis, Path: p, Span: hint.Span}); err != nil {
					return nil, nil, err
				}
			}
		}
	}
	return edges, issues, nil
}

func (c *checker) bindHeritage(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	return g.RecordRelations(c.resolveTypeRelations(ctx, g.Scope.Files, paths, &NamespaceIndex{Index: g.Index}, limit))
}
