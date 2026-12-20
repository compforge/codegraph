package syntax

import (
	"slices"

	"github.com/compforge/codegraph/internal/ir"
	gts "github.com/odvcencio/gotreesitter"
	canopy "m31labs.dev/canopy/pkg/facts"
)

func moduleTypeName(n *gts.Node, lang *gts.Language, source []byte, constructors map[Span]canopy.CallRef) (string, string) {
	if n == nil {
		return "", ""
	}
	switch n.Type(lang) {
	case "identifier", "type_identifier":
		return n.Text(source), ""
	case "type_annotation", "parenthesized_expression":
		if n.NamedChildCount() > 0 {
			return moduleTypeName(n.NamedChild(0), lang, source, constructors)
		}
	case "new_expression":
		ref := constructors[NodeSpan(n)]
		return ref.Name, ref.Receiver
	case "call", "call_expression":
		return moduleTypeName(n.ChildByFieldName("function", lang), lang, source, constructors)
	case "generic_type":
		return moduleTypeName(n.ChildByFieldName("name", lang), lang, source, constructors)
	case "attribute", "member_expression":
		for _, field := range []string{"attribute", "property"} {
			if member := n.ChildByFieldName(field, lang); member != nil {
				if recv := n.ChildByFieldName("object", lang); recv != nil && recv.Type(lang) == "identifier" {
					return member.Text(source), recv.Text(source)
				}
			}
		}
	}
	return "", ""
}

func (x ModuleExtractor) moduleReceiverHints(f *Facts, tree *gts.Tree, use Span, receiver string) []CallTarget {
	owner := ReferenceOwner(f, use)
	if owner >= 0 && f.Declarations[owner].Parent >= 0 {
		class := f.Declarations[f.Declarations[owner].Parent]
		if class.Kind == "class" {
			self := x.Dialect.Self(f, tree, owner, receiver, x.signatures)
			if self {
				return []CallTarget{{ReceiverType: class.Name, Kind: "method", Basis: "lexical_receiver"}}
			}
		}
	}
	var hints []CallTarget
	bindings := x.lexical.Lookup(receiver, use)
	for _, binding := range bindings {
		for _, hint := range binding.Hints {
			// A parameter's annotation describes the incoming value. Rebinding the
			// name needs flow evidence to retain a specific receiver class.
			if len(bindings) > 1 && hint.Annotation.End > hint.Annotation.Start {
				return nil
			}
			hints = append(hints, hint)
		}
	}
	return hints
}

// +tmp=Until gotreesitter groups await f<T>() as await(call), recover
// the same call and operand spans from call(await(f), type_arguments).
// Parenthesized (await f)<T>() has a different callee and must stay intact.
// +link=component://docs/languages.md#javascript--typescript--tsx
func CallExpression(n *gts.Node, lang *gts.Language) (*gts.Node, Span) {
	fn, at := n.ChildByFieldName("function", lang), NodeSpan(n)
	if fn != nil && fn.Type(lang) == "await_expression" && n.ChildByFieldName("type_arguments", lang) != nil {
		operand := fn.NamedChild(fn.NamedChildCount() - 1)
		if operand != nil && (operand.Type(lang) == "identifier" || operand.Type(lang) == "member_expression") {
			at.Start = int(operand.StartByte())
			return operand, at
		}
	}
	return fn, at
}

func callTypeArguments(n *gts.Node, lang *gts.Language) []Span {
	if n == nil {
		return nil
	}
	args := n.ChildByFieldName("type_arguments", lang)
	if args == nil {
		return nil
	}
	var sites []Span
	for i := 0; i < args.NamedChildCount(); i++ {
		arg := args.NamedChild(i)
		if arg.Type(lang) != "comment" {
			sites = append(sites, NodeSpan(arg))
		}
	}
	return sites
}

func (x ModuleExtractor) extractModuleCalls(f *Facts, tree *gts.Tree, facts canopy.FactSet) {
	lang := tree.Language()
	closures := x.Dialect.UnownedBodies()
	for _, ref := range facts.Calls {
		span := Span{Start: int(ref.StartByte), End: int(ref.EndByte)}
		f.Calls = append(f.Calls, Call{Name: ref.Name, NameSpan: Span{Start: int(ref.NameStartByte), End: int(ref.NameEndByte)}, Receiver: ref.Receiver, Span: span, Blocked: true})
		call := &f.Calls[len(f.Calls)-1]
		inClosure := slices.ContainsFunc(closures, func(c Span) bool { return c.Start <= span.Start && c.End >= span.End })
		node := NodeAtExactRange(tree.RootNode(), ref.StartByte, ref.EndByte)
		call.TypeArguments = callTypeArguments(node, lang)
		if ref.Kind == "constructor" {
			// A dynamic constructor still contributes a site, without a target.
			if !inClosure && ref.Name != "" {
				call.Targets = append(call.Targets, CallTarget{Name: ref.Name, Module: ref.Receiver, Kind: "constructor", Basis: "constructor_syntax"})
			}
			continue
		}
		if node == nil {
			continue
		}
		fn, span := CallExpression(node, lang)
		if span != call.Span {
			call.Span = span
			call.Receiver = ""
		}
		var object *gts.Node
		if recv, ok := f.MemberReceivers[call.NameSpan]; ok {
			call.Receiver = string(f.Source[recv.Start:recv.End])
			object = NodeAtExactRange(node, uint32(recv.Start), uint32(recv.End))
		}
		// +tmp=Canopy can name the last identifier in (flag ? a : b)().
		// Use the syntax operand until CallRef supplies a computed callee span.
		// +link=component://docs/analysis.md#方法值与调用签名
		if fn != nil && fn.Type(lang) == "parenthesized_expression" && (f.Language == "typescript" || f.Language == "tsx") {
			call.CalleeExpression = NodeSpan(fn)
			call.Blocked = inClosure
			continue
		}
		if inClosure {
			continue
		}
		if fn != nil && fn.Type(lang) == "identifier" {
			// The visible binding may itself hold a callable. The names pass
			// decides which declaration it denotes, including under shadowing.
			call.Blocked = false
		}
		if x.hasVisibleImport(f, call.Name, call.Receiver, span, ir.ValueSpace) {
			call.Imported, call.Blocked = true, false
		}
		if call.Receiver != "" && !call.Imported {
			hints := x.moduleReceiverHints(f, tree, span, call.Receiver)
			if len(hints) == 0 {
				// A selector chain needs evidence about its final receiver.
				basis := "method_name"
				if object != nil && object.Type(lang) != "identifier" {
					basis = "receiver_binding"
				}
				hints = []CallTarget{{Kind: "method", Basis: basis}}
			}
			for _, hint := range hints {
				hint.Name = call.Name
				call.Targets = append(call.Targets, hint)
			}
		}
		if call.Receiver == "" && !call.Blocked {
			// Python class calls share ordinary call syntax. Only the visible
			// binding can supply a local class or an imported constructor.
			visible := x.lexical.Lookup(call.Name, span)
			localClass := len(visible) == 1 && visible[0].Target >= 0 && f.Declarations[visible[0].Target].Kind == "class"
			if call.Imported || localClass {
				call.Targets = append(call.Targets, CallTarget{Name: call.Name, Kind: "constructor", Basis: "class_call"})
			}
		}
	}
}
