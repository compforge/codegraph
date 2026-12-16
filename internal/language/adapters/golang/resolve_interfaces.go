package golang

import (
	"context"
	"slices"
	"strings"

	"github.com/compforge/codegraph/internal/analysis"
)

// Only observed arguments to resolved package functions provide positional
// evidence. No instance flow is implied by a shared parameter type.
func (s *session) arguments(ctx context.Context, g *analysis.SemanticGraph, limit int) error {
	for _, path := range s.scope.Names {
		caller := s.scope.Files[path]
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
				callee := s.scope.Files[call.Target.Path]
				signature := typeShape(callee.Declarations[call.Target.Declaration].Extension)
				if signature == nil || len(signature.Parameters) != len(args) {
					continue
				}
				for slot, arg := range args {
					if arg == nil {
						continue
					}
					at := analysis.SourceLocation{Path: path, Span: syntax.Span}
					b := analysis.ArgumentBinding{Site: at, Callee: call.Target, Slot: slot}
					if err := s.argument(g, b, signature.Parameters[slot], arg, limit); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

func (s *session) argument(g *analysis.SemanticGraph, b analysis.ArgumentBinding, param, arg *GoType, limit int) error {
	files, module := s.scope.Files, s.scope.Module
	parameters := goNamedTypeRefs(files[b.Callee.Path], param, files, module, s.methods)
	for _, p := range parameters {
		if files[p.Path].Declarations[p.Declaration].Kind != "interface" {
			continue
		}
		b.ParameterType = p
		for _, a := range goNamedTypeRefs(files[b.Site.Path], arg, files, module, s.methods) {
			kind := files[a.Path].Declarations[a.Declaration].Kind
			if kind != "struct" && kind != "type" {
				continue
			}
			if len(g.Arguments) >= g.Remaining(limit) {
				return ErrEdgeLimit
			}
			b.ArgumentType = a
			g.Arguments = append(g.Arguments, b)
		}
	}
	return nil
}

type dispatchTarget struct {
	method    Ref
	testOnly  bool
	injection analysis.SourceLocation
}

// +spec=An interface argument supports a possible implementation, never an exact dispatch.
// +link=component://docs/build.md
func (s *session) dispatch(ctx context.Context, g *analysis.SemanticGraph, limit int) error {
	candidates := map[Ref][]dispatchTarget{}
	count := 0
	for _, arg := range g.Arguments {
		if err := ctx.Err(); err != nil {
			return err
		}
		p := arg.ParameterType
		test := strings.HasSuffix(arg.Site.Path, "_test.go")
		for i, member := range s.scope.Files[p.Path].Declarations {
			if member.Parent != p.Declaration || member.Kind != "method" || !exported(member.Name) {
				continue
			}
			contract := analysis.DeclarationRef(p.Path, i)
			targets, err := s.methods.lookup(ctx, []Ref{arg.ArgumentType}, member.Name, test, g.Remaining(limit))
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
	for _, path := range s.scope.Names {
		for site := range g.CandidateCalls(s.scope.Files[path]) {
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
					proof := analysis.TargetProof{Target: c.method, Confidence: analysis.Speculative, Basis: "interface_argument", Location: &c.injection}
					if err := g.BindCall(site, limit, proof); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

func goNamedTypeRefs(source analysis.Facts, hint *GoType, files map[string]analysis.Facts, module string, methods *methodIndex) []Ref {
	if hint == nil || hint.Name == "" {
		return nil
	}
	if hint.Bound {
		if hint.Target >= 0 {
			return []Ref{analysis.SourceRef(source.Path, hint.Target)}
		}
		return nil
	}
	var out []Ref
	for _, target := range goTypeTargets(source, hint.Name, hint.Module, files, methods.namespaces, module) {
		out = append(out, target.Ref)
	}
	return out
}
