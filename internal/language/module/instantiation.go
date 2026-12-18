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

func (v *valueResolver) substitution(ref Ref, site ir.SourceLocation) ir.Substitution {
	name := v.files[ref.Path].Declarations[ref.Declaration].NameSpan
	return ir.Substitution{Owner: ir.SourceLocation{Path: ref.Path, Span: name}, TypeReference: ir.TypeReference{Application: site}}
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
