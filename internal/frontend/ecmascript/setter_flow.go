package ecmascript

import (
	"context"
	"slices"

	"github.com/compforge/codegraph/internal/compiler/analysis/flow"
	"github.com/compforge/codegraph/internal/compiler/analysis/modulecall"
	"github.com/compforge/codegraph/internal/ir"
)

func (r *flowReader) recordSetter(name, site, rhs Span) {
	v := r.f.Values
	params := v.ParameterSites[name]
	s := ir.SetterSlots{Receiver: slices.Index(params, v.MemberRoots[site]), Value: slices.Index(params, v.Origins[rhs].Root), Key: v.Values[site].Name}
	if s.Receiver < 0 || s.Value < 0 || s.Key == "" {
		return
	}
	if r.syntax.setters == nil {
		r.syntax.setters = map[Span]ir.SetterSlots{}
	}
	r.syntax.setters[name] = s
}

func setterEffect(g *ir.Graph) flow.CallEffect {
	return func(path string, site Span) (ir.FlowAccess, bool, error) {
		v := g.Scope.Files[path].Values
		fn := v.Values[site].Input
		targets := g.Resolution.Names.At(ir.SourceLocation{Path: path, Span: fn}).Targets
		if len(targets) != 1 || targets[0].Confidence != ir.Exact {
			return ir.FlowAccess{}, false, nil
		}
		write, input := modulecall.SetterStore(g, path, site, targets[0].Ref)
		if input.End != 0 {
			write.Scope = g.Scope.Files[path].Lexical.ScopeAt(write.Receiver)
		}
		return ir.FlowAccess{Span: site, Variable: write, Kind: ir.StoreName}, input.End != 0 && contains(v.Evaluations[site].Body, write.Receiver), nil
	}
}

// Effects in another body or through an ambiguous callable have no
// unique ordering at this read. Do not fall back to the initial field.
func (p *receiverAnalysis) indexSetters(ctx context.Context) error {
	if len(p.syntax.calls) == 0 {
		return nil
	}
	reader := p.writes.Resolver(ctx)
	p.setters = map[Span]Span{}
	p.uncertain = map[ir.FlowVariable]bool{}
	for _, site := range p.syntax.calls {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := p.graph.ChargeFlow(1); err != nil {
			return err
		}
		fn := ir.SourceLocation{Path: p.path, Span: p.values.Values[site].Input}
		targets := p.graph.Resolution.Names.At(fn).Targets
		if len(targets) == 1 && targets[0].Confidence == ir.Exact {
			write, input := modulecall.SetterStore(p.graph, p.path, site, targets[0].Ref)
			if input.End != 0 {
				if !p.syntax.optional[site] && contains(p.values.Evaluations[site].Body, write.Receiver) {
					p.setters[site] = input
				} else {
					p.uncertain[write] = true
				}
				continue
			}
		}
		possible, err := reader.Candidates(fn)
		if err != nil {
			return err
		}
		for _, c := range possible {
			write, input := modulecall.SetterStore(p.graph, p.path, site, c.Target)
			if input.End != 0 {
				p.uncertain[write] = true
			}
		}
	}
	return nil
}
