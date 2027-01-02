package dependency

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// PrepareDiscovery selects references, resolves call and reference origins,
// and records direct imports once reaching definitions are available.
// +spec=Repository proofs outrank external origins. A checked call origin
// takes precedence over selector and lexical evidence.
// +link=component://docs/compiler/pipeline.md#依赖发现的输入
func PrepareDiscovery(ctx context.Context, g *ir.Graph) error {
	for _, path := range g.Scope.Names {
		if err := ctx.Err(); err != nil {
			return err
		}
		f := g.Scope.Files[path]
		external := g.Scope.Resolution.External[path]
		inputs := g.DiscoveryFor(path)
		// Direct imports depend on reaching definitions computed after linking.
		for i := range g.Uses[path] {
			u := &g.Uses[path][i]
			if u.IsHeritage() {
				h := f.TypeRelations[u.Ordinal]
				u.Direct = directImport(g, f, h.Name, h.Module, h.Span, h.Space, !h.Blocked)
			}
		}
		for i, r := range f.References {
			if err := ctx.Err(); err != nil {
				return err
			}
			if inputs.References[i].NonSymbol || g.Preparation.OmittedMemberReads[path][i] {
				continue
			}
			target, local := f.Local(r)
			if !r.Candidate(local) || g.Plan.OmitReference(f, r, target, local) {
				continue
			}
			site := &inputs.References[i]
			site.Included = true
			site.Direct = directImport(g, f, r.Name, r.Receiver, r.Span, r.Space().Root(r.Receiver), local == ir.NotApplicable)
			if len(g.Scope.Resolution.DeferredImports) > 0 && r.Receiver != "" {
				inputs.RecordDeferredQualifier(g, f, i)
			}
			if g.ReferenceOrigin(*site) == pkg.OriginUnknown {
				origin := pkg.OriginUnknown
				if external != nil {
					origin = external.ReferenceOrigin(r, local != ir.NotApplicable)
				}
				selected := g.Selections[ir.SourceLocation{Path: path, Span: r.Span}]
				site.SetFallback(memberOrigin(selected, r.Name, r.UseKind(), origin))
			}
			if r.AliasTarget && r.Owner >= 0 && r.UseKind() == pkg.UsesType {
				g.CompleteTypeAlias(ir.DeclarationRef(path, r.Owner), g.ReferenceOrigin(*site))
			}
		}
		for i := range g.Calls[path] {
			if err := ctx.Err(); err != nil {
				return err
			}
			site := &g.Calls[path][i]
			c := f.Calls[site.Ordinal]
			if direct, shared := inputs.CalleeImport(c); shared {
				site.Direct = direct
			} else {
				site.Direct = directImport(g, f, c.Name, c.Receiver, c.NameSpan, ir.ValueSpace, c.Imported)
			}
			if qualifier, shared := inputs.ReceiverQualifier(g, path, c); shared {
				site.Qualifier = qualifier
			} else {
				site.Qualifier = g.CallQualifier(f, c)
			}
			selected := g.Selections[ir.SourceLocation{Path: path, Span: c.CalleeSpan()}]
			site.Origin = memberOrigin(selected, c.Name, pkg.Calls, site.Origin)
		}
		g.ReleaseLexical(path)
	}
	// External name resolvers can also reference the document's lexical table.
	g.Scope.Resolution.External = nil
	return ctx.Err()
}

func directImport(g *ir.Graph, f ir.Facts, name, receiver string, span ir.Span, space ir.BindingSpace, allowed bool) *ir.Ref {
	if allowed && receiver == "" {
		if ref, ok := g.LocalImport(f, name, span, space); ok {
			return &ref
		}
	}
	return nil
}

// +spec=Only a unanimous union can classify a member without a repository
// target. A builtin property alone does not establish a callable.
func memberOrigin(s ir.Selection, name string, operation pkg.RelationKind, fallback pkg.TargetOrigin) pkg.TargetOrigin {
	if len(s.Parts) == 0 && s.MemberOrigin.OutsideRepository() && (operation != pkg.Calls || s.ExternalCallable) {
		return s.MemberOrigin
	}
	if s.Receiver.IsExternal() && s.Receiver.AllowsMember(name) {
		return pkg.OriginExternal
	}
	if len(s.Parts) == 0 || s.PartsKind() != ir.Union {
		return fallback
	}
	origin := memberOrigin(s.Parts[0], name, operation, pkg.OriginUnknown)
	for _, part := range s.Parts[1:] {
		if origin != memberOrigin(part, name, operation, pkg.OriginUnknown) {
			return fallback
		}
	}
	if origin.OutsideRepository() {
		return origin
	}
	return fallback
}
