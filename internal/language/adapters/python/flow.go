package python

import (
	"context"

	"github.com/compforge/codegraph/internal/semantic"
)

// +spec=Only reachable predecessors contribute at a join. A nested definition starts a new flow.
// +case=component://tests/semantics/python_narrowing_test.go
// +link=component://docs/compiler.md
func controlFlow(ctx context.Context, g *semantic.Graph, paths []string, limit int) error {
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		f := g.Scope.Files[path]
		if len(f.Statements) == 0 {
			continue
		}
		b := flowBuilder{lexical: f.Lexical}
		b.statements(b.block(), f.Statements)
		g.Flow[path] = b.ControlFlow
	}
	return ctx.Err()
}

type flowBuilder struct {
	semantic.ControlFlow
	lexical *semantic.SymbolTable
}

func (b *flowBuilder) block(in ...semantic.FlowEdge) int {
	b.Blocks = append(b.Blocks, semantic.BasicBlock{Incoming: in})
	return len(b.Blocks) - 1
}

func (b *flowBuilder) branch(at int, condition *Expression) (int, int) {
	at = b.expression(at, condition)
	yes := semantic.FlowEdge{From: at, Condition: condition.Span, Truth: true}
	no := semantic.FlowEdge{From: at, Condition: condition.Span}
	if test, positive := b.instanceTest(condition); positive {
		yes.Guard = test
	} else {
		no.Guard = test
	}
	return b.block(yes), b.block(no)
}

func (b *flowBuilder) join(left, right int) int {
	if left < 0 {
		return right
	}
	if right < 0 {
		return left
	}
	return b.block(semantic.FlowEdge{From: left}, semantic.FlowEdge{From: right})
}

func (b *flowBuilder) access(at int, name string, span Span, write bool) {
	block := &b.Blocks[at]
	block.Accesses = append(block.Accesses, semantic.FlowAccess{Name: name, Span: span, Write: write})
}

func (b *flowBuilder) statements(at int, statements []Statement) int {
	for i := range statements {
		if at < 0 {
			break
		}
		s := &statements[i]
		switch s.Kind {
		case "if":
			yes, no := b.branch(at, &s.Value)
			at = b.join(b.statements(yes, s.Body), b.statements(no, s.Else))
		case "function_definition", "class_definition":
			b.statements(b.block(), s.Body)
			b.access(at, s.Name, Span{}, true)
		case "return_statement", "raise_statement":
			b.expression(at, &s.Value)
			return -1
		case "opaque", "for_statement":
			// Loops and exceptional transfers require additional edges.
			// Do not carry a condition across an unmodeled path.
			at = b.block()
		case "assignment", "augmented_assignment", "delete_statement":
			at = b.expression(at, &s.Value)
			if s.Target.Kind == "identifier" {
				b.access(at, s.Target.Text, s.Target.Span, true)
			} else {
				at = b.block()
			}
		case "import_statement", "import_from_statement":
			for _, imp := range s.Imports {
				for _, item := range imp.Bindings {
					b.access(at, item.Local, item.NameSpan, true)
				}
			}
		default:
			at = b.expression(at, &s.Value)
		}
	}
	return at
}

func (b *flowBuilder) expression(at int, e *Expression) int {
	switch e.Kind {
	case "conditional_expression":
		// Python writes the true arm before the condition, but evaluates
		// the condition first.
		if len(e.Children) != 3 {
			return b.block()
		}
		yes, no := b.branch(at, &e.Children[1])
		return b.join(b.expression(yes, &e.Children[0]), b.expression(no, &e.Children[2]))
	case "attribute":
		if len(e.Children) == 1 && e.Children[0].Kind == "identifier" {
			obj := e.Children[0]
			b.access(at, obj.Text, obj.Span, false)
			return at
		}
	case "lambda", "generator_expression":
		return at
	case "assignment", "named_expression", "list_comprehension", "dictionary_comprehension", "set_comprehension", "unknown":
		return b.block()
	}
	for i := range e.Children {
		at = b.expression(at, &e.Children[i])
	}
	return at
}
