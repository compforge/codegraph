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
			if ref := g.CalleeAt(path, call.NameSpan); ref != nil && (ref.Basis == "imported_binding" || ref.Basis == "lexical_binding") {
				basis = ref.Basis
			} else if call.Imported {
				basis = "imported_binding"
			}
			b, known := g.Names[at]
			targets := functions(g, b)
			if len(targets) == 0 {
				basis = "callable_binding"
				defs := g.Index.Reaching[path].Uses[call.NameSpan]
				if !call.Blocked && !defs.MayBeUnbound && len(defs.Sites) > 0 && g.Scope.Files[path].Values != nil {
					// Read a copy at its own assignment, even if its source
					// has since been rebound. A partial set cannot prove a call.
					for _, site := range defs.Sites {
						copies := copiedFunctions(ctx, g, at.Path, site, aliases)
						if len(copies) == 0 {
							targets = nil
							break
						}
						if len(copies) > g.Remaining(limit)-len(targets) {
							return semantic.ErrEvidenceLimit
						}
						targets = append(targets, copies...)
					}
					targets = uniqueBindingTargets(targets)
				} else if known {
					targets = aliasFunctions(ctx, g, at, b, aliases)
				}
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

// Use the value at the right-hand side of this particular store. An
// immutable alias can then be followed independently of subsequent stores.
func copiedFunctions(ctx context.Context, g *semantic.Graph, path string, site semantic.Span, cache map[semantic.SourceLocation][]bindingTarget) []bindingTarget {
	at := semantic.SourceLocation{Path: path, Span: site}
	if input, ok := g.Scope.Files[path].Values.Copies[site]; ok {
		at.Span = input
		b := g.Names[at]
		if targets := functions(g, b); len(targets) > 0 {
			for i := range targets {
				targets[i].Confidence = targets[i].Confidence.Weaker(semantic.Constrained)
			}
			return targets
		}
		return aliasFunctions(ctx, g, at, b, cache)
	}
	return aliasFunctions(ctx, g, at, semantic.NameBinding{Local: site}, cache)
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
