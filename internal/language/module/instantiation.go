package module

import (
	"github.com/compforge/codegraph/internal/analysis/inference"
	"github.com/compforge/codegraph/internal/analysis/types"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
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

// A method can bind its own parameters as well as the enclosing receiver's.
// An inherited member takes its operands from the declaring base clause.
func (v *valueResolver) bindings(receiver ir.Type, target Ref, call ir.SourceLocation) ir.TypeMapper {
	if !target.IsDeclaration() {
		return nil
	}
	f := v.files[target.Path]
	d := f.Declarations[target.Declaration]
	var frames ir.TypeMapper
	if call.End != 0 && f.Lexical.Generic(d.NameSpan) {
		frames = append(frames, ir.Substitution{Owner: ir.SourceLocation{Path: target.Path, Span: d.NameSpan}, TypeReference: ir.TypeReference{Application: call}})
	}
	root := receiver.Symbol.Anchor
	if root.IsDeclaration() && d.Parent >= 0 && !isStatic(f, d) {
		owner := ir.DeclarationRef(target.Path, d.Parent)
		if v.namespaces.SymbolOf(owner).ID != receiver.Symbol {
			var base ir.SourceLocation
			for _, edge := range v.graph.Hierarchy.Clauses(root) {
				if edge.Kind != pkg.Extends || edge.Target != owner {
					continue
				}
				if base.Path != "" {
					return frames
				}
				base = ir.SourceLocation{Path: edge.Path, Span: edge.Span}
			}
			if base.Path == "" {
				return frames
			}
			frames = append(frames, ir.Substitution{Owner: ir.SourceLocation{Path: target.Path, Span: f.Declarations[d.Parent].NameSpan}, TypeReference: ir.TypeReference{Application: base}})
			owner = root
		}
		if receiver.Application.Path != "" {
			name := v.files[owner.Path].Declarations[owner.Declaration].NameSpan
			frames = append(frames, ir.Substitution{Owner: ir.SourceLocation{Path: owner.Path, Span: name}, TypeReference: ir.TypeReference{Application: receiver.Application}})
		}
	}
	return append(frames, receiver.Bindings...)
}
