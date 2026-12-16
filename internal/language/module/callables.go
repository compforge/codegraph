package module

import (
	"context"

	"github.com/compforge/codegraph/internal/semantic"
)

func (r Rules) callables(ctx context.Context, g *semantic.Graph, paths []string, limit int) error {
	aliases := make(map[semantic.SourceLocation][]bindingTarget)
	for _, path := range paths {
		// A result can be used in a closure even when the call has no
		// publishable owner. The calls pass enforces publication eligibility.
		for _, call := range g.Scope.Files[path].Calls {
			if err := ctx.Err(); err != nil {
				return err
			}
			at := semantic.SourceLocation{Path: path, Span: call.NameSpan}
			basis := "lexical_binding"
			if call.Imported {
				basis = "imported_binding"
			}
			b, known := g.Names[at]
			if !known {
				continue
			}
			targets := functions(g, b)
			if len(targets) == 0 {
				targets = aliasFunctions(ctx, g, at, b, aliases)
				basis = "callable_binding"
			}
			if err := g.BindCallable(at, semantic.CallableBinding{Targets: targets, Basis: basis}, limit); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}

func functions(g *semantic.Graph, b semantic.NameBinding) []bindingTarget {
	var targets []bindingTarget
	for _, t := range b.Targets {
		if !t.IsDeclaration() {
			continue
		}
		d := g.Scope.Files[t.Path].Declarations[t.Declaration]
		if d.Kind == "function" || d.Callable {
			targets = append(targets, t)
		}
	}
	return targets
}

// Follow only immutable value copies. Cache each definition, including
// failures, so a cycle terminates and shared chains are visited once.
func aliasFunctions(ctx context.Context, g *semantic.Graph, at semantic.SourceLocation, b semantic.NameBinding, cache map[semantic.SourceLocation][]bindingTarget) []bindingTarget {
	var chain []semantic.SourceLocation
	var targets []bindingTarget
	for ctx.Err() == nil {
		if b.Local.End > b.Local.Start {
			at.Span = b.Local
		} else if len(b.Targets) == 1 && b.Targets[0].IsDeclaration() {
			t := b.Targets[0]
			at = semantic.SourceLocation{Path: t.Path, Span: g.Scope.Files[t.Path].Declarations[t.Declaration].NameSpan}
		} else {
			break
		}
		if cached, ok := cache[at]; ok {
			targets = cached
			break
		}
		values := g.Scope.Files[at.Path].Values
		if values == nil {
			break
		}
		expr := values.Values[at.Span]
		if expr.Op != semantic.AliasValue {
			break
		}
		cache[at] = nil
		chain = append(chain, at)
		for expr.Op == semantic.AliasValue {
			at.Span = expr.Input
			expr = values.Values[at.Span]
		}
		if expr.Op != semantic.ValueName {
			break
		}
		b = g.Names[at]
		if len(b.Targets) > 1 {
			break
		}
		if targets = functions(g, b); len(targets) > 0 {
			targets[0].Confidence = targets[0].Confidence.Weaker(semantic.Constrained)
			break
		}
	}
	for _, site := range chain {
		cache[site] = targets
	}
	return targets
}
