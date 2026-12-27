package python

import (
	"sort"

	"github.com/compforge/codegraph/internal/compiler/ir"
	"github.com/compforge/codegraph/pkg"
)

type flowReader struct {
	optionalParameters map[Span]Expression
	lexical            *ir.SymbolTable
	refs               []ir.Reference
	stores             []*ir.Binding
	bodies             ir.StructuredFlow
}

func (d *Dialect) extractFlow() ir.StructuredFlow {
	f := d.f
	if len(f.Statements) == 0 {
		return nil
	}
	b := flowReader{optionalParameters: d.optionalParameters, lexical: f.Lexical, refs: f.References, bodies: ir.StructuredFlow{{}}}
	module := b.statements(f.Statements)
	b.bodies[0].Actions = module
	return b.bodies
}

// +spec=An unmodeled region cannot restore a definition killed before it.
// +case=component://tests/semantics/python_reaching_test.go
func (b *flowReader) barrier(region Span) ir.FlowInvalidation {
	return b.barrierIn(region, b.lexical.ScopeAt(region))
}

func (b *flowReader) barrierIn(region Span, scope int) ir.FlowInvalidation {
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
		// Repeat writes and deletes are references, not fresh declarations.
		for _, r := range b.refs {
			if !r.Member && (r.Kind == pkg.Writes || r.Kind == ir.ReadWriteUse) {
				b.stores = append(b.stores, &ir.Binding{Name: r.Name, Span: r.Span, Scope: namedScope(b.lexical.Scopes, b.lexical.ScopeAt(r.Span))})
			}
		}
		sort.Slice(b.stores, func(i, j int) bool { return b.stores[i].Start < b.stores[j].Start })
	}

	a := ir.FlowInvalidation{Barrier: ir.InvalidateWrites}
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
	if e.Kind == "not_operator" && len(e.Children) == 1 {
		test := b.condition(&e.Children[0])
		test.Negate = !test.Negate
		return test
	}
	if e.Kind == "boolean_operator" && len(e.Children) > 1 {
		test := b.condition(&e.Children[0])
		for i := 1; i < len(e.Children); i++ {
			test = &ir.BranchCondition{Left: test, Right: b.condition(&e.Children[i]), Or: e.Text == "or", Site: e.Span}
		}
		return test
	}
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
		case "assert_statement":
			var failure []ir.FlowAction
			for i := range s.Prelude {
				failure = b.expression(failure, &s.Prelude[i])
			}
			out = append(out, &ir.FlowBranch{Condition: b.condition(&s.Value), No: append(failure, ir.FlowJump{Kind: ir.Throw})})
		case "return_statement", "raise_statement":
			out = b.expression(out, &s.Value)
			for i := range s.Prelude {
				out = b.expression(out, &s.Prelude[i])
			}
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
		case "with_statement":
			for i := range s.Prelude {
				item := s.Prelude[i].Children
				out = b.expression(out, &item[0])
				if len(item) > 1 {
					out = b.target(out, &item[1], ir.StoreName)
				}
			}
			// __exit__ may suppress or propagate an exception after a
			// partial write. Preserve both exits without inventing a filter.
			region := &ir.FlowTry{Body: b.statements(s.Body), Handlers: []ir.FlowHandler{{}}}
			out = append(out, region, b.barrier(s.Span))
		case "match_statement":
			out = b.expression(out, &s.Value)
			var arms []ir.FlowAction
			for j := len(s.Body) - 1; j >= 0; j-- {
				arm := &s.Body[j]
				test := &ir.BranchCondition{Site: arm.Span}
				for k := range arm.Prelude {
					test.Actions = b.expression(test.Actions, &arm.Prelude[k])
				}
				entry := b.target(nil, &arm.Target, ir.StoreName)
				if arm.Value.End > 0 {
					// Captures are visible in the guard even if it fails.
					guard := b.condition(&arm.Value)
					first := guard
					for first.Left != nil {
						first = first.Left
					}
					first.Actions = append(entry, first.Actions...)
					test = &ir.BranchCondition{Left: test, Right: guard}
					entry = nil
				}
				arms = []ir.FlowAction{&ir.FlowBranch{Condition: test, Yes: append(entry, b.statements(arm.Body)...), No: arms}}
			}
			out = append(out, arms...)
			out = append(out, b.barrier(s.Span))
		case "opaque":
			a := b.barrier(s.Span)
			a.MayJump = mayJump(s.Body)
			out = append(out, a)
		case "assignment":
			out = b.expression(out, &s.Value)
			// A bare annotation creates a binding but does not write a value.
			if s.Value.End != 0 {
				out = b.target(out, &s.Target, ir.StoreName)
			}
		case "augmented_assignment":
			out = b.expression(out, &s.Target)
			out = b.expression(out, &s.Value)
			if s.Target.Kind == "identifier" {
				out = b.target(out, &s.Target, ir.StoreName)
			}
		case "delete_statement":
			out = b.target(out, &s.Target, ir.DeleteName)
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

// +spec=Unpacking and chained stores overwrite every target. Attribute
// and index operands are evaluated without replacing their base name.
func (b *flowReader) target(out []ir.FlowAction, e *Expression, kind ir.AccessKind) []ir.FlowAction {
	switch e.Kind {
	case "identifier":
		return append(out, access(e.Text, e.Span, kind))
	case "tuple", "list", "list_splat", "targets":
		for i := range e.Children {
			out = b.target(out, &e.Children[i], kind)
		}
		return out
	default:
		return b.expression(out, e)
	}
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
			// +link=component://docs/compiler/analysis.md#异常控制流
			if alias := clause.Target; alias.Kind == "identifier" {
				entry := []ir.FlowAction{access(alias.Text, alias.Span, ir.StoreName)}
				// An except* alias names a subgroup, not an instance of the filter.
				if !region.MatchSubgroups {
					if proof := instanceProof(alias.Text, clause.Value); proof != nil {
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
	case "boolean_operator":
		if len(e.Children) > 1 {
			return append(out, &ir.FlowBranch{Condition: b.condition(e)})
		}
	case "conditional_expression":
		// Python writes the true arm before the condition.
		if len(e.Children) != 3 {
			return append(out, b.barrier(e.Span))
		}
		return append(out, &ir.FlowBranch{Condition: b.condition(&e.Children[1]), Yes: b.expression(nil, &e.Children[0]), No: b.expression(nil, &e.Children[2])})
	case "identifier":
		return append(out, access(e.Text, e.Span, ir.LoadName))
	case "lambda":
		// Only the defaults run while creating the lambda.
		for _, p := range e.Children[0].Children {
			if p.Kind == "default_parameter" {
				out = b.expression(out, &p.Children[1])
			}
		}
		return out
	case "named_expression":
		out = b.expression(out, &e.Children[1])
		return b.target(out, &e.Children[0], ir.StoreName)
	case "comprehension", "generator":
		out = b.expression(out, &e.Children[0].Children[1])
		if e.Kind == "generator" {
			return out
		}
		// The iteration count is unknown. Invalidate outer writes without
		// exposing the iteration targets in the surrounding flow.
		return append(out, b.barrierIn(e.Span, namedScope(b.lexical.Scopes, b.lexical.ScopeAt(e.Span))))
	case "unknown":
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
		l.Body = b.target(l.Body, &s.Target, ir.StoreName)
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
