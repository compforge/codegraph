package ecmascript

import (
	"context"

	"github.com/compforge/codegraph/internal/compiler/analysis/flow"
	"github.com/compforge/codegraph/internal/compiler/ir"
)

type valueSyntax struct {
	scopes           map[Span]int
	literalFactories map[Span]bool
	instanceReads    map[Span]bool
	constructors     map[Span]bool
	callbackInputs   map[Span][]arrayInput
	fallback         map[Span][2]Span
	cleanupCopies    map[Span]Span
	postCleanupCalls map[Span]Span
	arrayReads       map[Span]*arrayHistory
	arguments        map[Span]ir.FlowAccess
	genericResults   map[Span]bool
	cleanupStores    map[Span]bool
	cleanupChecks    map[Span]Span
	complexReturns   map[Span]bool
	language         string
	captures         map[Span]bool
	annotated        map[Span]bool
	coalescing       map[Span]bool
	nullish          map[Span]bool
	optional         map[Span]bool
	setters          map[Span]ir.SetterSlots
	calls            []Span
	callbackBodies   map[Span]Span
	rest             map[Span]Span
}

func (s *valueSyntax) Language() string { return s.language }

func (r *flowReader) seed(slot ir.FlowVariable) {
	if _, seeded := r.slots[slot]; !seeded {
		r.slots[slot] = Span{}
		r.seeds = append(r.seeds, ir.FlowAccess{Variable: slot, Span: slot.Receiver, Kind: ir.StoreName})
	}
}

// +spec=Read a captured value when the outermost intervening expression
// creates its closure. A hoisted function has no such evaluation point.
// +link=component://docs/compiler/analysis.md#闭包捕获
func (r *flowReader) capture(root Span, a ir.FlowAccess) {
	r.syntax.captures[a.Span] = true
	for ; r != nil && r.parent != nil && r.deferred; r = r.parent {
		if contains(r.parent.body, root) {
			if a.Variable.Receiver.End != 0 {
				r.parent.seed(a.Variable)
			}
			r.captures = append(r.captures, a)
			return
		}
	}
}

func lowerValueFlow(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, ok := g.Flow[path]; ok {
			continue
		}
		if err := flow.LowerWithEffects(ctx, g, []string{path}, limit, setterEffect(g)); err != nil {
			return err
		}
		v := g.Scope.Files[path].Values
		if v == nil {
			continue
		}
		s, ok := v.Syntax.(*valueSyntax)
		if !ok || len(s.captures) == 0 {
			continue
		}
		blocks := g.Flow[path].Blocks
		for i, b := range blocks {
			if err := g.ChargeFlow(1 + len(b.Accesses)); err != nil {
				return err
			}
			keep := b.Accesses[:0]
			for j, a := range b.Accesses {
				if a.Kind == ir.LoadName && s.captures[a.Span] {
					stable, err := stableCapture(ctx, g, blocks, i, j+1, a.Variable)
					if err != nil {
						return err
					}
					if !stable {
						continue
					}
				}
				keep = append(keep, a)
			}
			blocks[i].Accesses = keep
		}
	}
	return ctx.Err()
}

// +spec=Any reachable subsequent store invalidates the capture, including
// a loop back edge or a cleanup on a return path.
func stableCapture(ctx context.Context, g *ir.Graph, blocks []ir.BasicBlock, start, offset int, variable ir.FlowVariable) (bool, error) {
	queue := []int{start}
	seen := map[int]bool{}
	for len(queue) > 0 {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		b := blocks[queue[0]]
		queue = queue[1:]
		if err := g.ChargeFlow(1 + len(b.Accesses) - offset + len(b.Successors)); err != nil {
			return false, err
		}
		if b.Barrier != ir.NoBarrier {
			return false, nil
		}
		for _, a := range b.Accesses[offset:] {
			if a.Variable == variable && a.Kind != ir.LoadName {
				return false, nil
			}
		}
		offset = 0
		for _, edge := range b.Successors {
			if !seen[edge.To] {
				seen[edge.To] = true
				queue = append(queue, edge.To)
			}
		}
	}
	return true, nil
}

// +spec=Receiver inference and later invocation checks read the same
// object operands. Retain slot scopes and literal order without syntax.
// +link=component://docs/compiler/analysis.md#成员值流
func objectOperands(ctx context.Context, g *ir.Graph, paths []string, _ int) error {
	if g.CallInputs.Modules.Objects == nil {
		g.CallInputs.Modules.Objects = map[string]ir.ObjectFlow{}
	}
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		f := g.Scope.Files[path]
		v := f.Values
		if v == nil || v.MemberWrites == nil {
			continue
		}
		var o ir.ObjectFlow
		if s, ok := v.Syntax.(*valueSyntax); ok {
			o.Nullish, o.Setters = s.nullish, s.setters
			o.CleanupCopies, o.PostCleanupCalls = s.cleanupCopies, s.postCleanupCalls
			o.Scopes = s.scopes
		}
		for root, lit := range v.Literals {
			if parts, ok := lit.Shape.(literalOrder); ok {
				if o.Order == nil {
					o.Order = map[Span][]ir.LiteralPart{}
				}
				o.Order[root] = parts
			}
		}
		g.CallInputs.Modules.Objects[path] = o
	}
	return ctx.Err()
}
