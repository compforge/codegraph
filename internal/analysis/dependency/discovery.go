package dependency

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// DiscoverUses joins source sites with proofs after dispatch has completed.
// A bare name can already identify a dependency before its role is known.
// +link=component://docs/compiler.md#依赖发现与细化
func DiscoverUses(ctx context.Context, g *ir.Graph) error {
	refs := make(map[string][]int)
	for i, b := range g.Bindings {
		refs[b.Path] = append(refs[b.Path], i)
	}
	for _, path := range g.Scope.Names {
		if err := ctx.Err(); err != nil {
			return err
		}
		f := g.Scope.Files[path]
		// Direct imports depend on reaching definitions computed after linking.
		for i := range g.Uses[path] {
			u := &g.Uses[path][i]
			if u.IsHeritage() {
				h := f.TypeRelations[u.Ordinal]
				u.Direct = directImport(g.Index, f, h.Name, h.Module, h.Span, h.Space, !h.Blocked)
			}
		}
		calls := map[ir.Span]*ir.CallSite{}
		for i := range g.Calls[path] {
			if err := ctx.Err(); err != nil {
				return err
			}
			site := &g.Calls[path][i]
			c := f.Calls[site.Ordinal]
			callee := c.CalleeSpan()
			if callee.End > callee.Start {
				calls[callee] = site
			}
			direct := directImport(g.Index, f, c.Name, c.Receiver, c.NameSpan, ir.ValueSpace, c.Imported)
			u := ir.Use{
				UseSite:  ir.UseSite{Form: pkg.Calls, Ordinal: site.Ordinal, Owner: site.Owner, Direct: direct},
				Bindings: site.Targets,
			}
			origin, status := pkg.OriginUnknown, pkg.StatusUnresolved
			if len(site.Targets) == 0 {
				if site.Origin.OutsideRepository() {
					origin = site.Origin
				} else {
					if f.External != nil {
						origin = f.External.CallOrigin(c)
					}
					selection := g.Selections[ir.SourceLocation{Path: path, Span: callee}]
					origin = memberOrigin(selection, c.Name, pkg.Calls, origin)
				}
				if origin.OutsideRepository() {
					site.Gap = ""
				}
				if site.Gap == "dynamic_call" {
					status = pkg.StatusDynamic
				}
			}
			u.Resolve(g.Index, origin, status)
			if site.Gap != "" && len(site.Targets) == 0 {
				name := c.Name
				if f.Language == "go" && c.Receiver != "" {
					name = c.Receiver + "." + name
				}
				// The call subsumes the callee diagnostic. Preserve its binding failure.
				var reason string
				if site.Callee != nil && site.Callee.State == ir.Unresolved {
					reason = site.Callee.Reason
				}
				g.RecordUseGap(&u, ir.Gap{
					Resolution: u.Resolution, Path: path, Span: c.Span, Code: site.Gap,
					Reference: name, Relation: string(pkg.Calls), Reason: reason,
					ImportFailure: importFailure(g.Index, u.Direct, reason),
				})
			}
			g.Uses[path] = append(g.Uses[path], u)
		}
		bound := make([]*ir.ReferenceBinding, len(f.References))
		for _, id := range refs[path] {
			b := &g.Bindings[id]
			bound[b.Reference] = b
		}
		for i, r := range f.References {
			if err := ctx.Err(); err != nil {
				return err
			}
			if g.OmittedMemberReads[path][i] {
				continue
			}
			target, local := f.Local(r)
			if !r.Candidate(local) || g.Plan.OmitReference(f, r, target, local) {
				continue
			}
			reference(g, f, i, bound[i], calls[r.Span], local)
		}
	}
	return nil
}

// +spec=Only a matching invoked declaration can subsume a callee read.
// +why=Reading a function variable and calling the function it holds are distinct facts.
func reference(g *ir.Graph, f ir.Facts, i int, b *ir.ReferenceBinding, call *ir.CallSite, local ir.MatchState) {
	r := f.References[i]
	u := ir.Use{UseSite: ir.UseSite{
		Form: r.UseKind(), Ordinal: i, Owner: r.Owner, Decorated: r.Decorated,
		Direct: directImport(g.Index, f, r.Name, r.Receiver, r.Span, r.Space().Root(r.Receiver), local == ir.NotApplicable),
	}}
	if b != nil {
		roles := explicitRoles(b.Operation)
		for _, t := range b.Targets {
			if b.Operation == ir.CallTargetUse && call.Invokes(t.Ref) && t.IsDeclaration() && g.Scope.Files[t.Path].Declarations[t.Declaration].IsCallable() {
				continue
			}
			u.Bindings = append(u.Bindings, ir.UseBinding{Target: t.Ref, Confidence: t.Confidence, Basis: b.Basis, Roles: roles})
		}
		if len(b.Targets) > 0 && len(u.Bindings) == 0 {
			return // The call already accounts for all callee targets.
		}
	}
	origin := pkg.OriginUnknown
	if len(u.Bindings) == 0 {
		if f.External != nil {
			origin = f.External.ReferenceOrigin(r, local != ir.NotApplicable)
		}
		selected := g.Selections[ir.SourceLocation{Path: f.Path, Span: r.Span}]
		origin = memberOrigin(selected, r.Name, r.UseKind(), origin)
	}
	u.Resolve(g.Index, origin, pkg.StatusUnresolved)
	// A dispatch target cannot by itself explain an unresolved lexical binding.
	if b != nil && b.State == ir.Unresolved && !origin.OutsideRepository() && (call == nil || call.Gap == "" || len(call.Targets) > 0) {
		g.RecordUseGap(&u, ir.Gap{
			Resolution: u.Resolution, Path: f.Path, Span: r.Span, Code: "unresolved_reference",
			Reference: r.Name, Relation: string(r.UseKind()), Reason: b.Reason,
			ImportFailure: importFailure(g.Index, u.Direct, b.Reason),
		})
	}
	g.Uses[f.Path] = append(g.Uses[f.Path], u)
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

// +spec=Propagate an import failure only along a unique direct source binding.
// +why=Shadowing, member access and multiple reaching imports can change the target.
func importFailure(index *ir.Index, direct *ir.Ref, reason string) string {
	if reason != "import_target_unknown" || direct == nil {
		return ""
	}
	return index.BoundImports[*direct].Failure
}

func directImport(index *ir.Index, f ir.Facts, name, receiver string, span ir.Span, space ir.BindingSpace, allowed bool) *ir.Ref {
	if allowed && receiver == "" {
		if ref, ok := index.LocalImport(f, name, span, space); ok {
			return &ref
		}
	}
	return nil
}

// Syntax, language binding and dispatch can already establish some roles.
func explicitRoles(form pkg.RelationKind) ir.Role {
	switch form {
	case ir.ReadWriteUse:
		return ir.RoleRead | ir.RoleWrite
	case pkg.Reads:
		return ir.RoleRead
	case pkg.Writes:
		return ir.RoleWrite
	case ir.TypeConversion, pkg.UsesType:
		return ir.RoleType
	case pkg.Decorates:
		return ir.RoleDecorator
	default:
		return 0
	}
}
