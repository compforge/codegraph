package module

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
)

// +spec=Resolve an annotation in the declaring document. A caller can use
// the signature even if it shadows every type name in that document.
// +link=component://docs/compiler.md
func (r Rules) Signatures(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	v := r.values(ctx, g, limit)
	for _, path := range paths {
		f := g.Scope.Files[path]
		if f.Values == nil {
			continue
		}
		for i, d := range f.Declarations {
			if err := ctx.Err(); err != nil {
				return err
			}
			owner := ir.SourceLocation{Path: path, Span: d.NameSpan}
			generic := f.Lexical.Generic(d.NameSpan)
			if generic && f.Values.Objects[d.NameSpan] != nil {
				shape := ir.Type{Structural: ir.ExpressionKey{Path: path, Span: d.NameSpan}}
				fields, err := v.collectInferenceConstraints(owner, []ir.Type{shape}, false)
				if err != nil {
					return err
				}
				if len(fields) != 0 {
					g.PropertyConstraints[g.Index.SymbolOf(ir.DeclarationRef(path, i)).ID] = fields
				}
			}
			params := f.Values.Parameters[d.NameSpan]
			result, hasResult := f.Values.Results[d.NameSpan]
			rest, variadic := f.Values.RestParameters[d.NameSpan]
			if len(params) == 0 && !hasResult && !variadic {
				continue
			}
			sig := ir.Signature{}
			for _, p := range params {
				t, err := v.declared(f, p, nil)
				if err != nil {
					return err
				}
				sig.Parameters = append(sig.Parameters, t)
			}
			if variadic {
				t, err := v.declared(f, rest, nil)
				if err != nil {
					return err
				}
				sig.Rest = &t
			}
			if hasResult {
				t, err := v.declared(f, result, nil)
				if err != nil {
					return err
				}
				sig.Results = []ir.Type{t}
			}
			// A construct signature binds the class's slots, not method-local slots.
			if d.Parent >= 0 {
				class := f.Declarations[d.Parent].NameSpan
				if ctor, ok := f.Values.Constructors[class]; ok && ctor == i {
					owner.Span = class
					generic = f.Lexical.Generic(class)
				}
			}
			if generic {
				var err error
				sig.InferenceConstraints, err = v.collectInferenceConstraints(owner, sig.Parameters, false)
				if err != nil {
					return err
				}
				sig.ResultConstraints, err = v.collectInferenceConstraints(owner, sig.Results, true)
				if err != nil {
					return err
				}
			}
			g.Signatures[ir.DeclarationRef(path, i)] = sig
		}
	}
	return ctx.Err()
}
