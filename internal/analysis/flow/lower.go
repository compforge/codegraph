package flow

import (
	"context"
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

// +spec=Every body has independent jump targets. Only reachable exits
// contribute to a result, and only the module supplies the file exit.
// +link=component://docs/analysis.md#结构化控制流
func Lower(ctx context.Context, g *ir.Graph, paths []string, _ int) error {
	for _, path := range paths {
		program := g.Scope.Files[path].StructuredFlow
		if len(program) == 0 {
			continue
		}
		b := builder{ctx: ctx, graph: g}
		for i, body := range program {
			b.summary = ir.FunctionSummary{Async: body.Async}
			b.incomplete = false
			end := b.sequence(b.Entry(), body.Actions, targets{})
			if b.err != nil {
				return b.err
			}
			if i == 0 {
				b.Exit = end
			}
			if body.ResultSite.End != 0 && !b.incomplete && len(b.summary.Returns) > 0 {
				if b.Functions == nil {
					b.Functions = map[ir.Span]ir.FunctionSummary{}
				}
				b.Functions[body.ResultSite] = b.summary
			}
		}
		if g.Plan.DemandDriven {
			restrictToConsumers(&b.ControlFlow, g.Scope.Files[path])
		}
		g.Flow[path] = b.ControlFlow
	}
	return ctx.Err()
}

type builder struct {
	ir.ControlFlow
	ctx        context.Context
	graph      *ir.Graph
	summary    ir.FunctionSummary
	incomplete bool
	err        error
}

// A loop owns both targets. A switch shadows only the break target.
type targets struct {
	breaks, continues *jumps
}

type jumps []int

func (j *jumps) add(at int) {
	if j != nil {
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
		switch a := action.(type) {
		case ir.FlowAccess:
			b.Access(at, a.Variable, a.Span, a.Kind)
		case ir.FlowJump:
			switch a.Kind {
			case ir.Break:
				dst.breaks.add(at)
			case ir.Continue:
				dst.continues.add(at)
			case ir.Return:
				if a.Result.End != 0 {
					b.summary.Returns = append(b.summary.Returns, a.Result)
				}
			case ir.Throw:
				// An exceptional exit supplies no result.
			}
			return -1
		case ir.FlowInvalidation:
			at = b.Next(at)
			b.Blocks[at].Barrier = a.Barrier
			b.Blocks[at].UnknownWrites = slices.Clone(a.Writes)
			if a.MayJump {
				b.incomplete = true
				dst.breaks.add(at)
				dst.continues.add(at)
				at = b.Next(at)
			}
		case *ir.FlowBranch:
			yes, no := b.condition(at, a.Condition)
			at = b.Join(b.sequence(yes, a.Yes, dst), b.sequence(no, a.No, dst))
		case *ir.FlowLoop:
			at = b.loop(at, a, dst)
		case *ir.FlowSwitch:
			at = b.selection(at, a, dst)
		}
		if at < 0 || b.err != nil {
			return -1
		}
	}
	return at
}

// Join only outcomes with the same truth value. For a && b the true
// continuation carries both proofs, even when b itself proves nothing.
func (b *builder) condition(at int, c *ir.BranchCondition) (int, int) {
	yes, no := b.split(at, c)
	if c.Negate {
		return no, yes
	}
	return yes, no
}

func (b *builder) split(at int, c *ir.BranchCondition) (int, int) {
	if c.Left != nil {
		yes, no := b.condition(at, c.Left)
		if c.Or {
			rYes, rNo := b.condition(no, c.Right)
			return b.Join(yes, rYes), rNo
		}
		rYes, rNo := b.condition(yes, c.Right)
		return rYes, b.Join(no, rNo)
	}
	at = b.sequence(at, c.Actions, targets{})
	if at < 0 {
		return -1, -1
	}
	test := c.Test
	if test == nil {
		return b.Split(at, c.Site, nil, true)
	}
	if test.Guard.Kind == ir.InstanceOf {
		if b.Operands == nil {
			b.Operands = map[ir.Span]ir.ValueExpr{}
		}
		b.Operands[test.Guard.Operand] = test.Operand
	}
	return b.Split(at, c.Site, &test.Guard, !test.Negate)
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
		body, normal = b.condition(head, l.Condition)
	}
	var breaks, continues jumps
	end := b.sequence(body, l.Body, targets{breaks: &breaks, continues: &continues})
	resume := b.sequence(continues.join(b, end), l.Update, targets{})
	if resume >= 0 && l.PostTest {
		switch l.Mode {
		case ir.NeverLoop:
			normal, resume = resume, -1
		case ir.ConditionalLoop:
			resume, normal = b.condition(resume, l.Condition)
		}
	}
	b.Connect(resume, head)
	return breaks.join(b, b.sequence(normal, l.Else, outer))
}
