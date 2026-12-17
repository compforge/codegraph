package semantic

import (
	"context"

	"github.com/compforge/codegraph/pkg"
)

// DiscoverUses joins source sites with proofs after dispatch has completed.
// A bare name can already identify a dependency before its role is known.
// +link=component://docs/compiler.md#依赖发现与细化
func (g *Graph) DiscoverUses(ctx context.Context) error {
	refs := make(map[string][]int)
	for i, b := range g.Bindings {
		refs[b.Path] = append(refs[b.Path], i)
	}
	for _, path := range g.Scope.Names {
		if err := ctx.Err(); err != nil {
			return err
		}
		f := g.Scope.Files[path]
		calls := map[Span]*CallSite{}
		for i := range g.Calls[path] {
			if err := ctx.Err(); err != nil {
				return err
			}
			site := &g.Calls[path][i]
			c := f.Calls[site.Ordinal]
			if c.NameSpan.End > c.NameSpan.Start {
				calls[c.NameSpan] = site
			}
			direct := directImport(g.Index, f, c.Name, c.Receiver, c.NameSpan, ValueSpace, c.Imported)
			g.Uses[path] = append(g.Uses[path], Use{
				UseSite:  UseSite{Form: pkg.Calls, Ordinal: site.Ordinal, Owner: site.Owner, Direct: direct},
				Bindings: site.Targets,
			})
			if site.Gap != "" && len(site.Targets) == 0 {
				name := c.Name
				if f.Language == "go" && c.Receiver != "" {
					name = c.Receiver + "." + name
				}
				g.Gaps = append(g.Gaps, Gap{Path: path, Span: c.Span, Code: site.Gap, Reference: name, Relation: string(pkg.Calls)})
			}
		}
		bound := make([]*ReferenceBinding, len(f.References))
		for _, id := range refs[path] {
			b := &g.Bindings[id]
			bound[b.Reference] = b
		}
		for i, r := range f.References {
			if err := ctx.Err(); err != nil {
				return err
			}
			target, local := f.Local(r)
			if !r.Candidate(local) || g.Plan.omitReference(f, r, target, local) {
				continue
			}
			g.reference(f, i, bound[i], calls[r.Span], local)
		}
	}
	return nil
}

// +spec=Only a matching invoked declaration can subsume a callee read.
// +why=Reading a function variable and calling the function it holds are distinct facts.
func (g *Graph) reference(f Facts, i int, b *ReferenceBinding, call *CallSite, local MatchState) {
	r := f.References[i]
	u := Use{UseSite: UseSite{
		Form: r.UseKind(), Ordinal: i, Owner: r.Owner, Decorated: r.Decorated,
		Direct: directImport(g.Index, f, r.Name, r.Receiver, r.Span, r.Space(), local == NotApplicable),
	}}
	if b != nil {
		// A dispatch target cannot by itself explain an unresolved lexical binding.
		if b.State == Unresolved && (call == nil || call.Gap == "" || len(call.Targets) > 0) {
			g.Gaps = append(g.Gaps, Gap{Path: f.Path, Code: "unresolved_reference", Reference: r.Name, Relation: string(r.UseKind()), Span: r.Span, Reason: b.Reason})
		}
		roles := explicitRoles(b.Operation)
		for _, t := range b.Targets {
			if b.Operation == CallTargetUse && call.invokes(t.Ref) && t.IsDeclaration() && g.Scope.Files[t.Path].Declarations[t.Declaration].IsCallable() {
				continue
			}
			u.Bindings = append(u.Bindings, UseBinding{Target: t.Ref, Confidence: t.Confidence, Basis: b.Basis, Roles: roles})
		}
		if len(b.Targets) > 0 && len(u.Bindings) == 0 {
			return // The call already accounts for all callee targets.
		}
	}
	g.Uses[f.Path] = append(g.Uses[f.Path], u)
}

func directImport(index *Index, f Facts, name, receiver string, span Span, space BindingSpace, allowed bool) *Ref {
	if allowed && receiver == "" {
		if ref, ok := index.LocalImport(f, name, span, space); ok {
			return &ref
		}
		if f.Language == "go" {
			for i := range f.Imports {
				ref := ImportItemRef(f.Path, i, -1)
				item := index.Entities[ref]
				if item.Binding != nil && item.Binding.Form == "namespace" && item.Binding.LocalName == name {
					return &ref
				}
			}
		}
	}
	return nil
}
