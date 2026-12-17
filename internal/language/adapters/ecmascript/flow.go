package ecmascript

import (
	"context"

	"github.com/compforge/codegraph/internal/semantic"
)

// flowSyntax retains evaluation order and structured branches, never AST nodes.
// Each body starts independently, including a nested arrow or method.
type flowSyntax struct {
	language string
	bodies   [][]flowAction
}

func (s *flowSyntax) Language() string { return s.language }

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
	branch
	iterate
	breakLoop
	continueLoop
	terminate
	unknownControl
	barrier
)

type flowBranch struct {
	yes, no []flowAction
	test    *instanceTest
}

type flowLoop struct {
	condition, body, update []flowAction
	test                    *instanceTest
	postTest                bool
	mode                    loopCondition
}

type loopCondition uint8

const (
	conditional loopCondition = iota
	always
	never
)

type instanceTest struct {
	variable semantic.FlowVariable
	class    Span
	operand  semantic.ValueExpr
	positive bool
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
		var flow semantic.ControlFlow
		for i, body := range program.bodies {
			if err := ctx.Err(); err != nil {
				return err
			}
			end := lowerFlow(&flow, flow.Entry(), body, nil)
			if i == 0 {
				flow.Exit = end
			}
		}
		g.SetControlFlow(path, flow)
	}
	return ctx.Err()
}

func lowerFlow(flow *semantic.ControlFlow, at int, actions []flowAction, loop *semantic.LoopJumps) int {
	for _, a := range actions {
		switch a.kind {
		case readName:
			flow.Access(at, a.variable, a.site, semantic.LoadName)
		case writeName:
			flow.Access(at, a.variable, a.site, semantic.StoreName)
		case terminate:
			return -1
		case barrier, unknownControl:
			at = flow.Next(at)
			flow.Blocks[at].Barrier = semantic.InvalidateAll
			if loop != nil && a.kind == unknownControl {
				at = loop.Unknown(flow, at)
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
			at = a.loop.lower(flow, at, a.site)
		case branch:
			yes, no := splitFlow(flow, at, a.site, a.branch.test)
			at = flow.Join(lowerFlow(flow, yes, a.branch.yes, loop), lowerFlow(flow, no, a.branch.no, loop))
		}
		if at < 0 {
			return -1
		}
	}
	return at
}

func splitFlow(flow *semantic.ControlFlow, at int, site Span, test *instanceTest) (int, int) {
	var guard *semantic.TypeGuard
	if test != nil {
		if flow.Operands == nil {
			flow.Operands = map[Span]semantic.ValueExpr{}
		}
		flow.Operands[test.class] = test.operand
		guard = &semantic.TypeGuard{Variable: test.variable, Class: test.class}
	}
	return flow.Split(at, site, guard, test != nil && test.positive)
}

// +spec=Continue runs a for increment before the next test. A do body
// executes before its first test. Break bypasses both increment and test.
// +case=component://tests/semantics/typescript_flow_test.go
func (l *flowLoop) lower(flow *semantic.ControlFlow, at int, site Span) int {
	if !l.postTest && l.mode == never {
		return at
	}
	head := flow.Next(at)
	body, normal := head, -1
	if !l.postTest && l.mode == conditional {
		test := lowerFlow(flow, head, l.condition, nil)
		body, normal = splitFlow(flow, test, site, l.test)
	}
	var jumps semantic.LoopJumps
	end := lowerFlow(flow, body, l.body, &jumps)
	resume := jumps.Resume(flow, end)
	if resume >= 0 {
		resume = lowerFlow(flow, resume, l.update, nil)
		if l.postTest && l.mode == never {
			return jumps.Exit(flow, resume)
		}
		if l.postTest && l.mode == conditional {
			test := lowerFlow(flow, resume, l.condition, nil)
			resume, normal = splitFlow(flow, test, site, l.test)
		}
		flow.Connect(resume, head)
	}
	return jumps.Exit(flow, normal)
}
