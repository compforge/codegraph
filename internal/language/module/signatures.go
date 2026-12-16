package module

import (
	"context"

	"github.com/compforge/codegraph/internal/semantic"
)

// +spec=Resolve an annotation in the declaring document. A caller can use
// the signature even if it shadows every type name in that document.
// +link=component://docs/compiler.md
func (r Rules) Signatures(ctx context.Context, g *semantic.Graph, paths []string, limit int) error {
	v := valueResolver{moduleBinder: moduleBinder{ctx, g.Scope.Files, limit, &NamespaceIndex{g.Index, r.Policy}}, graph: g}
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
			sig := semantic.Signature{}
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
				sig.Results = []semantic.Type{t}
			}
			g.Signatures[semantic.DeclarationRef(path, i)] = sig
		}
	}
	return ctx.Err()
}
