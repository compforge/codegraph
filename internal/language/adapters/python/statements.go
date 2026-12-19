package python

import (
	"strings"

	gts "github.com/odvcencio/gotreesitter"
	canopy "m31labs.dev/canopy/pkg/facts"

	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
)

func pythonProgram(f *Facts, tree *gts.Tree, facts canopy.FactSet) []Statement {
	lang := tree.Language()
	arguments := syntax.ArgumentsByCall(facts.CallArguments)
	imports := map[int][]Import{}
	for _, imp := range f.Imports {
		imports[imp.Start] = append(imports[imp.Start], imp)
	}
	remaining := 10000
	exhausted := false
	take := func() bool {
		remaining--
		if remaining < 0 {
			exhausted = true
			return false
		}
		return true
	}
	var expr func(*gts.Node, int) Expression
	expr = func(n *gts.Node, depth int) Expression {
		if n == nil {
			return Expression{}
		}
		if depth > 64 || !take() {
			exhausted = true
			return Expression{Kind: "unknown"}
		}
		e := Expression{Kind: n.Type(lang), Span: syntax.NodeSpan(n)}
		switch e.Kind {
		case "identifier", "integer", "true", "false", "none":
			e.Text = n.Text(f.Source)
		case "string":
			raw := n.Text(f.Source)
			if len(raw) >= 2 && (raw[0] == '\'' || raw[0] == '"') && raw[len(raw)-1] == raw[0] && !strings.ContainsAny(raw[1:len(raw)-1], "\\\n\r") && !strings.Contains(raw[1:len(raw)-1], string(raw[0])) {
				e.Text = raw[1 : len(raw)-1]
			} else {
				e.Kind = "unknown"
				// Literal text and escapes cannot change import context. Only
				// interpolation contains executable expressions worth traversing.
				for i := 0; i < n.NamedChildCount(); i++ {
					child := n.NamedChild(i)
					if child.Type(lang) == "interpolation" {
						e.Children = append(e.Children, expr(child, depth+1))
					}
				}
			}
		case "attribute":
			if attr := n.ChildByFieldName("attribute", lang); attr != nil {
				e.Text = attr.Text(f.Source)
				// Canopy MemberReferences currently covers ECMAScript. Use the
				// existing Python attribute operand until it supplies Python spans.
				if obj := n.ChildByFieldName("object", lang); obj != nil && obj.Type(lang) == "identifier" {
					f.MemberReceivers[syntax.NodeSpan(attr)] = syntax.NodeSpan(obj)
				}
			}
			e.Children = []Expression{expr(n.ChildByFieldName("object", lang), depth+1)}
		case "binary_operator":
			if op := n.ChildByFieldName("operator", lang); op != nil {
				e.Text = op.Text(f.Source)
			}
			e.Children = []Expression{expr(n.ChildByFieldName("left", lang), depth+1), expr(n.ChildByFieldName("right", lang), depth+1)}
		case "call":
			e.Children = []Expression{expr(n.ChildByFieldName("function", lang), depth+1)}
			for _, arg := range arguments[syntax.NodeSpan(n)] {
				e.Children = append(e.Children, expr(syntax.NodeAtExactRange(n, arg.StartByte, arg.EndByte), depth+1))
			}
		default:
			for i := 0; i < n.NamedChildCount(); i++ {
				e.Children = append(e.Children, expr(n.NamedChild(i), depth+1))
			}
		}
		return e
	}
	var statements func(*gts.Node, int) []Statement
	statements = func(n *gts.Node, depth int) []Statement {
		if n == nil || n.Type(lang) == "comment" {
			return nil
		}
		if depth > 64 || !take() {
			exhausted = true
			return nil
		}
		kind := n.Type(lang)
		s := Statement{Span: syntax.NodeSpan(n), Kind: kind, Line: int(n.StartPoint().Row) + 1}
		switch kind {
		case "module", "block", "expression_statement", "else_clause", "finally_clause":
			var out []Statement
			for i := 0; i < n.NamedChildCount(); i++ {
				out = append(out, statements(n.NamedChild(i), depth+1)...)
			}
			return out
		case "import_statement", "import_from_statement", "future_import_statement":
			s.Imports = imports[int(n.StartByte())]
		case "assignment", "augmented_assignment":
			s.Target = expr(n.ChildByFieldName("left", lang), 0)
			s.Value = expr(n.ChildByFieldName("right", lang), 0)
			if kind == "assignment" && s.Target.Kind == "identifier" && s.Value.Kind == "identifier" {
				valueFlow(f).RecordWrite(s.Target.Span, s.Value.Span, ir.ValueExpr{Op: ir.ValueName, Name: s.Value.Text})
			}
		case "if_statement", "elif_clause":
			s.Kind = "if"
			s.Value = expr(n.ChildByFieldName("condition", lang), 0)
			s.Body = statements(n.ChildByFieldName("consequence", lang), depth+1)
			// The grammar repeats the alternative field. Each elif test runs
			// only along the preceding false edge.
			tail := &s.Else
			for i := 0; i < n.NamedChildCount(); i++ {
				child := n.NamedChild(i)
				switch child.Type(lang) {
				case "elif_clause":
					arm := statements(child, depth+1)
					if len(arm) == 1 {
						*tail = arm
						tail = &arm[0].Else
					}
				case "else_clause":
					*tail = statements(child, depth+1)
				}
			}
		case "while_statement":
			s.Value = expr(n.ChildByFieldName("condition", lang), 0)
			s.Body = statements(n.ChildByFieldName("body", lang), depth+1)
			s.Else = statements(n.ChildByFieldName("alternative", lang), depth+1)
		case "for_statement":
			s.Target = expr(n.ChildByFieldName("left", lang), 0)
			s.Value = expr(n.ChildByFieldName("right", lang), 0)
			s.Body = statements(n.ChildByFieldName("body", lang), depth+1)
			s.Else = statements(n.ChildByFieldName("alternative", lang), depth+1)
		case "function_definition", "class_definition":
			if name := n.ChildByFieldName("name", lang); name != nil {
				s.Name = name.Text(f.Source)
				s.NameSpan = syntax.NodeSpan(name)
			}
			params := n.ChildByFieldName("parameters", lang)
			if params != nil {
				s.Target = Expression{Kind: "parameters"}
				if parameters, ok := syntax.SignatureParameters(facts.Signatures, params, lang); ok {
					for _, p := range parameters {
						// Preserve splat target structure for context evaluation.
						binding := syntax.NodeAtExactRange(params, p.NameStartByte, p.NameEndByte)
						s.Target.Children = append(s.Target.Children, expr(binding, 0))
					}
				}
				for i := 0; i < params.NamedChildCount(); i++ {
					param := params.NamedChild(i)
					// Parameter targets bind names, not annotation/default references.
					// Defaults are captured once below; other expressions (including
					// lambda defaults) keep their complete expression structure.
					if value := param.ChildByFieldName("value", lang); value != nil {
						s.Prelude = append(s.Prelude, expr(value, 0))
					}
				}
			}
			if bases := n.ChildByFieldName("superclasses", lang); bases != nil {
				s.Prelude = append(s.Prelude, expr(bases, 0))
			}
			s.Body = statements(n.ChildByFieldName("body", lang), depth+1)
		case "decorated_definition":
			var out []Statement
			for i := 0; i < n.NamedChildCount(); i++ {
				child := n.NamedChild(i)
				if child.Type(lang) == "decorator" {
					out = append(out, Statement{Kind: "expression", Line: int(child.StartPoint().Row) + 1, Value: expr(child, 0)})
				}
			}
			return append(out, statements(n.ChildByFieldName("definition", lang), depth+1)...)
		case "try_statement":
			for i := 0; i < n.NamedChildCount(); i++ {
				child := n.NamedChild(i)
				clause := Statement{Kind: child.Type(lang), Span: syntax.NodeSpan(child), Line: int(child.StartPoint().Row) + 1}
				switch clause.Kind {
				case "block", "else_clause", "finally_clause":
					clause.Body = statements(child, depth+1)
				case "except_clause":
					for j := 0; j < child.ChildCount(); j++ {
						part := child.Child(j)
						switch part.Type(lang) {
						case "*":
							clause.Kind = "except_group_clause"
						case "block":
							clause.Body = statements(part, depth+1)
						}
					}
					value := child.ChildByFieldName("value", lang)
					if value != nil && value.Type(lang) == "as_pattern" {
						if alias := value.ChildByFieldName("alias", lang); alias != nil {
							clause.Target = expr(alias.NamedChild(0), 0)
						}
						value = value.NamedChild(0)
					}
					clause.Value = expr(value, 0)
				default:
					continue
				}
				s.Body = append(s.Body, clause)
			}
		case "with_statement", "match_statement", "case_clause":
			s.Kind = "opaque"
			for i := 0; i < n.NamedChildCount(); i++ {
				s.Body = append(s.Body, statements(n.NamedChild(i), depth+1)...)
			}
		case "delete_statement":
			s.Target = expr(n, 0)
			if len(s.Target.Children) == 1 {
				s.Target = s.Target.Children[0]
			}
		default:
			s.Value = expr(n, 0)
		}
		return []Statement{s}
	}
	result := statements(tree.RootNode(), 0)
	if exhausted {
		f.Issues = append(f.Issues, Issue{Code: "context_limit", Message: "Python context extraction limit reached", Subject: "context", Span: Span{End: len(f.Source)}})
	}
	return result
}
