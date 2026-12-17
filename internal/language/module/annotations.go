package module

import (
	"slices"

	"github.com/compforge/codegraph/internal/semantic"
	"github.com/compforge/codegraph/pkg"
)

func (v *valueResolver) declared(f semantic.Facts, expr semantic.ValueExpr, read semantic.ReadType) (semantic.Type, error) {
	confidence := semantic.Exact
	if expr.Nullable || expr.Application.End != 0 || len(expr.Filters) != 0 {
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
				// Signatures may refer to aliases before the inference pass.
				if err := v.inference().Solve(v.ctx, site); err != nil {
					return semantic.Type{}, err
				}
				read = v.graph.Values.Read
			}
			types := read(site)
			if len(types) != 1 {
				return semantic.Type{}, nil
			}
			return wrapType(types[0], expr, target.Confidence), nil
		}
		if d.Kind != "interface" && d.Kind != "class" {
			return semantic.Type{}, nil
		}
		id := v.namespaces.SymbolOf(target.Ref).ID
		if result.Symbol.Anchor.IsDeclaration() && result.Symbol != id {
			return semantic.Type{}, nil
		}
		result.Symbol = id
		if expr.Application.End != 0 {
			result.Application = semantic.ExpressionKey{Path: f.Path, Span: expr.Application}
		}
		result.Layers = expr.Layers
		result.Filters = expr.Filters
		result.Confidence = result.Confidence.Stronger(target.Confidence)
	}
	return result, nil
}

func (v *valueResolver) staticType(target bindingTarget) (semantic.Type, bool) {
	switch v.files[target.Path].Declarations[target.Declaration].Kind {
	case "class":
		return v.classType(target), true
	case "enum":
		return semantic.Type{Symbol: v.namespaces.SymbolOf(target.Ref).ID, Confidence: target.Confidence, Layers: []semantic.TypeLayer{semantic.EnumValueLayer}}, true
	}
	return semantic.Type{}, false
}

// A class in value position exposes static members. Construction produces an instance.
func (v *valueResolver) classType(target bindingTarget) semantic.Type {
	return semantic.Type{Symbol: v.namespaces.SymbolOf(target.Ref).ID, Confidence: target.Confidence.Weaker(semantic.Constrained), Layers: []semantic.TypeLayer{semantic.ClassValueLayer}}
}

func wrapType(t semantic.Type, expr semantic.ValueExpr, confidence semantic.Confidence) semantic.Type {
	// Filtering the container itself says nothing about its elements.
	if len(expr.Filters) != 0 && len(t.Layers) != 0 {
		return semantic.Type{}
	}
	t.Filters = slices.Concat(expr.Filters, t.Filters)
	t.Layers = slices.Concat(expr.Layers, t.Layers)
	t.Confidence = t.Confidence.Weaker(confidence)
	return t
}

// +spec=Match a member's type parameter by position on its declaring type.
// Bind the argument in the document that applied that type, never by spelling at the use.
// +link=component://docs/languages.md
func (v *valueResolver) memberArgument(receiver semantic.Type, member Ref, expr semantic.ValueExpr, read semantic.ReadType) (semantic.Type, error) {
	f := v.files[member.Path]
	d := f.Declarations[member.Declaration]
	if expr.Op != semantic.NamedType || expr.Qualifier != "" || expr.Application.End != 0 || d.Parent < 0 ||
		isStatic(f, d) || d.Method != nil && len(d.Method.TypeParameters) != 0 {
		return semantic.Type{}, nil
	}
	parent := f.Declarations[d.Parent]
	i := slices.Index(f.Values.TypeParameters[parent.NameSpan], expr.Name)
	if i < 0 {
		return semantic.Type{}, nil
	}
	owner := semantic.DeclarationRef(member.Path, d.Parent)
	site := receiver.Application
	if v.namespaces.SymbolOf(owner).ID != receiver.Symbol {
		site = semantic.ExpressionKey{}
		for _, e := range v.graph.Hierarchy.Clauses(receiver.Symbol.Anchor) {
			if e.Kind != pkg.Extends || e.Target != owner {
				continue
			}
			if site.Path != "" {
				return semantic.Type{}, nil
			}
			site = semantic.ExpressionKey{Path: e.Path, Span: e.Span}
		}
	}
	source := v.files[site.Path]
	if source.Values == nil || i >= len(source.Values.TypeArguments[site.Span]) {
		return semantic.Type{}, nil
	}
	t, err := v.declared(source, source.Values.TypeArguments[site.Span][i], read)
	return wrapType(t, expr, semantic.Constrained), err
}
