package module

import "github.com/compforge/codegraph/internal/compiler/ir"

func (v moduleBinder) heritageTargets(f ir.Facts, h ir.TypeRelation, limit int) ([]bindingTarget, error) {
	v.limit = limit
	lookup := typeDeclarations
	if h.Space == ir.ValueSpace {
		lookup = valueDeclarations
	}
	binding, err := v.resolveName(f, h.Name, h.Module, h.Span, lookup)
	if err != nil {
		return nil, err
	}
	want := "class"
	if h.Space == ir.TypeSpace {
		want = "interface"
	}
	var eligible []bindingTarget
	for _, t := range binding.Targets {
		if t.IsDeclaration() && v.files[t.Path].Declarations[t.Declaration].Kind == want {
			eligible = append(eligible, t)
		}
	}
	return v.namespaces.UniqueBindingTargets(eligible), nil
}
