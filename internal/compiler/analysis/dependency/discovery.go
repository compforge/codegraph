package dependency

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// DiscoverUses consumes the per-document facts produced by PrepareDiscovery.
// A bare name can already identify a dependency before its role is known.
// +link=component://docs/compiler/README.md#依赖发现与细化
func DiscoverUses(ctx context.Context, g *ir.Graph) error {
	for _, path := range g.Scope.Names {
		if err := ctx.Err(); err != nil {
			return err
		}
		f := g.Scope.Files[path]
		inputs := g.Discovery[path]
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
			direct := inputs.CallImports[site.Ordinal]
			u := ir.Use{
				UseSite:  ir.UseSite{Form: pkg.Calls, Ordinal: site.Ordinal, Owner: site.Owner, Direct: direct.Item},
				Bindings: site.Targets,
			}
			origin, status := pkg.OriginUnknown, pkg.StatusUnresolved
			if len(site.Targets) == 0 {
				if site.Origin.OutsideRepository() {
					origin = site.Origin
					site.Gap = ""
				}
				if site.Gap == "dynamic_call" {
					status = pkg.StatusDynamic
				}
			}
			u.Resolve(g.Index, origin, status)
			if site.Gap != "" && len(site.Targets) == 0 {
				name := c.Name
				if inputs.Rules.QualifyCallDiagnostics && c.Receiver != "" {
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
					ImportFailure: importFailure(direct, reason),
				})
			}
			g.Uses[path] = append(g.Uses[path], u)
		}
		bound := make([]*ir.ReferenceBinding, len(inputs.References))
		for _, index := range inputs.BindingIndices {
			b := &g.Bindings[index]
			bound[b.Reference] = b
		}
		for i, site := range inputs.References {
			if err := ctx.Err(); err != nil {
				return err
			}
			if site.Included {
				reference(g, f, i, inputs, bound[i], calls[f.References[i].Span])
			}
		}
		// Uses own the targets now. References above still needed the callee
		// to distinguish a failed binding from a failed invocation.
		delete(g.Calls, path)
		delete(g.Discovery, path)
	}
	g.Calls, g.Discovery = nil, nil
	return nil
}

// +spec=Only a matching invoked declaration can subsume a callee read.
// +why=Reading a function variable and calling the function it holds are distinct facts.
func reference(g *ir.Graph, f ir.Facts, i int, inputs *ir.DiscoveryInputs, b *ir.ReferenceBinding, call *ir.CallSite) {
	r := f.References[i]
	site := inputs.References[i]
	direct := inputs.ReferenceImports[i]
	u := ir.Use{UseSite: ir.UseSite{
		Form: r.UseKind(), Ordinal: i, Owner: r.Owner, Decorated: r.Decorated,
		Direct: direct.Item,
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
		if roles == 0 && inputs.Rules.TypeOnlyDeclarations && (u.Form == ir.NameUse || u.Form == ir.CompositeKeyUse) && !g.Plan.DeferName(f.Path, u) {
			for j := range u.Bindings {
				if g.Index.Entities[u.Bindings[j].Target].IsType() {
					u.Bindings[j].Roles = ir.RoleType
				}
			}
		}
	}
	origin := site.Origin()
	status, code := pkg.StatusUnresolved, "unresolved_reference"
	if b != nil && b.Reason == "dynamic_receiver" {
		status, code = pkg.StatusDynamic, "dynamic_reference"
	}
	u.Resolve(g.Index, origin, status)
	// A dispatch target cannot by itself explain an unresolved lexical binding.
	if b != nil && b.State == ir.Unresolved && !origin.OutsideRepository() && (call == nil || call.Gap == "" || len(call.Targets) > 0) {
		g.RecordUseGap(&u, ir.Gap{
			Resolution: u.Resolution, Path: f.Path, Span: r.Span, Code: code,
			Reference: r.Name, Relation: string(r.UseKind()), Reason: b.Reason,
			ImportFailure: importFailure(direct, b.Reason),
		})
	}
	g.Uses[f.Path] = append(g.Uses[f.Path], u)
}

// +spec=Propagate an import failure only along a unique direct source binding.
// +why=Shadowing, member access and multiple reaching imports can change the target.
func importFailure(direct ir.DirectImport, reason string) string {
	if reason != "import_target_unknown" {
		return ""
	}
	return direct.Failure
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
