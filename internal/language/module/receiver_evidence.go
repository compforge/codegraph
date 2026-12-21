package module

import (
	"context"
	"fmt"
	"slices"

	"github.com/compforge/codegraph/internal/analysis/inference"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +spec=Only supply missing receiver proofs before reference binding.
// Known selections and existing types keep their original meaning.
// +link=component://docs/compiler.md#编译器提供的接收者类型
func (r Rules) ReceiverEvidence(ctx context.Context, g *ir.Graph, paths []string, limit int, provider pkg.ReceiverProvider) error {
	var sites []pkg.MemberSite
	for _, path := range paths {
		f := g.Scope.Files[path]
		if err := ctx.Err(); err != nil {
			return err
		}
		for _, i := range g.MemberUses[path] {
			ref := f.References[i]
			recv, ok := f.MemberReceivers[ref.Span]
			if !ok || g.Selections[ir.SourceLocation{Path: path, Span: ref.Span}].Known {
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
	project := pkg.ReceiverProject{
		Sources:   make(map[string]string, len(paths)),
		Imports:   make(map[string]map[string]string),
		Workspace: make(map[string]string),
	}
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
			if (resolution.Confidence == ir.Exact || resolution.ProjectWide) && len(resolution.Targets) == 1 {
				target = resolution.Targets[0]
				if resolution.ProjectWide {
					project.Workspace[imp.Path] = target
				}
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
	// Resolve source names once per file. No compiler symbol or extra
	// declaration can enter the shared graph through this mapping.
	classes := map[ir.SourceLocation]ir.Ref{}
	for _, path := range paths {
		for i, d := range g.Scope.Files[path].Declarations {
			if d.Kind == "class" && d.NameSpan.End > d.NameSpan.Start {
				classes[ir.SourceLocation{Path: path, Span: d.NameSpan}] = ir.DeclarationRef(path, i)
			}
		}
	}
	var roots []inference.MemberKey
	for _, s := range sites {
		proof, ok := results[s]
		if !ok {
			continue
		}
		if proof.MemberOrigin != "" {
			if proof.MemberOrigin.OutsideRepository() && proof.Builtin == "" && proof.Class.Path == "" && proof.Function.Path == "" && proof.CalleeEndByte == 0 {
				at := ir.SourceLocation{Path: s.Path, Span: ir.Span{Start: s.StartByte, End: s.EndByte}}
				// Origin alone does not establish a typed receiver. In particular,
				// a callback property must keep its unresolved dispatch reason.
				g.Selections[at] = ir.Selection{MemberOrigin: proof.MemberOrigin, BuiltinMethod: proof.Method}
			}
			continue
		}
		var t ir.Type
		switch proof.Builtin {
		case "string", "number", "boolean", "?[]":
			if proof.Class.Path != "" || proof.Function.Path != "" {
				continue
			}
			t = r.Library.DeclarationType(proof.Builtin)
		case "":
			if (proof.Function.Path != "" || proof.CalleeEndByte != 0) && !matchesFunction(g, s, proof) {
				continue
			}
			ref, found := classes[ir.SourceLocation{Path: proof.Class.Path, Span: ir.Span{Start: proof.Class.StartByte, End: proof.Class.EndByte}}]
			if !found {
				continue
			}
			t = ir.Type{Symbol: g.Index.SymbolOf(ref).ID, Confidence: ir.Constrained}
		default:
			continue
		}
		key := ir.ExpressionKey{Path: s.Path, Span: ir.Span{Start: s.ReceiverStartByte, End: s.ReceiverEndByte}}
		v, _ := g.Values.Lookup(key)
		if len(v.Types) > 0 && !v.Types[0].SameType(t) {
			return fmt.Errorf("conflicting receiver types in %s at byte %d", key.Path, key.Start)
		}
		v.Types = ir.TypeSet{t}
		g.Values.Record(key, v)
		roots = append(roots, inference.MemberKey{Receiver: key, Selector: ir.Span{Start: s.StartByte, End: s.EndByte}, Name: s.Name})
	}
	return r.values(ctx, g, limit).inference().SolveMembers(ctx, roots)
}

// +spec=The checker and the shared binder must agree on a unique function.
// +why=Checker recovery can choose the first of conflicting imports or exports.
// +case=component://semantics/typescript/tsgo/provider_test.go
func matchesFunction(g *ir.Graph, site pkg.MemberSite, proof pkg.ReceiverType) bool {
	if proof.CalleeEndByte <= site.ReceiverStartByte || proof.CalleeEndByte >= site.ReceiverEndByte {
		return false
	}
	use := ir.SourceLocation{Path: site.Path, Span: ir.Span{Start: site.ReceiverStartByte, End: proof.CalleeEndByte}}
	targets := g.Names[use].Targets
	if len(targets) != 1 || !targets[0].IsDeclaration() || targets[0].Path != proof.Function.Path {
		return false
	}
	decl := g.Scope.Files[targets[0].Path].Declarations[targets[0].Declaration]
	return decl.NameSpan.Start == proof.Function.StartByte && decl.NameSpan.End == proof.Function.EndByte
}
