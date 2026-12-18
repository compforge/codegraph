package ecmascript

import (
	"context"

	"github.com/compforge/codegraph/internal/semantic"
)

// flowSyntax retains evaluation order and structured branches, never AST nodes.
// Each body starts independently, including a nested arrow or method.
type flowSyntax struct {
	language string
	bodies   []flowBody
}

func (s *flowSyntax) Language() string { return s.language }

type flowBody struct {
	actions []flowAction
	name    Span
	async   bool
}

type flowBuilder struct {
	semantic.ControlFlow
	summary    semantic.FunctionSummary
	incomplete bool
}

type flowAction struct {
	kind     flowKind
	site     Span
	variable semantic.FlowVariable
	branch   *flowBranch
	loop     *flowLoop
}

type flowKind uint8

const (
	readName flowKind = iota
	writeName
	writeMember
	branch
	iterate
	breakLoop
	continueLoop
	terminate
	unknownControl
	barrier
)

type flowBranch struct {
	yes, no   []flowAction
	condition *flowCondition
}

type flowCondition struct {
	site        Span
	actions     []flowAction
	test        *branchTest
	left, right *flowCondition
	or, negate  bool
}

type flowLoop struct {
	body, update []flowAction
	condition    *flowCondition
	postTest     bool
	mode         loopCondition
}

type loopCondition uint8

const (
	conditional loopCondition = iota
	always
	never
)

type branchTest struct {
	variable     semantic.FlowVariable
	discriminant semantic.Discriminant
	class        Span
	operand      semantic.ValueExpr
}

// +spec=Only an instanceof outcome proving membership carries a class guard.
// +case=component://tests/semantics/typescript_flow_test.go
// +link=component://docs/compiler.md
func controlFlow(ctx context.Context, g *semantic.Graph, paths []string, limit int) error {
	for _, path := range paths {
		program, ok := g.Scope.Files[path].FlowSyntax.(*flowSyntax)
		if !ok {
			continue
		}
		var flow flowBuilder
		for i, body := range program.bodies {
			if err := ctx.Err(); err != nil {
				return err
			}
			flow.summary = semantic.FunctionSummary{Async: body.async}
			flow.incomplete = false
			end := lowerFlow(&flow, flow.Entry(), body.actions, nil)
			if body.name.End != 0 && !flow.incomplete && len(flow.summary.Returns) > 0 {
				if flow.Functions == nil {
					flow.Functions = map[Span]semantic.FunctionSummary{}
				}
				flow.Functions[body.name] = flow.summary
			}
			if i == 0 {
				flow.Exit = end
			}
		}
		g.SetControlFlow(path, flow.ControlFlow)
	}
	return ctx.Err()
}

func lowerFlow(flow *flowBuilder, at int, actions []flowAction, loop *semantic.LoopJumps) int {
	for _, a := range actions {
		switch a.kind {
		case readName:
			flow.Access(at, a.variable, a.site, semantic.LoadName)
		case writeName:
			flow.Access(at, a.variable, a.site, semantic.StoreName)
		case writeMember:
			flow.Access(at, a.variable, a.site, semantic.StoreMember)
		case terminate:
			if a.site.End != 0 {
				flow.summary.Returns = append(flow.summary.Returns, a.site)
			}
			return -1
		case barrier, unknownControl:
			at = flow.Next(at)
			flow.Blocks[at].Barrier = semantic.InvalidateAll
			// Opaque transfers may hide another return or override a prior one.
			if a.kind == unknownControl {
				flow.incomplete = true
			}
			if loop != nil && a.kind == unknownControl {
				at = loop.Unknown(&flow.ControlFlow, at)
			}
		case breakLoop, continueLoop:
			if loop == nil {
				return -1
			}
			if a.kind == breakLoop {
				loop.Break(at)
			} else {
				loop.Continue(at)
			}
			return -1
		case iterate:
			at = a.loop.lower(flow, at)
		case branch:
			yes, no := a.branch.condition.lower(flow, at)
			at = flow.Join(lowerFlow(flow, yes, a.branch.yes, loop), lowerFlow(flow, no, a.branch.no, loop))
		}
		if at < 0 {
			return -1
		}
	}
	return at
}

// Join only outcomes with the same truth value. For a && b the true
// continuation carries both proofs, even when b itself proves nothing.
func (c *flowCondition) lower(flow *flowBuilder, at int) (int, int) {
	yes, no := c.split(flow, at)
	if c.negate {
		return no, yes
	}
	return yes, no
}

func (c *flowCondition) split(flow *flowBuilder, at int) (int, int) {
	if c.left != nil {
		yes, no := c.left.lower(flow, at)
		if c.or {
			rYes, rNo := c.right.lower(flow, no)
			return flow.Join(yes, rYes), rNo
		}
		rYes, rNo := c.right.lower(flow, yes)
		return rYes, flow.Join(no, rNo)
	}
	at = lowerFlow(flow, at, c.actions, nil)
	test := c.test
	var guard *semantic.TypeGuard
	if test != nil && test.discriminant.Member != "" {
		guard = &semantic.TypeGuard{Variable: test.variable, Test: test.discriminant}
	} else if test != nil {
		if flow.Operands == nil {
			flow.Operands = map[Span]semantic.ValueExpr{}
		}
		flow.Operands[test.class] = test.operand
		guard = &semantic.TypeGuard{Variable: test.variable, Class: test.class}
	}
	return flow.Split(at, c.site, guard, true)
}

// +spec=Continue runs a for increment before the next test. A do body
// executes before its first test. Break bypasses both increment and test.
// +case=component://tests/semantics/typescript_flow_test.go
func (l *flowLoop) lower(flow *flowBuilder, at int) int {
	if !l.postTest && l.mode == never {
		return at
	}
	head := flow.Next(at)
	body, normal := head, -1
	if !l.postTest && l.mode == conditional {
		body, normal = l.condition.lower(flow, head)
	}
	var jumps semantic.LoopJumps
	end := lowerFlow(flow, body, l.body, &jumps)
	resume := jumps.Resume(&flow.ControlFlow, end)
	if resume >= 0 {
		resume = lowerFlow(flow, resume, l.update, nil)
		if l.postTest && l.mode == never {
			return jumps.Exit(&flow.ControlFlow, resume)
		}
		if l.postTest && l.mode == conditional {
			resume, normal = l.condition.lower(flow, resume)
		}
		flow.Connect(resume, head)
	}
	return jumps.Exit(&flow.ControlFlow, normal)
}
