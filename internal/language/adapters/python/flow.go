package python

import (
	"context"
	"sort"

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
		b.Exit = b.statements(b.Entry(), f.Statements, nil)
		g.SetControlFlow(path, b.ControlFlow)
	}
	return ctx.Err()
}

type flowBuilder struct {
	semantic.ControlFlow
	lexical *semantic.SymbolTable
	stores  []*semantic.Binding
}

// +spec=An unmodeled region cannot restore a definition killed before it.
// +case=component://tests/semantics/python_reaching_test.go
func (b *flowBuilder) barrier(at int, region Span) int {
	if region.End == 0 {
		next := b.Next(at)
		b.Blocks[next].Barrier = semantic.InvalidateAll
		return next
	}
	// Bindings include imports collected separately from local stores. Keep
	// a source-ordered view without changing the cached symbol table.
	if b.stores == nil {
		b.stores = make([]*semantic.Binding, len(b.lexical.Bindings))
		for i := range b.lexical.Bindings {
			b.stores[i] = &b.lexical.Bindings[i]
		}
		sort.Slice(b.stores, func(i, j int) bool { return b.stores[i].Start < b.stores[j].Start })
	}
	next := b.Next(at)
	block := &b.Blocks[next]
	block.Barrier = semantic.InvalidateWrites
	scope := b.lexical.ScopeAt(region)
	start := sort.Search(len(b.stores), func(i int) bool { return b.stores[i].Start >= region.Start })
	for _, binding := range b.stores[start:] {
		if binding.Start >= region.End {
			break
		}
		if binding.Scope == scope && binding.End <= region.End {
			block.UnknownWrites = append(block.UnknownWrites, semantic.FlowVariable{Name: binding.Name})
		}
	}
	return next
}

func (b *flowBuilder) branch(at int, condition *Expression) (int, int) {
	at = b.expression(at, condition)
	test, positive := b.instanceTest(condition)
	return b.Split(at, condition.Span, test, positive)
}

func (b *flowBuilder) access(at int, name string, span Span, kind semantic.AccessKind) {
	b.Access(at, semantic.FlowVariable{Name: name}, span, kind)
}

func (b *flowBuilder) statements(at int, statements []Statement, loop *semantic.LoopJumps) int {
	for i := range statements {
		if at < 0 {
			break
		}
		s := &statements[i]
		switch s.Kind {
		case "if":
			yes, no := b.branch(at, &s.Value)
			at = b.Join(b.statements(yes, s.Body, loop), b.statements(no, s.Else, loop))
		case "function_definition", "class_definition":
			for i := range s.Prelude {
				at = b.expression(at, &s.Prelude[i])
			}
			entry := b.Entry()
			for _, p := range s.Target.Children {
				if p.Kind == "identifier" {
					b.access(entry, p.Text, p.Span, semantic.StoreName)
				}
			}
			b.statements(entry, s.Body, nil)
			b.access(at, s.Name, s.NameSpan, semantic.StoreName)
		case "return_statement", "raise_statement":
			b.expression(at, &s.Value)
			return -1
		case "for_statement", "while_statement":
			at = b.loop(at, s, loop)
		case "break_statement", "continue_statement":
			if loop == nil {
				return -1
			}
			if s.Kind == "break_statement" {
				loop.Break(at)
			} else {
				loop.Continue(at)
			}
			return -1
		case "opaque":
			at = b.barrier(at, s.Span)
			if loop != nil && mayJump(s.Body) {
				at = loop.Unknown(&b.ControlFlow, at)
			}
		case "assignment", "augmented_assignment", "delete_statement":
			at = b.expression(at, &s.Value)
			if s.Target.Kind != "identifier" {
				at = b.barrier(at, s.Span)
				continue
			}
			kind := semantic.StoreName
			if s.Kind == "delete_statement" {
				kind = semantic.DeleteName
			}
			b.access(at, s.Target.Text, s.Target.Span, kind)
		case "import_statement", "import_from_statement", "future_import_statement":
			for _, imp := range s.Imports {
				for _, item := range imp.Bindings {
					site := item.NameSpan
					if site.End == 0 {
						site = item.Span
					}
					b.access(at, item.Local, site, semantic.StoreName)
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
			return b.barrier(at, e.Span)
		}
		yes, no := b.branch(at, &e.Children[1])
		return b.Join(b.expression(yes, &e.Children[0]), b.expression(no, &e.Children[2]))
	case "identifier":
		b.access(at, e.Text, e.Span, semantic.LoadName)
		return at
	case "lambda", "generator_expression":
		return at
	case "assignment", "named_expression", "list_comprehension", "dictionary_comprehension", "set_comprehension", "unknown":
		return b.barrier(at, e.Span)
	}
	for i := range e.Children {
		at = b.expression(at, &e.Children[i])
	}
	return at
}

// +spec=Evaluate the iterable once. Only normal exhaustion reaches else,
// and a jump inside else belongs to the surrounding loop.
// +case=component://tests/semantics/python_reaching_test.go
func (b *flowBuilder) loop(at int, s *Statement, outer *semantic.LoopJumps) int {
	if s.Kind == "while_statement" && s.Value.Kind == "false" {
		return b.statements(at, s.Else, outer)
	}
	if s.Kind == "for_statement" {
		at = b.expression(at, &s.Value)
	}
	head := b.Next(at)
	var body, normal int
	if s.Kind == "for_statement" {
		body, normal = b.Split(head, s.Value.Span, nil, true)
		if s.Target.Kind == "identifier" {
			b.access(body, s.Target.Text, s.Target.Span, semantic.StoreName)
		} else {
			body = b.barrier(body, s.Target.Span)
		}
	} else if s.Value.Kind == "true" {
		body, normal = b.Next(head), -1
	} else {
		body, normal = b.branch(head, &s.Value)
	}
	var jumps semantic.LoopJumps
	end := b.statements(body, s.Body, &jumps)
	b.Connect(jumps.Resume(&b.ControlFlow, end), head)
	normal = b.statements(normal, s.Else, outer)
	return jumps.Exit(&b.ControlFlow, normal)
}

// Only jumps targeting the enclosing loop can escape an opaque statement.
func mayJump(body []Statement) bool {
	for _, s := range body {
		switch s.Kind {
		case "break_statement", "continue_statement":
			return true
		case "function_definition", "class_definition":
			continue
		case "for_statement", "while_statement":
			if mayJump(s.Else) {
				return true
			}
		default:
			if mayJump(s.Body) || mayJump(s.Else) {
				return true
			}
		}
	}
	return false
}
