package ecmascript

import (
	"context"

	"github.com/compforge/codegraph/internal/compiler/ir"
	"github.com/compforge/codegraph/pkg"
)

// +spec=A local selector can supply a downstream receiver or an
// exported function value. O1 needs its proof but omits the use.
// +link=component://docs/compiler/pipeline.md#成员读取的推导需求
func appendOperandSelectors(ctx context.Context, g *ir.Graph, paths []string, sites []pkg.MemberSite) ([]pkg.MemberSite, error) {
	if len(g.OmittedMemberReads) == 0 {
		return sites, nil
	}
	wanted := map[ir.SourceLocation]bool{}
	seen := map[ir.SourceLocation]bool{}
	walk := func(path string, input ir.Span) error {
		if len(g.OmittedMemberReads[path]) == 0 {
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
			return nil, err
		}
	}
	for at, binding := range g.Names {
		decl := binding.ValueSite
		if decl.Path == at.Path || decl.End == 0 || len(g.OmittedMemberReads[decl.Path]) == 0 {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		v := g.Scope.Files[decl.Path].Values
		if v == nil {
			continue
		}
		if err := walk(decl.Path, v.WriteSources[decl.Span]); err != nil {
			return nil, err
		}
	}
	for _, site := range sites {
		delete(wanted, ir.SourceLocation{Path: site.Path, Span: ir.Span{Start: site.StartByte, End: site.EndByte}})
	}
	if len(wanted) == 0 {
		return sites, nil
	}
	for _, path := range paths {
		if len(g.OmittedMemberReads[path]) == 0 {
			continue
		}
		f := g.Scope.Files[path]
		for i, ref := range f.References {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			at := ir.SourceLocation{Path: path, Span: ref.Span}
			if !g.OmittedMemberReads[path][i] || !wanted[at] {
				continue
			}
			recv := f.MemberReceivers[ref.Span]
			if recv.End != 0 {
				delete(wanted, at)
				sites = append(sites, pkg.MemberSite{Path: path, Name: ref.Name, StartByte: ref.Start, EndByte: ref.End, ReceiverStartByte: recv.Start, ReceiverEndByte: recv.End})
			}
		}
	}
	return sites, nil
}
