package golang

import (
	"context"
	"slices"
	"strings"

	"github.com/compforge/codegraph/internal/analysis/flow"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/language/module"
)

// Only observed arguments to resolved package functions provide positional
// evidence. No instance flow is implied by a shared parameter type.
func arguments(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	ns := &NamespaceIndex{Index: g.Index}
	for _, path := range paths {
		caller := g.Scope.Files[path]
		for site, syntax := range g.CandidateCalls(caller) {
			if err := ctx.Err(); err != nil {
				return err
			}
			args := usage(syntax.Extension).Arguments
			if len(args) == 0 {
				continue
			}
			for _, call := range site.Targets {
				if call.Basis != "imported_function" && call.Basis != "package_function" {
					continue
				}
				signature := g.Signatures[call.Target]
				if len(signature.Parameters) != len(args) {
					continue
				}
				for slot, arg := range args {
					if arg == nil {
						continue
					}
					at := ir.SourceLocation{Path: path, Span: syntax.Span}
					b := ir.ArgumentBinding{Site: at, Callee: call.Target, Slot: slot}
					if err := argument(g, ns, b, arg, limit); err != nil {
						return err
					}
				}
			}
		}
	}
	return flow.BindArguments(ctx, g, paths, limit)
}

func argument(g *ir.Graph, ns *NamespaceIndex, b ir.ArgumentBinding, arg *GoType, limit int) error {
	param := b.Parameter(g)
	files := g.Scope.Files
	parameters := []Ref{param.Symbol.Anchor}
	if !param.Symbol.Anchor.IsDeclaration() {
		parameters = goNamedTypeRefs(files[b.Callee.Path], typeShape(param.Structural.Shape), files, ns)
	}
	for _, p := range parameters {
		if files[p.Path].Declarations[p.Declaration].Kind != "interface" {
			continue
		}
		for _, a := range goNamedTypeRefs(files[b.Site.Path], arg, files, ns) {
			kind := files[a.Path].Declarations[a.Declaration].Kind
			if kind != "struct" && kind != "type" {
				continue
			}
			if len(g.Arguments) >= g.Remaining(limit) {
				return ErrEdgeLimit
			}
			g.Arguments = append(g.Arguments, ir.InterfaceArgument{ArgumentBinding: b, ParameterType: p, ArgumentType: a})
		}
	}
	return nil
}

type dispatchTarget struct {
	method    Ref
	testOnly  bool
	injection ir.SourceLocation
}

// +spec=An interface argument supports a possible implementation, never an exact dispatch.
// +link=component://docs/compiler.md
func dispatch(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	methods := methodsFor(g)
	candidates := map[Ref][]dispatchTarget{}
	count := 0
	for _, arg := range g.Arguments {
		if err := ctx.Err(); err != nil {
			return err
		}
		p := arg.ParameterType
		test := strings.HasSuffix(arg.Site.Path, "_test.go")
		for i, member := range g.Scope.Files[p.Path].Declarations {
			if member.Parent != p.Declaration || member.Kind != "method" || !exported(member.Name) {
				continue
			}
			contract := ir.DeclarationRef(p.Path, i)
			targets, err := methods.lookup(ctx, []Ref{arg.ArgumentType}, member.Name, test, g.Remaining(limit))
			if err != nil {
				return err
			}
			for _, t := range targets {
				entry := dispatchTarget{t.Ref, test || strings.HasSuffix(t.Path, "_test.go"), arg.Site}
				if slices.ContainsFunc(candidates[contract], func(old dispatchTarget) bool { return old.method == entry.method && old.testOnly == entry.testOnly }) {
					continue
				}
				if count >= g.Remaining(limit) {
					return ErrEdgeLimit
				}
				candidates[contract] = append(candidates[contract], entry)
				count++
			}
		}
	}
	for _, path := range paths {
		for site := range g.CandidateCalls(g.Scope.Files[path]) {
			if err := ctx.Err(); err != nil {
				return err
			}
			seen := map[Ref]bool{}
			for _, call := range site.Targets {
				for _, c := range candidates[call.Target] {
					if seen[c.method] || c.testOnly && !strings.HasSuffix(path, "_test.go") {
						continue
					}
					seen[c.method] = true
					proof := ir.UseBinding{Target: c.method, Confidence: ir.Speculative, Basis: "interface_argument", Location: &c.injection}
					if err := g.BindCall(site, limit, proof); err != nil {
						return err
					}
				}
			}
		}
	}
	return module.Dispatch(ctx, g, paths, limit)
}

func goNamedTypeRefs(source ir.Facts, hint *GoType, files map[string]ir.Facts, ns *NamespaceIndex) []Ref {
	if hint == nil || hint.Name == "" {
		return nil
	}
	if hint.Bound {
		if hint.Target >= 0 {
			return []Ref{ir.SourceRef(source.Path, hint.Target)}
		}
		return nil
	}
	var out []Ref
	for _, target := range goTypeTargets(source, hint.Name, hint.Module, files, ns) {
		out = append(out, target.Ref)
	}
	return out
}
