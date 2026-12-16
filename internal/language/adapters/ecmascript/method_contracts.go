package ecmascript

import (
	"context"
	"strings"

	"github.com/compforge/codegraph/internal/analysis"
	"github.com/compforge/codegraph/pkg"
	canopy "m31labs.dev/canopy/pkg/facts"
)

// Start at each bound parent, not at the declaring class, where the new method
// would shadow the very declaration we want to find.
func methodRelations(ctx context.Context, g *analysis.SemanticGraph, paths []string, limit int) error {
	index := g.Index
	var edges []analysis.Edge
	for _, path := range paths {
		f := index.Files[path]
		for i, d := range f.Declarations {
			if err := ctx.Err(); err != nil {
				return err
			}
			if d.Parent < 0 || d.Kind != "method" || d.Method == nil || d.Name == "constructor" || strings.HasPrefix(d.Name, "#") {
				continue
			}
			owner := analysis.DeclarationRef(path, d.Parent)
			if index.Entities[owner].Kind != pkg.Class || len(index.Namespace(owner).Members(d.Name)) != 1 {
				continue
			}
			source := analysis.DeclarationRef(path, i)
			for _, parent := range g.Hierarchy.Clauses(owner) {
				if parent.Source == parent.Target || parent.Kind == pkg.Extends && index.Entities[parent.Target].Kind != pkg.Class {
					continue
				}
				root := analysis.BindingTarget{Ref: parent.Target, Confidence: parent.Confidence}
				targets, err := g.Hierarchy.Lookup(ctx, []analysis.BindingTarget{root}, d.Name, func(analysis.Ref) bool { return true }, limit-len(edges))
				if err != nil {
					return err
				}
				if len(targets) != 1 || targets[0].Ref == source {
					continue
				}
				target := targets[0]
				base := index.Files[target.Path].Declarations[target.Declaration]
				if !compatibleMethods(d.Method, base.Method) {
					continue
				}
				kind, basis := pkg.Overrides, "base_method"
				if parent.Kind == pkg.Implements {
					kind, basis = pkg.Implements, "interface_method"
				}
				edges = append(edges, index.ContractEdge(source, target.Ref, kind, basis, target.Confidence.Weaker(analysis.Constrained)))
			}
		}
	}
	return g.RecordRelations(edges, nil, nil)
}

// Structural candidates only. TypeScript allows a method to ignore trailing
// arguments. Generic substitution and structural assignability require type checking.
func compatibleMethods(impl, base *canopy.SignatureFact) bool {
	if base == nil || len(impl.TypeParameters) != 0 || len(base.TypeParameters) != 0 {
		return false
	}
	for i, p := range impl.Parameters {
		if i >= len(base.Parameters) {
			if !p.Optional && !p.Variadic {
				return false
			}
			continue
		}
		q := base.Parameters[i]
		if p.Variadic != q.Variadic || q.Optional && !p.Optional || p.Type != q.Type {
			return false
		}
	}
	if len(impl.Results) == 0 || len(base.Results) == 0 {
		return true
	}
	return base.Results[0].Type == "void" || impl.Results[0].Type == base.Results[0].Type
}
