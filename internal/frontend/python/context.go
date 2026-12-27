package python

import "slices"

// +spec=Bound the exported statement context independently of declarations,
// imports and structured flow. A truncated assignment must not change exports.
// +link=component://docs/frontend/python.md#单文件语句事实
func limitContext(f *Facts) {
	budget := contextBudget{remaining: 10000}
	f.Statements = budget.statements(f.Statements, 0)
	if budget.exhausted {
		f.Issues = append(f.Issues, Issue{Code: "context_limit", Message: "Python context extraction limit reached", Subject: "context", Span: Span{End: len(f.Source)}})
	}
}

type contextBudget struct {
	remaining int
	exhausted bool
}

func (b *contextBudget) take(depth int) bool {
	if depth > 64 || b.remaining == 0 {
		b.exhausted = true
		return false
	}
	b.remaining--
	return true
}

func (b *contextBudget) statements(body []Statement, depth int) []Statement {
	for i := range body {
		if !b.take(depth) {
			return slices.Delete(body, i, len(body))
		}
		s := &body[i]
		b.expression(&s.Target, 0)
		b.expression(&s.Value, 0)
		s.Prelude = b.expressions(s.Prelude, 0)
		s.Body = b.statements(s.Body, depth+1)
		s.Else = b.statements(s.Else, depth+1)
	}
	return body
}

func (b *contextBudget) expressions(list []Expression, depth int) []Expression {
	for i := range list {
		if b.remaining == 0 {
			b.exhausted = true
			return slices.Delete(list, i, len(list))
		}
		b.expression(&list[i], depth)
	}
	return list
}

func (b *contextBudget) expression(e *Expression, depth int) {
	if e.Kind == "" && e.End == 0 && len(e.Children) == 0 {
		return
	}
	if !b.take(depth) {
		*e = Expression{Kind: "unknown", Span: e.Span}
		return
	}
	e.Children = b.expressions(e.Children, depth+1)
}
