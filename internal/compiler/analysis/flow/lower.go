package flow

import (
	"context"
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

// +spec=Every body has independent jump targets. Only reachable exits
// contribute to a result, and only the module supplies the file exit.
// +link=component://docs/compiler/analysis.md#结构化控制流
func Lower(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	return LowerWithEffects(ctx, g, paths, limit, nil)
}

type CallEffect func(path string, site ir.Span) (ir.FlowAccess, bool, error)

// +spec=A call can supply one proven store. Resolve the effect at
// invocation and route the store through the same exception edges.
// +link=component://docs/compiler/analysis.md#属性中的函数值
func LowerWithEffects(ctx context.Context, g *ir.Graph, paths []string, _ int, effect CallEffect) error {
	for _, path := range paths {
		if _, ready := g.Flow[path]; ready {
			continue
		}
		program := g.Scope.Files[path].StructuredFlow
		if len(program) == 0 {
			continue
		}
		b := builder{ctx: ctx, graph: g, path: path, effect: effect}
		var summaries map[ir.Span]ir.FunctionSummary
		for i, body := range program {
			var returns returnExits
			b.incomplete = false
			end := b.sequence(b.Entry(), body.Actions, targets{returns: &returns})
			if b.err != nil {
				return b.err
			}
			if i == 0 {
				b.Exit = end
			}
			if body.ResultSite.End != 0 && !b.incomplete && len(returns.results) > 0 {
				if summaries == nil {
					summaries = map[ir.Span]ir.FunctionSummary{}
				}
				summaries[body.ResultSite] = ir.FunctionSummary{
					Async: body.Async, Returns: returns.uniqueResults(),
					DeclaredResult: body.DeclaredResult, MayOmitValue: end >= 0 || returns.missing,
				}
			}
		}
		if g.Plan.DemandDriven {
			restrictToConsumers(&b.ControlFlow, g.Scope.Files[path])
		}
		if summaries != nil {
			g.FunctionSummaries[path] = summaries
		}
		g.Flow[path] = b.ControlFlow
	}
	return ctx.Err()
}

type builder struct {
	ir.ControlFlow
	ctx           context.Context
	graph         *ir.Graph
	path          string
	effect        CallEffect
	expansion     *expansion
	incomplete    bool
	pendingAbrupt bool
	err           error
}

// A loop owns both targets. A switch shadows only the break target.
type targets struct {
	breaks, continues, throws *jumps
	returns                   *returnExits
}

type jumps []int

func (j *jumps) add(at int) {
	if j != nil && at >= 0 {
		*j = append(*j, at)
	}
}

func (j jumps) join(b *builder, normal int) int {
	if len(j) == 0 {
		return normal
	}
	to := b.Next(normal)
	for _, from := range j {
		b.Connect(from, to)
	}
	return to
}

func (b *builder) sequence(at int, actions []ir.FlowAction, dst targets) int {
	if at < 0 || b.err != nil {
		return -1
	}
	if b.err = b.ctx.Err(); b.err != nil {
		return -1
	}
	if b.err = b.graph.ChargeFlow(len(actions)); b.err != nil {
		return -1
	}
	for _, action := range actions {
		if call, ok := action.(ir.FlowCall); ok {
			if b.effect == nil {
				continue
			}
			write, found, err := b.effect(b.path, call.Span)
			if err != nil {
				b.err = err
				return -1
			}
			if !found {
				continue
			}
			action = write
		}
		switch a := action.(type) {
		case ir.FlowAccess:
			if a.Kind == ir.LoadName && a.Snapshot && a.NormalOnly && b.pendingAbrupt {
				continue
			}
			if a.Kind == ir.LoadName && b.expansion != nil {
				at = b.expansion.read(b, at, a)
				continue
			}
			b.Blocks[at].Accesses = append(b.Blocks[at].Accesses, a)
			if a.Kind != ir.LoadName {
				at = b.mayThrow(at, dst)
			}
		case ir.FlowAssume:
			b.recordOperand(&a.Test)
			guard := a.Test.Guard
			guard.Positive = !a.Test.Negate
			at = b.Branch(at, ir.FlowEdge{Condition: guard.Operand, Guard: &guard, Truth: true})
		case ir.FlowJump:
			switch a.Kind {
			case ir.Break:
				dst.breaks.add(at)
			case ir.Continue:
				dst.continues.add(at)
			case ir.Return:
				dst.returns.add(at)
				if a.Result.End != 0 {
					dst.returns.results = append(dst.returns.results, a.Result)
				} else {
					dst.returns.missing = true
				}
			case ir.Throw:
				dst.throws.add(at)
			}
			return -1
		case ir.FlowInvalidation:
			at = b.Next(at)
			b.Blocks[at].Barrier = a.Barrier
			b.Blocks[at].UnknownWrites = slices.Clone(a.Writes)
			at = b.mayThrow(at, dst)
			if a.MayJump {
				b.incomplete = true
				dst.breaks.add(at)
				dst.continues.add(at)
				at = b.Next(at)
			}
		case *ir.FlowBranch:
			yes, no := b.condition(at, a.Condition, dst)
			at = b.Join(b.sequence(yes, a.Yes, dst), b.sequence(no, a.No, dst))
		case *ir.FlowSwitch:
			at = b.selection(at, a, dst)
		case *ir.FlowLoop:
			at = b.loop(at, a, dst)
		case *ir.FlowTry:
			at = b.protected(at, a, dst)
		}
		if at < 0 || b.err != nil {
			return -1
		}
	}
	return at
}

// Join only outcomes with the same truth value. For a && b the true
// continuation carries both proofs, even when b itself proves nothing.
func (b *builder) condition(at int, c *ir.BranchCondition, dst targets) (int, int) {
	yes, no := b.split(at, c, dst)
	if c.Negate {
		return no, yes
	}
	return yes, no
}

func (b *builder) split(at int, c *ir.BranchCondition, dst targets) (int, int) {
	if c.Left != nil {
		yes, no := b.condition(at, c.Left, dst)
		if c.Or {
			rYes, rNo := b.condition(no, c.Right, dst)
			return b.Join(yes, rYes), rNo
		}
		rYes, rNo := b.condition(yes, c.Right, dst)
		return rYes, b.Join(no, rNo)
	}
	at = b.sequence(at, c.Actions, dst)
	if at < 0 {
		return -1, -1
	}
	test := c.Test
	if test == nil {
		return b.Split(at, c.Site, nil, true)
	}
	b.recordOperand(test)
	return b.Split(at, c.Site, &test.Guard, !test.Negate)
}

func (b *builder) recordOperand(test *ir.BranchTest) {
	if b.Operands == nil {
		b.Operands = map[ir.Span]ir.ValueExpr{}
	}
	b.Operands[test.Guard.Operand] = test.Operand
}

// +spec=Test labels in order on the unmatched path before entering default.
// Fallthrough enters a body directly. Only break targets the switch exit.
// +link=component://docs/compiler/analysis.md#结构化控制流
func (b *builder) selection(unmatched int, s *ir.FlowSwitch, outer targets) int {
	if b.err = b.graph.ChargeFlow(len(s.Clauses)); b.err != nil {
		return -1
	}
	entries := make([]int, len(s.Clauses))
	for i, clause := range s.Clauses {
		entries[i] = -1
		if clause.Condition == nil || clause.Duplicate {
			continue
		}
		entries[i], unmatched = b.condition(unmatched, clause.Condition, outer)
		if b.err != nil {
			return -1
		}
	}

	var breaks jumps
	dst := outer
	dst.breaks = &breaks
	previous := -1
	for i, clause := range s.Clauses {
		entry := entries[i]
		if clause.Condition == nil {
			entry, unmatched = unmatched, -1
		}
		previous = b.sequence(b.Join(entry, previous), clause.Body, dst)
		if b.err != nil {
			return -1
		}
	}
	return breaks.join(b, b.Join(unmatched, previous))
}

// +spec=Continue reaches the update before the next test. Break skips
// both the update and the normal-exhaustion arm of the loop.
// +case=component://tests/semantics/python_reaching_test.go
// +case=component://tests/semantics/typescript_flow_test.go
func (b *builder) loop(at int, l *ir.FlowLoop, outer targets) int {
	if !l.PostTest && l.Mode == ir.NeverLoop {
		return b.sequence(at, l.Else, outer)
	}
	head := b.Next(at)
	body, normal := head, -1
	if !l.PostTest && l.Mode == ir.ConditionalLoop {
		body, normal = b.condition(head, l.Condition, outer)
	}
	var breaks, continues jumps
	dst := outer
	dst.breaks, dst.continues = &breaks, &continues
	end := b.sequence(body, l.Body, dst)
	resume := b.sequence(continues.join(b, end), l.Update, outer)
	if resume >= 0 && l.PostTest {
		switch l.Mode {
		case ir.NeverLoop:
			normal, resume = resume, -1
		case ir.ConditionalLoop:
			resume, normal = b.condition(resume, l.Condition, outer)
		}
	}
	b.Connect(resume, head)
	return breaks.join(b, b.sequence(normal, l.Else, outer))
}
