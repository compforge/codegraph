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
		calls := map[ir.Span]*ir.CallSite{}
		for i := range g.Calls[path] {
			if err := ctx.Err(); err != nil {
				return err
			}
			site := &g.Calls[path][i]
			c := f.Calls[site.Ordinal]
			if c.NameSpan.End > c.NameSpan.Start {
				calls[c.NameSpan] = site
			}
			direct := directImport(g.Index, f, c.Name, c.Receiver, c.NameSpan, ir.ValueSpace, c.Imported)
			g.Uses[path] = append(g.Uses[path], ir.Use{
				UseSite:  ir.UseSite{Form: pkg.Calls, Ordinal: site.Ordinal, Owner: site.Owner, Direct: direct},
				Bindings: site.Targets,
			})
			if site.Gap != "" && len(site.Targets) == 0 {
				name := c.Name
				if f.Language == "go" && c.Receiver != "" {
					name = c.Receiver + "." + name
				}
				g.Gaps = append(g.Gaps, ir.Gap{Path: path, Span: c.Span, Code: site.Gap, Reference: name, Relation: string(pkg.Calls)})
			}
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
		Direct: directImport(g.Index, f, r.Name, r.Receiver, r.Span, r.Space(), local == ir.NotApplicable),
	}}
	if b != nil {
		// A dispatch target cannot by itself explain an unresolved lexical binding.
		if b.State == ir.Unresolved && (call == nil || call.Gap == "" || len(call.Targets) > 0) {
			g.Gaps = append(g.Gaps, ir.Gap{Path: f.Path, Code: "unresolved_reference", Reference: r.Name, Relation: string(r.UseKind()), Span: r.Span, Reason: b.Reason})
		}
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
	g.Uses[f.Path] = append(g.Uses[f.Path], u)
}

func directImport(index *ir.Index, f ir.Facts, name, receiver string, span ir.Span, space ir.BindingSpace, allowed bool) *ir.Ref {
	if allowed && receiver == "" {
		if ref, ok := index.LocalImport(f, name, span, space); ok {
			return &ref
		}
		if f.Language == "go" {
			for i := range f.Imports {
				ref := ir.ImportItemRef(f.Path, i, -1)
				item := index.Entities[ref]
				if item.Binding != nil && item.Binding.Form == "namespace" && item.Binding.LocalName == name {
					return &ref
				}
			}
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

// Explicit type clauses are structural edges from the heritage pass. Derived method
// contracts do not introduce a new source occurrence.
func RecordTypeUses(ctx context.Context, g *ir.Graph) error {
	for _, path := range g.Scope.Names {
		f := g.Scope.Files[path]
		for i, h := range f.TypeRelations {
			if err := ctx.Err(); err != nil {
				return err
			}
			kind := pkg.RelationKind(h.Kind)
			var ids []int
			for id, e := range g.Hierarchy.Clauses(ir.SourceRef(path, h.Owner)) {
				if e.Kind == kind && e.Span == h.Span {
					ids = append(ids, id)
				}
			}
			direct := directImport(g.Index, f, h.Name, h.Module, h.Span, h.Space, !h.Blocked)
			site := ir.UseSite{Form: kind, Ordinal: i, Owner: h.Owner, Direct: direct}
			g.Index.Occurrences[path] = append(g.Index.Occurrences[path], ir.Occurrence{UseSite: site, Kind: kind, Edges: ids})
		}
	}
	return nil
}
