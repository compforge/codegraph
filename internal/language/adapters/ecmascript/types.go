package ecmascript

import (
	"slices"

	gts "github.com/odvcencio/gotreesitter"
	canopy "m31labs.dev/canopy/pkg/facts"

	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
)

// The index belongs to one extraction. Only detached value expressions reach binding.
type typeReader struct {
	f           *Facts
	lang        *gts.Language
	root        *gts.Node
	expressions map[Span]*canopy.TypeExpressionFact
}

func (r *typeReader) recordBound(p ir.TypeParameter, bound ir.ValueExpr) {
	flow := r.f.Values
	if flow.TypeBounds == nil {
		flow.TypeBounds = map[ir.ExpressionKey]ir.ValueExpr{}
	}
	flow.TypeBounds[p.BoundKey()] = bound
}

func (r *typeReader) node(op canopy.TypeOperand) *gts.Node {
	return syntax.NodeAtExactRange(r.root, op.StartByte, op.EndByte)
}

// Follow only direct union branches and parentheses. An unsupported leaf is
// still an alternative, even when other branches have known literal values.
func (r *typeReader) alternatives(operands ...canopy.TypeOperand) []canopy.TypeOperand {
	stack := slices.Clone(operands)
	slices.Reverse(stack)
	var leaves []canopy.TypeOperand
	for len(stack) != 0 {
		last := len(stack) - 1
		next := stack[last]
		stack = stack[:last]
		if next.NodeType != "union_type" && next.NodeType != "parenthesized_type" {
			leaves = append(leaves, next)
			continue
		}
		fact := r.expressions[Span{Start: int(next.StartByte), End: int(next.EndByte)}]
		if fact == nil || fact.Incomplete {
			return nil
		}
		for i := len(fact.Operands) - 1; i >= 0; i-- {
			stack = append(stack, fact.Operands[i])
		}
	}
	return leaves
}

// Canopy exposes union operands directly. Until it also emits intersection
// facts, detach their named operands from the same syntax tree.
func (r *typeReader) intersection(n *gts.Node) []ir.ValueExpr {
	if n.HasError() {
		return nil
	}
	var parts []ir.ValueExpr
	stack := []*gts.Node{n}
	for len(stack) > 0 {
		current := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		switch current.Type(r.lang) {
		case "intersection_type":
			for i := current.NamedChildCount() - 1; i >= 0; i-- {
				stack = append(stack, current.NamedChild(i))
			}
		case "comment":
		default:
			parts = append(parts, r.valueType(current))
		}
	}
	return parts
}

// +spec=Unknown keys can change both inclusion and exclusion. Only a complete literal set provides a member restriction.
// +link=component://docs/languages.md
func (r *typeReader) memberKeys(op canopy.TypeOperand) []string {
	var names []string
	for _, leaf := range r.alternatives(op) {
		if leaf.StringValue == nil {
			return nil
		}
		names = append(names, *leaf.StringValue)
	}
	return names
}

func (r *typeReader) valueType(n *gts.Node) ir.ValueExpr {
	var v ir.ValueExpr
	f, lang := r.f, r.lang
	for n != nil {
		fact := r.expressions[syntax.NodeSpan(n)]
		if fact != nil && fact.Incomplete {
			return ir.ValueExpr{}
		}
		switch n.Type(lang) {
		case "union_type":
			if fact == nil {
				return ir.ValueExpr{}
			}
			var parts []*gts.Node
			for _, op := range r.alternatives(fact.Operands...) {
				if op.NodeType == "literal_type" {
					switch string(f.Source[op.StartByte:op.EndByte]) {
					case "null", "undefined":
						v.Nullable = true
						continue
					}
				}
				parts = append(parts, r.node(op))
			}
			switch len(parts) {
			case 0:
				return ir.ValueExpr{}
			case 1:
				n = parts[0]
				continue
			}
			v.Op, v.Input = ir.CompoundType, syntax.NodeSpan(n)
			v.Compound = &ir.Composition[ir.ValueExpr]{Kind: ir.Union}
			for _, part := range parts {
				v.Compound.Parts = append(v.Compound.Parts, r.valueType(part))
			}
			return v
		case "intersection_type":
			v.Op, v.Input = ir.CompoundType, syntax.NodeSpan(n)
			v.Compound = &ir.Composition[ir.ValueExpr]{Kind: ir.Intersection, Parts: r.intersection(n)}
			return v
		case "parenthesized_type", "type_annotation":
			if fact == nil || len(fact.Operands) != 1 {
				return ir.ValueExpr{}
			}
			n = r.node(fact.Operands[0])
			continue
		case "readonly_type":
		case "array_type":
			if len(v.Filters) != 0 {
				return ir.ValueExpr{}
			}
			v.Layers = append(v.Layers, ir.ArrayLayer)
		case "generic_type":
			n = r.generic(fact, &v)
			if v.Op == ir.InstanceType {
				return v
			}
			continue
		case "type_query":
			// Keep the value operand of typeof separate from ordinary type names.
			if n.HasError() || n.NamedChildCount() != 1 {
				return ir.ValueExpr{}
			}
			name := n.NamedChild(0)
			v.Input = syntax.NodeSpan(name)
			if name.Type(lang) == "member_expression" {
				base := name.ChildByFieldName("object", lang)
				name = name.ChildByFieldName("property", lang)
				if base == nil || base.Type(lang) != "identifier" || name == nil || name.Type(lang) != "property_identifier" {
					return ir.ValueExpr{}
				}
				v.Qualifier = base.Text(f.Source)
			} else if name.Type(lang) != "identifier" {
				return ir.ValueExpr{}
			}
			v.Op, v.Name = ir.TypeQuery, name.Text(f.Source)
			return v
		case "function_type":
			v.Op, v.Input = ir.FunctionType, syntax.NodeSpan(n)
			return v
		case "object_type":
			v.Op, v.Input = ir.ObjectType, syntax.NodeSpan(n)
			return v
		case "predefined_type":
			if n.Text(f.Source) != "number" {
				return ir.ValueExpr{}
			}
			v.Op = ir.NumberType
			return v
		case "type_identifier":
			v.Op, v.Name, v.Input = ir.NamedType, n.Text(f.Source), syntax.NodeSpan(n)
			return v
		case "nested_type_identifier":
			module, name := n.ChildByFieldName("module", lang), n.ChildByFieldName("name", lang)
			if module != nil && module.Type(lang) == "identifier" && name != nil {
				v.Op, v.Name, v.Qualifier, v.Input = ir.NamedType, name.Text(f.Source), module.Text(f.Source), syntax.NodeSpan(n)
			}
			return v
		default:
			return ir.ValueExpr{}
		}
		if n.NamedChildCount() != 1 {
			break
		}
		n = n.NamedChild(0)
	}
	return ir.ValueExpr{}
}

// A lexical declaration named Pick or Omit still has its own members.
// Only the unshadowed utility types constrain the underlying member set.
func (r *typeReader) generic(fact *canopy.TypeExpressionFact, v *ir.ValueExpr) *gts.Node {
	if fact == nil {
		return nil
	}
	at := Span{Start: int(fact.NameStartByte), End: int(fact.NameEndByte)}
	text := string(r.f.Source[at.Start:at.End])
	args := fact.Operands
	shadowed := func() bool {
		l := r.f.Lexical
		return l.TypeParameterAt(text, at) || len(l.LookupIn(text, at, ir.TypeSpace)) != 0
	}
	switch text {
	case "InstanceType":
		if shadowed() {
			break
		}
		if len(args) != 1 {
			return nil
		}
		query := r.node(args[0])
		if query == nil || query.Type(r.lang) != "type_query" || query.NamedChildCount() != 1 {
			return nil
		}
		name := query.NamedChild(0)
		if name.Type(r.lang) != "identifier" {
			return nil
		}
		v.Op, v.Input = ir.InstanceType, syntax.NodeSpan(name)
		r.f.Values.Values[v.Input] = ir.ValueExpr{Op: ir.ValueName, Name: name.Text(r.f.Source)}
		return nil
	case "Pick", "Omit":
		if shadowed() {
			break
		}
		if len(args) != 2 {
			return nil
		}
		names := r.memberKeys(args[1])
		if len(names) == 0 {
			return nil
		}
		v.Filters = append(v.Filters, ir.MemberFilter{Include: text == "Pick", Names: names})
		return r.node(args[0])
	case "Array", "ReadonlyArray", "Promise", "PromiseLike":
		if len(args) != 1 || len(v.Filters) != 0 || shadowed() {
			return nil
		}
		layer := ir.ArrayLayer
		if text == "Promise" || text == "PromiseLike" {
			layer = ir.PromiseLayer
		}
		v.Layers = append(v.Layers, layer)
		return r.node(args[0])
	}

	v.Application = Span{Start: int(fact.StartByte), End: int(fact.EndByte)}
	return syntax.NodeAtExactRange(r.root, fact.NameStartByte, fact.NameEndByte)
}
