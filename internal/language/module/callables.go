package module

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
)

func (r Rules) callables(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	aliases := make(map[ir.SourceLocation][]bindingTarget)
	bind := func(at ir.SourceLocation, basis string, blocked bool) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		b, known := g.Names[at]
		targets := functions(g, b)
		if len(targets) == 0 {
			basis = "callable_binding"
			defs := g.Index.Reaching[at.Path].Uses[at.Span]
			if !blocked && !defs.MayBeUnbound && len(defs.Sites) > 0 && g.Scope.Files[at.Path].Values != nil {
				// Read a copy at its own assignment, even if its source
				// has since been rebound. A partial set cannot prove a call.
				for _, site := range defs.Sites {
					copies := copiedFunctions(ctx, g, at.Path, site, aliases)
					if len(copies) == 0 {
						targets = nil
						break
					}
					if len(copies) > g.Remaining(limit)-len(targets) {
						return ir.ErrEvidenceLimit
					}
					targets = append(targets, copies...)
				}
				targets = uniqueBindingTargets(targets)
			} else if known {
				targets = aliasFunctions(ctx, g, b.ValueSite, aliases)
			}
		}
		return g.BindCallable(at, ir.CallableBinding{Targets: targets, Basis: basis}, limit)
	}
	for _, path := range paths {
		// A result can be used in a closure even when the call has no
		// publishable owner. The calls pass enforces publication eligibility.
		for _, call := range g.Scope.Files[path].Calls {
			at := ir.SourceLocation{Path: path, Span: call.NameSpan}
			basis := "lexical_binding"
			if ref := g.CalleeAt(path, call.NameSpan); ref != nil && (ref.Basis == "imported_binding" || ref.Basis == "lexical_binding") {
				basis = ref.Basis
			} else if call.Imported {
				basis = "imported_binding"
			}
			if err := bind(at, basis, call.Blocked); err != nil {
				return err
			}
		}
		// A callback argument can supply a return type without being a call
		// in the source. Never add these operands to the published call sites.
		if flow := g.Scope.Files[path].Values; flow != nil {
			for _, site := range flow.CallbackNames {
				if err := bind(ir.SourceLocation{Path: path, Span: site}, "callable_binding", false); err != nil {
					return err
				}
			}
		}
	}
	return ctx.Err()
}

func functions(g *ir.Graph, b ir.NameBinding) []bindingTarget {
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
func copiedFunctions(ctx context.Context, g *ir.Graph, path string, site ir.Span, cache map[ir.SourceLocation][]bindingTarget) []bindingTarget {
	at := ir.SourceLocation{Path: path, Span: site}
	if input, ok := g.Scope.Files[path].Values.Copies[site]; ok {
		at.Span = input
		b := g.Names[at]
		if targets := functions(g, b); len(targets) > 0 {
			for i := range targets {
				targets[i].Confidence = targets[i].Confidence.Weaker(ir.Constrained)
			}
			return targets
		}
		return aliasFunctions(ctx, g, b.ValueSite, cache)
	}
	return aliasFunctions(ctx, g, at, cache)
}

// Follow only immutable value copies. Cache each definition, including
// failures, so a cycle terminates and shared chains are visited once.
func aliasFunctions(ctx context.Context, g *ir.Graph, at ir.SourceLocation, cache map[ir.SourceLocation][]bindingTarget) []bindingTarget {
	var chain []ir.SourceLocation
	var targets []bindingTarget
	for at.End > at.Start && ctx.Err() == nil {
		if cached, ok := cache[at]; ok {
			targets = cached
			break
		}
		values := g.Scope.Files[at.Path].Values
		if values == nil {
			break
		}
		expr := values.Values[at.Span]
		if expr.Op != ir.AliasValue && expr.Op != ir.MemberValue {
			break
		}
		cache[at] = nil
		chain = append(chain, at)
		for expr.Op == ir.AliasValue {
			at.Span = expr.Input
			expr = values.Values[at.Span]
		}
		// Only a statically bound module member (including a destructured
		// import) has a name proof here. Instance members await inference.
		if expr.Op != ir.ValueName && expr.Op != ir.MemberValue {
			break
		}
		b := g.Names[at]
		if len(b.Targets) > 1 {
			break
		}
		if targets = functions(g, b); len(targets) > 0 {
			targets[0].Confidence = targets[0].Confidence.Weaker(ir.Constrained)
			break
		}
		at = b.ValueSite
	}
	for _, site := range chain {
		cache[site] = targets
	}
	return targets
}
