package syntax

import (
	"github.com/compforge/codegraph/internal/analysis"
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

// AddLexicalBinding records only identifier leaves selected by the adapter.
func AddLexicalBinding(l *analysis.SymbolTable, f *Facts, tree *gts.Tree, scope int, name, owner *gts.Node, kind string, constructors map[Span]canopy.CallRef) {
	if name == nil {
		return
	}
	span, at := NodeSpan(owner), NodeSpan(name)
	b := analysis.Binding{Name: name.Text(f.Source), Kind: kind, Scope: scope, Target: -1, Span: span, NameSite: at}
	for i, d := range f.Declarations {
		if d.Name == b.Name && (d.Span == span || d.Start == at.Start) {
			b.Target = i
			break
		}
	}
	for _, field := range []string{"type", "value", "right"} {
		value := owner.ChildByFieldName(field, tree.Language())
		if value == nil {
			continue
		}
		name, module := moduleTypeName(value, tree.Language(), f.Source, constructors)
		if name != "" {
			b.Hints = append(b.Hints, CallTarget{ReceiverType: name, Module: module, Kind: "method", Basis: "receiver_binding"})
		}
	}
	l.Add(b)
}
func AddLexicalImports(l *analysis.SymbolTable, f *Facts) {
	for i, imp := range f.Imports {
		for j, b := range imp.Bindings {
			if b.ReExport {
				continue
			}
			if b.Local != "" {
				l.Add(analysis.Binding{Name: b.Local, Kind: "import", Scope: l.ScopeAt(b.Span), Target: -1, Span: b.Span})
			} else if b.Name != "" {
				l.AddInlineImport(b.NameSpan, i, j)
			}
		}
	}
}
