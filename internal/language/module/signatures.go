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
			params := f.Values.Parameters[d.NameSpan]
			result, hasResult := f.Values.Results[d.NameSpan]
			if len(params) == 0 && !hasResult {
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
			if hasResult {
				t, err := v.declared(f, result, nil)
				if err != nil {
					return err
				}
				sig.Results = []ir.Type{t}
			}
			if f.Lexical.Generic(d.NameSpan) {
				owner := ir.SourceLocation{Path: path, Span: d.NameSpan}
				if err := v.collectInferenceConstraints(&sig, owner); err != nil {
					return err
				}
			}
			g.Signatures[ir.DeclarationRef(path, i)] = sig
		}
	}
	return ctx.Err()
}
