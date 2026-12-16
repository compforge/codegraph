package module

import (
	"slices"

	"github.com/compforge/codegraph/internal/semantic"
)

func (v *valueResolver) declared(f semantic.Facts, expr semantic.ValueExpr, read semantic.ReadType) (semantic.Type, error) {
	confidence := semantic.Exact
	if expr.Nullable || expr.Generic || len(expr.Filters) != 0 {
		confidence = semantic.Constrained
	}
	if expr.Op == semantic.ObjectType {
		return semantic.Type{Structural: semantic.ExpressionKey{Path: f.Path, Span: expr.Input}, Layers: expr.Layers, Filters: expr.Filters, Confidence: confidence}, nil
	}
	if expr.Op == semantic.ConstructedType {
		targets := v.graph.Names[semantic.SourceLocation{Path: f.Path, Span: expr.Input}].Targets
		if len(targets) != 1 || !targets[0].IsDeclaration() || v.files[targets[0].Path].Declarations[targets[0].Declaration].Kind != "class" {
			return semantic.Type{}, nil
		}
		t := v.classType(targets[0])
		t.Layers = nil
		return t, nil
	}
	if expr.Op != semantic.NamedType {
		return semantic.Type{}, nil
	}
	if expr.Qualifier == "" && f.Lexical.TypeParameterAt(expr.Name, expr.Input) {
		return semantic.Type{}, nil
	}
	binding, err := v.resolveName(f, expr.Name, expr.Qualifier, expr.Input, typeDeclarations)
	targets := binding.Targets
	if err != nil {
		return semantic.Type{}, err
	}
	var result semantic.Type
	for _, target := range targets {
		if !target.IsDeclaration() {
			return semantic.Type{}, nil
		}
		target.Confidence = target.Confidence.Weaker(confidence)
		d := v.files[target.Path].Declarations[target.Declaration]
		if d.Kind == "type_alias" && len(targets) == 1 {
			// Read the alias at its definition. Cyclic aliases have no seed.
			site := semantic.ExpressionKey{Path: target.Path, Span: d.NameSpan}
			if read == nil {
				// Signatures may refer to aliases before the expressions pass.
				if err := v.graph.Values.Solve(v.ctx, site, v.infer); err != nil {
					return semantic.Type{}, err
				}
				read = v.graph.Values.Read
			}
			types := read(site)
			if len(types) != 1 {
				return semantic.Type{}, nil
			}
			t := types[0]
			// Filtering the container itself says nothing about its elements.
			if len(expr.Filters) != 0 && len(t.Layers) != 0 {
				return semantic.Type{}, nil
			}
			t.Filters = slices.Concat(expr.Filters, t.Filters)
			t.Layers = slices.Concat(expr.Layers, t.Layers)
			t.Confidence = t.Confidence.Weaker(target.Confidence)
			return t, nil
		}
		if d.Kind != "interface" && d.Kind != "class" {
			return semantic.Type{}, nil
		}
		id := v.namespaces.SymbolOf(target.Ref).ID
		if result.Symbol.Anchor.IsDeclaration() && result.Symbol != id {
			return semantic.Type{}, nil
		}
		result.Symbol = id
		if expr.Generic && len(f.Values.TypeArguments[expr.Input]) != 0 {
			result.Application = semantic.ExpressionKey{Path: f.Path, Span: expr.Input}
		}
		result.Layers = expr.Layers
		result.Filters = expr.Filters
		result.Confidence = result.Confidence.Stronger(target.Confidence)
	}
	return result, nil
}

// A class in value position exposes static members. Construction produces an instance.
func (v *valueResolver) classType(target bindingTarget) semantic.Type {
	return semantic.Type{Symbol: v.namespaces.SymbolOf(target.Ref).ID, Confidence: target.Confidence.Weaker(semantic.Constrained), Layers: []semantic.TypeLayer{semantic.ClassValueLayer}}
}
