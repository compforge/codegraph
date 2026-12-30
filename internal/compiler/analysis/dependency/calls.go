package dependency

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
)

// +spec=Only an application's own callee binding can reclassify it as a conversion.
// +link=component://docs/compiler/README.md
func Classify(ctx context.Context, g *ir.Graph) error {
	defer g.Classification.Release()
	for _, path := range g.Scope.Names {
		f := g.Scope.Files[path]
		external := g.Scope.Resolution.External[path]
		sites := g.Calls[path]
		for i, c := range f.Calls {
			if err := ctx.Err(); err != nil {
				return err
			}
			site := ir.CallSite{Ordinal: i, Owner: ir.EnclosingDeclaration(f, c.Span)}
			site.Callee = g.CalleeAt(path, c.CalleeSpan())
			if site.Callee != nil && site.Callee.Operation == ir.TypeConversion || g.Classification.Conversions[ir.SourceLocation{Path: path, Span: c.Span}] {
				continue
			}
			if external != nil {
				site.Origin = external.CallOrigin(c)
				site.Excluded = site.Origin.OutsideRepository()
			}
			// A checked callee is fallback evidence. Keep the application in
			// dispatch so a repository target can still take precedence.
			if !site.Excluded && site.Callee != nil && site.Callee.Origin.OutsideRepository() {
				site.Origin = site.Callee.Origin
			}
			sites = append(sites, site)
			g.EvaluateCall(&sites[len(sites)-1])
		}
		if len(sites) != 0 {
			g.Calls[path] = sites
		}
	}
	return nil
}
