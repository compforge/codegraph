package golang

import (
	"context"
	"go/types"

	"github.com/compforge/codegraph/internal/compiler/analysis/dependency"
	"github.com/compforge/codegraph/internal/compiler/ir"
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
	return namespaces.UniqueBindingTargets(out)
}

func (c *checker) bindHeritage(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	ns := &NamespaceIndex{Index: g.Index}
	return dependency.BindHeritage(ctx, g, paths, limit, func(f ir.Facts, h ir.TypeRelation, _ int) ([]bindingTarget, error) {
		var eligible []bindingTarget
		if obj := c.uses[ir.SourceLocation{Path: f.Path, Span: h.Operand}]; obj != nil {
			if t, ok := obj.(*types.TypeName); ok && types.IsInterface(t.Type()) {
				if ref := c.decls[obj.Pos()]; ref.IsDeclaration() {
					eligible = append(eligible, bindingTarget{Ref: ref, Confidence: ir.Exact})
				}
			}
		} else {
			for _, target := range goTypeTargets(f, h.Name, h.Module, g.Scope.Files, ns) {
				if g.Scope.Files[target.Path].Declarations[target.Declaration].Kind == "interface" {
					eligible = append(eligible, target)
				}
			}
		}
		return eligible, nil
	})
}
