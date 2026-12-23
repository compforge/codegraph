package golang

import (
	"context"
	"go/types"

	"github.com/compforge/codegraph/internal/ir"
)

// Go preserves the position of every result, including unsupported slots.
// The structural type retains container shape, pointer and addressability.
func (c *checker) signatures(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	ns := &NamespaceIndex{Index: g.Index}
	for _, path := range paths {
		f := g.Scope.Files[path]
		slots := func(shapes []*GoType, tuple *types.Tuple) []ir.Type {
			if len(shapes) == 0 && tuple.Len() == 0 {
				return nil
			}
			out := make([]ir.Type, max(len(shapes), tuple.Len()))
			for i := range out {
				if i < tuple.Len() {
					if checked := c.resultShape(tuple.At(i).Type()); checked != nil && !checked.partial {
						out[i] = structuralType(path, checked)
						out[i].Structural.Path = path
						continue
					}
				}
				if i >= len(shapes) {
					continue
				}
				shape := shapes[i]
				if shape == nil {
					continue
				}
				t := structuralType(path, shape)
				if refs := goNamedTypeRefs(f, shape, g.Scope.Files, ns); len(refs) == 1 {
					t.Symbol = g.Index.SymbolOf(refs[0]).ID
				}
				out[i] = t
			}
			return out
		}
		for i, d := range f.Declarations {
			if err := ctx.Err(); err != nil {
				return err
			}
			if shape := typeShape(d.Extension); shape != nil && shape.Kind == "function" {
				ref := ir.DeclarationRef(path, i)
				var params, results *types.Tuple
				t := c.literals[ir.SourceLocation{Path: path, Span: d.Span}]
				if obj := c.defs[ref]; obj != nil {
					t = obj.Type()
				}
				if validType(t) {
					if sig, ok := t.Underlying().(*types.Signature); ok {
						params, results = sig.Params(), sig.Results()
					}
				}
				g.Signatures[ref] = ir.Signature{Parameters: slots(shape.Parameters, params), Results: slots(shape.Results, results)}
			}
		}
	}
	return ctx.Err()
}
