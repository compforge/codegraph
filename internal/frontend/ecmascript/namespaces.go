package ecmascript

import (
	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/binder"
	"github.com/buke/typescript-go-internal/v7/pkg/core"

	"github.com/compforge/codegraph/internal/compiler/ir"
	"github.com/compforge/codegraph/internal/frontend/ecmascript/tsprogram"
)

// +spec=A namespace selector starts at its visible value symbol and follows
// explicit SDK exports. A script can use only globals in the admitted file.
// +link=component://docs/frontend/typescript.md#可见性与类型关系
func (m *moduleSyntax) bindNamespaceUses(f *Facts) {
	if len(m.namespaces) == 0 {
		return
	}
	binder.BindSourceFile(m.file)
	namespaces := make(map[*ast.Symbol]bool, len(m.namespaces))
	for _, decl := range m.namespaces {
		s := decl.Symbol()
		if s == nil {
			continue
		}
		code, message := "", ""
		switch {
		case !ast.IsIdentifier(decl.Name()) || decl.Flags&(ast.NodeFlagsAmbient|ast.NodeFlagsNestedNamespace) != 0 || decl.Body() == nil || !ast.IsModuleBlock(decl.Body()):
			code, message = "unsupported_declaration", "ambient and dotted namespaces have no static member binding"
		case len(s.Declarations()) != 1:
			code, message = "unsupported_namespace_merge", "merged namespace has multiple declarations"
		}
		namespaces[s] = code == "" && !tsprogram.HasBindingError(m.file, decl.Name())
		if code != "" {
			f.Issues = append(f.Issues, ir.Issue{Code: code, Subject: "declarations", Message: message, Span: m.span(decl.Name())})
		}
	}

	resolver := binder.NameResolver{CompilerOptions: &core.CompilerOptions{}, Globals: m.file.Locals}
	members := map[Span]int{}
	var visit ast.Visitor
	visit = func(n *ast.Node) bool {
		if !ast.IsIdentifier(n) {
			return n.ForEachChild(visit)
		}
		selector := namespaceSelector(n)
		if selector == nil {
			return false
		}
		s := resolver.Resolve(n, n.Text(), ast.SymbolFlagsValue|ast.SymbolFlagsExportValue|ast.SymbolFlagsAlias, nil, false, false)
		if s != nil && s.ExportSymbol() != nil {
			s = s.ExportSymbol()
		}
		for selector != nil {
			valid, namespace := namespaces[s]
			if !namespace {
				break
			}
			site := m.span(selector)
			target := -1
			if valid {
				s = s.Exports().Get(selector.Text())
				if s != nil && len(s.Declarations()) == 1 && s.ValueDeclaration() != nil && s.ValueDeclaration().Name() != nil && !tsprogram.HasBindingError(m.file, s.ValueDeclaration().Name()) {
					if i, ok := m.declarations[m.span(s.ValueDeclaration().Name())]; ok {
						target = i
					}
				}
			}
			members[site] = target
			f.RecordLocal(site, target)
			if target < 0 {
				break
			}
			selector = namespaceSelector(selector.Parent)
		}
		return false
	}
	m.file.ForEachChild(visit)
	for i := range f.Calls {
		c := &f.Calls[i]
		if target, ok := members[c.NameSpan]; ok && c.Receiver != "" && len(c.Targets) > 0 && c.Targets[0].Kind == "method" {
			if target < 0 || f.Declarations[target].Kind == "function" {
				c.Blocked = target < 0
				c.Targets = nil
			}
		}
	}
}

// Return the next selector token of the static access rooted at this operand.
func namespaceSelector(operand *ast.Node) *ast.Node {
	for ast.IsParenthesizedExpression(operand.Parent) {
		operand = operand.Parent
	}
	p := operand.Parent
	if ast.IsPropertyAccessExpression(p) && p.Expression() == operand {
		return p.Name()
	}
	if ast.IsQualifiedName(p) && p.AsQualifiedName().Left == operand && ast.IsPartOfTypeQuery(p) {
		return p.AsQualifiedName().Right
	}
	return nil
}
