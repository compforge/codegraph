package module

import (
	"context"
	"fmt"
	"slices"

	"github.com/compforge/codegraph/internal/analysis/inference"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +spec=After dispatch, only missing receiver proofs can be supplied. A
// candidate call, known selection or existing type keeps its original meaning.
// +link=component://docs/compiler.md#编译器提供的接收者类型
func (r Rules) ReceiverEvidence(ctx context.Context, g *ir.Graph, paths []string, limit int, provider pkg.ReceiverProvider) error {
	var sites []pkg.MemberSite
	for _, path := range paths {
		f := g.Scope.Files[path]
		if err := ctx.Err(); err != nil {
			return err
		}
		bound := map[ir.Span]bool{}
		for _, site := range g.Calls[path] {
			if len(site.Targets) > 0 {
				bound[f.Calls[site.Ordinal].CalleeSpan()] = true
			}
		}
		for _, i := range g.MemberUses[path] {
			ref := f.References[i]
			recv, ok := f.MemberReceivers[ref.Span]
			if !ok || bound[ref.Span] || g.Selections[ir.SourceLocation{Path: path, Span: ref.Span}].Known {
				continue
			}
			if len(g.Values.Read(ir.ExpressionKey{Path: path, Span: recv})) != 0 {
				continue
			}
			sites = append(sites, pkg.MemberSite{
				Path: path, Name: ref.Name, StartByte: ref.Start, EndByte: ref.End,
				ReceiverStartByte: recv.Start, ReceiverEndByte: recv.End,
			})
		}
	}
	if len(sites) == 0 {
		return nil
	}
	if err := g.Values.Charge(len(sites)); err != nil {
		return err
	}
	project := pkg.ReceiverProject{Sources: make(map[string]string, len(paths)), Imports: make(map[string]map[string]string)}
	for _, path := range paths {
		f := g.Scope.Files[path]
		project.Sources[path] = string(f.Source)
		for _, imp := range f.Imports {
			resolution, ok := g.Scope.Resolution.Import(f, imp)
			if !ok {
				continue
			}
			targets := project.Imports[path]
			if targets == nil {
				targets = make(map[string]string)
				project.Imports[path] = targets
			}
			target := ""
			if resolution.Confidence == ir.Exact && len(resolution.Targets) == 1 {
				target = resolution.Targets[0]
			}
			if prev, seen := targets[imp.Path]; seen && prev != target {
				target = ""
			}
			targets[imp.Path] = target
		}
	}
	results, err := provider(ctx, project, slices.Clone(sites))
	if err != nil {
		return err
	}
	var roots []inference.MemberKey
	for _, s := range sites {
		id := results[s]
		switch id {
		case "string", "number", "boolean", "?[]":
		default:
			continue
		}
		key := ir.ExpressionKey{Path: s.Path, Span: ir.Span{Start: s.ReceiverStartByte, End: s.ReceiverEndByte}}
		v, _ := g.Values.Lookup(key)
		t := r.Library.DeclarationType(id)
		if len(v.Types) > 0 && !v.Types[0].SameType(t) {
			return fmt.Errorf("conflicting receiver types in %s at byte %d", key.Path, key.Start)
		}
		v.Types = ir.TypeSet{t}
		g.Values.Record(key, v)
		roots = append(roots, inference.MemberKey{Receiver: key, Selector: ir.Span{Start: s.StartByte, End: s.EndByte}, Name: s.Name})
	}
	return r.values(ctx, g, limit).inference().SolveMembers(ctx, roots)
}
