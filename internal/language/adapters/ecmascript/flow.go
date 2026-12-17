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
}

type flowKind uint8

const (
	readName flowKind = iota
	writeName
	branch
	terminate
	barrier
)

type flowBranch struct {
	yes, no []flowAction
	test    *instanceTest
}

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
			end := lowerFlow(&flow, flow.Block(), body)
			if i == 0 {
				flow.Exit = end
			}
		}
		g.Flow[path] = flow
	}
	return ctx.Err()
}

func lowerFlow(flow *semantic.ControlFlow, at int, actions []flowAction) int {
	for _, a := range actions {
		switch a.kind {
		case readName:
			flow.Access(at, a.variable, a.site, semantic.LoadName)
		case writeName:
			flow.Access(at, a.variable, a.site, semantic.StoreName)
		case terminate:
			return -1
		case barrier:
			at = flow.Block()
		case branch:
			var guard *semantic.TypeGuard
			test := a.branch.test
			if test != nil {
				if flow.Operands == nil {
					flow.Operands = map[Span]semantic.ValueExpr{}
				}
				flow.Operands[test.class] = test.operand
				guard = &semantic.TypeGuard{Variable: test.variable, Class: test.class}
			}
			yes, no := flow.Split(at, a.site, guard, test != nil && test.positive)
			at = flow.Join(lowerFlow(flow, yes, a.branch.yes), lowerFlow(flow, no, a.branch.no))
			if at < 0 {
				return -1
			}
		}
	}
	return at
}
