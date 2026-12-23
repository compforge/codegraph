package ecmascript

import (
	"context"
	"fmt"
	"slices"

	"github.com/compforge/codegraph/internal/analysis/inference"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/language/module"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/semantics/typescript/tsgo"
)

// +spec=Batch contract checks and missing receiver proofs before reference binding.
// Known selections and existing types keep their original meaning.
// +link=component://docs/compiler.md#编译器提供的接收者类型
func projectMembers(ctx context.Context, g *ir.Graph, paths []string, limit int, rules module.Rules) error {
	if err := inference.PlanMemberReads(ctx, g, paths); err != nil {
		return err
	}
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
	methods, err := methodCandidates(ctx, g, paths, limit)
	if err != nil {
		return err
	}
	if len(sites)+len(methods) == 0 {
		return nil
	}
	if err := g.Values.Charge(len(sites) + len(methods)); err != nil {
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
	provider := g.Scope.Resolution.TypeScriptProvider
	if provider == nil {
		provider = tsgo.New(tsgo.Project{})
	}
	queries := slices.Clone(sites)
	for _, m := range methods {
		queries = append(queries, m.site)
	}
	results, err := provider(ctx, project, queries)
	if err != nil {
		return err
	}
	if err := recordMethods(ctx, g, methods, results); err != nil {
		return err
	}
	if len(sites) == 0 {
		return ctx.Err()
	}
	targets, err := indexSourceMembers(ctx, g, paths, results)
	if err != nil {
		return err
	}
	lookup := memberLookup(g, rules.MemberLookup(ctx, g, limit))
	for _, s := range sites {
		if err := ctx.Err(); err != nil {
			return err
		}
		proof, ok := results[s]
		if !ok {
			continue
		}
		if proof.Function.Path != "" || proof.CalleeEndByte != 0 {
			if proof.MemberOrigin != "" || proof.Builtin != "" || !matchesFunction(g, s, proof) {
				continue
			}
		}
		at := ir.SourceLocation{Path: s.Path, Span: ir.Span{Start: s.StartByte, End: s.EndByte}}
		if proof.Member.Path != "" {
			if proof.MemberOrigin != "" || proof.Builtin != "" {
				continue
			}
			if sel, ok := targets.selection(g, s.Name, proof); ok {
				if err := g.Values.Charge(1); err != nil {
					return err
				}
				g.Selections[at] = sel
			}
			continue
		}
		if proof.MemberOrigin != "" {
			if proof.MemberOrigin.OutsideRepository() && proof.Builtin == "" && proof.Class.Path == "" {
				// Origin alone does not establish a typed receiver. In particular,
				// a callback property must keep its unresolved dispatch reason.
				g.Selections[at] = ir.Selection{MemberOrigin: proof.MemberOrigin, ExternalCallable: proof.Method}
			}
			continue
		}
		var t ir.Type
		switch proof.Builtin {
		case "string", "number", "boolean", "?[]":
			if proof.Class.Path != "" {
				continue
			}
			t = declarationType(proof.Builtin)
		case "":
			ref, found := targets.classes[sourceLocation(proof.Class)]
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
		sel, err := inference.Select(&g.Values, t, s.Name, lookup)
		if err != nil {
			return err
		}
		v.Types = ir.TypeSet{t}
		g.Values.Record(key, v)
		if sel.Known {
			g.Selections[at] = sel
		}
	}
	return ctx.Err()
}

// Restore only declarations and literal keys recorded by the single-file
// adapter. Neither an external file nor a guessed offset creates a symbol.
type literalMember struct {
	name string
	span ir.Span
}

type sourceMembers struct {
	classes    map[ir.SourceLocation]ir.Ref
	members    map[ir.SourceLocation]ir.Ref
	properties map[ir.SourceLocation]literalMember
}

func sourceLocation(l pkg.Location) ir.SourceLocation {
	return ir.SourceLocation{Path: l.Path, Span: ir.Span{Start: l.StartByte, End: l.EndByte}}
}

func indexSourceMembers(ctx context.Context, g *ir.Graph, paths []string, results map[pkg.MemberSite]pkg.ReceiverType) (sourceMembers, error) {
	wanted := map[ir.SourceLocation]bool{}
	for _, proof := range results {
		if proof.Member.Path != "" {
			wanted[sourceLocation(proof.Member)] = true
		}
		if proof.Class.Path != "" {
			wanted[sourceLocation(proof.Class)] = true
		}
	}
	if len(wanted) == 0 {
		return sourceMembers{}, nil
	}
	targets := sourceMembers{classes: map[ir.SourceLocation]ir.Ref{}, members: map[ir.SourceLocation]ir.Ref{}, properties: map[ir.SourceLocation]literalMember{}}
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return sourceMembers{}, err
		}
		f := g.Scope.Files[path]
		for i, d := range f.Declarations {
			if d.NameSpan.End <= d.NameSpan.Start {
				continue
			}
			at := ir.SourceLocation{Path: path, Span: d.NameSpan}
			if !wanted[at] {
				continue
			}
			switch d.Kind {
			case "class":
				targets.classes[at] = ir.DeclarationRef(path, i)
			case "field", "property", "method", "constant":
				targets.members[at] = ir.DeclarationRef(path, i)
			}
		}
		if f.Values != nil {
			for _, obj := range f.Values.Literals {
				for name, field := range obj.Fields {
					at := ir.SourceLocation{Path: path, Span: field.Key}
					if wanted[at] && !targets.members[at].IsDeclaration() {
						targets.properties[at] = literalMember{name, field.Span}
					}
				}
			}
		}
	}
	return targets, nil
}

func (targets sourceMembers) selection(g *ir.Graph, name string, proof pkg.ReceiverType) (ir.Selection, bool) {
	at := sourceLocation(proof.Member)
	sel := ir.Selection{Known: true, Receiver: ir.Type{Confidence: ir.Constrained}}
	if field, ok := targets.properties[at]; ok {
		if field.name != name {
			return ir.Selection{}, false
		}
		sel.Property = &ir.PropertySite{SourceLocation: ir.SourceLocation{Path: at.Path, Span: field.span}, Key: at.Span}
		return sel, true
	}
	ref, found := targets.members[at]
	if !found {
		return ir.Selection{}, false
	}
	d := g.Scope.Files[ref.Path].Declarations[ref.Declaration]
	if d.Name != name || d.Parent < 0 {
		return ir.Selection{}, false
	}
	match := ir.MethodTarget{BindingTarget: ir.BindingTarget{Ref: ref, Confidence: ir.Constrained}}
	if proof.Class.Path != "" {
		class, ok := targets.classes[sourceLocation(proof.Class)]
		if !ok {
			return ir.Selection{}, false
		}
		sel.Receiver.Symbol = g.Index.SymbolOf(class).ID
		match.Inherited = class != ir.DeclarationRef(ref.Path, d.Parent)
	}
	sel.Members = []ir.MethodTarget{match}
	return sel, true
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
