package module

import (
	"github.com/compforge/codegraph/internal/analysis/inference"
	"github.com/compforge/codegraph/internal/analysis/types"
	"github.com/compforge/codegraph/internal/ir"
)

// Signatures can demand an alias or argument before joint inference starts.
// Inside a solve all reads go through the active dependency tracker.
func (v *valueResolver) readType(site ir.ExpressionKey, read inference.ReadType) (ir.Type, error) {
	if read == nil {
		if err := v.inference().Solve(v.ctx, site); err != nil {
			return ir.Type{}, err
		}
		read = v.graph.Values.Read
	}
	if set := read(site); len(set) == 1 {
		return set[0], nil
	}
	return ir.Type{}, nil
}

func (v *valueResolver) instantiate(t ir.Type, frames ir.TypeMapper, read inference.ReadType) (ir.Type, error) {
	return types.Substitute(t, frames, func(key ir.ExpressionKey) (ir.Type, error) {
		return v.readType(key, read)
	}, v.graph.Values.Charge)
}

// A bare type name and a construction with no value arguments can
// instantiate an all-default declaration. Share that instance across uses.
func (v *valueResolver) typeApplication(ref Ref, f ir.Facts, expr ir.ValueExpr) ir.SourceLocation {
	if expr.Application.End != 0 && (expr.Op != ir.ConstructedType || len(f.Values.TypeArguments[expr.Application]) != 0) {
		return ir.SourceLocation{Path: f.Path, Span: expr.Application}
	}
	owner := v.files[ref.Path]
	if owner.Values == nil {
		return ir.SourceLocation{}
	}
	name := owner.Declarations[ref.Declaration].NameSpan
	if expr.Op == ir.ConstructedType && (expr.Spread || len(f.Values.Arguments[expr.Application]) != 0) {
		if !owner.Lexical.Generic(name) {
			return ir.SourceLocation{}
		}
		return ir.SourceLocation{Path: f.Path, Span: expr.Application}
	}
	if defaults := owner.Values.TypeDefaults[name]; len(defaults) != 0 && defaults[0].Site.End != 0 {
		return ir.SourceLocation{Path: ref.Path, Span: name}
	}
	return ir.SourceLocation{}
}

func (v *valueResolver) substitution(ref Ref, site ir.SourceLocation) ir.Substitution {
	f := v.files[ref.Path]
	name := f.Declarations[ref.Declaration].NameSpan
	frame := ir.Substitution{Owner: ir.SourceLocation{Path: ref.Path, Span: name}, TypeReference: ir.TypeReference{Application: site}}
	if f.Values == nil || len(f.Values.TypeDefaults[name]) == 0 {
		return frame
	}
	defaults := f.Values.TypeDefaults[name]
	values := v.files[site.Path].Values
	args, explicit := values.TypeArguments[site.Span]
	// Without an explicit list a call chooses evidence per slot in inference.
	if op := values.Values[site.Span].Op; !explicit && (op == ir.CallResult || op == ir.MethodResult || op == ir.ConstructedType) {
		return frame
	}
	if len(args) < len(defaults) && defaults[len(args)].Site.End != 0 {
		frame.Defaults = &ir.DefaultRange{First: len(args), End: len(defaults)}
	}
	return frame
}

func (v *valueResolver) callBindings(target Ref, call ir.SourceLocation) ir.TypeMapper {
	if call.End == 0 || !target.IsDeclaration() {
		return nil
	}
	f := v.files[target.Path]
	if !f.Lexical.Generic(f.Declarations[target.Declaration].NameSpan) {
		return nil
	}
	return ir.TypeMapper{v.substitution(target, call)}
}

// Bind the declaring base first. Each argument is interpreted in the
// next derived declaration, ending at the concrete receiver application.
func (v *valueResolver) receiverBindings(receiver ir.Type, target Ref) (ir.TypeMapper, error) {
	f := v.files[target.Path]
	d := f.Declarations[target.Declaration]
	root := receiver.Symbol.Anchor
	if !root.IsDeclaration() || d.Parent < 0 || isStatic(f, d) || !f.Lexical.Generic(f.Declarations[d.Parent].NameSpan) {
		return receiver.Bindings, nil
	}
	owner := ir.DeclarationRef(target.Path, d.Parent)
	var frames ir.TypeMapper
	if v.namespaces.SymbolOf(owner).ID != receiver.Symbol {
		path, err := v.graph.Hierarchy.BasePath(v.ctx, root, owner, v.graph.Values.Charge)
		if err != nil || len(path) == 0 {
			return nil, err
		}
		for _, edge := range path {
			frames = append(frames, v.substitution(edge.Target, ir.SourceLocation{Path: edge.Path, Span: edge.Span}))
		}
		owner = root
	}
	if receiver.Application.Path != "" {
		frames = append(frames, v.substitution(owner, receiver.Application))
	}
	return append(frames, receiver.Bindings...), nil
}
