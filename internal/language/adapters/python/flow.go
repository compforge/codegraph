package python

import (
	"sort"

	"github.com/compforge/codegraph/internal/ir"
)

type flowReader struct {
	lexical *ir.SymbolTable
	stores  []*ir.Binding
	bodies  ir.StructuredFlow
}

func extractFlow(f *Facts) ir.StructuredFlow {
	if len(f.Statements) == 0 {
		return nil
	}
	b := flowReader{lexical: f.Lexical, bodies: ir.StructuredFlow{{}}}
	module := b.statements(f.Statements)
	b.bodies[0].Actions = module
	return b.bodies
}

// +spec=An unmodeled region cannot restore a definition killed before it.
// +case=component://tests/semantics/python_reaching_test.go
func (b *flowReader) barrier(region Span) ir.FlowInvalidation {
	if region.End == 0 {
		return ir.FlowInvalidation{Barrier: ir.InvalidateAll}
	}
	// Bindings include imports collected separately from local stores. Keep
	// a source-ordered view without changing the cached symbol table.
	if b.stores == nil {
		b.stores = make([]*ir.Binding, len(b.lexical.Bindings))
		for i := range b.lexical.Bindings {
			b.stores[i] = &b.lexical.Bindings[i]
		}
		sort.Slice(b.stores, func(i, j int) bool { return b.stores[i].Start < b.stores[j].Start })
	}

	a := ir.FlowInvalidation{Barrier: ir.InvalidateWrites}
	scope := b.lexical.ScopeAt(region)
	start := sort.Search(len(b.stores), func(i int) bool { return b.stores[i].Start >= region.Start })
	for _, binding := range b.stores[start:] {
		if binding.Start >= region.End {
			break
		}
		if binding.Scope == scope && binding.End <= region.End {
			a.Writes = append(a.Writes, ir.FlowVariable{Name: binding.Name})
		}
	}

	return a
}

func (b *flowReader) condition(e *Expression) *ir.BranchCondition {
	return &ir.BranchCondition{Site: e.Span, Actions: b.expression(nil, e), Test: b.instanceTest(e)}
}

func access(name string, span Span, kind ir.AccessKind) ir.FlowAccess {
	return ir.FlowAccess{Variable: ir.FlowVariable{Name: name}, Span: span, Kind: kind}
}

func (b *flowReader) statements(statements []Statement) []ir.FlowAction {
	var out []ir.FlowAction
	for i := range statements {
		s := &statements[i]
		switch s.Kind {
		case "if":
			out = append(out, &ir.FlowBranch{Condition: b.condition(&s.Value), Yes: b.statements(s.Body), No: b.statements(s.Else)})
		case "function_definition", "class_definition":
			for i := range s.Prelude {
				out = b.expression(out, &s.Prelude[i])
			}
			var body ir.FlowBody
			for _, p := range s.Target.Children {
				if p.Kind == "identifier" {
					body.Actions = append(body.Actions, access(p.Text, p.Span, ir.StoreName))
				}
			}
			body.Actions = append(body.Actions, b.statements(s.Body)...)
			b.bodies = append(b.bodies, body)
			out = append(out, access(s.Name, s.NameSpan, ir.StoreName))
		case "return_statement", "raise_statement":
			out = b.expression(out, &s.Value)
			kind := ir.Return
			if s.Kind == "raise_statement" {
				kind = ir.Throw
			}
			out = append(out, ir.FlowJump{Kind: kind})
		case "for_statement", "while_statement":
			out = b.loop(out, s)
		case "break_statement":
			out = append(out, ir.FlowJump{Kind: ir.Break})
		case "continue_statement":
			out = append(out, ir.FlowJump{Kind: ir.Continue})
		case "try_statement":
			out = append(out, b.tryStatement(s))
		case "opaque":
			a := b.barrier(s.Span)
			a.MayJump = mayJump(s.Body)
			out = append(out, a)
		case "assignment", "augmented_assignment", "delete_statement":
			out = b.expression(out, &s.Value)
			if s.Target.Kind != "identifier" {
				out = append(out, b.barrier(s.Span))
				continue
			}
			kind := ir.StoreName
			if s.Kind == "delete_statement" {
				kind = ir.DeleteName
			}
			out = append(out, access(s.Target.Text, s.Target.Span, kind))
		case "import_statement", "import_from_statement":
			for _, imp := range s.Imports {
				for _, item := range imp.Bindings {
					site := item.NameSpan
					if site.End == 0 {
						site = item.Span
					}
					out = append(out, access(item.Local, site, ir.StoreName))
				}
			}
		case "future_import_statement":
			continue
		default:
			out = b.expression(out, &s.Value)
		}
	}
	return out
}

func (b *flowReader) tryStatement(s *Statement) *ir.FlowTry {
	region := &ir.FlowTry{}
	for i := range s.Body {
		clause := &s.Body[i]
		body := b.statements(clause.Body)
		switch clause.Kind {
		case "block":
			region.Body = body
		case "else_clause":
			region.Else = body
		case "finally_clause":
			region.Finally = body
		case "except_clause", "except_group_clause":
			region.MatchSubgroups = clause.Kind == "except_group_clause"
			// +spec=Python deletes the exception alias on every handler
			// exit, including a jump. It does not restore an earlier binding.
			// +link=component://docs/analysis.md#异常控制流
			if alias := clause.Target; alias.Kind == "identifier" {
				entry := []ir.FlowAction{access(alias.Text, alias.Span, ir.StoreName)}
				// An except* alias names a subgroup, not an instance of the filter.
				if !region.MatchSubgroups {
					if proof := instanceProof(alias.Text, clause.Value, false); proof != nil {
						entry = append(entry, ir.FlowAssume{Test: *proof})
					}
				}
				body = append(entry, &ir.FlowTry{Body: body, Finally: []ir.FlowAction{access(alias.Text, alias.Span, ir.DeleteName)}})
			}
			region.Handlers = append(region.Handlers, ir.FlowHandler{
				Filter: b.expression(nil, &clause.Value), CatchAll: clause.Value.Kind == "", Body: body,
			})
		}
	}
	return region
}

func (b *flowReader) expression(out []ir.FlowAction, e *Expression) []ir.FlowAction {
	switch e.Kind {
	case "conditional_expression":
		// Python writes the true arm before the condition.
		if len(e.Children) != 3 {
			return append(out, b.barrier(e.Span))
		}
		return append(out, &ir.FlowBranch{Condition: b.condition(&e.Children[1]), Yes: b.expression(nil, &e.Children[0]), No: b.expression(nil, &e.Children[2])})
	case "identifier":
		return append(out, access(e.Text, e.Span, ir.LoadName))
	case "lambda", "generator_expression":
		return out
	case "assignment", "named_expression", "list_comprehension", "dictionary_comprehension", "set_comprehension", "unknown":
		return append(out, b.barrier(e.Span))
	}
	for i := range e.Children {
		out = b.expression(out, &e.Children[i])
	}
	return out
}

// +spec=Evaluate the iterable once. Only normal exhaustion reaches else,
// and a jump inside else belongs to the surrounding loop.
// +case=component://tests/semantics/python_reaching_test.go
func (b *flowReader) loop(out []ir.FlowAction, s *Statement) []ir.FlowAction {
	l := &ir.FlowLoop{}
	switch {
	case s.Kind == "for_statement":
		out = b.expression(out, &s.Value)
		l.Condition = &ir.BranchCondition{Site: s.Value.Span}
		if s.Target.Kind == "identifier" {
			l.Body = append(l.Body, access(s.Target.Text, s.Target.Span, ir.StoreName))
		} else {
			l.Body = append(l.Body, b.barrier(s.Target.Span))
		}
	case s.Value.Kind == "true":
		l.Mode = ir.AlwaysLoop
	case s.Value.Kind == "false":
		l.Mode = ir.NeverLoop
	default:
		l.Condition = b.condition(&s.Value)
	}
	l.Body = append(l.Body, b.statements(s.Body)...)
	l.Else = b.statements(s.Else)
	return append(out, l)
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
