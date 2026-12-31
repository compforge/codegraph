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
		calls := map[ir.Span]int{}
		for i := range g.Calls[path] {
			if err := ctx.Err(); err != nil {
				return err
			}
			site := &g.Calls[path][i]
			c := f.Calls[site.Ordinal]
			callee := c.CalleeSpan()
			if callee.End > callee.Start {
				calls[callee] = len(g.Uses[path])
			}
			direct := inputs.CallImports[site.Ordinal]
			u, code := g.CallUse(site, direct)
			if code != "" {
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
					Resolution: u.Resolution, Path: path, Span: c.Span, Code: code,
					Reference: name, Relation: string(pkg.Calls), Reason: reason,
					ImportFailure: importFailure(g.Index, direct, reason),
				})
			}
			g.AddUse(path, u)
		}
		// The durable uses now own the targets and any invocation diagnostic.
		delete(g.Calls, path)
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
				var call *ir.Use
				if id, ok := calls[f.References[i].Span]; ok {
					call = &g.Uses[path][id]
				}
				reference(g, f, i, inputs, bound[i], call)
			}
		}
		delete(g.Discovery, path)
	}
	g.Calls, g.Discovery = nil, nil
	return nil
}

// +spec=Only a matching invoked declaration can subsume a callee read.
// +why=Reading a function variable and calling the function it holds are distinct facts.
func reference(g *ir.Graph, f ir.Facts, i int, inputs *ir.DiscoveryInputs, b *ir.ReferenceBinding, call *ir.Use) {
	r := f.References[i]
	site := inputs.References[i]
	direct := inputs.ReferenceImports[i]
	u := ir.Use{UseSite: ir.UseSite{
		Form: r.UseKind(), Ordinal: i, Owner: r.Owner, Decorated: r.Decorated,
		Direct: direct,
	}}
	if b != nil {
		roles := explicitRoles(b.Operation)
		for _, t := range b.Targets {
			if b.Operation == ir.CallTargetUse && call != nil && ir.Invokes(call.Bindings, t.Ref) && t.IsDeclaration() && g.Scope.Files[t.Path].Declarations[t.Declaration].IsCallable() {
				continue
			}
			u.Bindings = append(u.Bindings, ir.UseBinding{Target: t.Ref, Confidence: t.Confidence, Basis: b.Basis, Roles: roles})
		}
		if len(b.Targets) > 0 && len(u.Bindings) == 0 {
			return // The call already accounts for all callee targets.
		}
	}
	origin := site.Origin()
	status, code := pkg.StatusUnresolved, "unresolved_reference"
	if b != nil && b.Reason == "dynamic_receiver" {
		status, code = pkg.StatusDynamic, "dynamic_reference"
	}
	u.Resolve(g.Index, origin, status)
	// A dispatch target cannot by itself explain an unresolved lexical binding.
	if b != nil && b.State == ir.Unresolved && !origin.OutsideRepository() && (call == nil || call.GapID == 0) {
		g.RecordUseGap(&u, ir.Gap{
			Resolution: u.Resolution, Path: f.Path, Span: r.Span, Code: code,
			Reference: r.Name, Relation: string(r.UseKind()), Reason: b.Reason,
			ImportFailure: importFailure(g.Index, direct, b.Reason),
		})
	}
	use := g.AddUse(f.Path, u)
	if inputs.Rules.TypeOnlyDeclarations && (use.Form == ir.NameUse || use.Form == ir.CompositeKeyUse) && g.Plan.NeedsRole(use) {
		for i := range use.Bindings {
			b := &use.Bindings[i]
			if b.Roles == 0 && g.Index.Nodes[b.Target].IsType() {
				b.Roles = ir.RoleType
			}
		}
		g.EvaluateUse(use)
	}
}

// +spec=Propagate an import failure only along a unique direct source binding.
// +why=Shadowing, member access and multiple reaching imports can change the target.
func importFailure(index *ir.Index, direct *ir.Ref, reason string) string {
	if direct == nil || reason != "import_target_unknown" {
		return ""
	}
	return index.Nodes[*direct].ImportFailure()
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
