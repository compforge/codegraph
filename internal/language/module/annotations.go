package module

import (
	"github.com/compforge/codegraph/internal/analysis/inference"
	"github.com/compforge/codegraph/internal/analysis/types"

	"github.com/compforge/codegraph/internal/ir"
)

func (v *valueResolver) declared(f ir.Facts, expr ir.ValueExpr, read inference.ReadType) (ir.Type, error) {
	confidence := ir.Exact
	if expr.Nullable || expr.Application.End != 0 || len(expr.Filters) != 0 || expr.Presence != ir.DeclaredPresence {
		confidence = ir.Constrained
	}
	if expr.Op == ir.IntrinsicValue || expr.Op == ir.ComputedType {
		t := ir.Type{Intrinsic: expr.Intrinsic, Literal: expr.Literal, Expression: expr.Expression, Layers: expr.Layers, MemberRules: expr.MemberRules, Confidence: confidence}
		if expr.Application.End != 0 {
			t.Application = ir.SourceLocation{Path: f.Path, Span: expr.Application}
		}
		return t, nil
	}
	if expr.Op == ir.CompoundType {
		if err := v.graph.Values.Charge(len(expr.Compound.Parts)); err != nil {
			return ir.Type{}, err
		}
		parts := make([]ir.Type, 0, len(expr.Compound.Parts))
		for _, part := range expr.Compound.Parts {
			if err := v.ctx.Err(); err != nil {
				return ir.Type{}, err
			}
			t, err := v.declared(f, part, read)
			if err != nil {
				return ir.Type{}, err
			}
			if t.Known() {
				parts = append(parts, t)
			}
		}
		// Record every dependency before deciding whether this application
		// can be published. A missing branch may acquire a type on the next solve.
		if len(parts) < 2 || len(parts) != len(expr.Compound.Parts) {
			return ir.Type{}, nil
		}
		return types.Wrap(types.Compose(expr.Compound.Kind, parts), expr, ir.Constrained), nil
	}
	if expr.Op == ir.ObjectType || expr.Op == ir.FunctionType {
		return ir.Type{Structural: ir.ExpressionKey{Path: f.Path, Span: expr.Input}, Layers: expr.Layers, MemberRules: expr.MemberRules, Confidence: confidence}, nil
	}
	if expr.Op == ir.TypeQuery {
		// The referenced signature may be compiled later in this pass.
		// Preserve the function identity until a callback needs a slot.
		b, err := v.resolveName(f, expr.Name, expr.Qualifier, expr.Input, queriedValues)
		if err != nil || len(b.Targets) != 1 {
			return ir.Type{}, err
		}
		target := b.Targets[0]
		if !target.IsDeclaration() || !v.files[target.Path].Declarations[target.Declaration].IsCallable() {
			return ir.Type{}, nil
		}
		return ir.Type{Symbol: v.namespaces.SymbolOf(target.Ref).ID, Layers: expr.Layers, MemberRules: expr.MemberRules, Confidence: target.Confidence.Weaker(confidence)}, nil
	}
	if expr.Op == ir.ConstructedType {
		targets := v.graph.Names[ir.SourceLocation{Path: f.Path, Span: expr.Input}].Targets
		if len(targets) != 1 || !targets[0].IsDeclaration() || v.files[targets[0].Path].Declarations[targets[0].Declaration].Kind != "class" {
			return ir.Type{}, nil
		}
		t := v.classType(targets[0])
		if expr.Application.End != 0 {
			t.Application = ir.SourceLocation{Path: f.Path, Span: expr.Application}
		}
		t.Layers = nil
		return t, nil
	}
	if expr.Op != ir.NamedType {
		return ir.Type{}, nil
	}
	var targets []bindingTarget
	if item, inline := f.Lexical.InlineImport(expr.Input); inline {
		// An imported qualifier cannot bind a local type parameter.
		var err error
		targets, _, err = v.itemTargets(item.Ref(f.Path), expr.Name, false, typeDeclarations)
		if err != nil {
			return ir.Type{}, err
		}
	} else {
		if parameter, ok := f.Lexical.Parameter(expr.Name, expr.Input); expr.Qualifier == "" && ok {
			if expr.Application.End != 0 {
				return ir.Type{}, nil
			}
			return ir.Type{Parameter: parameter, Layers: expr.Layers, MemberRules: expr.MemberRules, Confidence: ir.Constrained}, nil
		}
		binding, err := v.resolveName(f, expr.Name, expr.Qualifier, expr.Input, typeDeclarations)
		if err != nil {
			return ir.Type{}, err
		}
		targets = binding.Targets
	}
	var result ir.Type
	for _, target := range targets {
		if !target.IsDeclaration() {
			return ir.Type{}, nil
		}
		target.Confidence = target.Confidence.Weaker(confidence)
		d := v.files[target.Path].Declarations[target.Declaration]
		if d.Kind == "type_alias" && len(targets) == 1 {
			// Read the alias at its definition. Cyclic aliases have no seed.
			site := ir.DeclarationTypeKey(target.Path, d.NameSpan)
			template, err := v.readType(site, read)
			if err != nil || !template.Known() {
				return ir.Type{}, err
			}
			t := template
			if expr.Application.End != 0 {
				frame := ir.Substitution{Owner: ir.SourceLocation{Path: target.Path, Span: d.NameSpan}, TypeReference: ir.TypeReference{Application: ir.SourceLocation{Path: f.Path, Span: expr.Application}}}
				t, err = v.instantiate(t, ir.TypeMapper{frame}, read)
				if err != nil || !t.Known() {
					return ir.Type{}, err
				}
			}
			return types.Wrap(t, expr, target.Confidence), nil
		}
		if d.Kind != "interface" && d.Kind != "class" {
			return ir.Type{}, nil
		}
		id := v.namespaces.SymbolOf(target.Ref).ID
		if result.Symbol.Anchor.IsDeclaration() && result.Symbol != id {
			return ir.Type{}, nil
		}
		result.Symbol = id
		if expr.Application.End != 0 {
			result.Application = ir.SourceLocation{Path: f.Path, Span: expr.Application}
		}
		result.Layers = expr.Layers
		result.MemberRules = expr.MemberRules
		result.Confidence = result.Confidence.Stronger(target.Confidence)
	}
	return result, nil
}

// A class in value position exposes static members. Construction produces an instance.
func (v *valueResolver) classType(target bindingTarget) ir.Type {
	return ir.Type{Symbol: v.namespaces.SymbolOf(target.Ref).ID, Confidence: target.Confidence.Weaker(ir.Constrained), Layers: []ir.TypeLayer{ir.ClassValueLayer}}
}
