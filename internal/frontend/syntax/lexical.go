package syntax

import (
	"github.com/compforge/codegraph/internal/ir"
	gts "github.com/odvcencio/gotreesitter"
	canopy "m31labs.dev/canopy/pkg/facts"
)

func NodeSpan(n *gts.Node) Span {
	if n == nil {
		return Span{}
	}
	return Span{Start: int(n.StartByte()), End: int(n.EndByte())}
}

func ByteSpan(r gts.Range) Span {
	return Span{Start: int(r.StartByte), End: int(r.EndByte)}
}

// InitializerSite keeps the expression span used by constructor facts and type flow.
func InitializerSite(value *gts.Node, lang *gts.Language) Span {
	for value != nil && value.Type(lang) == "parenthesized_expression" && value.NamedChildCount() == 1 {
		value = value.NamedChild(0)
	}
	return NodeSpan(value)
}

// AddLexicalBinding records only identifier leaves selected by the adapter.
func AddLexicalBinding(l *ir.ScopeFacts, f *Facts, tree *gts.Tree, scope int, name, owner *gts.Node, kind string, constructors map[Span]canopy.CallRef) {
	if name == nil {
		return
	}
	span, at := NodeSpan(owner), NodeSpan(name)
	b := ir.Binding{Name: name.Text(f.Source), Kind: kind, Scope: scope, Target: -1, Span: span, NameSite: at}
	for i, d := range f.Declarations {
		if d.Name == b.Name && (d.Span == span || d.Start == at.Start) {
			b.Target = i
			break
		}
	}
	lang := tree.Language()
	for _, field := range []string{"type", "value", "right"} {
		value := owner.ChildByFieldName(field, lang)
		if value == nil {
			continue
		}
		// Resolve constructor hints at the initializer. Retrying just the
		// name at a later method call would bypass lexical shadowing.
		if (f.Language == "typescript" || f.Language == "tsx") && field == "value" {
			// A mutable initializer is evidence only where its write reaches
			// the receiver. A lexical hint would survive unknown overwrites.
			if parent := owner.Parent(); parent != nil && parent.Type(lang) == "lexical_declaration" {
				if k := parent.ChildByFieldName("kind", lang); k != nil && k.Text(f.Source) == "let" {
					continue
				}
			}
			site := InitializerSite(value, lang)
			if ref, ok := constructors[site]; ok {
				// A destructured name does not denote the whole constructed object.
				hint := CallTarget{Kind: "method", Basis: "receiver_binding"}
				if owner.ChildByFieldName("type", lang) == nil && NodeSpan(owner.ChildByFieldName("name", lang)) == at {
					hint.ReceiverType, hint.Annotation = ref.Name, site
				}
				b.Hints = append(b.Hints, hint)
				continue
			}
		}
		name, module := moduleTypeName(value, lang, f.Source, constructors)
		if name != "" {
			b.Hints = append(b.Hints, CallTarget{NameSpan: NodeSpan(value), ReceiverType: name, Module: module, Kind: "method", Basis: "receiver_binding"})
		}
	}
	l.Add(b)
}

// CollectLexicalImports installs projected aliases and inline uses before scope analysis.
func CollectLexicalImports(l *ir.ScopeFacts, f *Facts) {
	for i, imp := range f.Imports {
		for j, b := range imp.Bindings {
			if b.ReExport {
				continue
			}
			if b.Local != "" {
				l.Add(ir.Binding{Name: b.Local, NameSite: b.NameSpan, Kind: "import", Item: ir.ImportSite{Import: i, Binding: j}, Scope: l.ScopeAt(b.Span), Target: -1, Span: b.Span})
			} else if b.Name != "" {
				l.AddInlineImport(b.NameSpan, i, j)
			}
		}
	}
}
