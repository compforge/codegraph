package module

import (
	"github.com/compforge/codegraph/internal/analysis/inference"
	"github.com/compforge/codegraph/internal/analysis/types"

	"github.com/compforge/codegraph/internal/ir"
)

func (v *valueResolver) declared(f ir.Facts, expr ir.ValueExpr, read inference.ReadType) (ir.Type, error) {
	return v.annotation(f, expr, func(key ir.ExpressionKey) (ir.Type, error) {
		return v.readType(key, read)
	})
}

func (v *valueResolver) annotation(f ir.Facts, expr ir.ValueExpr, read func(ir.ExpressionKey) (ir.Type, error)) (ir.Type, error) {
	confidence := ir.Exact
	if expr.Nullable || expr.Application.End != 0 || len(expr.Filters) != 0 || expr.Presence != ir.DeclaredPresence {
		confidence = ir.Constrained
	}
	if expr.Op == ir.IntrinsicValue || expr.Op == ir.ComputedType {
		t := ir.Type{Nullable: expr.Nullable, Intrinsic: expr.Intrinsic, Literal: expr.Literal, Expression: expr.Expression, Layers: expr.Layers, MemberRules: expr.MemberRules, Confidence: confidence}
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
			t, err := v.annotation(f, part, read)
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
		return ir.Type{Nullable: expr.Nullable, Structural: ir.ExpressionKey{Path: f.Path, Span: expr.Input}, Layers: expr.Layers, MemberRules: expr.MemberRules, Confidence: confidence}, nil
	}
	if expr.Op == ir.TypeQuery {
		// The referenced signature may be compiled later in this pass.
		// Preserve the function identity until a callback needs a slot.
		b, err := v.resolveName(f, expr.Name, expr.Qualifier, expr.Input, queriedValues)
		if err != nil {
			return ir.Type{}, err
		}
		if len(b.Targets) == 1 && b.Targets[0].IsDeclaration() {
			target := b.Targets[0]
			d := v.files[target.Path].Declarations[target.Declaration]
			if d.Kind == "enum" {
				return types.Wrap(v.enumType(target), expr, confidence), nil
			}
			if d.IsCallable() {
				return types.Wrap(v.functionType(target, nil), expr, confidence), nil
			}
			confidence = confidence.Weaker(target.Confidence)
		}
		if len(b.Targets) == 0 && b.ValueSite.End == 0 {
			binding := externalDeclaration(f, expr.Name, expr.Qualifier, expr.Input, queriedValues)
			if value := v.library.DeclarationType(binding.Value); value.Known() {
				return types.Wrap(value, expr, ir.Constrained), nil
			}
		}
		// Query the lexical declaration, independent of guards on runtime loads.
		at := b.DeclarationSite(v.files)
		if at.End == 0 || len(b.Targets) > 1 {
			return ir.Type{}, nil
		}
		key := ir.DeclarationTypeKey(at.Path, at.Span)
		if at.Path == f.Path && f.Values.Values[expr.Input].Op == ir.ValueName && !f.Values.HasOperand(at.Span) {
			key = ir.ExpressionKey{Path: f.Path, Span: expr.Input}
		}
		t, err := read(key)
		if err != nil || !t.Known() {
			return ir.Type{}, err
		}
		return types.Wrap(t, expr, confidence), nil
	}
	if expr.Op == ir.ConstructedType {
		targets := v.graph.Names[ir.SourceLocation{Path: f.Path, Span: expr.Input}].Targets
		if len(targets) == 0 {
			b := externalDeclaration(f, expr.Name, expr.Qualifier, expr.Input, valueDeclarations)
			if t := v.declarationInstance(f, expr, b); t.Known() {
				return types.Wrap(t, expr, ir.Constrained), nil
			}
		}
		if len(targets) == 0 && v.externalType(f, expr, ir.ValueSpace) {
			return externalReceiver(expr), nil
		}
		if len(targets) != 1 || !targets[0].IsDeclaration() || v.files[targets[0].Path].Declarations[targets[0].Declaration].Kind != "class" {
			return ir.Type{}, nil
		}
		t := v.classType(targets[0])
		t.Nullable = expr.Nullable
		t.Application = v.typeApplication(targets[0].Ref, f, expr)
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
			return ir.Type{Nullable: expr.Nullable, Parameter: parameter, Layers: expr.Layers, MemberRules: expr.MemberRules, Confidence: ir.Constrained}, nil
		}
		binding, err := v.resolveName(f, expr.Name, expr.Qualifier, expr.Input, typeDeclarations)
		if err != nil {
			return ir.Type{}, err
		}
		targets = binding.Targets
	}
	if len(targets) == 0 {
		if expr.Qualifier != "" && expr.Application.End == 0 {
			lit, err := v.enumLiteral(f, expr.Qualifier, expr.Name, expr.Input, namespaceDeclarations)
			if err != nil {
				return ir.Type{}, err
			}
			if lit != nil {
				t := ir.Type{Intrinsic: ir.IntrinsicType(lit.Kind), Literal: lit, Confidence: ir.Constrained}
				return types.Wrap(t, expr, ir.Constrained), nil
			}
		}
		b := externalDeclaration(f, expr.Name, expr.Qualifier, expr.Input, typeDeclarations)
		if t := v.declarationInstance(f, expr, b); t.Known() {
			return types.Wrap(t, expr, ir.Constrained), nil
		}
	}
	if len(targets) == 0 && v.externalType(f, expr, ir.TypeSpace) {
		return externalReceiver(expr), nil
	}
	var result ir.Type
	for _, target := range targets {
		if !target.IsDeclaration() {
			return ir.Type{}, nil
		}
		target.Confidence = target.Confidence.Weaker(confidence)
		d := v.files[target.Path].Declarations[target.Declaration]
		application := v.typeApplication(target.Ref, f, expr)
		if d.Kind == "type_alias" && len(targets) == 1 {
			// Read the alias at its definition. Cyclic aliases have no seed.
			site := ir.DeclarationTypeKey(target.Path, d.NameSpan)
			template, err := read(site)
			if err != nil || !template.Known() {
				return ir.Type{}, err
			}
			t := template
			if application.Path != "" {
				frame := v.substitution(target.Ref, application)
				t, err = types.Substitute(t, ir.TypeMapper{frame}, read, v.graph.Values.Charge)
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
		result.Nullable = expr.Nullable
		result.Symbol = id
		result.Application = application
		result.Layers = expr.Layers
		result.MemberRules = expr.MemberRules
		result.Confidence = result.Confidence.Stronger(target.Confidence)
	}
	return result, nil
}

func externalReceiver(expr ir.ValueExpr) ir.Type {
	return ir.Type{Intrinsic: ir.External, Nullable: expr.Nullable, Layers: expr.Layers, MemberRules: expr.MemberRules, Confidence: ir.Constrained}
}

// A class in value position exposes static members. Construction produces an instance.
func (v *valueResolver) classType(target bindingTarget) ir.Type {
	return ir.Type{Symbol: v.namespaces.SymbolOf(target.Ref).ID, Confidence: target.Confidence.Weaker(ir.Constrained), Layers: []ir.TypeLayer{ir.ClassValueLayer}}
}

// A negative predicate needs a complete domain before publishing a receiver.
// Read only immutable annotations and explicit arguments here. An inferred
// argument could still change during the current fixed-point solve.
// +link=component://docs/analysis.md#控制流与类型收窄
func (v *valueResolver) writtenType(key ir.ExpressionKey) (ir.Type, error) {
	return v.written.resolve(v, key, writtenOperand(v.files[key.Path], key), v.writtenType)
}

type annotationCache map[ir.ExpressionKey]ir.Type

func (c *annotationCache) resolve(v *valueResolver, key ir.ExpressionKey, expr ir.ValueExpr, read func(ir.ExpressionKey) (ir.Type, error)) (ir.Type, error) {
	if t, ok := (*c)[key]; ok {
		return t, nil
	}
	if err := v.ctx.Err(); err != nil {
		return ir.Type{}, err
	}
	if err := v.graph.Values.Charge(1); err != nil {
		return ir.Type{}, err
	}
	if *c == nil {
		*c = make(annotationCache)
	}
	// A cyclic alias cannot establish a finite type.
	(*c)[key] = ir.Type{}
	t, err := v.annotation(v.files[key.Path], expr, read)
	(*c)[key] = t
	return t, err
}

func writtenOperand(f ir.Facts, key ir.ExpressionKey) ir.ValueExpr {
	if f.Values == nil {
		return ir.ValueExpr{}
	}
	var expr ir.ValueExpr
	switch key.Role {
	case ir.DeclarationType:
		expr = f.Values.Values[key.Span]
	case ir.TypeDefault:
		expr = f.Values.TypeDefaults[key.Span][key.Slot].Template
	case ir.TypeArgument:
		args := f.Values.TypeArguments[key.Span]
		if key.Slot < 0 || key.Slot >= len(args) {
			return ir.ValueExpr{}
		}
		expr = args[key.Slot]
	default:
		return ir.ValueExpr{}
	}
	return expr
}
