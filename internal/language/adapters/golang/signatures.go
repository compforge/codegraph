package golang

import (
	"context"

	"github.com/compforge/codegraph/internal/semantic"
)

// Go preserves the position of every result, including unsupported slots.
// The structural type retains container shape, pointer and addressability.
func signatures(ctx context.Context, g *semantic.Graph, paths []string, limit int) error {
	ns := &NamespaceIndex{Index: g.Index}
	for _, path := range paths {
		f := g.Scope.Files[path]
		slots := func(shapes []*GoType) []semantic.Type {
			if len(shapes) == 0 {
				return nil
			}
			out := make([]semantic.Type, len(shapes))
			for i, shape := range shapes {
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
				g.Signatures[semantic.DeclarationRef(path, i)] = semantic.Signature{Parameters: slots(shape.Parameters), Results: slots(shape.Results)}
			}
		}
	}
	return ctx.Err()
}
