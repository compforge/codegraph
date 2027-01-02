package inference

import (
	"context"

	"github.com/compforge/codegraph/internal/extension"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +spec=Only unresolved selectors that need receiver evidence reach the
// resolver. A known empty selection is a result, not a missing proof.
// +link=component://docs/compiler/pipeline.md#按需查询语言证据
func QueryMembers(resolver extension.MemberResolver) extension.PassFunc {
	return func(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
		if err := PlanMemberReads(ctx, g, paths); err != nil {
			return err
		}
		// Keep the snapshot available for imported sources. Only owned paths are
		// query sites for this component.
		groups := map[string][]string{}
		var roots []string
		for _, name := range paths {
			if err := ctx.Err(); err != nil {
				return err
			}
			root := g.Scope.Resolution.Owner(name).Root
			if groups[root] == nil {
				roots = append(roots, root)
			}
			groups[root] = append(groups[root], name)
		}

		for _, root := range roots {
			q := extension.MemberQuery{
				Component:    g.Scope.Resolution.Components[root],
				Paths:        groups[root],
				Sources:      paths,
				PropertyUses: make(map[pkg.MemberSite]pkg.RelationKind),
			}
			if err := collectMembers(ctx, g, &q); err != nil {
				return err
			}
			if resolver.NeedsOperands != nil && resolver.NeedsOperands(q.Component) {
				if err := includeOperands(ctx, g, &q); err != nil {
					return err
				}
			}
			if err := resolver.Resolve(ctx, g, q, limit); err != nil {
				return err
			}
		}
		return ctx.Err()
	}
}

func collectMembers(ctx context.Context, g *ir.Graph, q *extension.MemberQuery) error {
	for _, path := range q.Paths {
		f := g.Scope.Files[path]
		if err := ctx.Err(); err != nil {
			return err
		}
		for _, i := range g.Preparation.MemberUses[path] {
			ref := f.References[i]
			recv, ok := f.MemberReceivers[ref.Span]
			if !ok || g.Selections[ir.SourceLocation{Path: path, Span: ref.Span}].Known {
				continue
			}
			if len(g.Values.Read(ir.ExpressionKey{Path: path, Span: recv})) != 0 {
				continue
			}
			site := pkg.MemberSite{
				Path: path, Name: ref.Name, StartByte: ref.Start, EndByte: ref.End,
				ReceiverStartByte: recv.Start, ReceiverEndByte: recv.End,
			}
			q.Sites = append(q.Sites, site)
			if !ref.TypeQuery {
				switch use := ref.UseKind(); use {
				case ir.NameUse, pkg.Reads:
					q.PropertyUses[site] = pkg.Reads
				case pkg.Writes, ir.ReadWriteUse, ir.CallTargetUse:
					q.PropertyUses[site] = use
				}
			}
		}
	}
	return ctx.Err()
}

// +spec=A local selector can supply a downstream receiver or an
// exported function value. O1 needs its proof but omits the use.
// +link=component://docs/compiler/pipeline.md#成员读取的推导需求
func includeOperands(ctx context.Context, g *ir.Graph, q *extension.MemberQuery) error {
	sites := q.Sites
	if len(g.Preparation.OmittedMemberReads) == 0 {
		return nil
	}
	wanted := map[ir.SourceLocation]bool{}
	seen := map[ir.SourceLocation]bool{}
	walk := func(path string, input ir.Span) error {
		if len(g.Preparation.OmittedMemberReads[path]) == 0 {
			return nil
		}
		v := g.Scope.Files[path].Values
		if v == nil {
			return nil
		}
		for input.End != 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
			at := ir.SourceLocation{Path: path, Span: input}
			if seen[at] {
				break
			}
			expr := v.Values[input]
			if expr.Op != ir.MemberValue && expr.Op != ir.AliasValue {
				break
			}
			if err := g.Values.Charge(1); err != nil {
				return err
			}
			seen[at] = true
			if expr.Op == ir.MemberValue && expr.Selector.End != 0 {
				wanted[ir.SourceLocation{Path: path, Span: expr.Selector}] = true
			}
			input = expr.Input
		}
		return nil
	}
	for _, site := range sites {
		if err := walk(site.Path, ir.Span{Start: site.ReceiverStartByte, End: site.ReceiverEndByte}); err != nil {
			return err
		}
	}
	for at, binding := range g.Resolution.Names.All {
		decl := binding.ValueSite
		if decl.Path == at.Path || decl.End == 0 || len(g.Preparation.OmittedMemberReads[decl.Path]) == 0 {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		v := g.Scope.Files[decl.Path].Values
		if v == nil {
			continue
		}
		if err := walk(decl.Path, v.WriteSources[decl.Span]); err != nil {
			return err
		}
	}
	for _, site := range sites {
		delete(wanted, ir.SourceLocation{Path: site.Path, Span: ir.Span{Start: site.StartByte, End: site.EndByte}})
	}
	if len(wanted) == 0 {
		return nil
	}
	for _, path := range q.Paths {
		if len(g.Preparation.OmittedMemberReads[path]) == 0 {
			continue
		}
		f := g.Scope.Files[path]
		for i, ref := range f.References {
			if err := ctx.Err(); err != nil {
				return err
			}
			at := ir.SourceLocation{Path: path, Span: ref.Span}
			if !g.Preparation.OmittedMemberReads[path][i] || !wanted[at] {
				continue
			}
			recv := f.MemberReceivers[ref.Span]
			if recv.End != 0 {
				delete(wanted, at)
				q.Sites = append(q.Sites, pkg.MemberSite{Path: path, Name: ref.Name, StartByte: ref.Start, EndByte: ref.End, ReceiverStartByte: recv.Start, ReceiverEndByte: recv.End})
			}
		}
	}
	return nil
}
