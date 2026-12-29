package tsprogram

import (
	"context"
	"slices"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/bundled"
	"github.com/buke/typescript-go-internal/v7/pkg/checker"
	"github.com/buke/typescript-go-internal/v7/pkg/jsnum"
	"github.com/buke/typescript-go-internal/v7/pkg/scanner"

	"github.com/compforge/codegraph/pkg"
)

// Keep writes local to one Program. A closure can observe a later store
// in another function body, outside the SDK flow graph for that reference.
type flowChecks struct {
	*Batch
	writes        map[*ast.SourceFile][]*ast.Node
	constructors  map[*ast.Node]constructorWrites
	privateFields map[*ast.Node]bool
}

// +spec=A class narrowed into a primitive cannot be re-selected by
// the location-independent annotation fallback. Publish a negative
// proof only for that binding and the SDK's exact source class.
// +link=component://docs/frontend/typescript.md#成员选择与调用证据
func (b *Batch) rejectedClass(c *checker.Checker, site pkg.MemberSite, recv *ast.Node, actual *checker.Type) bool {
	if b.Expressions == nil || !ast.IsIdentifier(recv) || actual == nil || actual.Flags()&checker.TypeFlagsAnyOrUnknown != 0 {
		return false
	}
	if actual.Flags()&(checker.TypeFlagsNever|checker.TypeFlagsPrimitive) == 0 && !(actual.IsIntersection() && slices.ContainsFunc(actual.Types(), func(x *checker.Type) bool { return x.Flags()&checker.TypeFlagsPrimitive != 0 })) {
		return false
	}
	s := c.GetSymbolAtLocation(recv)
	d := uniqueValueDeclaration(s)
	if d == nil || !ast.IsParameterDeclaration(d) || d.Type() == nil || conflictingReceiver(c, recv) {
		return false
	}
	declared := c.GetTypeOfSymbol(s)
	if !declared.IsClass() || declared == actual {
		return false
	}
	class := closedDeclaration(c, declared)
	if class == nil || !ast.IsClassDeclaration(class) {
		return false
	}
	proof := MissingMember{Owner: sourceName(class), Binding: sourceName(d)}
	if proof.Owner.Path == "" || proof.Binding.Path != site.Path {
		return false
	}
	if b.Missing == nil {
		b.Missing = map[pkg.MemberSite]MissingMember{}
	}
	b.Missing[site] = proof
	return true
}

// +spec=Only the checker selects a narrowed type. Inspect its antecedents
// for evidence that cannot justify a repository edge, including a guard on
// an erased value or a write to the discriminant through an alias.
// +link=component://docs/compiler/analysis.md#控制流与类型收窄
func (b flowChecks) acceptsFlow(ctx context.Context, c *checker.Checker, recv *ast.Node, propertyRead bool) (bool, error) {
	if len(b.Queries.SignatureFiles) > 0 {
		if ok, err := b.acceptsSummaryPath(ctx, c, recv); err != nil || !ok {
			return false, err
		}
	}
	if len(b.Queries.ReceiverSlots) > 0 {
		if ok, err := b.receiverOwner(c, recv); err != nil || !ok {
			return false, err
		}
	}
	// Walk back to the binding. A variant-dependent field needs its
	// own evidence before we can use the outer local's annotation.
	declaredPath := propertyRead
	for n := ast.SkipParentheses(recv); ; {
		if ast.IsAwaitExpression(n) {
			return b.stableAwait(c, n)
		}
		if !ast.IsIdentifier(n) && !ast.IsAccessExpression(n) {
			return true, nil
		}
		if ast.IsElementAccessExpression(n) {
			key := ast.SkipParentheses(n.AsElementAccessExpression().ArgumentExpression)
			if ast.IsCallExpression(key) && bundledSymbol(c.GetSymbolAtLocation(key.Expression())) && invalidLibraryCall(c, key) {
				return false, nil
			}
			if ast.IsIdentifier(key) && c.GetTypeAtLocation(key).Flags()&checker.TypeFlagsNumberLike != 0 {
				sym := c.GetSymbolAtLocation(key)
				if sym != nil && sym.ValueDeclaration() != nil && !ast.IsVarConst(sym.ValueDeclaration()) {
					index := guardedRead{c: c, read: key, numericIndex: true}
					if ok, err := index.check(ctx, b); err != nil || !ok {
						return false, err
					}
				}
			}
		}
		symbolNode := n
		if _, key := MemberOperand(n); key != nil {
			symbolNode = key
		}
		s := c.GetSymbolAtLocation(symbolNode)
		if s != nil {
			if s.Flags()&ast.SymbolFlagsOptional != 0 && ast.IsAccessExpression(n) {
				if ok, err := b.optionalSource(c, n.Expression(), s.Name()); err != nil || !ok {
					return false, err
				}
			}
			if len(b.SummaryTypes) > 0 {
				if ok, err := b.indexedInput(c, s.ValueDeclaration()); err != nil || !ok {
					return false, err
				}
			}
			if ok, err := b.stableField(ctx, c, s, n); err != nil || !ok {
				return false, err
			}
			declared := c.GetTypeOfSymbol(s)
			if declared.IsUnion() || declared.Flags()&checker.TypeFlagsAnyOrUnknown != 0 || declared.IsClass() {
				actual := c.GetTypeAtLocation(n)
				if actual != declared {
					if declared.IsClass() && actual.IsIntersection() && slices.ContainsFunc(actual.Types(), func(t *checker.Type) bool { return t.Flags()&checker.TypeFlagsPrimitive != 0 }) {
						return false, nil
					}
					g := guardedRead{c: c, read: n, declared: declared, propertyRead: propertyRead}
					if declaredPath && actual != c.GetNonNullableType(declared) {
						var err error
						declaredPath, err = g.nestedField(ctx, b, recv, actual)
						if err != nil {
							return false, err
						}
					}
					g.declaredField = declaredPath && g.hasDeclaredField(s, actual)
					if ok, err := g.check(ctx, b); err != nil || !ok {
						return false, err
					}
				}
			}
		}
		if !ast.IsAccessExpression(n) {
			if s != nil && s.ValueDeclaration() != nil {
				d := s.ValueDeclaration()
				if ast.IsVariableDeclaration(d) && d.Type() == nil && ast.IsVarConst(d) && d.Initializer() != nil && d.End() < n.End() && (ast.IsAccessExpression(d.Initializer()) || ast.IsAwaitExpression(d.Initializer())) {
					n = d.Initializer()
					continue
				}
			}
			return true, nil
		}
		n = ast.SkipParentheses(n.Expression())
	}
}

// +spec=The checker can fold a literal into a named type using an error
// type in a sibling field. Only an omitted optional member depends on
// that compatibility proof. An explicitly provided member stands alone.
// +link=component://docs/compiler/analysis.md#缺失属性与类型拓宽
func (b flowChecks) optionalSource(c *checker.Checker, base *ast.Node, name string) (bool, error) {
	type source struct {
		node   *ast.Node
		nested bool
	}
	pending := []source{{node: base}}
	seen := map[source]bool{}
	for len(pending) != 0 {
		if err := b.charge(); err != nil {
			return false, err
		}
		last := len(pending) - 1
		input := pending[last]
		pending = pending[:last]
		n := ast.SkipParentheses(input.node)
		if input.nested {
			t := c.GetTypeAtLocation(n)
			if recoveredType(c, t) || recoveredType(c, c.GetElementTypeOfArrayType(t)) {
				return false, nil
			}
		}
		switch {
		case ast.IsIdentifier(n):
			d := uniqueValueDeclaration(c.GetSymbolAtLocation(n))
			if d == nil || !ast.IsVariableDeclaration(d) || !ast.IsVarConst(d) || d.Type() != nil || d.Initializer() == nil ||
				d.End() >= n.End() || ast.GetSourceFileOfNode(d) != ast.GetSourceFileOfNode(n) {
				continue
			}
			// Distinct branches can share the same literal or alias chain.
			next := source{d.Initializer(), input.nested}
			if !seen[next] {
				seen[next] = true
				pending = append(pending, next)
			}
		case ast.IsConditionalExpression(n):
			if !input.nested && c.GetTypeAtLocation(n).IsUnion() {
				continue
			}
			x := n.AsConditionalExpression()
			pending = append(pending, source{x.WhenTrue, input.nested}, source{x.WhenFalse, input.nested})
		case ast.IsObjectLiteralExpression(n):
			if !input.nested && c.GetPropertyOfType(c.GetTypeAtLocation(n), name) != nil {
				continue
			}
			// Descend only through literal syntax, never the declared
			// properties of an external or recursive field type.
			for _, field := range n.Properties() {
				if err := b.charge(); err != nil {
					return false, err
				}
				if ast.IsPropertyAssignment(field) {
					pending = append(pending, source{field.Initializer(), true})
				} else if ast.IsShorthandPropertyAssignment(field) {
					pending = append(pending, source{field.Name(), true})
				}
			}
		case input.nested && ast.IsArrayLiteralExpression(n):
			for _, item := range n.Elements() {
				if err := b.charge(); err != nil {
					return false, err
				}
				pending = append(pending, source{item, true})
			}
		}
	}
	return true, nil
}

// The SDK may return a signature even after rejecting a callback.
// Only positional arguments can be checked against instantiated slots.
// Spread cardinality is checked separately for awaited results.
func invalidLibraryCall(c *checker.Checker, call *ast.Node) bool {
	sig := c.GetResolvedSignature(call)
	if sig == nil || sig.Flags()&checker.SignatureFlagsIsSignatureCandidateForOverloadFailure != 0 {
		return true
	}
	return !slices.ContainsFunc(call.Arguments(), ast.IsSpreadElement) && !consistentArguments(c, call, sig)
}

// +spec=A summary receiver slot belongs to the declaring interface.
// It cannot select an argument from a subclass with a different owner.
// +link=component://docs/frontend/typescript.md#声明环境
func (b flowChecks) receiverOwner(c *checker.Checker, n *ast.Node) (bool, error) {
	for n != nil {
		if err := b.charge(); err != nil {
			return false, err
		}
		n = ast.SkipParentheses(n)
		switch {
		case ast.IsCallExpression(n), ast.IsAwaitExpression(n), ast.IsNonNullExpression(n):
			n = n.Expression()
			continue
		case ast.IsIdentifier(n):
			s := c.GetSymbolAtLocation(n)
			if s == nil || s.ValueDeclaration() == nil || s.ValueDeclaration().End() >= n.End() {
				return true, nil
			}
			d := s.ValueDeclaration()
			if ast.IsBindingElement(d) {
				n = d
				continue
			}
			if !ast.IsVariableDeclaration(d) || !ast.IsVarConst(d) || d.Type() != nil {
				return true, nil
			}
			n = d.Initializer()
			continue
		}
		base, key := MemberOperand(n)
		if base == nil {
			if ast.IsElementAccessExpression(n) {
				n = n.Expression()
				continue
			}
			return true, nil
		}
		t := c.GetApparentType(c.GetNonNullableType(c.GetTypeAtLocation(base)))
		if s := c.GetPropertyOfType(t, key.Text()); s != nil {
			for _, root := range c.GetRootSymbols(s) {
				for _, d := range root.Declarations() {
					f := ast.GetSourceFileOfNode(d)
					if f == nil || !b.Queries.ReceiverSlots[f.FileName().AsString()][scanner.GetTokenPosOfNode(d, f, false)] {
						continue
					}
					if t.Symbol() == nil || !slices.Contains(t.Symbol().Declarations(), d.Parent) {
						return false, nil
					}
				}
			}
		}
		n = base
	}
	return true, nil
}

// A missing spread can change callback positions or the cardinality
// of the tuple adopted by a library promise. Check only the operation
// that supplied this awaited value, keeping unrelated arguments usable.
func (b flowChecks) stableAwait(c *checker.Checker, n *ast.Node) (bool, error) {
	value := ast.SkipParentheses(n.Expression())
	// A merged global interface may retain the SDK's standard then()
	// while also carrying a conflicting declaration from the repository.
	for _, part := range c.GetTypeAtLocation(value).Distributed() {
		s := part.Symbol()
		if s == nil || len(s.Declarations()) < 2 || c.GetPromisedTypeOfPromise(part) == nil {
			continue
		}
		var library, local bool
		for _, d := range s.Declarations() {
			if err := b.charge(); err != nil {
				return false, err
			}
			if f := ast.GetSourceFileOfNode(d); f != nil && bundled.IsBundled(f.FileName().AsString()) {
				library = true
			} else {
				local = true
			}
			if library && local {
				return false, nil
			}
		}
	}
	for call := value; ast.IsCallExpression(call); {
		base, key := MemberOperand(call.Expression())
		if base == nil || !bundledSymbol(c.GetSymbolAtLocation(key)) {
			break
		}
		if err := b.charge(); err != nil {
			return false, err
		}
		t := c.GetTypeAtLocation(call)
		if !bundledSymbol(t.Symbol()) || t.Symbol().Name() != "Promise" {
			break
		}
		if len(call.TypeArguments()) != 0 && invalidLibraryCall(c, call) {
			return false, nil
		}
		for _, arg := range call.Arguments() {
			arg = ast.SkipParentheses(arg)
			if ast.IsSpreadElement(arg) && !checker.IsTupleType(c.GetTypeAtLocation(arg.Expression())) {
				return false, nil
			}
			if ast.IsArrayLiteralExpression(arg) {
				for _, item := range arg.Elements() {
					if ast.IsSpreadElement(item) && c.GetTypeAtLocation(item.Expression()).Flags()&checker.TypeFlagsAnyOrUnknown != 0 {
						return false, nil
					}
				}
			}
		}
		call = ast.SkipParentheses(base)
	}
	return true, nil
}

type constructorWrites struct {
	keys    map[string]bool
	dynamic bool
}

// +spec=Check writes before using the inferred type of an unannotated
// field read. The receiver of a library callback also depends on it.
// +link=component://docs/frontend/javascript.md#模块绑定
func (b flowChecks) stableField(ctx context.Context, c *checker.Checker, s *ast.Symbol, read *ast.Node) (bool, error) {
	d := s.ValueDeclaration()
	if d != nil && ast.IsParameterDeclaration(d) && d.Type() == nil && d.Parent != nil && d.Parent.Parent != nil && ast.IsCallExpression(d.Parent.Parent) {
		base, key := MemberOperand(d.Parent.Parent.Expression())
		if base == nil || !bundledSymbol(c.GetSymbolAtLocation(key)) {
			return true, nil
		}
		_, field := MemberOperand(ast.SkipParentheses(base))
		if field == nil {
			return true, nil
		}
		s = c.GetSymbolAtLocation(field)
		if s == nil {
			return true, nil
		}
		d = s.ValueDeclaration()
	}
	if d == nil || !ast.IsPropertyDeclaration(d) || d.Type() != nil || d.Initializer() == nil ||
		!ast.IsNewExpression(ast.SkipParentheses(d.Initializer())) || !ast.IsClassLike(d.Parent) {
		return true, nil
	}
	key, ok := ast.TryGetTextOfPropertyName(d.Name())
	if !ok || ast.HasStaticModifier(d) {
		return false, nil
	}
	if !ast.HasModifier(d, ast.ModifierFlagsReadonly) {
		private := ast.IsPrivateIdentifier(d.Name()) || ast.HasModifier(d, ast.ModifierFlagsPrivate)
		if !private || !ast.IsNodeDescendantOf(read, d.Parent) {
			return false, nil
		}
		if stable, known := b.privateFields[d]; known {
			return stable, nil
		}
		stable, err := b.privateFieldType(ctx, c, d, key)
		b.privateFields[d] = stable
		return stable, err
	}
	writes, done := b.constructors[d.Parent]
	if !done {
		writes.keys = map[string]bool{}
		for _, ctor := range d.Parent.Members() {
			if !ast.IsConstructorDeclaration(ctor) || ctor.Body() == nil {
				continue
			}
			var err error
			var visit func(*ast.Node) bool
			visit = func(n *ast.Node) bool {
				if err = ctx.Err(); err != nil {
					return true
				}
				if ast.IsAccessExpression(n) && ast.SkipParentheses(n.Expression()).Kind == ast.KindThisKeyword && ast.IsAssignmentTarget(n) && ast.GetThisContainer(n, false, false) == ctor {
					if err = b.charge(); err != nil {
						return true
					}
					_, name := MemberOperand(n)
					if name == nil {
						writes.dynamic = true
						return true
					}
					writes.keys[name.Text()] = true
				}
				return n.ForEachChild(visit)
			}
			ctor.Body().ForEachChild(visit)
			if err != nil {
				return false, err
			}
		}
		b.constructors[d.Parent] = writes
	}
	return !writes.dynamic && !writes.keys[key], nil
}

// +spec=A private field may hold different instances of the same class.
// Structural compatibility alone cannot identify the method declaration.
// +link=component://docs/frontend/typescript.md#编译器提供的接收者类型
func (b flowChecks) privateFieldType(ctx context.Context, c *checker.Checker, d *ast.Node, key string) (bool, error) {
	initial := constructedType(c, d.Initializer())
	if initial == nil {
		return false, nil
	}
	for _, write := range b.writes[ast.GetSourceFileOfNode(d)] {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if err := b.charge(); err != nil {
			return false, err
		}
		if !ast.IsAccessExpression(write) {
			continue
		}
		_, name := MemberOperand(write)
		if name != nil && name.Text() != key {
			continue
		}
		var field *ast.Symbol
		if ast.IsPrivateIdentifier(d.Name()) {
			// Computed keys cannot address an ECMAScript private slot.
			if name == nil || !ast.IsPrivateIdentifier(name) {
				continue
			}
			field = c.GetSymbolAtLocation(name)
		} else {
			base := ast.SkipOuterExpressions(write.Expression(), ast.OEKParentheses|ast.OEKAssertions)
			field = c.GetPropertyOfType(c.GetTypeAtLocation(base), key)
		}
		if field == nil || field.ValueDeclaration() != d {
			continue
		}
		if name == nil || !ast.IsAssignmentExpression(write.Parent, true) {
			return false, nil
		}
		next := constructedType(c, write.Parent.AsBinaryExpression().Right)
		if next == nil || next.Symbol() != initial.Symbol() || !c.IsTypeAssignableTo(next, initial) {
			return false, nil
		}
	}
	return true, nil
}

func constructedType(c *checker.Checker, value *ast.Node) *checker.Type {
	value = ast.SkipParentheses(value)
	if !ast.IsNewExpression(value) || invalidConstruction(c, value) {
		return nil
	}
	ctor := runtimeTarget(c, c.GetSymbolAtLocation(value.Expression()))
	if ctor == nil || ctor.Flags()&ast.SymbolFlagsClass == 0 {
		return nil
	}
	t := c.GetTypeAtLocation(value)
	if t.Symbol() != ctor {
		return nil
	}
	return t
}

type guardedRead struct {
	c             *checker.Checker
	read          *ast.Node
	declared      *checker.Type
	propertyRead  bool
	declaredField bool
	numericIndex  bool
}

// +spec=When narrowing only removes null and undefined, an annotated
// local keeps its declared fields across assignments. A union must
// share the same field declaration across all remaining alternatives.
// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
func (g guardedRead) hasDeclaredField(s *ast.Symbol, actual *checker.Type) bool {
	if !ast.IsIdentifier(g.read) {
		return false
	}
	d := uniqueValueDeclaration(s)
	if d == nil || !ast.IsVariableDeclaration(d) || d.Type() == nil {
		return false
	}
	if !actual.IsUnion() {
		return true
	}
	_, name := MemberOperand(g.read.Parent)
	if name == nil {
		return false
	}
	field := g.c.GetPropertyOfType(actual, name.Text())
	if field == nil {
		return false
	}
	roots := g.c.GetRootSymbols(field)
	return len(roots) == 1 && len(roots[0].Declarations()) == 1
}

func (g guardedRead) check(ctx context.Context, b flowChecks) (bool, error) {
	body := ast.GetContainingFunction(g.read)
	for _, write := range b.writes[ast.GetSourceFileOfNode(g.read)] {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if err := b.charge(); err != nil {
			return false, err
		}
		writer := ast.GetContainingFunction(write)
		// An assignment in the outer body completed before the closure
		// was created. The checker already accounted for it at capture.
		if g.numericIndex && writer != body {
			if g.matches(g.read, write) && !g.numericStore(write) {
				return false, nil
			}
			continue
		}
		if writer == body || body != nil && ast.IsFunctionExpressionOrArrowFunction(body) && writer == ast.GetContainingFunction(body) && write.End() <= body.Pos() {
			continue
		}
		if !g.declaredField && g.matches(g.read, write) || g.mutates(write) {
			return false, nil
		}
	}
	var aliasGuard, backWrite bool
	seen := map[*ast.FlowNode]bool{}
	pending := []*ast.FlowNode{g.read.FlowNodeData().FlowNode}
	for len(pending) > 0 {
		flow := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if flow == nil || seen[flow] {
			continue
		}
		seen[flow] = true
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if err := b.charge(); err != nil {
			return false, err
		}
		n := flow.Node
		switch {
		case g.numericIndex:
			if flow.Flags&ast.FlowFlagsAssignment != 0 && ast.IsIdentifier(n) && g.matches(g.read, n) {
				if !g.numericStore(n) {
					return false, nil
				}
				if ast.IsBinaryExpression(n.Parent) && n.Parent.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
					continue
				}
			}
		case flow.Flags&(ast.FlowFlagsCondition|ast.FlowFlagsCall) != 0:
			// Only an 'in' check needs the underlying operand. Keep ordinary
			// truthiness tests intact so !x.field is never treated as a tag.
			condition := ast.SkipParentheses(n)
			test := guardOperand(condition)
			for ast.IsIdentifier(test) {
				s := g.c.GetSymbolAtLocation(test)
				if s == nil || s.ValueDeclaration() == nil {
					break
				}
				d := s.ValueDeclaration()
				if !ast.IsVariableDeclaration(d) || !ast.IsVarConst(d) || d.Initializer() == nil {
					break
				}
				source := ast.SkipParentheses(d.Initializer())
				if test == condition && g.concerns(source) {
					if !g.validTag(source) {
						return false, nil
					}
					aliasGuard = true
				}
				// The checker can narrow through inferred const conditions.
				// Follow earlier definitions to check the same evidence there.
				if d.Type() != nil || d.End() >= test.End() {
					break
				}
				if err := ctx.Err(); err != nil {
					return false, err
				}
				if err := b.charge(); err != nil {
					return false, err
				}
				test = guardOperand(source)
			}
			if ast.IsBinaryExpression(test) && test.AsBinaryExpression().OperatorToken.Kind == ast.KindInKeyword {
				expr := test.AsBinaryExpression()
				if ok, err := g.presence(ctx, b, expr); err != nil || !ok {
					return false, err
				}
				if flow == g.read.FlowNodeData().FlowNode && flow.Flags&ast.FlowFlagsTrueCondition != 0 && test == condition && g.guardsReadField(expr) {
					g.declaredField = true
				}
			} else if !g.condition(condition) {
				return false, nil
			} else if flow == g.read.FlowNodeData().FlowNode && flow.Flags&ast.FlowFlagsTrueCondition != 0 && g.propertyRead && g.guardsVariant(condition) {
				closed, err := g.completeAlternatives(ctx, b, nil)
				if err != nil {
					return false, err
				}
				g.declaredField = closed
			}
		case flow.Flags&ast.FlowFlagsSwitchClause != 0:
			stmt := n.AsFlowSwitchClauseData().SwitchStatement.AsSwitchStatement()
			if g.concerns(stmt.Expression) {
				for _, clause := range stmt.CaseBlock.AsCaseBlock().Clauses.Nodes {
					if ast.IsCaseClause(clause) && !g.caseValue(clause.AsCaseClause().Expression) {
						return false, nil
					}
				}
			}
		case flow.Flags&ast.FlowFlagsAssignment != 0:
			// +spec=Each iteration initializes a fresh const binding. A guard
			// reached through the back edge belongs to the previous value.
			// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
			if g.propertyRead && ast.IsVariableDeclaration(n) && ast.IsVarConst(n) && ast.IsForOfStatement(n.Parent.Parent) &&
				ast.IsIdentifier(g.read) && uniqueValueDeclaration(g.c.GetSymbolAtLocation(g.read)) == n {
				continue
			}
			if ast.IsIdentifier(n) && n.Pos() > g.read.End() && g.matches(g.read, n) {
				backWrite = true
			}
			if g.mutates(n) {
				return false, nil
			}
			if ast.IsVariableDeclaration(n) && n.Initializer() != nil && g.matches(g.read, n.Name()) && g.unknownTag(ast.SkipParentheses(n.Initializer())) {
				return false, nil
			}
		case flow.Flags&ast.FlowFlagsArrayMutation != 0 && ast.IsBinaryExpression(n):
			if g.mutates(n.AsBinaryExpression().Left) {
				return false, nil
			}
		}
		if flow.Antecedent != nil {
			pending = append(pending, flow.Antecedent)
		}
		for a := flow.Antecedents; a != nil; a = a.Next {
			pending = append(pending, a.Flow)
		}
	}
	// A direct guard is evaluated on every iteration. A cached condition
	// from before the loop cannot prove a value replaced on its back edge.
	return !(aliasGuard && backWrite), nil
}

// +spec=A declared number can survive a conflicting assignment in the
// checker's recovery type. Check the store itself, including loop updates.
// +link=component://docs/compiler/analysis.md#表达式类型
func (g guardedRead) numericStore(n *ast.Node) bool {
	update := n.Parent
	if ast.IsBinaryExpression(update) && update.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
		update = update.AsBinaryExpression().Right
	}
	return g.c.GetTypeAtLocation(update).Flags()&checker.TypeFlagsNumberLike != 0
}

// Compare lexical symbols and the entire property path. Only immutable
// aliases can identify the same storage across an arbitrary flow edge.
func (g guardedRead) matches(ref, n *ast.Node) bool {
	ref = ast.SkipParentheses(ref)
	n = ast.SkipParentheses(n)
	for ast.IsAccessExpression(ref) {
		_, property := MemberOperand(ref)
		base, key := MemberOperand(n)
		if base == nil || property == nil || key.Text() != property.Text() {
			return false
		}
		ref = ast.SkipParentheses(ref.Expression())
		n = ast.SkipParentheses(base)
	}
	if !ast.IsIdentifier(ref) {
		return false
	}
	target := g.c.GetSymbolAtLocation(ref)
	for ast.IsIdentifier(n) {
		s := g.c.GetSymbolAtLocation(n)
		if s == nil {
			return false
		}
		if s == target {
			return true
		}
		d := s.ValueDeclaration()
		if d == nil || !ast.IsVariableDeclaration(d) || !ast.IsVarConst(d) || d.Initializer() == nil || d.End() >= n.End() {
			return false
		}
		n = ast.SkipParentheses(d.Initializer())
	}
	return false
}

func (g guardedRead) concerns(n *ast.Node) bool {
	if g.matches(g.read, n) {
		return true
	}
	recv, _ := MemberOperand(n)
	return recv != nil && g.matches(g.read, recv)
}

func (g guardedRead) caseValue(n *ast.Node) bool {
	n = ast.SkipParentheses(n)
	if ast.IsPrimitiveLiteralValue(n, true) || n.Kind == ast.KindNullKeyword {
		return true
	}
	if ast.IsPropertyAccessExpression(n) {
		s := g.c.GetSymbolAtLocation(n.Name())
		return s != nil && s.Flags()&ast.SymbolFlagsEnumMember != 0 && !conflictingReceiver(g.c, n)
	}
	return false
}

// Negation changes the selected branch, leaving its evidence requirements intact.
func guardOperand(n *ast.Node) *ast.Node {
	for {
		n = ast.SkipOuterExpressions(n, ast.OEKParentheses|ast.OEKNonNullAssertions|ast.OEKSatisfies)
		if !ast.IsPrefixUnaryExpression(n) || n.AsPrefixUnaryExpression().Operator != ast.KindExclamationToken {
			return n
		}
		n = n.AsPrefixUnaryExpression().Operand
	}
}

func (g guardedRead) condition(n *ast.Node) bool {
	if ast.IsCallExpression(n) {
		sig := g.c.GetResolvedSignature(n)
		if sig == nil {
			return true
		}
		p := g.c.GetTypePredicateOfSignature(sig)
		if p == nil || p.ParameterIndex() < 0 || int(p.ParameterIndex()) >= len(n.Arguments()) {
			return true
		}
		i := int(p.ParameterIndex())
		if !g.matches(g.read, n.Arguments()[i]) {
			return true
		}
		if ast.IsOptionalChain(n) || conflictingReceiver(g.c, n.Expression()) {
			return false
		}
		var writes func(*ast.Node) bool
		writes = func(expr *ast.Node) bool {
			if ast.IsFunctionLike(expr) {
				return false
			}
			return ast.IsAssignmentTarget(expr) && g.matches(g.read, expr) || expr.ForEachChild(writes)
		}
		return !slices.ContainsFunc(n.Arguments()[i+1:], writes)
	}
	if !ast.IsBinaryExpression(n) {
		return g.validTag(n)
	}
	expr := n.AsBinaryExpression()
	l, r := ast.SkipParentheses(expr.Left), ast.SkipParentheses(expr.Right)
	switch op := expr.OperatorToken.Kind; op {
	case ast.KindInstanceOfKeyword:
		if !g.matches(g.read, l) {
			return true
		}
		symbol := g.c.GetSymbolAtLocation(r)
		if bundledSymbol(symbol) || augmentedLibraryConstructor(symbol) {
			return true
		}
		return !conflictingReceiver(g.c, r)
	case ast.KindEqualsEqualsToken, ast.KindExclamationEqualsToken, ast.KindEqualsEqualsEqualsToken, ast.KindExclamationEqualsEqualsToken:
		if !g.concerns(l) {
			l, r = r, l
		}
		if !g.concerns(l) {
			return true
		}
		if op == ast.KindEqualsEqualsToken || op == ast.KindExclamationEqualsToken {
			return r.Kind == ast.KindNullKeyword || ast.IsIdentifier(r) && g.c.IsUndefinedSymbol(g.c.GetSymbolAtLocation(r))
		}
		if ast.IsPropertyAccessExpression(r) && conflictingReceiver(g.c, r) {
			return false
		}
		return g.validTag(l)
	}
	return true
}

// +spec=An ambient interface can extend the instance type without
// replacing the library value used by instanceof. Only this guard
// depends solely on the constructor. Members retain their own origins.
// +link=component://docs/compiler/analysis.md#控制流与类型收窄
func augmentedLibraryConstructor(s *ast.Symbol) bool {
	value := uniqueValueDeclaration(s)
	if value == nil || !ast.IsVariableDeclaration(value) || s.Flags()&ast.SymbolFlagsAlias != 0 {
		return false
	}
	for _, d := range s.Declarations() {
		file := ast.GetSourceFileOfNode(d)
		if file == nil || HasBindingError(file, d) {
			return false
		}
		if !bundled.IsBundled(file.FileName().AsString()) && (!dependencyFile(file) || !ast.IsInterfaceDeclaration(d)) {
			return false
		}
	}
	return true
}

func bundledSymbol(s *ast.Symbol) bool {
	return s != nil && s.Flags()&ast.SymbolFlagsAlias == 0 && len(s.Declarations()) > 0 && !slices.ContainsFunc(s.Declarations(), func(d *ast.Node) bool {
		f := ast.GetSourceFileOfNode(d)
		return f == nil || !bundled.IsBundled(f.FileName().AsString())
	})
}

// +spec=An omitted base can hide the property tested by 'in'. The checker
// appends resolved bases across all declarations of a merged interface.
// Check that same total at every ancestor before trusting exclusion.
// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
func (g guardedRead) presence(ctx context.Context, b flowChecks, expr *ast.BinaryExpression) (bool, error) {
	if !g.matches(g.read, ast.SkipParentheses(expr.Right)) {
		return true, nil
	}
	key := ast.SkipParentheses(expr.Left)
	if !ast.IsStringOrNumericLiteralLike(key) {
		return false, nil
	}
	if !g.declared.IsUnion() {
		return true, nil
	}
	return g.completeAlternatives(ctx, b, key)
}

// +spec=A positive literal "key" in value test immediately guarding
// value.key can establish its unique declaration independently of older
// tests on sibling fields. Presence has already checked the union is closed.
// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
func (g guardedRead) guardsReadField(expr *ast.BinaryExpression) bool {
	if !g.propertyRead || !g.declared.IsUnion() || !g.matches(g.read, expr.Right) {
		return false
	}
	base, key := MemberOperand(g.read.Parent)
	name := ast.SkipParentheses(expr.Left)
	if base != g.read || !ast.IsStringLiteralLike(name) || name.Text() != key.Text() {
		return false
	}
	return g.uniqueField(key.Text())
}

// +spec=A fresh tag test can select a field after an earlier check
// of an optional sibling. Only the checker chooses the union variant.
// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
func (g guardedRead) guardsVariant(condition *ast.Node) bool {
	if !g.declared.IsUnion() || !g.testsDiscriminant(condition) {
		return false
	}
	recv, member := MemberOperand(g.read.Parent)
	return recv == g.read && slices.Contains(g.declared.Types(), g.c.GetTypeAtLocation(g.read)) && g.uniqueField(member.Text())
}

func (g guardedRead) testsDiscriminant(condition *ast.Node) bool {
	if !ast.IsBinaryExpression(condition) {
		return false
	}
	test := condition.AsBinaryExpression()
	if test.OperatorToken.Kind != ast.KindEqualsEqualsEqualsToken || !ast.IsStringLiteralLike(test.Right) {
		return false
	}
	base, key := MemberOperand(test.Left)
	if base == nil || !g.matches(g.read, base) {
		return false
	}
	tag := g.c.GetPropertyOfType(g.c.GetNonNullableType(g.declared), key.Text())
	return tag != nil && tag.Flags()&ast.SymbolFlagsOptional == 0 && tag.CheckFlags()&ast.CheckFlagsNonUniformAndLiteral == ast.CheckFlagsNonUniformAndLiteral
}

func (g guardedRead) uniqueField(name string) bool {
	selected := g.c.GetPropertyOfType(g.c.GetTypeAtLocation(g.read), name)
	if !declaredField(selected) {
		return false
	}
	found := false
	for _, alt := range g.declared.Types() {
		field := g.c.GetPropertyOfType(alt, name)
		if field == nil {
			continue
		}
		if !declaredField(field) || field.Declarations()[0] != selected.Declarations()[0] {
			return false
		}
		found = true
	}
	return found
}

// +spec=Only the checker selects a variant. If the other alternatives
// can also supply the field, require a fresh local discriminant check.
// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
func (g guardedRead) nestedField(ctx context.Context, b flowChecks, recv *ast.Node, actual *checker.Type) (bool, error) {
	if g.read != recv || !ast.IsAccessExpression(recv) || !g.declared.IsUnion() || !slices.Contains(g.declared.Types(), actual) {
		return false, nil
	}
	base, key := MemberOperand(recv.Parent)
	if base != recv || key == nil {
		return false, nil
	}
	field := g.c.GetPropertyOfType(actual, key.Text())
	if field == nil || field.Flags()&ast.SymbolFlagsOptional != 0 {
		return false, nil
	}
	roots := g.c.GetRootSymbols(field)
	if len(roots) != 1 || len(roots[0].Declarations()) != 1 {
		return false, nil
	}
	if ok, err := g.completeAlternatives(ctx, b, nil); err != nil || !ok {
		return false, err
	}
	for _, part := range g.declared.Types() {
		if part != actual && g.c.GetPropertyOfType(part, key.Text()) != nil {
			return g.assignedDiscriminant(ctx, b)
		}
	}
	return true, nil
}

// The read must follow the positive tag test directly. Before the
// test only walk straight-line assignments in this function.
func (g guardedRead) assignedDiscriminant(ctx context.Context, b flowChecks) (bool, error) {
	flow := g.read.FlowNodeData().FlowNode
	if flow == nil || flow.Flags&ast.FlowFlagsTrueCondition == 0 || !g.testsDiscriminant(flow.Node) {
		return false, nil
	}
	local := g.read.Expression()
	if !ast.IsIdentifier(local) {
		return false, nil
	}
	body := ast.GetContainingFunction(g.read)
	for store := flow.Antecedent; store != nil && store.Flags&ast.FlowFlagsAssignment != 0; store = store.Antecedent {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if err := b.charge(); err != nil {
			return false, err
		}
		n := store.Node
		if !ast.IsIdentifier(n) || !ast.IsAssignmentExpression(n.Parent, true) || ast.GetContainingFunction(n) != body {
			break
		}
		if g.matches(local, n) {
			return true, nil
		}
	}
	return false, nil
}

func (g guardedRead) completeAlternatives(ctx context.Context, b flowChecks, key *ast.Node) (bool, error) {
	named := key != nil && ast.IsStringLiteralLike(key) && !jsnum.IsNumericLiteralName(key.Text())
	pending := slices.Clone(g.declared.Types())
	seen := map[*checker.Type]bool{}
	for len(pending) > 0 {
		t := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if t.ObjectFlags()&checker.ObjectFlagsReference != 0 && t.Target() != nil {
			t = t.Target()
		}
		if seen[t] {
			continue
		}
		seen[t] = true
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if err := b.charge(); err != nil {
			return false, err
		}
		// A numeric index cannot supply an unrelated literal property.
		// Other index signatures remain open.
		for _, index := range g.c.GetIndexInfosOfType(t) {
			if !named || index.KeyType().Flags() != checker.TypeFlagsNumber {
				return false, nil
			}
		}
		if incompleteBase(g.c, t) {
			return false, nil
		}
		if t.IsIntersection() {
			pending = append(pending, t.Types()...)
		} else if t.ObjectFlags()&checker.ObjectFlagsInterface != 0 {
			pending = append(pending, g.c.GetBaseTypes(t)...)
		}
	}
	return true, nil
}

func incompleteBase(c *checker.Checker, t *checker.Type) bool {
	if t.ObjectFlags()&checker.ObjectFlagsInterface == 0 || t.Symbol() == nil {
		return false
	}
	declared := 0
	for _, d := range t.Symbol().Declarations() {
		if ast.IsInterfaceDeclaration(d) {
			declared += len(ast.GetExtendsHeritageClauseElements(d))
		}
	}
	return declared > len(c.GetBaseTypes(t))
}

func (g guardedRead) validTag(n *ast.Node) bool {
	base, key := MemberOperand(n)
	if base == nil || !g.matches(g.read, base) || !g.declared.IsUnion() {
		return true
	}
	// +spec=An optional field can establish that its receiver exists.
	// Only choosing between distinct variants requires a discriminant.
	// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
	if present := g.c.GetNonNullableType(g.declared); g.declaredField || !present.IsUnion() && present == g.c.GetTypeAtLocation(g.read) {
		return true
	}
	// A guard that leaves the receiver type unchanged does not select
	// between the remaining variants, even if there are several.
	if g.propertyRead {
		actual := g.c.GetTypeAtLocation(g.read)
		if g.c.GetTypeAtLocation(base) == actual || !actual.IsUnion() && g.exclusiveField(key.Text(), actual) {
			return true
		}
	}
	if used, name := MemberOperand(g.read.Parent); used == g.read && name.Text() != key.Text() {
		if p := g.c.GetPropertyOfType(g.declared, name.Text()); p != nil && p.Flags()&ast.SymbolFlagsOptional != 0 {
			// A required discriminant selects a field declaration without
			// proving the field is present on the selected variant.
			tag := g.c.GetPropertyOfType(g.declared, key.Text())
			if !g.propertyRead || tag == nil || tag.Flags()&ast.SymbolFlagsOptional != 0 ||
				tag.CheckFlags()&ast.CheckFlagsNonUniformAndLiteral != ast.CheckFlagsNonUniformAndLiteral {
				return false
			}
		}
	}
	for _, t := range g.declared.Types() {
		p := g.c.GetPropertyOfType(t, key.Text())
		if p != nil && p.Flags()&ast.SymbolFlagsOptional != 0 && slices.ContainsFunc(p.Declarations(), ast.HasQuestionToken) {
			return false
		}
		if t.ObjectFlags()&checker.ObjectFlagsInterface != 0 {
			var tag *checker.Type
			for _, parent := range g.c.GetBaseTypes(t) {
				if v := g.c.GetTypeOfPropertyOfType(parent, key.Text()); v != nil {
					if tag != nil && tag != v {
						return false
					}
					tag = v
				}
			}
		}
	}
	return true
}

// +spec=In a pair of alternatives, an explicit optional never field
// excludes a value supplied by the required field on the other side.
// Only the checker can select the surviving alternative.
// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
func (g guardedRead) exclusiveField(name string, actual *checker.Type) bool {
	parts := g.declared.Types()
	if len(parts) != 2 || !slices.Contains(parts, actual) {
		return false
	}
	var excluded bool
	for _, part := range parts {
		field := g.c.GetPropertyOfType(part, name)
		if field == nil {
			return false
		}
		if field.Flags()&ast.SymbolFlagsOptional == 0 {
			continue
		}
		d := uniqueValueDeclaration(field)
		if excluded || d == nil || !ast.IsPropertySignatureDeclaration(d) || !ast.HasQuestionToken(d) || d.Type() == nil || d.Type().Kind != ast.KindNeverKeyword {
			return false
		}
		excluded = true
	}
	return excluded
}

// A recovered any on the discriminant does not establish a variant
// merely because the other fields happen to fit that variant.
func (g guardedRead) unknownTag(obj *ast.Node) bool {
	if !ast.IsObjectLiteralExpression(obj) || !g.declared.IsUnion() {
		return false
	}
	seen := map[string]bool{}
	for _, p := range obj.Properties() {
		if !ast.IsPropertyAssignment(p) {
			continue
		}
		key, ok := ast.TryGetTextOfPropertyName(p.Name())
		if !ok {
			if len(seen) > 0 && ast.IsComputedPropertyName(p.Name()) {
				// A later unknown property can replace any preceding tag.
				name := g.c.GetTypeAtLocation(p.Name().Expression())
				if !name.IsStringLiteral() || seen[checker.GetPropertyNameFromType(name)] {
					return true
				}
			}
			continue
		}
		tag := g.c.GetPropertyOfType(g.declared, key)
		if tag != nil && tag.CheckFlags()&ast.CheckFlagsNonUniformAndLiteral == ast.CheckFlagsNonUniformAndLiteral {
			if seen[key] || g.c.GetTypeAtLocation(p.Initializer()).Flags()&checker.TypeFlagsAnyOrUnknown != 0 {
				return true
			}
			seen[key] = true
		}
	}
	return false
}

func (g guardedRead) mutates(n *ast.Node) bool {
	if !ast.IsElementAccessExpression(n) && !ast.IsPropertyAccessExpression(n) {
		return false
	}
	if g.matches(g.read, n) {
		return true
	}
	if !g.matches(g.read, n.Expression()) {
		return false
	}
	_, key := MemberOperand(n)
	if key == nil {
		return true
	}
	if !g.declared.IsUnion() {
		return false
	}
	// A sibling assignment leaves the tested path alone.
	p := g.c.GetPropertyOfType(g.declared, key.Text())
	if p == nil {
		return false
	}
	return p.CheckFlags()&ast.CheckFlagsNonUniformAndLiteral == ast.CheckFlagsNonUniformAndLiteral
}
