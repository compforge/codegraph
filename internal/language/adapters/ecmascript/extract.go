package ecmascript

import (
	"strings"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/scanner"

	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

func (d *Dialect) text(n *ast.Node) string {
	if n == nil {
		return ""
	}
	s := d.span(n)
	return d.file.Text()[s.Start:s.End]
}

// +spec=All declaration and use locations come from the SDK tree for the admitted document.
// +link=component://docs/frontend.md
func (d *Dialect) visit(n *ast.Node, scope, owner int) {
	switch n.Kind {
	case ast.KindImportDeclaration, ast.KindImportEqualsDeclaration, ast.KindExportDeclaration:
		return
	case ast.KindIdentifier, ast.KindPrivateIdentifier:
		d.reference(n, owner)
		return
	case ast.KindCallExpression, ast.KindNewExpression:
		d.call(n, owner)
	case ast.KindObjectLiteralExpression:
		d.objectLiteral(n)
	case ast.KindHeritageClause:
		d.heritage(n, owner)
	case ast.KindBlock, ast.KindForStatement, ast.KindForOfStatement, ast.KindForInStatement, ast.KindCatchClause:
		scope = d.layout.AddScope(d.span(n), scope, "block")
	default:
		owner = d.declaration(n, scope, owner)
	}
	if ast.IsFunctionLike(n) {
		scope = d.layout.AddScope(d.span(n), scope, "function")
	} else if ast.IsClassLike(n) || ast.IsInterfaceDeclaration(n) || ast.IsModuleDeclaration(n) || ast.IsTypeAliasDeclaration(n) {
		scope = d.layout.AddScope(d.span(n), scope, "declaration")
	}
	n.ForEachChild(func(child *ast.Node) bool { d.visit(child, scope, owner); return false })
}

// Keep written property ranges independently of any later checker selection.
// Only selected keys become graph entities, under the ordinary entity budget.
func (d *Dialect) objectLiteral(n *ast.Node) {
	obj := ir.ObjectLiteral{Fields: make(map[string]ir.ObjectField)}
	for _, p := range n.Properties() {
		switch p.Kind {
		case ast.KindPropertyAssignment, ast.KindShorthandPropertyAssignment:
			name := p.Name()
			if !ast.IsIdentifier(name) && !ast.IsStringLiteralLike(name) {
				obj.IncompleteKeys = true
				continue
			}
			value := name
			if ast.IsPropertyAssignment(p) {
				value = p.Initializer()
			}
			obj.Fields[name.Text()] = ir.ObjectField{Span: d.span(p), Key: d.span(name), Value: d.span(value), Declaration: -1, AfterSpreads: len(obj.Spreads)}
		case ast.KindSpreadAssignment:
			obj.Spreads = append(obj.Spreads, d.span(p.Expression()))
		default:
			obj.IncompleteKeys = true
		}
	}
	if d.f.Values.Literals == nil {
		d.f.Values.Literals = map[Span]ir.ObjectLiteral{}
	}
	d.f.Values.Literals[d.span(n)] = obj
}

func (d *Dialect) declaration(n *ast.Node, scope, owner int) int {
	var kind, binding string
	switch n.Kind {
	case ast.KindClassDeclaration, ast.KindClassExpression:
		kind, binding = "class", "class_declaration"
	case ast.KindFunctionDeclaration:
		kind, binding = "function", "function_declaration"
	case ast.KindMethodDeclaration, ast.KindMethodSignature, ast.KindGetAccessor, ast.KindSetAccessor:
		kind = "method"
	case ast.KindPropertySignature:
		kind = "property"
	case ast.KindPropertyDeclaration:
		kind = "field"
	case ast.KindModuleDeclaration:
		kind, binding = "namespace", "internal_module"
	case ast.KindEnumDeclaration:
		kind, binding = "enum", "enum_declaration"
	case ast.KindEnumMember:
		kind = "constant"
	case ast.KindInterfaceDeclaration:
		kind, binding = "interface", "interface_declaration"
	case ast.KindTypeAliasDeclaration:
		kind, binding = "type_alias", "type_alias_declaration"
	case ast.KindVariableDeclaration, ast.KindBindingElement:
		kind, binding = "variable", "local"
		if ast.IsVariableDeclaration(n) && !ast.IsVarConst(n) && !ast.IsVarLet(n) {
			binding = "var"
		}
	case ast.KindParameter:
		binding = "parameter"
	case ast.KindTypeParameter:
		binding = "type_parameter"
	default:
		return owner
	}
	name := n.Name()
	at := d.span(n)
	// The export statement and its declaration are distinct source items.
	// Keep declaration modifiers such as async and abstract inside the header.
	if mods := n.Modifiers(); mods != nil {
		for _, mod := range mods.Nodes {
			if mod.Kind != ast.KindExportKeyword && mod.Kind != ast.KindDefaultKeyword {
				break
			}
			at.Start = scanner.GetRangeOfTokenAtPosition(d.file, mod.End()).Pos()
		}
	}
	var site Span
	var text string
	if name != nil && (ast.IsIdentifier(name) || ast.IsPrivateIdentifier(name) || ast.IsStringLiteralLike(name) || ast.IsNumericLiteral(name)) {
		site = d.span(name)
		text = name.Text()
	} else if ast.IsFunctionDeclaration(n) && ast.HasSyntacticModifier(n, ast.ModifierFlagsDefault) {
		token := scanner.GetRangeOfTokenAtPosition(d.file, n.Modifiers().End())
		site = Span{Start: token.Pos(), End: token.End()}
		text = "default"
	} else {
		return owner
	}
	b := ir.Binding{Kind: binding, Name: text, NameSite: site, Scope: scope, Span: at, Target: -1}
	if ast.IsParameterDeclaration(n) || ast.IsVariableDeclaration(n) {
		if t := n.Type(); t != nil && ast.IsTypeReferenceNode(t) {
			id := t.AsTypeReferenceNode().TypeName
			if ast.IsIdentifier(id) {
				b.Hints = []ir.CallTarget{{Kind: "method", Basis: "receiver_type", ReceiverType: id.Text()}}
			}
		}
	}
	if kind != "" {
		decl := ir.Declaration{Kind: kind, Name: text, QualifiedName: text, NameSpan: site, Span: at, Parent: owner}
		if owner >= 0 {
			decl.QualifiedName = d.f.Declarations[owner].QualifiedName + "." + text
		}
		if ast.IsVariableDeclaration(n) {
			decl.ImmutableBinding = ast.IsVarConst(n)
			if v := n.Initializer(); v != nil && (ast.IsArrowFunction(v) || ast.IsFunctionExpression(v)) {
				decl.Callable = true
			}
		}
		if ast.IsFunctionLike(n) {
			if body := n.Body(); body != nil {
				decl.SignatureSpan = Span{Start: at.Start, End: d.span(body).Start}
			}
			if kind == "method" {
				decl.Method = d.method(n)
				decl.ReplaceableMethod = ast.IsMethodDeclaration(n)
			}
		}
		d.comments(n, &decl)
		owner = len(d.f.Declarations)
		b.Target = owner
		d.f.Declarations = append(d.f.Declarations, decl)
	}
	if binding != "" {
		d.layout.Add(b)
	}
	return owner
}

func (d *Dialect) method(n *ast.Node) *ir.MethodSignature {
	m := &ir.MethodSignature{Generic: len(n.TypeParameters()) > 0, Result: d.text(n.Type())}
	if ast.IsGetAccessorDeclaration(n) {
		m.Accessor = "get"
	} else if ast.IsSetAccessorDeclaration(n) {
		m.Accessor = "set"
	}
	for _, node := range n.Parameters() {
		p := node.AsParameterDeclaration()
		m.Parameters = append(m.Parameters, ir.MethodParameter{Type: d.text(p.Type), Optional: p.QuestionToken != nil || p.Initializer != nil, Variadic: p.DotDotDotToken != nil})
	}
	return m
}

func (d *Dialect) comments(n *ast.Node, decl *ir.Declaration) {
	if ast.IsVariableDeclaration(n) && ast.IsVariableDeclarationList(n.Parent) && ast.IsVariableStatement(n.Parent.Parent) {
		if len(n.Parent.AsVariableDeclarationList().Declarations.Nodes) != 1 {
			return
		}
		n = n.Parent.Parent
	}
	src := d.file.Text()
	for c := range scanner.GetLeadingCommentRanges(nil, src, n.Pos()) {
		raw := src[c.Pos():c.End()]
		decl.Comments = append(decl.Comments, syntax.ParseMarkers(raw, c.Pos())...)
		between := src[c.End():d.span(n).Start]
		if strings.HasPrefix(raw, "/**") && strings.TrimSpace(between) == "" && strings.Count(between, "\n") <= 1 {
			decl.Documentation = append(decl.Documentation, ir.Documentation{Span: Span{Start: c.Pos(), End: c.End()}, Text: raw})
		}
	}
}

func (d *Dialect) reference(n *ast.Node, owner int) {
	p := n.Parent
	if ast.IsDeclarationNameOrImportPropertyName(n) && !ast.IsShorthandPropertyAssignment(p) {
		return
	}
	r := ir.Reference{Owner: owner, Span: d.span(n), Name: n.Text(), Kind: ir.NameUse}
	target := n
	if ast.IsPropertyAccessExpression(p) && p.Name() == n {
		target = p
		r.Member = true
		r.Receiver = d.text(p.Expression())
		d.f.MemberReceivers[r.Span] = d.span(p.Expression())
	} else if ast.IsQualifiedName(p) && p.AsQualifiedName().Right == n {
		r.Member = true
		r.Receiver = d.text(p.AsQualifiedName().Left)
	}
	if ast.IsPartOfTypeNode(n) && !(ast.IsTypePredicateNode(p) && p.AsTypePredicateNode().ParameterName == n) {
		r.Kind = pkg.UsesType
		r.TypeQuery = ast.IsPartOfTypeQuery(n)
	} else if ast.IsAssignmentTarget(target) {
		r.Kind = pkg.Writes
		if ast.IsPrefixUnaryExpression(target.Parent) || ast.IsPostfixUnaryExpression(target.Parent) || ast.IsAssignmentExpression(target.Parent, false) && !ast.IsAssignmentExpression(target.Parent, true) {
			r.Kind = ir.ReadWriteUse
		}
	}
	if ast.IsDecorator(target.Parent) && owner >= 0 {
		r.Kind = pkg.Decorates
		r.Decorated = owner
	}
	d.f.References = append(d.f.References, r)
}

func (d *Dialect) call(n *ast.Node, owner int) {
	fn := ast.SkipParentheses(n.Expression())
	if fn.Kind == ast.KindImportKeyword {
		return
	}
	c := ir.Call{Span: d.span(n), NameSpan: d.span(fn)}
	switch {
	case ast.IsIdentifier(fn):
		c.Name = fn.Text()
	case ast.IsPropertyAccessExpression(fn):
		c.Name, c.NameSpan, c.Receiver = fn.Name().Text(), d.span(fn.Name()), d.text(fn.Expression())
		if !ast.IsIdentifier(fn.Expression()) {
			target := ir.CallTarget{Kind: "method", Name: c.Name, Basis: "receiver_binding"}
			if fn.Expression().Kind == ast.KindThisKeyword {
				container := ast.GetThisContainer(fn.Expression(), false, false)
				if container != nil && container.Parent != nil && ast.IsClassLike(container.Parent) && container.Parent.Name() != nil {
					target.ReceiverType = container.Parent.Name().Text()
					target.Basis = "lexical_receiver"
				}
			}
			c.Targets = []ir.CallTarget{target}
		}
	default:
		c.Blocked = true
		c.CalleeExpression = d.span(fn)
	}
	for _, t := range n.TypeArguments() {
		c.TypeArguments = append(c.TypeArguments, d.span(t))
	}
	if ast.IsNewExpression(n) && c.Name != "" {
		c.Blocked = true
		c.Targets = []ir.CallTarget{{Kind: "constructor", Name: c.Name, Module: c.Receiver, Basis: "constructor_syntax"}}
	}
	d.f.Calls = append(d.f.Calls, c)
	inv := ir.Invocation{Owner: owner, Span: c.Span, Name: c.Name, Receiver: c.Receiver, Constructor: ast.IsNewExpression(n)}
	for _, v := range n.Arguments() {
		arg := ir.Argument{Span: d.span(v), Text: d.text(v), Spread: ast.IsSpreadElement(v)}
		if ast.IsStringLiteralLike(v) && !strings.Contains(arg.Text, "\\") {
			value := v.Text()
			arg.Literal = &value
		}
		if ast.IsPropertyAccessExpression(v) && ast.IsMetaProperty(v.Expression()) && v.Name().Text() == "url" {
			arg.ModuleURL = true
		}
		inv.Arguments = append(inv.Arguments, arg)
	}
	d.f.Invocations = append(d.f.Invocations, inv)
}

func (d *Dialect) heritage(n *ast.Node, owner int) {
	if owner < 0 {
		return
	}
	clause := n.AsHeritageClause()
	kind, space := "extends", ir.TypeSpace
	if clause.Token == ast.KindImplementsKeyword {
		kind = "implements"
	} else if d.f.Declarations[owner].Kind == "class" {
		space = ir.ValueSpace
	}
	for _, base := range clause.Types.Nodes {
		v := base.Expression()
		t := ir.TypeRelation{Owner: owner, Kind: kind, Basis: kind, Space: space}
		if ast.IsPropertyAccessExpression(v) {
			t.Module = d.text(v.Expression())
			v = v.Name()
		}
		if !ast.IsIdentifier(v) {
			continue
		}
		t.Name, t.Span = v.Text(), d.span(v)
		d.f.TypeRelations = append(d.f.TypeRelations, t)
	}
}

func invocationTarget(f Facts, name, receiver string, use ir.Span) *ir.Callable {
	local := name
	if receiver != "" {
		local = receiver
	}
	site, ok := f.Lexical.ImportAt(local, use, ir.ValueSpace)
	if !ok {
		if receiver == "" && len(f.Lexical.Lookup(name, use)) == 0 {
			return &ir.Callable{Name: name}
		}
		return nil
	}
	imp := f.Imports[site.Import]
	b := imp.Bindings[site.Binding]
	if b.TypeOnly {
		return nil
	}
	if receiver == "" && !b.Namespace && b.Name != "*" {
		return &ir.Callable{Module: imp.Path, Name: b.Name}
	}
	if receiver != "" && (b.Namespace || b.Name == "default") {
		return &ir.Callable{Module: imp.Path, Name: name}
	}
	return nil
}
