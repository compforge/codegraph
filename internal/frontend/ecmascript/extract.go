package ecmascript

import (
	"strings"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/scanner"

	"github.com/compforge/codegraph/internal/frontend/ecmascript/tsprogram"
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

type useSite struct {
	node  *ast.Node
	owner int
}

type syntaxVisitor struct {
	*Dialect
	references, calls []useSite
	invocations       int
}

// Bind each use to its enclosing declaration during the syntax walk.
// Lower the collected sites in source order into final-sized IR tables.
func (d *Dialect) collectSyntax() {
	v := syntaxVisitor{Dialect: d, references: make([]useSite, 0, d.file.IdentifierCount)}
	v.visit(d.file.AsNode(), 0, -1)
	d.f.References = make([]ir.Reference, 0, len(v.references))
	for _, site := range v.references {
		d.reference(site.node, site.owner)
	}
	d.f.Calls = make([]ir.Call, 0, len(v.calls))
	d.f.Invocations = make([]ir.Invocation, 0, v.invocations)
	for _, site := range v.calls {
		d.call(site.node, site.owner)
	}
}

// +spec=All declaration and use locations come from the SDK tree for the admitted document.
// +link=component://docs/frontend/README.md
func (d *syntaxVisitor) visit(n *ast.Node, scope, owner int) {
	switch n.Kind {
	case ast.KindImportDeclaration, ast.KindImportEqualsDeclaration, ast.KindExportDeclaration:
		return
	case ast.KindIdentifier, ast.KindPrivateIdentifier:
		if isReference(n) {
			d.references = append(d.references, useSite{n, owner})
		}
		return
	case ast.KindCallExpression, ast.KindNewExpression, ast.KindTaggedTemplateExpression:
		if ast.SkipParentheses(ast.GetInvokedExpression(n)).Kind != ast.KindImportKeyword {
			d.calls = append(d.calls, useSite{n, owner})
			if !ast.IsTaggedTemplateExpression(n) {
				d.invocations++
			}
		}
	case ast.KindFunctionExpression, ast.KindArrowFunction:
		owner = d.functionExpression(n, owner)
	case ast.KindObjectLiteralExpression:
		d.objectLiteral(n)
	case ast.KindBindingElement, ast.KindElementAccessExpression:
		if recv, _ := tsprogram.MemberOperand(n); recv != nil {
			d.references = append(d.references, useSite{n, owner})
		}
		owner = d.declaration(n, scope, owner)
	case ast.KindHeritageClause:
		d.heritage(n, owner)
	case ast.KindIndexSignature:
		// The signature can type an access without declaring a named field.
		d.f.Issues = append(d.f.Issues, ir.Issue{Code: "unsupported_declaration", Subject: "declarations", Message: "index_signature", Span: d.span(n)})
	case ast.KindCallSignature, ast.KindConstructSignature:
		d.unsupportedDeclaration(n)
	default:
		owner = d.declaration(n, scope, owner)
	}
	switch {
	case ast.IsFunctionLikeOrClassStaticBlockDeclaration(n):
		if ast.IsFunctionExpression(n) && n.Name() != nil {
			// The expression name is private to the function, outside its parameters.
			scope = d.layout.AddScope(d.span(n), scope, "declaration")
			target := -1
			if d.bodies[n].End > 0 {
				target = owner
			}
			d.layout.Add(ir.Binding{Kind: "declaration", Space: declarationSpace(n), Name: n.Name().Text(), NameSite: d.span(n.Name()), Scope: scope, Target: target, Span: d.span(n)})
		}
		scope = d.layout.AddScope(d.span(n), scope, "function")
	case ast.IsModuleDeclaration(n):
		scope = d.layout.AddScope(d.span(n), scope, "namespace")
	case ast.IsClassLike(n), ast.IsInterfaceDeclaration(n), ast.IsTypeAliasDeclaration(n):
		scope = d.layout.AddScope(d.span(n), scope, "declaration")
		if ast.IsClassExpression(n) && n.Name() != nil {
			d.layout.Add(ir.Binding{Kind: "declaration", Space: ir.BothSpaces, Name: n.Name().Text(), NameSite: d.span(n.Name()), Scope: scope, Target: owner, Span: d.span(n)})
		}
	// Body-local bindings are invisible to parameter initializers. A var
	// still hoists to the function scope during AnalyzeScopes.
	case ast.IsFunctionBlock(n), ast.IsModuleBlock(n), !ast.IsSourceFile(n) && ast.IsBlockScope(n, n.Parent):
		scope = d.layout.AddScope(d.span(n), scope, "block")
	}
	n.ForEachChild(func(child *ast.Node) bool { d.visit(child, scope, owner); return false })
}

// +spec=Field initializers own their function bodies independently of
// whether later reads can be resolved to the original value.
// +link=component://docs/compiler/analysis.md#属性中的函数值
func (d *Dialect) functionExpression(n *ast.Node, owner int) int {
	field := ast.WalkUpParenthesizedExpressions(n.Parent)
	// +spec=Inline argument callbacks retain their lexical scope, but static
	// dependencies inside them belong to the enclosing declaration. An IIFE
	// instead supplies a separate callee.
	// +link=component://docs/frontend/javascript.md#模块绑定
	if ast.IsCallOrNewExpression(field) && ast.SkipParentheses(field.Expression()) != n {
		return owner
	}
	if ast.IsVariableDeclaration(field) && ast.IsIdentifier(field.Name()) {
		return owner
	}
	at := d.span(n)
	name, site := "function", Span{Start: at.Start, End: at.Start + len("function")}
	if ast.IsArrowFunction(n) {
		name, site = "=>", d.span(n.AsArrowFunction().EqualsGreaterThanToken)
	} else if n.Name() != nil {
		name, site = n.Name().Text(), d.span(n.Name())
	} else if mods := n.Modifiers(); mods != nil {
		token := scanner.GetRangeOfTokenAtPosition(d.file, mods.End())
		site = Span{Start: token.Pos(), End: token.End()}
	}
	kind := "function"
	if ast.IsPropertyAssignment(field) && ast.IsIdentifier(field.Name()) {
		kind = "property"
		name, site = field.Name().Text(), d.span(field.Name())
	}
	qualified := name
	if owner >= 0 {
		qualified = d.f.Declarations[owner].QualifiedName + "." + name
	}
	i := len(d.f.Declarations)
	d.f.Declarations = append(d.f.Declarations, ir.Declaration{Kind: kind, Callable: kind == "property", Name: name, QualifiedName: qualified, Parent: owner, NameSpan: site, Span: at})
	d.bodies[n] = site
	if kind == "property" {
		d.f.Declarations[i].Span = d.span(field)
	}
	d.f.RecordFunctionLiteral(i)
	values := d.f.Values
	values.Values[at] = ir.ValueExpr{Op: ir.FunctionType, Input: d.f.Declarations[i].Span}
	if owner >= 0 && d.f.Declarations[owner].Kind == "field" && ast.IsPropertyDeclaration(field) &&
		stableFieldInitializer(field) && ast.SkipParentheses(field.Initializer()) == n {
		values.RecordWrite(d.f.Declarations[owner].NameSpan, at, values.Values[at])
	}
	return i
}

type literalOrder []ir.LiteralPart

func (literalOrder) Language() string { return "ecmascript" }

// +spec=The keyed fields and the ordered spread operands refer to the
// same SDK tokens. A spread or unknown key may replace an earlier field.
// +link=component://docs/compiler/analysis.md#成员值流
func (d *Dialect) objectLiteral(n *ast.Node) {
	obj := ir.ObjectLiteral{Fields: make(map[string]ir.ObjectField)}
	props := n.Properties()
	order := make(literalOrder, len(props))
	var lastOverride int
	for i, p := range props {
		part := &order[i]
		part.Site = d.span(p)
		if ast.IsSpreadAssignment(p) {
			part.Spread, part.Input = true, d.span(p.Expression())
			lastOverride = p.End()
			continue
		}
		name := p.Name()
		key, known := ast.TryGetTextOfPropertyName(name)
		if !known || key == "__proto__" && ast.IsPropertyAssignment(p) && !ast.IsComputedPropertyName(name) {
			lastOverride = p.End()
			continue
		}
		part.Name = key
		field := ir.ObjectField{Span: part.Site, Key: d.span(name)}
		if ast.IsPropertyAssignment(p) {
			part.Input = d.span(p.Initializer())
		} else if ast.IsShorthandPropertyAssignment(p) {
			part.Input = field.Key
		}
		field.Value = part.Input
		obj.Fields[key] = field
	}
	if lastOverride != 0 || len(obj.Fields) < len(props) {
		obj.Shape = order
		for key, field := range obj.Fields {
			if field.Key.Start < lastOverride {
				field.Value = Span{}
				obj.Fields[key] = field
			}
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
	case ast.KindConstructor:
		if !ast.NodeIsPresent(n.Body()) || owner < 0 || d.f.Declarations[owner].Kind != "class" {
			return owner
		}
		kind = "constructor"
	case ast.KindClassDeclaration:
		kind, binding = "class", "declaration"
	case ast.KindClassExpression:
		kind = "class"
	case ast.KindFunctionDeclaration:
		kind, binding = "function", "declaration"
	case ast.KindMethodDeclaration, ast.KindMethodSignature, ast.KindGetAccessor, ast.KindSetAccessor:
		kind = "method"
	case ast.KindPropertySignature:
		kind = "property"
	case ast.KindPropertyDeclaration:
		kind = "field"
	case ast.KindModuleDeclaration:
		kind, binding = "namespace", "declaration"
	case ast.KindEnumDeclaration:
		kind, binding = "enum", "declaration"
	case ast.KindEnumMember:
		kind = "constant"
	case ast.KindInterfaceDeclaration:
		kind, binding = "interface", "declaration"
	case ast.KindTypeAliasDeclaration:
		kind, binding = "type_alias", "declaration"
	case ast.KindVariableDeclaration, ast.KindBindingElement:
		// +spec=Destructuring introduces lexical bindings without moving the
		// initializer or defaults under any one of the bound names.
		// +link=component://docs/compiler/analysis.md#解构与剩余绑定
		if ast.IsVariableDeclaration(n) {
			kind = "variable"
		}
		switch {
		case ast.IsPartOfParameterDeclaration(n):
			binding = "parameter"
		case ast.IsBlockOrCatchScoped(n):
			binding = "local"
		default:
			binding = "var"
		}
	case ast.KindParameter:
		binding = "parameter"
		if ast.IsParameterPropertyDeclaration(n, n.Parent) && owner >= 0 && d.f.Declarations[owner].Kind == "constructor" {
			// The parameter binds locally but the property belongs to the class.
			owner = d.f.Declarations[owner].Parent
			kind = "field"
		}
	case ast.KindTypeParameter:
		binding = "type_parameter"
	default:
		return owner
	}
	name := n.Name()
	at := d.span(n)
	// A field owns its initializer. The class member separator belongs to
	// the surrounding list, just as for a variable declarator.
	if ast.IsPropertyDeclaration(n) {
		if init := n.Initializer(); init != nil {
			at.End = init.End()
		} else {
			at.End = declarationHeaderEnd(n)
		}
	}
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
	if name != nil {
		if ast.IsBindingPattern(name) {
			return owner
		}
		var ok bool
		if text, ok = ast.TryGetTextOfPropertyName(name); !ok {
			d.unsupportedDeclaration(n)
			return owner
		}
		site = d.span(name)
	} else if ast.IsClassExpression(n) || ast.IsConstructorDeclaration(n) {
		// +spec=An anonymous class owns its members at the class keyword.
		// Its enclosing variable keeps the lexical binding.
		// +link=component://docs/frontend/typescript.md#构造器
		pos := at.Start
		if mods := n.Modifiers(); mods != nil {
			pos = mods.End()
		}
		token := scanner.GetRangeOfTokenAtPosition(d.file, pos)
		site = Span{Start: token.Pos(), End: token.End()}
		text = kind
	} else if ast.IsFunctionDeclaration(n) && ast.HasSyntacticModifier(n, ast.ModifierFlagsDefault) {
		token := scanner.GetRangeOfTokenAtPosition(d.file, n.Modifiers().End())
		site = Span{Start: token.Pos(), End: token.End()}
		text = "default"
	} else {
		return owner
	}
	b := ir.Binding{Kind: binding, Name: text, NameSite: site, Scope: scope, Span: at, Target: -1}
	// A class name is its static side. Even a missing selection must
	// suppress the fallback that looks for unrelated instance methods.
	if ast.IsClassDeclaration(n) {
		b.Hints = []ir.CallTarget{{Kind: "method", Basis: "receiver_binding"}}
	}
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
		decl.SignatureSpan = d.signature(n)
		if (kind == "method" || kind == "field") && ast.HasStaticModifier(n) {
			if d.f.Values.Static == nil {
				d.f.Values.Static = map[Span]bool{}
			}
			d.f.Values.Static[site] = true
		}
		if ast.IsVariableDeclaration(n) {
			decl.ImmutableBinding = ast.IsVarConst(n)
			if v := n.Initializer(); v != nil {
				if fn := ast.SkipParentheses(v); ast.IsFunctionExpressionOrArrowFunction(fn) {
					decl.Callable = true
					d.bodies[fn] = site
				}
			}
		}
		if ast.IsFunctionLike(n) {
			if body := n.Body(); body != nil {
				d.bodies[n] = site
			}
			if kind == "method" {
				if ast.IsGetAccessorDeclaration(n) {
					decl.Accessor = "get"
				} else if ast.IsSetAccessorDeclaration(n) {
					decl.Accessor = "set"
				}
				decl.ReplaceableMethod = ast.IsMethodDeclaration(n) || ast.IsMethodSignatureDeclaration(n)
			}
		}
		d.comments(n, &decl)
		owner = len(d.f.Declarations)
		// The bare parameter and this.field share a token, not a binding.
		if !ast.IsParameterDeclaration(n) {
			b.Target = owner
		}
		d.f.Declarations = append(d.f.Declarations, decl)
	}
	if binding != "" {
		b.Space = declarationSpace(n)
		b.InitializedAtDeclaration = binding == "local"
		d.layout.Add(b)
	}
	return owner
}

func (d *Dialect) unsupportedDeclaration(n *ast.Node) {
	d.f.Issues = append(d.f.Issues, ir.Issue{Code: "unsupported_declaration", Subject: "declarations", Message: n.Kind.String(), Span: d.span(n)})
}

// +spec=The signature includes export modifiers while the declaration keeps
// its own range. Body boundaries come from SDK nodes, even for empty classes.
// +link=component://docs/frontend/README.md
func (d *Dialect) signature(n *ast.Node) Span {
	at := d.span(n)
	switch {
	case ast.IsClassLike(n), ast.IsInterfaceDeclaration(n), ast.IsEnumDeclaration(n):
		// SDK member lists start immediately after the opening brace.
		at.End = n.MemberList().Pos() - 1
	case n.Body() != nil:
		at.End = n.Body().Pos()
	case ast.IsVariableDeclaration(n), ast.IsPropertyDeclaration(n), ast.IsPropertySignatureDeclaration(n), ast.IsEnumMember(n):
		at.End = declarationHeaderEnd(n)
		// Only the first declarator owns the shared keyword and modifiers.
		if ast.IsVariableDeclaration(n) && ast.IsVariableDeclarationList(n.Parent) && ast.IsVariableStatement(n.Parent.Parent) && n.Parent.AsVariableDeclarationList().Declarations.Nodes[0] == n {
			at.Start = d.span(n.Parent.Parent).Start
		}
	}
	at.End = at.Start + len(strings.TrimSpace(d.file.Text()[at.Start:at.End]))
	return at
}

func declarationHeaderEnd(n *ast.Node) int {
	if typ := n.Type(); typ != nil {
		return typ.End()
	}
	if token := n.PostfixToken(); token != nil {
		return token.End()
	}
	return n.Name().End()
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

// +spec=The origin of a call or index result comes from the selected
// member. An external root can return a repository object.
// +link=component://docs/frontend/typescript.md#编译器提供的接收者类型
func (d *Dialect) computedReceiver(n *ast.Node) bool {
	for ast.IsPropertyAccessExpression(n) {
		n = n.Expression()
	}
	return ast.IsCallExpression(n) || ast.IsElementAccessExpression(n) || ast.IsNewExpression(n)
}

// Only the terminal name of the entire RHS denotes a direct alias.
func directAliasTarget(n *ast.Node) bool {
	if p := n.Parent; ast.IsQualifiedName(p) && p.AsQualifiedName().Right == n {
		n = p
	}
	t := n.Parent
	if !ast.IsTypeReferenceNode(t) || t.AsTypeReferenceNode().TypeName != n || len(t.TypeArguments()) != 0 {
		return false
	}
	for ast.IsParenthesizedTypeNode(t.Parent) {
		t = t.Parent
	}
	return ast.IsTypeAliasDeclaration(t.Parent) && t.Parent.Type() == t
}

func isReference(n *ast.Node) bool {
	p := n.Parent
	// +spec=Meta-property names and labels do not refer to lexical values.
	// +link=component://docs/frontend/typescript.md#sdk-与语法节点
	if ast.IsMetaProperty(p) || ast.IsLabelName(n) {
		return false
	}
	if ast.IsTypeReferenceNode(p) && p.Parent != nil && ast.IsConstAssertion(p.Parent) {
		return false
	}
	if ast.IsBindingElement(p) && p.AsBindingElement().PropertyName == n {
		return false
	}
	return !ast.IsDeclarationNameOrImportPropertyName(n) || ast.IsShorthandPropertyAssignment(p)
}

func (d *Dialect) reference(n *ast.Node, owner int) {
	if ast.IsBindingElement(n) || ast.IsElementAccessExpression(n) {
		recv, key := tsprogram.MemberOperand(n)
		at, kind := d.span(key), ir.NameUse
		if ast.IsElementAccessExpression(n) && ast.IsAssignmentTarget(n) {
			kind = pkg.Writes
		}
		d.f.References = append(d.f.References, ir.Reference{Owner: owner, Span: at, Name: key.Text(), Kind: kind, Member: true, Receiver: d.text(recv), ComputedReceiver: true})
		d.f.MemberReceivers[at] = d.span(recv)
		return
	}
	p := n.Parent
	r := ir.Reference{Owner: owner, Span: d.span(n), Name: n.Text(), Kind: ir.NameUse, TypeQuery: ast.IsPartOfTypeQuery(n)}
	target := n
	if ast.IsPropertyAccessExpression(p) && p.Name() == n {
		target = p
		r.Member = true
		r.Receiver = d.text(p.Expression())
		r.ComputedReceiver = d.computedReceiver(p.Expression())
		d.f.MemberReceivers[r.Span] = d.span(p.Expression())
	} else if ast.IsQualifiedName(p) && p.AsQualifiedName().Right == n {
		r.Member = true
		r.Receiver = d.text(p.AsQualifiedName().Left)
		d.f.MemberReceivers[r.Span] = d.span(p.AsQualifiedName().Left)
	}
	if r.TypeQuery {
		r.Kind = pkg.Reads
	} else if ast.IsQualifiedName(p) && (p.AsQualifiedName().Left == n || ast.IsQualifiedName(p.Parent)) {
		// In a type path A.B.C only C is a type. Both A and A.B qualify it.
		r.Kind, r.TypeQualifier = pkg.UsesType, true
	} else if ast.IsPartOfTypeNode(n) && !(ast.IsTypePredicateNode(p) && p.AsTypePredicateNode().ParameterName == n) {
		r.Kind = pkg.UsesType
		r.AliasTarget = directAliasTarget(n)
	} else if ast.IsAssignmentTarget(target) {
		r.Kind = pkg.Writes
		if ast.IsPrefixUnaryExpression(target.Parent) || ast.IsPostfixUnaryExpression(target.Parent) || ast.IsAssignmentExpression(target.Parent, false) && !ast.IsAssignmentExpression(target.Parent, true) {
			r.Kind = ir.ReadWriteUse
		}
	}
	modifier := target.Parent
	if ast.IsCallExpression(modifier) && modifier.Expression() == target {
		modifier = modifier.Parent
	}
	if ast.IsDecorator(modifier) && owner >= 0 {
		r.Kind, r.Decorated, r.Span = pkg.Decorates, owner, d.span(modifier)
		r.Owner = d.f.Declarations[owner].Parent
	}
	d.f.References = append(d.f.References, r)
}

func (d *Dialect) call(n *ast.Node, owner int) {
	fn := ast.SkipParentheses(ast.GetInvokedExpression(n))
	c := ir.Call{Span: d.span(n), NameSpan: d.span(fn)}
	switch {
	case ast.IsIdentifier(fn):
		c.Name = fn.Text()
	case ast.IsElementAccessExpression(fn):
		recv, key := tsprogram.MemberOperand(fn)
		if key == nil || ast.IsNewExpression(n) {
			c.Blocked, c.CalleeExpression = true, d.span(fn)
			break
		}
		// A written static key can address the same selection as a dot
		// property. It cannot justify a same-name fallback on its own.
		c.Name, c.NameSpan, c.Receiver = key.Text(), d.span(key), d.text(recv)
		c.ComputedReceiver = true
		c.Targets = []ir.CallTarget{{Kind: "method", Name: c.Name, Basis: "receiver_binding"}}
	case ast.IsPropertyAccessExpression(fn):
		c.Name, c.NameSpan, c.Receiver = fn.Name().Text(), d.span(fn.Name()), d.text(fn.Expression())
		c.ComputedReceiver = d.computedReceiver(fn.Expression())
		if !ast.IsIdentifier(fn.Expression()) {
			target := ir.CallTarget{Kind: "method", Name: c.Name, Basis: "receiver_binding"}
			if fn.Expression().Kind == ast.KindThisKeyword {
				container := ast.GetThisContainer(fn.Expression(), false, false)
				if container != nil && container.Parent != nil && ast.IsClassLike(container.Parent) && container.Parent.Name() != nil &&
					(!ast.IsFunctionLike(container) || ast.GetThisParameter(container) == nil) {
					target.ReceiverType = container.Parent.Name().Text()
					target.Basis = "lexical_receiver"
				}
			}
			c.Targets = []ir.CallTarget{target}
		}
	default:
		c.Blocked = true
		c.CalleeExpression = d.span(fn)
		if ast.IsAwaitExpression(fn) {
			if value := ast.SkipParentheses(fn.Expression()); ast.IsIdentifier(value) {
				c.NameSpan = d.span(value)
			}
		}
	}
	for _, t := range n.TypeArguments() {
		c.TypeArguments = append(c.TypeArguments, d.span(t))
	}
	if ast.IsNewExpression(n) && c.Name != "" {
		c.Blocked = true
		c.Targets = []ir.CallTarget{{Kind: "constructor", Name: c.Name, Module: c.Receiver, Basis: "constructor_syntax"}}
	}
	d.f.Calls = append(d.f.Calls, c)
	// Template substitutions are not ordinary positional call arguments.
	if ast.IsTaggedTemplateExpression(n) {
		return
	}
	inv := ir.Invocation{Ordinal: len(d.f.Calls) - 1, Owner: owner, Constructor: ast.IsNewExpression(n)}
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
	if ast.IsCallExpression(n) {
		var args []Span
		for _, arg := range inv.Arguments {
			if arg.Spread {
				if d.f.Values.SpreadPrefixes == nil {
					d.f.Values.SpreadPrefixes = map[Span][]Span{}
				}
				d.f.Values.SpreadPrefixes[c.Span] = args
				args = nil
				break
			}
			args = append(args, arg.Span)
		}
		d.f.Values.Arguments[c.Span] = args
		operand := fn
		if ast.IsIdentifier(fn) {
			// A factory proof locates the complete callee, including parentheses.
			operand = n.Expression()
		}
		d.f.Values.Values[c.Span] = ir.ValueExpr{Op: ir.CallResult, Input: d.span(operand)}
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
		v := ast.GetHeritageClauseElementName(base)
		t := ir.TypeRelation{Owner: owner, Kind: kind, Basis: kind, Space: space}
		if ast.IsPropertyAccessExpression(v) {
			t.Module = d.text(v.Expression())
			v = v.Name()
		} else if ast.IsQualifiedName(v) {
			t.Module = d.text(v.AsQualifiedName().Left)
			v = v.AsQualifiedName().Right
		}
		if !ast.IsIdentifier(v) {
			continue
		}
		t.Name, t.Operand, t.Span = v.Text(), d.span(v), d.span(base)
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
	if receiver == "" && b.Form != ir.FormNamespace && b.Form != ir.FormWildcard {
		return &ir.Callable{Module: imp.Path, Name: b.Name}
	}
	if receiver != "" && (b.Form == ir.FormNamespace || b.Form == ir.FormDefault) {
		return &ir.Callable{Module: imp.Path, Name: name}
	}
	return nil
}
