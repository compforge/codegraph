package syntax

import (
	"sort"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
	gts "github.com/odvcencio/gotreesitter"
)

func (x ModuleExtractor) extractModuleReferences(f *Facts, tree *gts.Tree) {
	lang := tree.Language()
	var visit func(*gts.Node, *gts.Node, pkg.RelationKind, bool)
	visit = func(n, parent *gts.Node, role pkg.RelationKind, query bool) {
		typ := n.Type(lang)
		if typ == "comment" || typ == "string" || typ == "import_statement" || typ == "import_from_statement" {
			return
		}
		if _, expressions, handled := x.Dialect.Parameters(n, lang, x.signatures); handled {
			for _, expr := range expressions {
				visit(expr.Node, expr.Parameter, moduleUseRole(expr.Node, expr.Parameter, lang, role), false)
			}
			return
		}

		// A shorthand binding both introduces a local and reads the property at the same token.
		shorthand := typ == "shorthand_property_identifier_pattern" && parent != nil && parent.Type(lang) == "object_pattern"
		if shorthand || typ == "identifier" || typ == "property_identifier" || typ == "type_identifier" || typ == "shorthand_property_identifier" {
			binding := !shorthand && x.lexical.IsSyntax(NodeSpan(n))
			receiver := ""
			member := shorthand
			qualifier := false
			if parent != nil {
				pt := parent.Type(lang)
				// A literal key defines a property. Computed keys and shorthand
				// values still contribute uses, as do Python dictionary expressions.
				if pt == "pair" && typ == "property_identifier" {
					if key := parent.ChildByFieldName("key", lang); key != nil && NodeSpan(key) == NodeSpan(n) {
						return
					}
				}
				if pt == "pair_pattern" {
					if key := parent.ChildByFieldName("key", lang); key != nil && NodeSpan(key) == NodeSpan(n) {
						member = true
					}
				}
				for _, field := range []string{"name", "left", "parameter", "pattern", "alias"} {
					if child := parent.ChildByFieldName(field, lang); child != nil && child.StartByte() <= n.StartByte() && child.EndByte() >= n.EndByte() {
						switch pt {
						case "function_definition", "function_declaration", "class_definition", "class_declaration", "type_alias_declaration", "interface_declaration", "method_definition", "variable_declarator", "assignment", "assignment_expression", "augmented_assignment", "augmented_assignment_expression", "pair", "enum_assignment", "enum_declaration", "method_signature", "property_signature", "field_definition", "public_field_definition", "internal_module", "export_specifier", "typed_parameter", "default_parameter", "required_parameter", "optional_parameter", "arrow_function":
							binding = true
						}
					}
				}
				switch pt {
				case "parameters", "formal_parameters", "lambda_parameters", "enum_body":
					binding = true
				case "attribute":
					if child := parent.ChildByFieldName("attribute", lang); child != nil && NodeSpan(child) == NodeSpan(n) {
						if recv := parent.ChildByFieldName("object", lang); recv != nil {
							receiver = recv.Text(f.Source)
						}
					}
				case "nested_type_identifier", "nested_identifier":
					// Canopy records value receivers. Preserve the same source
					// ranges for each segment of a qualified type path.
					if pt == "nested_type_identifier" || role == pkg.UsesType {
						qualifier = typ != "type_identifier"
						if parent.NamedChildCount() >= 2 && parent.NamedChild(0).StartByte() != n.StartByte() {
							root := parent.NamedChild(0)
							member, receiver = true, root.Text(f.Source)
							f.MemberReceivers[NodeSpan(n)] = NodeSpan(root)
						}
					}
				case "member_expression":
					if recv, ok := f.MemberReceivers[NodeSpan(n)]; ok {
						receiver = string(f.Source[recv.Start:recv.End])
					}
				}
			}
			if (role == pkg.Writes || role == ir.ReadWriteUse) && !x.lexical.IsSyntax(NodeSpan(n)) {
				binding = false
			}
			if !binding {
				span := Span{Start: int(n.StartByte()), End: int(n.EndByte())}
				ref := Reference{Kind: role, Member: member, Name: n.Text(f.Source), Receiver: receiver, Span: span, Owner: ReferenceOwner(f, span)}
				ref.TypeQuery, ref.TypeQualifier = query, qualifier
				f.References = append(f.References, ref)
			}
		}
		for i := 0; i < n.NamedChildCount(); i++ {
			child := n.NamedChild(i)
			childQuery := typ == "type_query" || query && typ == "member_expression"
			visit(child, n, moduleUseRole(child, n, lang, role), childQuery)
		}
	}
	visit(tree.RootNode(), nil, ir.NameUse, false)
	sort.Slice(f.References, func(i, j int) bool { return f.References[i].Start < f.References[j].Start })
}

func moduleUseRole(n, parent *gts.Node, lang *gts.Language, inherited pkg.RelationKind) pkg.RelationKind {
	if parent == nil {
		return inherited
	}
	field := func(name string) bool {
		c := parent.ChildByFieldName(name, lang)
		return c != nil && NodeSpan(c) == NodeSpan(n)
	}
	typ := parent.Type(lang)
	switch typ {
	case "call", "call_expression", "new_expression":
		if field("function") || field("constructor") {
			return ir.CallTargetUse
		}
		return ir.NameUse
	case "attribute", "member_expression":
		if field("object") {
			return ir.NameUse
		}
	case "subscript", "subscript_expression":
		if inherited == pkg.UsesType {
			return inherited
		}
		return ir.NameUse
	case "assignment", "assignment_expression", "named_expression":
		if field("left") || field("name") {
			return pkg.Writes
		}
		return ir.NameUse
	case "augmented_assignment", "augmented_assignment_expression":
		if field("left") {
			return ir.ReadWriteUse
		}
		return ir.NameUse
	case "update_expression":
		return ir.ReadWriteUse
	case "nested_type_identifier":
		if n.Type(lang) == "nested_identifier" {
			return pkg.UsesType
		}
	case "type_predicate":
		// In "item is Item", only the right operand names a type.
		if field("name") {
			return ir.NameUse
		}
		return pkg.UsesType
	case "type_annotation", "generic_type", "type_arguments", "type_parameters", "union_type", "intersection_type", "extends_type_clause", "implements_clause":
		return pkg.UsesType
	}
	if field("type") || field("return_type") {
		return pkg.UsesType
	}
	if n.Type(lang) == "type_identifier" {
		return pkg.UsesType
	}
	return inherited
}
