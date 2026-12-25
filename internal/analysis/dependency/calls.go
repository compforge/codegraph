package dependency

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
)

// +spec=Only an application's own callee binding can reclassify it as a conversion.
// +link=component://docs/compiler.md
func Classify(ctx context.Context, g *ir.Graph) error {
	for _, path := range g.Scope.Names {
		f := g.Scope.Files[path]
		for i, c := range f.Calls {
			if err := ctx.Err(); err != nil {
				return err
			}
			site := ir.CallSite{Ordinal: i, Owner: ir.EnclosingDeclaration(f, c.Span)}
			site.Callee = g.CalleeAt(path, c.CalleeSpan())
			if site.Callee != nil && site.Callee.Operation == ir.TypeConversion || g.Conversions[ir.SourceLocation{Path: path, Span: c.Span}] {
				continue
			}
			if f.External != nil {
				site.Origin = f.External.CallOrigin(c)
				site.Excluded = site.Origin.OutsideRepository()
			}
			g.Calls[path] = append(g.Calls[path], site)
		}
	}
	return nil
}
